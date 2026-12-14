package mainwindow

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lmorg/ttyphoon/types"
	"github.com/lmorg/ttyphoon/utils/remote"
	"github.com/lmorg/ttyphoon/utils/wailsruntime"
)

type remoteTestEvent struct {
	name string
	data []any
}

type remoteTestRuntime struct {
	types.DesktopRuntime
	events chan remoteTestEvent
}

func (r *remoteTestRuntime) Emit(name string, data ...any) {
	r.events <- remoteTestEvent{name: name, data: data}
}

func (*remoteTestRuntime) ShowWindow() {}

func TestRemotePrompterAnswersAndCancels(t *testing.T) {
	desktop := &remoteTestRuntime{events: make(chan remoteTestEvent, 4)}
	app := &WApp{uiRuntime: desktop, ctx: wailsruntime.WithRuntime(context.Background(), desktop)}
	app.remotePrompter = newRemotePrompter(app)
	destination := remote.Destination{Host: "host", Address: "192.0.2.1", User: "user", Port: 22}
	result := make(chan string, 1)
	go func() {
		value, _ := app.remotePrompter.Prompt(context.Background(), remote.Prompt{
			Kind: remote.PromptSecret, Destination: destination, Message: "Password:",
		})
		result <- value
	}()
	event := <-desktop.events
	payload := event.data[0].(remotePromptEvent)
	if event.name != "remoteSSHPrompt" || payload.Kind != remote.PromptSecret || payload.Message != "Password:" {
		t.Fatalf("unexpected prompt: %+v", event)
	}
	if err := app.RemoteSSHRespond(payload.ID, "test-secret", true); err != nil {
		t.Fatal(err)
	}
	if got := <-result; got != "test-secret" {
		t.Fatal("secret was not returned to the SSH prompt")
	}
	if err := app.RemoteSSHRespond(payload.ID, "other", true); err == nil {
		t.Fatal("accepted a response to an expired prompt")
	}

	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan error, 1)
	go func() {
		_, err := app.remotePrompter.Prompt(ctx, remote.Prompt{Kind: remote.PromptApproval, Destination: destination})
		finished <- err
	}()
	event = <-desktop.events
	payload = event.data[0].(remotePromptEvent)
	cancel()
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled prompt: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled prompt did not finish")
	}
	event = <-desktop.events
	if event.name != "remoteSSHPromptCancel" || event.data[0] != payload.ID {
		t.Fatalf("missing prompt cancellation: %+v", event)
	}
}

func TestRemotePrompterChangesUsernameOnlyForPasswords(t *testing.T) {
	for _, test := range []struct {
		message    string
		user       string
		changeUser bool
		wantChange bool
	}{
		{"Password:", "actual-user", true, true},
		{"Password:", "assumed-user", true, false},
		{"Enter passphrase for key:", "actual-user", false, false},
	} {
		t.Run(test.message+test.user, func(t *testing.T) {
			desktop := &remoteTestRuntime{events: make(chan remoteTestEvent, 4)}
			app := &WApp{uiRuntime: desktop, ctx: wailsruntime.WithRuntime(context.Background(), desktop)}
			app.remotePrompter = newRemotePrompter(app)
			result := make(chan error, 1)
			go func() {
				value, err := app.remotePrompter.Prompt(context.Background(), remote.Prompt{
					Kind: remote.PromptSecret, Message: test.message,
					Destination: remote.Destination{User: "assumed-user"},
				})
				if err == nil && value != "test-secret" {
					err = errors.New("password not returned")
				}
				result <- err
			}()
			payload := (<-desktop.events).data[0].(remotePromptEvent)
			if payload.User != "assumed-user" || payload.ChangeUser != test.changeUser {
				t.Fatalf("prompt = %+v", payload)
			}
			if err := app.RemoteSSHRespondWithUser(payload.ID, "bad user", "test-secret", true); err == nil {
				t.Fatal("invalid username accepted")
			}
			if err := app.RemoteSSHRespondWithUser(payload.ID, test.user, "test-secret", true); err != nil {
				t.Fatal(err)
			}
			err := <-result
			var changed *remote.CredentialsChangedError
			if errors.As(err, &changed) != test.wantChange {
				t.Fatalf("username change = %v, want %t", err, test.wantChange)
			}
			if changed != nil && (changed.User != test.user || changed.Password != "test-secret") {
				t.Fatal("changed credentials were not preserved")
			}
		})
	}
}

func TestRemoteCredentialPrompterUsesPasswordOnceAndReapprovesChangedDestination(t *testing.T) {
	desktop := &remoteTestRuntime{events: make(chan remoteTestEvent, 4)}
	app := &WApp{uiRuntime: desktop, ctx: wailsruntime.WithRuntime(context.Background(), desktop)}
	previous := remote.Destination{Host: "host", User: "old-user", Address: "address", Port: 22}
	current := previous
	current.User = "new-user"
	p := &remoteCredentialPrompter{
		remotePrompter: newRemotePrompter(app), previous: previous,
		password: "test-secret", pendingPassword: true,
	}
	app.remotePrompter = p.remotePrompter
	if value, err := p.Prompt(context.Background(), remote.Prompt{Kind: remote.PromptApproval, Destination: current}); err != nil || value != "yes" {
		t.Fatalf("same destination approval = %q, %v", value, err)
	}
	passwordPrompt := remote.Prompt{Kind: remote.PromptSecret, Message: "Password:", Destination: current}
	if value, err := p.Prompt(context.Background(), passwordPrompt); err != nil || value != "test-secret" || p.password != "" {
		t.Fatalf("submitted password = %q, %v", value, err)
	}
	for _, prompt := range []remote.Prompt{
		passwordPrompt,
		{Kind: remote.PromptApproval, Destination: remote.Destination{Host: "host", Address: "other-address", Port: 22}},
	} {
		done := make(chan error, 1)
		go func() {
			_, err := p.Prompt(context.Background(), prompt)
			done <- err
		}()
		payload := (<-desktop.events).data[0].(remotePromptEvent)
		if err := app.RemoteSSHRespond(payload.ID, "", false); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err == nil {
			t.Fatal("cancelled prompt was accepted")
		}
	}
}
