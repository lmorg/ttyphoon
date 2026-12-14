package remote

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/lmorg/ttyphoon/config"
)

const (
	askpassModeEnv    = "TTYPHOON_REMOTE_ASKPASS"
	askpassSocketEnv  = "TTYPHOON_REMOTE_ASKPASS_SOCKET"
	askpassTokenEnv   = "TTYPHOON_REMOTE_ASKPASS_TOKEN"
	askpassOptionsEnv = "TTYPHOON_REMOTE_ASKPASS_OPTIONS"
)

type PromptKind string

const (
	PromptApproval PromptKind = "approval"
	PromptConfirm  PromptKind = "confirm"
	PromptSecret   PromptKind = "secret"
	PromptNotice   PromptKind = "notice"
)

type Prompt struct {
	Kind        PromptKind
	Destination Destination
	Message     string
}

// CredentialsChangedError requests a new connection without sending the password
// to the old account. Its error text must never include the credentials.
type CredentialsChangedError struct {
	User     string
	Password string
}

func (*CredentialsChangedError) Error() string { return "SSH username changed; reconnect required" }

// Prompter must return an error when the user cancels or declines a prompt.
// Confirmation prompts must return "yes" when accepted.
type Prompter interface {
	Prompt(context.Context, Prompt) (string, error)
}

type askpassRequest struct {
	Token   string `json:"token"`
	Message string `json:"message"`
	Hint    string `json:"hint"`
}

type askpassResponse struct {
	Value string `json:"value"`
	Error string `json:"error,omitempty"`
}

type askpassServer struct {
	listener net.Listener
	token    string
	ctx      context.Context
	cancel   context.CancelFunc
	failed   chan error
	wg       sync.WaitGroup
	settings config.RemotePromptTransportConfig
}

func newAskpassServer(socket string, destination Destination, prompter Prompter) (*askpassServer, error) {
	settings := config.RemoteSettings().PromptTransport
	if err := settings.Validate(); err != nil {
		return nil, err
	}
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return nil, fmt.Errorf("create SSH prompt token: %w", err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return nil, fmt.Errorf("listen for SSH prompts: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	server := &askpassServer{listener: listener, token: hex.EncodeToString(random), ctx: ctx, cancel: cancel, failed: make(chan error, 1)}
	server.settings = settings
	server.wg.Add(1)
	go server.serve(destination, prompter)
	return server, nil
}

func (s *askpassServer) serve(destination Destination, prompter Prompter) {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer conn.Close()
			_ = conn.SetReadDeadline(time.Now().Add(s.settings.Timeout))
			var request askpassRequest
			if err := json.NewDecoder(io.LimitReader(conn, s.settings.MaxMessageSizeKB*1024)).Decode(&request); err != nil {
				return
			}
			_ = conn.SetReadDeadline(time.Time{})
			if subtle.ConstantTimeCompare([]byte(request.Token), []byte(s.token)) != 1 {
				return
			}
			ctx, cancel := context.WithCancel(s.ctx)
			defer cancel()
			go func() {
				var b [1]byte
				_, _ = conn.Read(b[:])
				cancel()
			}()
			kind := PromptSecret
			if request.Hint == "none" {
				kind = PromptNotice
			} else if request.Hint == "confirm" ||
				strings.Contains(request.Message, "Are you sure you want to continue connecting (yes/no") {
				kind = PromptConfirm
			}
			value, err := prompter.Prompt(ctx, Prompt{Kind: kind, Destination: destination, Message: request.Message})
			if err != nil || strings.ContainsAny(value, "\r\n\x00") {
				failure := errors.New("SSH prompt cancelled or invalid")
				var changed *CredentialsChangedError
				if errors.As(err, &changed) {
					failure = err
				}
				select {
				case s.failed <- failure:
				default:
				}
				_ = json.NewEncoder(conn).Encode(askpassResponse{Error: "SSH prompt cancelled or invalid"})
				return
			}
			if kind == PromptConfirm && value != "yes" {
				_ = json.NewEncoder(conn).Encode(askpassResponse{Error: "SSH confirmation declined"})
				select {
				case s.failed <- errors.New("SSH confirmation declined"):
				default:
				}
				return
			}
			_ = json.NewEncoder(conn).Encode(askpassResponse{Value: value})
		}()
	}
}

func (s *askpassServer) close() {
	s.cancel()
	_ = s.listener.Close()
	s.wg.Wait()
}

// RunAskpass handles the private SSH_ASKPASS subprocess mode.
// The returned boolean is false during normal application startup.
func RunAskpass(args []string, output io.Writer) (bool, error) {
	if os.Getenv(askpassModeEnv) != "1" {
		return false, nil
	}
	if len(args) != 1 || os.Getenv(askpassSocketEnv) == "" || os.Getenv(askpassTokenEnv) == "" || os.Getenv(askpassOptionsEnv) == "" {
		return true, errors.New("invalid SSH prompt invocation")
	}
	var settings config.RemotePromptTransportConfig
	if err := json.Unmarshal([]byte(os.Getenv(askpassOptionsEnv)), &settings); err != nil {
		return true, fmt.Errorf("decode SSH prompt settings: %w", err)
	}
	if err := settings.Validate(); err != nil {
		return true, err
	}
	request := askpassRequest{
		Token: os.Getenv(askpassTokenEnv), Message: args[0], Hint: os.Getenv("SSH_ASKPASS_PROMPT"),
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return true, fmt.Errorf("encode SSH prompt: %w", err)
	}
	if int64(len(payload)) > settings.MaxMessageSizeKB*1024 {
		return true, fmt.Errorf("SSH prompt request exceeds the configured message size")
	}
	conn, err := net.DialTimeout("unix", os.Getenv(askpassSocketEnv), settings.Timeout)
	if err != nil {
		return true, fmt.Errorf("connect SSH prompt: %w", err)
	}
	defer conn.Close()
	if _, err := io.Copy(conn, bytes.NewReader(payload)); err != nil {
		return true, fmt.Errorf("send SSH prompt: %w", err)
	}
	var response askpassResponse
	if err := json.NewDecoder(io.LimitReader(conn, settings.MaxMessageSizeKB*1024)).Decode(&response); err != nil {
		return true, fmt.Errorf("read SSH prompt response: %w", err)
	}
	if response.Error != "" {
		return true, errors.New(response.Error)
	}
	if _, err := fmt.Fprintln(output, response.Value); err != nil {
		return true, fmt.Errorf("return SSH prompt response: %w", err)
	}
	return true, nil
}
