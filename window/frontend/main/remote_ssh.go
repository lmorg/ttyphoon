package mainwindow

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/lmorg/ttyphoon/utils/remote"
	runtime "github.com/lmorg/ttyphoon/utils/wailsruntime"
)

type remotePromptResponse struct {
	value    string
	user     string
	accepted bool
}

type remotePrompter struct {
	app     *WApp
	gate    chan struct{}
	mu      sync.Mutex
	pending map[string]chan remotePromptResponse
	users   map[string]string
}

type remotePromptEvent struct {
	ID         string            `json:"id"`
	Kind       remote.PromptKind `json:"kind"`
	Host       string            `json:"host"`
	User       string            `json:"user"`
	Address    string            `json:"address"`
	Port       int               `json:"port"`
	Message    string            `json:"message"`
	ChangeUser bool              `json:"changeUser"`
}

func newRemotePrompter(app *WApp) *remotePrompter {
	return &remotePrompter{app: app, gate: make(chan struct{}, 1), pending: make(map[string]chan remotePromptResponse)}
}

func (p *remotePrompter) Prompt(ctx context.Context, prompt remote.Prompt) (string, error) {
	if p.app.ctx == nil || p.app.uiRuntime == nil {
		return "", errors.New("SSH prompt window is unavailable")
	}
	event := remotePromptEvent{
		Kind: prompt.Kind, Host: prompt.Destination.Host, User: prompt.Destination.User,
		Address: prompt.Destination.Address, Port: prompt.Destination.Port, Message: prompt.Message,
		ChangeUser: isSSHPasswordPrompt(prompt),
	}
	if prompt.Kind == remote.PromptNotice {
		runtime.EventsEmit(p.app.ctx, "remoteSSHNotice", event)
		return "", nil
	}
	select {
	case p.gate <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	defer func() { <-p.gate }()
	event.ID = uuid.NewString()
	response := make(chan remotePromptResponse, 1)
	p.mu.Lock()
	p.pending[event.ID] = response
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.pending, event.ID)
		p.mu.Unlock()
	}()
	runtime.WindowShow(p.app.ctx)
	runtime.EventsEmit(p.app.ctx, "remoteSSHPrompt", event)
	select {
	case result := <-response:
		if !result.accepted {
			return "", errors.New("SSH prompt cancelled")
		}
		if prompt.Kind == remote.PromptApproval || prompt.Kind == remote.PromptConfirm {
			return "yes", nil
		}
		if event.ChangeUser && result.user != "" && result.user != prompt.Destination.User {
			return "", &remote.CredentialsChangedError{User: result.user, Password: result.value}
		}
		return result.value, nil
	case <-ctx.Done():
		runtime.EventsEmit(p.app.ctx, "remoteSSHPromptCancel", event.ID)
		return "", ctx.Err()
	}
}

// RemoteSSHRespond answers the currently displayed SSH prompt.
func (a *WApp) RemoteSSHRespond(id, value string, accepted bool) error {
	return a.respondRemoteSSH(id, "", value, accepted)
}

// RemoteSSHRespondWithUser submits the username and password together.
func (a *WApp) RemoteSSHRespondWithUser(id, user, value string, accepted bool) error {
	if accepted {
		if err := remote.ValidateUser(user); err != nil {
			return err
		}
	}
	return a.respondRemoteSSH(id, user, value, accepted)
}

func (a *WApp) respondRemoteSSH(id, user, value string, accepted bool) error {
	if a.remotePrompter == nil {
		return errors.New("SSH prompt is unavailable")
	}
	a.remotePrompter.mu.Lock()
	response, ok := a.remotePrompter.pending[id]
	if ok {
		delete(a.remotePrompter.pending, id)
	}
	a.remotePrompter.mu.Unlock()
	if !ok {
		return errors.New("SSH prompt is no longer active")
	}
	select {
	case response <- remotePromptResponse{user: user, value: value, accepted: accepted}:
		return nil
	default:
		return errors.New("SSH prompt has already been answered")
	}
}

func isSSHPasswordPrompt(prompt remote.Prompt) bool {
	message := strings.ToLower(prompt.Message)
	return prompt.Kind == remote.PromptSecret && strings.Contains(message, "password") && !strings.Contains(message, "passphrase")
}

type remoteCredentialPrompter struct {
	*remotePrompter
	previous        remote.Destination
	password        string
	pendingPassword bool
}

func (p *remoteCredentialPrompter) Prompt(ctx context.Context, prompt remote.Prompt) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if prompt.Kind == remote.PromptApproval && prompt.Destination.Host == p.previous.Host &&
		prompt.Destination.Address == p.previous.Address && prompt.Destination.Port == p.previous.Port {
		return "yes", nil
	}
	if p.pendingPassword && isSSHPasswordPrompt(prompt) {
		password := p.password
		p.password = ""
		p.pendingPassword = false
		return password, nil
	}
	return p.remotePrompter.Prompt(ctx, prompt)
}

func (a *WApp) connectRemote(ctx context.Context, host string, environment map[string]string) (*remote.Session, error) {
	if a.remoteManager == nil || a.remotePrompter == nil {
		return nil, errors.New("SSH connection manager is unavailable")
	}
	a.remotePrompter.mu.Lock()
	user := a.remotePrompter.users[host]
	a.remotePrompter.mu.Unlock()
	var destination remote.Destination
	var err error
	if user == "" {
		destination, err = remote.Resolve(ctx, host, environment)
	} else {
		destination, err = remote.ResolveForUser(ctx, host, environment, user)
	}
	if err != nil {
		return nil, err
	}
	if !destination.Remote {
		return nil, fmt.Errorf("host %q is local", destination.Host)
	}
	var prompter remote.Prompter = a.remotePrompter
	for {
		session, err := a.remoteManager.Connect(ctx, destination, environment, prompter)
		if credentials, ok := prompter.(*remoteCredentialPrompter); ok {
			credentials.password = ""
		}
		if err == nil {
			a.remotePrompter.mu.Lock()
			if a.remotePrompter.users == nil {
				a.remotePrompter.users = make(map[string]string)
			}
			a.remotePrompter.users[host] = destination.User
			a.remotePrompter.mu.Unlock()
			return session, nil
		}
		var changed *remote.CredentialsChangedError
		if !errors.As(err, &changed) {
			return nil, err
		}
		previous := destination
		destination, err = remote.ResolveForUser(ctx, host, environment, changed.User)
		if err != nil {
			return nil, err
		}
		prompter = &remoteCredentialPrompter{
			remotePrompter: a.remotePrompter, previous: previous,
			password: changed.Password, pendingPassword: true,
		}
	}
}
