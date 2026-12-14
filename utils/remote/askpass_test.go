package remote

import (
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAskpassRejectsInvalidTokenAndSignalsCancellation(t *testing.T) {
	loadRemoteTestConfig(t, "Remote:\n  PromptTransport:\n    MaxMessageSizeKB: 1\n")
	dir, err := os.MkdirTemp("", "tp-askpass-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(dir)
	path := filepath.Join(dir, "prompt")
	prompter := &testPrompter{decline: PromptSecret}
	server, err := newAskpassServer(path, Destination{}, prompter)
	if err != nil {
		t.Fatal(err)
	}
	defer server.close()
	request := func(token, message string) {
		t.Helper()
		conn, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if err := json.NewEncoder(conn).Encode(askpassRequest{Token: token, Message: message}); err != nil {
			t.Fatal(err)
		}
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		var response askpassResponse
		_ = json.NewDecoder(conn).Decode(&response)
	}
	request("invalid", "Password:")
	if prompter.count(PromptSecret) != 0 {
		t.Fatal("invalid token reached the prompt")
	}
	request(server.token, "Password:"+strings.Repeat("x", 1500))
	if prompter.count(PromptSecret) != 0 {
		t.Fatal("oversized request reached the prompt")
	}
	request(server.token, "Password:")
	select {
	case <-server.failed:
	case <-time.After(time.Second):
		t.Fatal("prompt cancellation was not signalled")
	}

	if prompter.count(PromptSecret) != 1 {
		t.Fatal("valid token did not reach the prompt")
	}
}

func TestAskpassValidatesParentTransportSettings(t *testing.T) {
	t.Setenv(askpassModeEnv, "1")
	t.Setenv(askpassSocketEnv, "unused")
	t.Setenv(askpassTokenEnv, "token")
	for _, options := range []string{"", "invalid", `{"Timeout":0,"MaxMessageSizeKB":1}`, `{"Timeout":1,"MaxMessageSizeKB":0}`} {
		t.Setenv(askpassOptionsEnv, options)
		if handled, err := RunAskpass([]string{"Password:"}, io.Discard); !handled || err == nil {
			t.Fatalf("accepted invalid transport settings: %q", options)
		}
	}
	t.Setenv(askpassOptionsEnv, `{"Timeout":750000000,"MaxMessageSizeKB":1}`)
	if handled, err := RunAskpass([]string{strings.Repeat("x", 1500)}, io.Discard); !handled ||
		err == nil || !strings.Contains(err.Error(), "configured message size") {
		t.Fatalf("helper ignored parent message limit: %v", err)
	}
}
