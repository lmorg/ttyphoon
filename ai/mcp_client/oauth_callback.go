package mcp_client

import (
	"context"
	_ "embed"
	"fmt"
	"html/template"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/lmorg/ttyphoon/app"
	"github.com/lmorg/ttyphoon/types"
)

//go:embed callback_complete.html
var _HTML_CALLBACK_COMPLETE string

var oauthCallbackPageTemplate = template.Must(template.New("oauth-callback-page").Parse(_HTML_CALLBACK_COMPLETE))

type oauthCallbackPageModel struct {
	AppName string
	Bg      *types.Colour
	Fg      *types.Colour
	Accent  *types.Colour
}

func renderOAuthCallbackPage(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	return oauthCallbackPageTemplate.Execute(w, oauthCallbackPageModel{
		AppName: app.Name(),
		Bg:      types.SGR_COLOR_BACKGROUND,
		Fg:      types.SGR_COLOR_FOREGROUND,
		Accent:  types.SGR_COLOR_ACCENT,
	})
}

type OAuthCallbackServer struct {
	server   *http.Server
	listener net.Listener
	result   chan OAuthCallbackResult
	err      chan error
}

type OAuthCallbackResult struct {
	Code  string
	State string
	Iss   string
}

type CustomOAuthCallback struct {
	state  string
	result chan OAuthCallbackResult
	err    chan error
}

var customOAuthCallbacks struct {
	sync.Mutex
	active  map[string]*CustomOAuthCallback
	pending map[string]customPendingCallback
}

type customPendingCallback struct {
	result  OAuthCallbackResult
	err     error
	expires time.Time
}

func init() {
	customOAuthCallbacks.active = make(map[string]*CustomOAuthCallback)
	customOAuthCallbacks.pending = make(map[string]customPendingCallback)
}

func isCustomTTYphoonRedirect(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u != nil && strings.EqualFold(u.Scheme, "ttyphoon") &&
		strings.EqualFold(u.Host, "oauth") && u.EscapedPath() == "/callback"
}

func startCustomTTYphoonCallback(expectedState string) (*CustomOAuthCallback, error) {
	if strings.TrimSpace(expectedState) == "" {
		return nil, fmt.Errorf("OAuth callback state is required")
	}
	callback := &CustomOAuthCallback{
		state:  expectedState,
		result: make(chan OAuthCallbackResult, 1),
		err:    make(chan error, 1),
	}

	customOAuthCallbacks.Lock()
	if _, exists := customOAuthCallbacks.active[expectedState]; exists {
		customOAuthCallbacks.Unlock()
		return nil, fmt.Errorf("an OAuth callback is already active for this state")
	}
	customOAuthCallbacks.active[expectedState] = callback
	pending, exists := customOAuthCallbacks.pending[expectedState]
	if exists && time.Now().Before(pending.expires) {
		delete(customOAuthCallbacks.pending, expectedState)
		customOAuthCallbacks.Unlock()
		if pending.err != nil {
			callback.err <- pending.err
		} else {
			callback.result <- pending.result
		}
		return callback, nil
	}
	delete(customOAuthCallbacks.pending, expectedState)
	customOAuthCallbacks.Unlock()
	return callback, nil
}

func (c *CustomOAuthCallback) Close() {
	customOAuthCallbacks.Lock()
	if customOAuthCallbacks.active[c.state] == c {
		delete(customOAuthCallbacks.active, c.state)
	}
	customOAuthCallbacks.Unlock()
}

func (c *CustomOAuthCallback) WaitContext(ctx context.Context) (*OAuthCallbackResult, error) {
	select {
	case result := <-c.result:
		return &result, nil
	case err := <-c.err:
		return nil, err
	case <-ctx.Done():
		return nil, fmt.Errorf("waiting for OAuth callback: %w", ctx.Err())
	}
}

// HandleExternalOAuthCallback validates and forwards an OS-routed OAuth callback.
// Matching callbacks may arrive before the authorization wait is installed and
// remain pending for a bounded two-minute period.
func HandleExternalOAuthCallback(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("invalid external OAuth callback: %w", err)
	}
	if u == nil || u.User != nil || u.Port() != "" ||
		!strings.EqualFold(u.Scheme, "ttyphoon") ||
		!strings.EqualFold(u.Host, "oauth") ||
		u.EscapedPath() != "/callback" ||
		u.Fragment != "" {
		return fmt.Errorf("invalid external OAuth callback URL")
	}

	state := u.Query().Get("state")
	if strings.TrimSpace(state) == "" {
		return fmt.Errorf("external OAuth callback missing state")
	}
	code := u.Query().Get("code")
	iss := u.Query().Get("iss")
	providerError := u.Query().Get("error")

	var result OAuthCallbackResult
	var callbackErr error
	switch {
	case providerError != "":
		callbackErr = fmt.Errorf("OAuth authorization failed: %s", providerError)
	case code == "":
		return fmt.Errorf("external OAuth callback missing code")
	default:
		result = OAuthCallbackResult{Code: code, State: state, Iss: iss}
	}

	customOAuthCallbacks.Lock()
	now := time.Now()
	for pendingState, pending := range customOAuthCallbacks.pending {
		if now.After(pending.expires) {
			delete(customOAuthCallbacks.pending, pendingState)
		}
	}
	callback, active := customOAuthCallbacks.active[state]
	if !active {
		if len(customOAuthCallbacks.active) > 0 {
			customOAuthCallbacks.Unlock()
			return fmt.Errorf("OAuth callback state does not match the active sign-in attempt")
		}
		customOAuthCallbacks.pending[state] = customPendingCallback{
			result:  result,
			err:     callbackErr,
			expires: now.Add(2 * time.Minute),
		}
		customOAuthCallbacks.Unlock()
		return nil
	}
	customOAuthCallbacks.Unlock()

	if callbackErr != nil {
		select {
		case callback.err <- callbackErr:
		default:
		}
		return callbackErr
	}
	select {
	case callback.result <- result:
	default:
	}
	return nil
}

func StartOAuthCallbackServer(redirectURI string) (*OAuthCallbackServer, error) {
	return startOAuthCallbackServer(redirectURI, "")
}

func startOAuthCallbackServer(redirectURI, expectedState string) (*OAuthCallbackServer, error) {
	log.Printf("[debug] MCP OAuth: starting callback server redirect_uri=%q", redirectURI)
	u, err := url.Parse(redirectURI)
	if err != nil {
		return nil, fmt.Errorf("invalid redirect URI: %w", err)
	}
	if u.Scheme != "http" {
		return nil, fmt.Errorf("redirect URI must use http loopback for automatic callback capture")
	}
	host := u.Hostname()
	if host != "127.0.0.1" && host != "localhost" {
		return nil, fmt.Errorf("redirect URI host must be localhost or 127.0.0.1")
	}
	if u.Port() == "" {
		return nil, fmt.Errorf("redirect URI must include a port")
	}

	path := u.Path
	if path == "" {
		path = "/"
	}

	result := make(chan OAuthCallbackResult, 1)
	errCh := make(chan error, 1)
	mux := http.NewServeMux()
	mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		log.Printf("[debug] MCP OAuth: callback request received remote=%q path=%q host=%q", r.RemoteAddr, r.URL.Path, r.Host)
		code := r.URL.Query().Get("code")
		state := r.URL.Query().Get("state")
		if expectedState != "" && state != expectedState {
			http.Error(w, "OAuth state does not match the active sign-in attempt", http.StatusBadRequest)
			return
		}
		if failure := r.URL.Query().Get("error"); failure != "" && state != "" {
			http.Error(w, "Authorization failed. You can close this window.", http.StatusBadRequest)
			select {
			case errCh <- fmt.Errorf("OAuth authorization failed: %s", failure):
			default:
			}
			return
		}
		if code == "" || state == "" {
			log.Printf("[error] MCP OAuth: callback missing code or state")
			http.Error(w, "Missing code or state", http.StatusBadRequest)
			return
		}

		if err := renderOAuthCallbackPage(w); err != nil {
			log.Printf("[error] MCP OAuth: failed to render callback page: %v", err)
			http.Error(w, "Authentication complete. You can close this window.", http.StatusOK)
		}
		select {
		case result <- OAuthCallbackResult{Code: code, State: state, Iss: r.URL.Query().Get("iss")}:
		default:
		}
	})

	listener, err := net.Listen("tcp", u.Host)
	if err != nil {
		return nil, fmt.Errorf("cannot listen on OAuth callback URI %s: %w", redirectURI, err)
	}
	log.Printf("[debug] MCP OAuth: callback server listening on %q", listener.Addr().String())

	server := &http.Server{Handler: mux}
	go func() {
		if serveErr := server.Serve(listener); serveErr != nil && serveErr != http.ErrServerClosed {
			log.Printf("[error] MCP OAuth: callback server serve error: %v", serveErr)
			errCh <- serveErr
		}
	}()

	return &OAuthCallbackServer{server: server, listener: listener, result: result, err: errCh}, nil
}

func (s *OAuthCallbackServer) Wait(timeout time.Duration) (*OAuthCallbackResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return s.WaitContext(ctx)
}

func (s *OAuthCallbackServer) WaitContext(ctx context.Context) (*OAuthCallbackResult, error) {
	select {
	case res := <-s.result:
		log.Printf("[debug] MCP OAuth: callback wait completed state_present=%t code_len=%d", res.State != "", len(res.Code))
		return &res, nil
	case err := <-s.err:
		log.Printf("[error] MCP OAuth: callback wait failed: %v", err)
		return nil, fmt.Errorf("OAuth callback server error: %w", err)
	case <-ctx.Done():
		return nil, fmt.Errorf("waiting for OAuth callback: %w", ctx.Err())
	}
}

func (s *OAuthCallbackServer) Close() {
	log.Printf("[info] MCP OAuth: shutting down callback server")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.server.Shutdown(ctx); err != nil {
		_ = s.server.Close()
	}
	_ = s.listener.Close()
}
