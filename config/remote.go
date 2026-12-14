package config

import (
	"fmt"
	"sync/atomic"
	"time"
)

type RemoteConfig struct {
	SSH             map[string]RemoteSSHConfig  `yaml:"SSH"`
	Notes           RemoteNotesConfig           `yaml:"Notes"`
	Manager         RemoteManagerConfig         `yaml:"Manager"`
	PromptTransport RemotePromptTransportConfig `yaml:"PromptTransport"`
	HomeDiscovery   RemoteHomeDiscoveryConfig   `yaml:"HomeDiscovery"`
}

type RemoteNotesConfig struct {
	CaptureTimeout       time.Duration `yaml:"CaptureTimeout"`
	PollInterval         time.Duration `yaml:"PollInterval"`
	PollDocumentLimit    int           `yaml:"PollDocumentLimit"`
	PollTimeout          time.Duration `yaml:"PollTimeout"`
	RetryBackoff         time.Duration `yaml:"RetryBackoff"`
	CleanupTimeout       time.Duration `yaml:"CleanupTimeout"`
	SFTPReconnectTimeout time.Duration `yaml:"SFTPReconnectTimeout"`
	SSHReconnectTimeout  time.Duration `yaml:"SSHReconnectTimeout"`
	MaxPollFileSizeMB    int64         `yaml:"MaxPollFileSizeMB"`
}

type RemoteManagerConfig struct {
	ReadyPollInterval   time.Duration `yaml:"ReadyPollInterval"`
	ReadyTimeout        time.Duration `yaml:"ReadyTimeout"`
	ShutdownTimeout     time.Duration `yaml:"ShutdownTimeout"`
	MaxDiagnosticSizeKB int64         `yaml:"MaxDiagnosticSizeKB"`
}

type RemotePromptTransportConfig struct {
	Timeout          time.Duration `yaml:"Timeout"`
	MaxMessageSizeKB int64         `yaml:"MaxMessageSizeKB"`
}

type RemoteHomeDiscoveryConfig struct {
	MaxOutputSizeKB int64 `yaml:"MaxOutputSizeKB"`
}

type AIFileDirectoryConfig struct {
	MaxEntries int `yaml:"MaxEntries"`
}

type AIFileSearchConfig struct {
	MaxEntries    int   `yaml:"MaxEntries"`
	MaxFileSizeMB int64 `yaml:"MaxFileSizeMB"`
	MaxLineSizeMB int64 `yaml:"MaxLineSizeMB"`
}

type FileIndexConfig struct {
	ScanConcurrency  int           `yaml:"ScanConcurrency"`
	ProgressInterval time.Duration `yaml:"ProgressInterval"`
}

type filesystemRuntimeConfig struct {
	remote    RemoteConfig
	directory AIFileDirectoryConfig
	search    AIFileSearchConfig
	fileIndex FileIndexConfig
}

var filesystemRuntime atomic.Pointer[filesystemRuntimeConfig]

// Readers use the last successfully loaded settings, never a partial reload.
func RemoteSettings() RemoteConfig {
	return filesystemRuntime.Load().remote
}

func DirectorySettings() AIFileDirectoryConfig {
	return filesystemRuntime.Load().directory
}

func SearchSettings() AIFileSearchConfig {
	return filesystemRuntime.Load().search
}

func FileIndexSettings() FileIndexConfig {
	return filesystemRuntime.Load().fileIndex
}

func publishFilesystemSettings() {
	filesystemRuntime.Store(&filesystemRuntimeConfig{
		remote: Config.Remote, directory: Config.Ai.Directory, search: Config.Ai.Search,
		fileIndex: Config.Notes.FileIndex,
	})
}

func validateFilesystemSettings() error {
	if Config.Notes.FileIndex.ScanConcurrency <= 0 {
		return fmt.Errorf("Notes.FileIndex.ScanConcurrency: concurrency must be positive")
	}
	for _, setting := range []struct {
		name  string
		value time.Duration
	}{
		{"Remote.Notes.CaptureTimeout", Config.Remote.Notes.CaptureTimeout},
		{"Remote.Notes.PollInterval", Config.Remote.Notes.PollInterval},
		{"Remote.Notes.PollTimeout", Config.Remote.Notes.PollTimeout},
		{"Remote.Notes.RetryBackoff", Config.Remote.Notes.RetryBackoff},
		{"Remote.Notes.CleanupTimeout", Config.Remote.Notes.CleanupTimeout},
		{"Remote.Notes.SFTPReconnectTimeout", Config.Remote.Notes.SFTPReconnectTimeout},
		{"Remote.Notes.SSHReconnectTimeout", Config.Remote.Notes.SSHReconnectTimeout},
		{"Remote.Manager.ReadyPollInterval", Config.Remote.Manager.ReadyPollInterval},
		{"Remote.Manager.ReadyTimeout", Config.Remote.Manager.ReadyTimeout},
		{"Remote.Manager.ShutdownTimeout", Config.Remote.Manager.ShutdownTimeout},
		{"Notes.FileIndex.ProgressInterval", Config.Notes.FileIndex.ProgressInterval},
	} {
		if setting.value <= 0 {
			return fmt.Errorf("%s: duration must be positive", setting.name)
		}
	}
	for _, setting := range []struct {
		name  string
		value int
	}{
		{"Remote.Notes.PollDocumentLimit", Config.Remote.Notes.PollDocumentLimit},
		{"AI.Directory.MaxEntries", Config.Ai.Directory.MaxEntries},
		{"AI.Search.MaxEntries", Config.Ai.Search.MaxEntries},
	} {
		if setting.value <= 0 {
			return fmt.Errorf("%s: entry limit must be positive", setting.name)
		}
	}
	for _, setting := range []struct {
		name        string
		value, unit int64
	}{
		{"Remote.Notes.MaxPollFileSizeMB", Config.Remote.Notes.MaxPollFileSizeMB, 1024 * 1024},
		{"Remote.Manager.MaxDiagnosticSizeKB", Config.Remote.Manager.MaxDiagnosticSizeKB, 1024},
		{"Remote.HomeDiscovery.MaxOutputSizeKB", Config.Remote.HomeDiscovery.MaxOutputSizeKB, 1024},
		{"AI.Search.MaxFileSizeMB", Config.Ai.Search.MaxFileSizeMB, 1024 * 1024},
		{"AI.Search.MaxLineSizeMB", Config.Ai.Search.MaxLineSizeMB, 1024 * 1024},
	} {
		if err := validateFilesystemSize(setting.name, setting.value, setting.unit); err != nil {
			return err
		}
	}
	return Config.Remote.PromptTransport.Validate()
}

func (settings RemotePromptTransportConfig) Validate() error {
	if settings.Timeout <= 0 {
		return fmt.Errorf("Remote.PromptTransport.Timeout: duration must be positive")
	}
	return validateFilesystemSize("Remote.PromptTransport.MaxMessageSizeKB", settings.MaxMessageSizeKB, 1024)
}

func validateFilesystemSize(name string, value, unit int64) error {
	maxInt := int64(^uint(0) >> 1)
	if value <= 0 || value > (maxInt-1)/unit {
		return fmt.Errorf("%s: size must be positive and within the supported byte range", name)
	}
	return nil
}
