package remote

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/lmorg/ttyphoon/config"
)

func TestLocalHostsDoNotRunSSH(t *testing.T) {
	local, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"", "localhost", "LOCALHOST", local} {
		got, err := resolve(context.Background(), host, nil, config.RemoteSSHConfig{}, "/nonexistent/ssh")
		if err != nil || got.Remote || got.Host != host {
			t.Fatalf("resolve(%q) = %+v, %v", host, got, err)
		}
	}
	got, err := Resolve(context.Background(), "localhost:2222", nil)
	if err != nil || got.Remote || got.Host != "localhost" {
		t.Fatalf("local OSC 7 authority = %+v, %v", got, err)
	}
}

func TestClassifyHostUsesOSC7AuthorityWithoutConnecting(t *testing.T) {
	local, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		host, hostname string
		remote         bool
	}{
		{"", "", false},
		{"localhost:2222", "localhost", false},
		{local, local, false},
		{"remote.example:2222", "remote.example", true},
		{"[2001:db8::1]:2222", "2001:db8::1", true},
	} {
		hostname, remote, err := ClassifyHost(tt.host)
		if err != nil || hostname != tt.hostname || remote != tt.remote {
			t.Fatalf("ClassifyHost(%q) = %q, %t, %v", tt.host, hostname, remote, err)
		}
	}
	if _, _, err := ClassifyHost("-invalid"); err == nil {
		t.Fatal("accepted invalid hostname")
	}
}

func TestResolveUsesOpenSSHConfigPaneEnvironmentAndOverrides(t *testing.T) {
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("OpenSSH is not installed")
	}
	dir := t.TempDir()
	configPath := filepath.Join(dir, "ssh_config")
	contents := `Match originalhost remote-session sessiontype none
  Port 2299
Match exec "test x$PANE_MARKER = xpane"
  Port 2201
Match user configured-override
  HostName conditional.example
Host remote-session
  HostName session.example
  User session-user
  Port 2200
Host remote-node
  HostName original.example
  User configured-user
  Port 2202
`
	if err := os.WriteFile(configPath, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	wrapper := filepath.Join(dir, "ssh")
	script := "#!/bin/sh\nexec " + quote(ssh) + " -F " + quote(configPath) + " \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("PANE_MARKER", "pane")
	previous := config.Config.Remote.SSH
	t.Cleanup(func() { config.Config.Remote.SSH = previous })
	config.Config.Remote.SSH = nil
	env := map[string]string{"SHELL": "/bin/sh", "PATH": "/usr/bin:/bin", "PANE_MARKER": "pane"}

	got, err := Resolve(context.Background(), "remote-node", env)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Remote || got.Address != "original.example" || got.User != "configured-user" || got.Port != 2201 {
		t.Fatalf("resolved configuration = %+v", got)
	}
	withoutMarker := map[string]string{"SHELL": "/bin/sh", "PATH": "/usr/bin:/bin"}
	got, err = Resolve(context.Background(), "remote-node", withoutMarker)
	if err != nil || got.Port != 2202 {
		t.Fatalf("resolution inherited the application environment: %+v, %v", got, err)
	}
	got, err = Resolve(context.Background(), "remote-session", withoutMarker)
	if err != nil || got.Port != 2299 || got.Address != "session.example" {
		t.Fatalf("no-session configuration was not applied: %+v, %v", got, err)
	}

	port := 2244
	config.Config.Remote.SSH = map[string]config.RemoteSSHConfig{
		"remote-node": {User: "configured-override", Port: &port},
	}
	got, err = Resolve(context.Background(), "remote-node:1000", env)
	if err != nil {
		t.Fatal(err)
	}
	wantOptions := []string{"-o", "User=configured-override", "-o", "Port=2244"}
	if got.Address != "conditional.example" || got.User != "configured-override" || got.Port != port ||
		!reflect.DeepEqual(got.sshOptions, wantOptions) {
		t.Fatalf("overridden configuration = %+v", got)
	}

	config.Config.Remote.SSH = map[string]config.RemoteSSHConfig{
		"remote-node": {User: "configured-override", Port: &port, Address: "192.0.2.10"},
	}
	got, err = Resolve(context.Background(), "remote-node", env)
	if err != nil {
		t.Fatal(err)
	}
	if got.Address != "192.0.2.10" || got.User != "configured-override" || got.Port != port ||
		!reflect.DeepEqual(got.sshOptions, append(wantOptions, "-o", "HostName=192.0.2.10")) {
		t.Fatalf("address override = %+v", got)
	}
}

func TestResolveErrorsDoNotExposePaneEnvironment(t *testing.T) {
	dir := t.TempDir()
	ssh := filepath.Join(dir, "ssh")
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\nprintf 'configuration refused: %s\\n' \"$SECRET\" >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	_, err := resolve(context.Background(), "remote", map[string]string{"SECRET": "sensitive-value"}, config.RemoteSSHConfig{}, ssh)
	if err == nil || !strings.Contains(err.Error(), "configuration refused") ||
		!strings.Contains(err.Error(), "[REDACTED]") || strings.Contains(err.Error(), "sensitive-value") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestResolveRejectsIncompleteOpenSSHOutput(t *testing.T) {
	ssh := filepath.Join(t.TempDir(), "ssh")
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\nprintf 'hostname remote\\nuser developer\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := resolve(context.Background(), "remote", nil, config.RemoteSSHConfig{}, ssh); err == nil {
		t.Fatal("accepted incomplete ssh -G output")
	}
}

func TestResolveUsesNoSessionContextAndRejectsProxyJump(t *testing.T) {
	ssh := filepath.Join(t.TempDir(), "ssh")
	script := `#!/bin/sh
if [ "$1" != "-G" ] || [ "$2" != "-N" ]; then exit 1; fi
printf 'hostname remote\nuser developer\nport 22\nproxyjump jump.example\n'
`
	if err := os.WriteFile(ssh, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	_, err := resolve(context.Background(), "remote", nil, config.RemoteSSHConfig{}, ssh)
	if err == nil || !strings.Contains(err.Error(), "ProxyJump") {
		t.Fatalf("expected explicit ProxyJump rejection: %v", err)
	}
}

func TestResolveRejectsInvalidInputsAndCancellation(t *testing.T) {
	port := 65536
	tests := []struct {
		host     string
		env      map[string]string
		override config.RemoteSSHConfig
	}{
		{host: "-invalid"},
		{host: "remote\ninvalid"},
		{host: "remote", env: map[string]string{"BAD=NAME": "value"}},
		{host: "remote", override: config.RemoteSSHConfig{User: "user\ninvalid"}},
		{host: "remote", override: config.RemoteSSHConfig{Port: &port}},
	}
	for _, tt := range tests {
		if _, err := resolve(context.Background(), tt.host, tt.env, tt.override, "/nonexistent/ssh"); err == nil {
			t.Fatalf("accepted invalid input: %+v", tt)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := resolve(ctx, "remote", nil, config.RemoteSSHConfig{}, "/bin/sh")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled resolution: %v", err)
	}
}
