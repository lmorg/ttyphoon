package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func TestRemoteSSHYAML(t *testing.T) {
	var decoded configT
	decoder := yaml.NewDecoder(strings.NewReader(`
Remote:
  SSH:
    server.example:
      User: developer
      Port: 2222
      Address: 192.0.2.10
`))
	decoder.KnownFields(true)
	if err := decoder.Decode(&decoded); err != nil {
		t.Fatal(err)
	}
	got := decoded.Remote.SSH["server.example"]
	if got.User != "developer" || got.Port == nil || *got.Port != 2222 || got.Address != "192.0.2.10" {
		t.Fatalf("SSH configuration = %+v", got)
	}
}

func TestFilesystemSettingsReloadAndValidation(t *testing.T) {
	previousRuntime := filesystemRuntime.Load()
	t.Cleanup(func() { filesystemRuntime.Store(previousRuntime) })
	first, _ := setupThemeConfig(t)
	path := filepath.Join(first, "remote.yaml")
	write := func(content string) {
		t.Helper()
		// Isolate the unrelated reserved-word merge state between reload cases.
		Config.Notes.Languages, langCache = nil, LanguagesT{}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`
Remote:
  Notes:
    CaptureTimeout: 45s
    PollInterval: 20ms
    PollDocumentLimit: 3
    PollTimeout: 40ms
    RetryBackoff: 500ms
    CleanupTimeout: 250ms
    SFTPReconnectTimeout: 1s
    SSHReconnectTimeout: 2s
    MaxPollFileSizeMB: 1
  Manager:
    ReadyPollInterval: 10ms
    ReadyTimeout: 500ms
    ShutdownTimeout: 1s
    MaxDiagnosticSizeKB: 1
  PromptTransport:
    Timeout: 750ms
    MaxMessageSizeKB: 1
  HomeDiscovery:
    MaxOutputSizeKB: 1
Notes:
  FileIndex:
    ScanConcurrency: 3
    ProgressInterval: 20ms
AI:
  Directory:
    MaxEntries: 2
  Search:
    MaxEntries: 3
    MaxFileSizeMB: 1
    MaxLineSizeMB: 1
`)
	if err := LoadConfig(); err != nil {
		t.Fatal(err)
	}
	if got := RemoteSettings(); got.Notes.CaptureTimeout != 45*time.Second ||
		got.Notes.PollDocumentLimit != 3 || got.Manager.MaxDiagnosticSizeKB != 1 ||
		got.PromptTransport.Timeout != 750*time.Millisecond || got.HomeDiscovery.MaxOutputSizeKB != 1 ||
		DirectorySettings().MaxEntries != 2 || SearchSettings().MaxFileSizeMB != 1 ||
		FileIndexSettings().ScanConcurrency != 3 || FileIndexSettings().ProgressInterval != 20*time.Millisecond {
		t.Fatalf("custom filesystem settings were not published: %+v", got)
	}
	accepted := filesystemRuntime.Load()
	for _, invalid := range []string{
		"Remote:\n  Notes:\n    PollInterval: 0s\n",
		"Remote:\n  Notes:\n    CaptureTimeout: -1s\n",
		"Remote:\n  Notes:\n    PollDocumentLimit: 0\n",
		"Remote:\n  Manager:\n    MaxDiagnosticSizeKB: -1\n",
		"Remote:\n  PromptTransport:\n    Timeout: invalid\n",
		"Remote:\n  PromptTransport:\n    MaxMessageSizeKB: 0\n",
		"Remote:\n  HomeDiscovery:\n    MaxOutputSizeKB: 9223372036854775807\n",
		"AI:\n  Directory:\n    MaxEntries: 0\n",
		"AI:\n  Search:\n    MaxFileSizeMB: 9223372036854775807\n",
		"AI:\n  Search:\n    MaxLineSizeMB: -1\n",
		"Remote:\n  Notes:\n    PollIntervall: 2s\n",
		"Notes:\n  FileIndex:\n    ScanConcurrency: 0\n",
		"Notes:\n  FileIndex:\n    ScanConcurrency: -1\n",
		"Notes:\n  FileIndex:\n    ProgressInterval: 0s\n",
		"Notes:\n  FileIndex:\n    ProgressInterval: invalid\n",
	} {
		write(invalid)
		if err := LoadConfig(); err == nil {
			t.Fatalf("accepted invalid settings: %s", invalid)
		}
		if !reflect.DeepEqual(Config.Remote, accepted.remote) ||
			Config.Ai.Directory != accepted.directory || Config.Ai.Search != accepted.search ||
			Config.Notes.FileIndex != accepted.fileIndex ||
			filesystemRuntime.Load() != accepted {
			t.Fatal("failed reload replaced active filesystem settings")
		}
	}
	write("Remote: {}\nAI: {}\n")
	if err := LoadConfig(); err != nil {
		t.Fatal(err)
	}
	if RemoteSettings().Notes.CaptureTimeout != 30*time.Second || RemoteSettings().Notes.PollDocumentLimit != 16 ||
		RemoteSettings().Manager.MaxDiagnosticSizeKB != 64 || RemoteSettings().PromptTransport.MaxMessageSizeKB != 16 ||
		RemoteSettings().HomeDiscovery.MaxOutputSizeKB != 32 ||
		DirectorySettings().MaxEntries != 5000 || SearchSettings().MaxFileSizeMB != 16 ||
		FileIndexSettings().ScanConcurrency != 10 || FileIndexSettings().ProgressInterval != 75*time.Millisecond {
		t.Fatal("removed overrides did not restore existing defaults")
	}
}

func TestRemoteSSHReloadAndInvalidPort(t *testing.T) {
	first, _ := setupThemeConfig(t)
	path := filepath.Join(first, "remote.yaml")
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("Remote:\n  SSH:\n    server:\n      User: first\n      Port: 2222\n")
	if err := LoadConfig(); err != nil {
		t.Fatal(err)
	}
	write("Remote:\n  SSH:\n    server:\n      Address: 192.0.2.10\n")
	if err := LoadConfig(); err != nil {
		t.Fatal(err)
	}
	got := Config.Remote.SSH["server"]
	if got.User != "" || got.Port != nil || got.Address != "192.0.2.10" {
		t.Fatalf("reload retained removed fields: %+v", got)
	}
	write("Remote:\n  SSH:\n    server:\n      Port: 0\n")
	if err := LoadConfig(); err == nil || Config.Remote.SSH["server"].Address != "192.0.2.10" {
		t.Fatalf("invalid reload did not preserve SSH configuration: %v", err)
	}
	write("Remote: {}\n")
	if err := LoadConfig(); err != nil {
		t.Fatal(err)
	}
	if len(Config.Remote.SSH) != 0 {
		t.Fatalf("reload retained removed SSH hosts: %+v", Config.Remote.SSH)
	}
}
