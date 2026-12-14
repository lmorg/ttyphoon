package config

import (
	"bytes"
	_ "embed"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/lmorg/murex/utils/lists"
	"github.com/lmorg/murex/utils/which"
	"github.com/lmorg/ttyphoon/codes"
	"github.com/lmorg/ttyphoon/utils/envvars"
	"github.com/lmorg/ttyphoon/utils/file"
	"github.com/lmorg/ttyphoon/utils/jupyter"
	"github.com/lmorg/ttyphoon/utils/themes/iterm2"
	"github.com/lmorg/ttyphoon/utils/workspace"
	"gopkg.in/yaml.v3"
)

//go:embed defaults.yaml
var defaults []byte

//go:embed reserved_words.yaml
var reservedWords []byte

var langCache = LanguagesT{}
var configRevision atomic.Uint64
var lspTimeouts atomic.Value

func init() {
	if err := LoadConfig(); err != nil {
		panic(err)
	}
}

func LoadConfig() (err error) {
	previousS3 := Config.Social.S3
	previousRemote := Config.Remote
	previousDirectory, previousSearch := Config.Ai.Directory, Config.Ai.Search
	previousFileIndex := Config.Notes.FileIndex
	Config.Notes.FileIndex = FileIndexConfig{}
	Config.Remote = RemoteConfig{}
	Config.Ai.Directory, Config.Ai.Search = AIFileDirectoryConfig{}, AIFileSearchConfig{}
	previousLspTimeouts := Config.Notes.LspTimeouts
	Config.Notes.LspTimeouts = nil
	previousTheme, previousThemeFiles := Config.Terminal.ColorTheme, Config.Terminal.EnvFiles
	Config.Terminal.ColorTheme, Config.Terminal.EnvFiles = "", nil
	previousLSPFiles := make(map[string][]string, len(Config.Notes.Languages))
	for language, settings := range Config.Notes.Languages {
		if settings != nil {
			previousLSPFiles[language] = settings.LSP.EnvFiles
			settings.LSP.EnvFiles = nil
		}
	}
	previousTyposFiles := Config.Notes.SpellCheck.TyposLsp.EnvFiles
	Config.Notes.SpellCheck.TyposLsp.EnvFiles = nil
	Config.Social.S3 = nil
	defer func() {
		if err != nil {
			Config.Notes.LspTimeouts = previousLspTimeouts
			Config.Social.S3 = previousS3
			Config.Remote = previousRemote
			Config.Ai.Directory, Config.Ai.Search = previousDirectory, previousSearch
			Config.Notes.FileIndex = previousFileIndex
			Config.Terminal.ColorTheme, Config.Terminal.EnvFiles = previousTheme, previousThemeFiles
			for language, files := range previousLSPFiles {
				if settings := Config.Notes.Languages[language]; settings != nil {
					settings.LSP.EnvFiles = files
				}
			}
			Config.Notes.SpellCheck.TyposLsp.EnvFiles = previousTyposFiles
		}
	}()
	Config.Ai.EnvFiles = nil
	for _, service := range Config.Ai.services {
		if service != nil {
			service.EnvFiles = nil
			service.Env = nil
		}
	}
	for _, service := range Config.Ai.ServicesYaml {
		if service != nil {
			service.EnvFiles = nil
			service.Env = nil
		}
	}

	err = readConfigFile(bytes.NewReader(defaults))
	if err != nil {
		return err
	}

	allowedLspTimeouts := make(map[string]bool, len(Config.Notes.LspTimeouts))
	for method := range Config.Notes.LspTimeouts {
		allowedLspTimeouts[method] = true
	}

	err = readConfigFile(bytes.NewReader(reservedWords))
	if err != nil {
		return err
	}

	files := file.GetConfigFiles(".", ".yaml")
	for i := range files {
		f, err := os.Open(files[i])
		if err != nil {
			return err
		}
		err = readConfigFile(f)
		if err != nil {
			return err
		}
	}

	for hostname, settings := range Config.Remote.SSH {
		if settings.Port != nil && (*settings.Port < 1 || *settings.Port > 65535) {
			return fmt.Errorf("Remote.SSH.%s.Port: must be between 1 and 65535", hostname)
		}
	}
	if err := validateFilesystemSettings(); err != nil {
		return err
	}

	timeouts := make(map[string]time.Duration, len(Config.Notes.LspTimeouts))
	for method, ms := range Config.Notes.LspTimeouts {
		if !allowedLspTimeouts[method] {
			return fmt.Errorf("Notes.LspTimeouts: unknown LSP method %q", method)
		}
		if ms <= 0 || ms > math.MaxInt64/int64(time.Millisecond) {
			return fmt.Errorf("Notes.LspTimeouts.%s: milliseconds must be positive and within the supported duration range", method)
		}
		timeouts[method] = time.Duration(ms) * time.Millisecond
	}
	for method := range allowedLspTimeouts {
		if _, ok := timeouts[method]; !ok {
			return fmt.Errorf("Notes.LspTimeouts: missing timeout for %q", method)
		}
	}

	if Config.Terminal.ColorTheme != "" {
		environment, err := envvars.Resolve(Config.Terminal.EnvFiles, nil)
		if err != nil {
			return fmt.Errorf("terminal color theme environment: %w", err)
		}
		colorTheme := os.Expand(Config.Terminal.ColorTheme, environment.Value)
		home, _ := os.UserHomeDir()
		colorTheme = strings.ReplaceAll(colorTheme, "~", home)
		if err := iterm2.GetTheme(colorTheme); err != nil {
			return fmt.Errorf("terminal color theme: %s", environment.Redactor()(err.Error()))
		}
	}

	for _, v := range Config.Notes.Languages {
		if len(v.Jupyter) != 0 {
			jupyter.Append(v.Jupyter)
		}
	}

	lspTimeouts.Store(timeouts)
	publishFilesystemSettings()
	configRevision.Add(1)
	return nil
}

// LspRequestTimeout returns the configured timeout for an LSP method.
func LspRequestTimeout(method string) (time.Duration, bool) {
	timeouts := lspTimeouts.Load().(map[string]time.Duration)
	timeout, ok := timeouts[method]
	return timeout, ok
}

func Revision() uint64 {
	return configRevision.Load()
}

func readConfigFile(r io.Reader) error {
	yml := yaml.NewDecoder(r)
	yml.KnownFields(true)

	err := yml.Decode(&Config)
	if err != nil {
		log.Printf("[error] %v", err)
		return err
	}

	for _, custom := range Config.Terminal.Widgets.AutoHyperlink.CustomRegexp {
		custom.Rx, err = regexp.Compile(custom.Match)
		if err != nil {
			return err
		}
	}

	// Lowercase all language keys in the Languages map
	lowercasedLanguages := make(LanguagesT)
	for k, v := range Config.Notes.Languages {
		lowercasedLanguages[strings.ToLower(k)] = v
	}
	Config.Notes.Languages = lowercasedLanguages

	// merge reserved words
	for k, v := range langCache {
		if Config.Notes.Languages[k] == nil {
			Config.Notes.Languages[k] = &LanguageOptionsT{}
		}
		for _, word := range v.ReservedWords {
			Config.Notes.Languages[k].ReservedWords = append(Config.Notes.Languages[k].ReservedWords, word)
		}
	}
	for k, v := range Config.Notes.Languages {
		if langCache[k] == nil {
			langCache[k] = &LanguageOptionsT{}
		}
		langCache[k].ReservedWords = v.ReservedWords
	}

	// merge AI services
	Config.Ai.services = MergeMap(Config.Ai.services, Config.Ai.ServicesYaml)

	return nil
}

var Config configT

const defaultPaneAutoCloseDelay = 30 * time.Second

func PaneAutoCloseDelay() time.Duration {
	delay, err := time.ParseDuration(strings.TrimSpace(Config.Terminal.PaneAutoCloseDelay))
	if err != nil || delay <= 0 {
		return defaultPaneAutoCloseDelay
	}
	return delay
}

type configT struct {
	Remote RemoteConfig `yaml:"Remote"`

	Social struct {
		S3 *S3Config `yaml:"S3"`
	} `yaml:"Social"`

	Tmux struct {
		Enabled            bool `yaml:"Enabled"`
		RestorePaneContext bool `yaml:"RestorePaneContext"`
	} `yaml:"Tmux"`

	Shell struct {
		Default  []string `yaml:"Default"`
		Fallback []string `yaml:"Fallback"`
	} `yaml:"Shell"`

	Hotkeys struct {
		PrefixTtl int              `yaml:"PrefixTTL"`
		RepeatTtl int              `yaml:"RepeatTTL"`
		Functions HotkeyFunctionsT `yaml:"Functions"`
	} `yaml:"Hotkeys"`

	Terminal struct {
		ColorTheme              string   `yaml:"ColorTheme"`
		EnvFiles                []string `yaml:"EnvFiles"`
		PaneAutoCloseDelay      string   `yaml:"PaneAutoCloseDelay"`
		ScrollbackHistory       int      `yaml:"ScrollbackHistory"`
		ScrollbackCloseKeyPress bool     `yaml:"ScrollbackCloseKeyPress"`
		WriteMarkdownHistory    bool     `yaml:"WriteMarkdownHistory"`
		JumpScrollLineCount     int      `yaml:"JumpScrollLineCount"`
		AutoHyperlink           bool     `yaml:"AutoHyperlink"`
		OSC8Hyperlinks          bool     `yaml:"OSC8Hyperlinks"`

		Widgets struct {
			Table struct {
				ScrollMultiplierX int32 `yaml:"ScrollMultiplierX"`
				ScrollMultiplierY int32 `yaml:"ScrollMultiplierY"`
			} `yaml:"Table"`

			AutoHyperlink struct {
				IncLineNumbers bool                          `yaml:"IncLineNumbers"`
				OpenAgents     OpenAgentsT                   `yaml:"OpenAgents"`
				CustomRegexp   []*AutoHyperlinkCustomRegexpT `yaml:"CustomRegexp"`
			} `yaml:"AutoHyperlink"`
		} `yaml:"Widgets"`
	} `yaml:"Terminal"`

	Window struct {
		StatusBar              bool `yaml:"StatusBar"`
		HoverEffectHighlight   bool `yaml:"HoverEffectHighlight"`
		RefreshInterval        int  `yaml:"RefreshInterval"`
		BellVisualNotification bool `yaml:"BellVisualNotification"`
		BellPlayAudio          bool `yaml:"BellPlayAudio"`
		AlwaysOnTop            bool `yaml:"AlwaysOnTop"`
	} `yaml:"Window"`

	Notes struct {
		FileIndex         FileIndexConfig `yaml:"FileIndex"`
		MaxFileSize       int64           `yaml:"MaxFileSizeMB"`
		StructViewMaxSize int64           `yaml:"StructViewMaxSizeKB"`
		MaxLogLines       int             `yaml:"MaxLogLines"`

		ExcludeDirectories map[string]bool `yaml:"ExcludeDirectories"`

		Languages   LanguagesT   `yaml:"Languages"`
		LspTimeouts LspTimeoutsT `yaml:"LspTimeouts"`

		SpellCheck struct {
			// TyposLsp configures the language-agnostic `typos-lsp` server used
			// for spellchecking project files and Jupyter code blocks when LSP
			// mode is enabled. When the command is empty or the server cannot
			// start, Notes falls back to the aspell spellchecker.
			TyposLsp LspT `yaml:"TyposLsp"`
		} `yaml:"SpellCheck"`
	} `yaml:"Notes"`

	TypeFace struct {
		FontName         string `yaml:"FontName"`
		FontSize         int    `yaml:"FontSize"`
		Ligatures        bool   `yaml:"Ligatures"`
		AdjustCellWidth  int    `yaml:"AdjustCellWidth"`
		AdjustCellHeight int    `yaml:"AdjustCellHeight"`
	} `yaml:"TypeFace"`

	Ai AiT `yaml:"AI"`

	Workspaces *workspace.WorkspaceT `yaml:"Workspaces"`
}

type RemoteSSHConfig struct {
	User    string `yaml:"User"`
	Port    *int   `yaml:"Port"`
	Address string `yaml:"Address"`
}

type LanguagesT map[string]*LanguageOptionsT

type LspTimeoutsT map[string]int64

func (timeouts *LspTimeoutsT) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("Notes.LspTimeouts: expected a map of LSP methods to integer milliseconds")
	}
	for i := 0; i < len(node.Content); i += 2 {
		if node.Content[i+1].Tag != "!!int" {
			return fmt.Errorf("Notes.LspTimeouts.%s: expected integer milliseconds", node.Content[i].Value)
		}
	}
	var values map[string]int64
	if err := node.Decode(&values); err != nil {
		return fmt.Errorf("Notes.LspTimeouts: %w", err)
	}
	if *timeouts == nil {
		*timeouts = make(LspTimeoutsT, len(values))
	}
	for method, ms := range values {
		(*timeouts)[method] = ms
	}
	return nil
}

type LanguageOptionsT struct {
	TabSpaceIndent int                         `yaml:"TabSpaceIndent"`
	LSP            LspT                        `yaml:"LSP"`
	ReservedWords  []string                    `yaml:"ReservedWords"`
	Jupyter        []*jupyter.LanguageBindingT `yaml:"Jupyter"`
}

type LspT struct {
	Command     []string       `yaml:"Command"`
	InitOptions map[string]any `yaml:"InitializationOptions"`
	EnvFiles    []string       `yaml:"EnvFiles"`
}

type AiT struct {
	Directory                   AIFileDirectoryConfig  `yaml:"Directory"`
	Search                      AIFileSearchConfig     `yaml:"Search"`
	OAuthUseBuiltinWebview      bool                   `yaml:"OAuthUseBuiltinWebview"`
	EnvFiles                    []string               `yaml:"EnvFiles"`
	MaxIterations               int                    `yaml:"MaxIterations"`
	MaxContinuations            int                    `yaml:"MaxContinuations"`
	RequestTimeout              string                 `yaml:"RequestTimeout"`
	ServicesYaml                map[string]*AIServiceT `yaml:"Services"`
	services                    map[string]*AIServiceT `yaml:"-"`
	DefaultService              string                 `yaml:"DefaultService"`
	ToolSummariseThresholdChars int                    `yaml:"ToolSummariseThresholdChars"`
}

func (ai *AiT) Environment() (*envvars.Environment, error) {
	return envvars.Resolve(ai.EnvFiles, nil)
}

func (ai *AiT) RequestTimeoutDuration() time.Duration {
	duration, err := time.ParseDuration(strings.TrimSpace(ai.RequestTimeout))
	if err != nil || duration <= 0 {
		return 5 * time.Minute
	}
	return duration
}

func (ai *AiT) Service(name string) *AIServiceT {
	service, ok := ai.services[name]
	if !ok {
		log.Println("[error] Service not found: " + name)
		return &AIServiceT{
			Label:       name,
			Description: "unset",
		}
	}
	return service
}

func (ai *AiT) Services() map[string]*AIServiceT {
	return ai.services
}

type AIServiceT struct {
	Label              string            `yaml:"Label"`
	Description        string            `yaml:"Description"`
	Provider           string            `yaml:"Provider"`
	ImageGenService    string            `yaml:"ImageGenService"`
	Models             []string          `yaml:"Models"`
	DefaultModel       string            `yaml:"DefaultModel"`
	SummariseModelYaml string            `yaml:"SummariseModel"`
	EnvFiles           []string          `yaml:"EnvFiles"`
	Env                map[string]string `yaml:"Env"`
}

func (ais *AIServiceT) SummariseModel() string {
	if ais.SummariseModelYaml != "" {
		return ais.SummariseModelYaml
	}

	return ais.DefaultModel
}

// GetTabIndent returns the number of spaces to use for indentation for a given language.
// If the language is not found, it falls back to the "default" key.
func (lt LanguagesT) GetTabIndent(language string) int {
	lang := strings.ToLower(language)
	if lang == "" {
		lang = "default"
	}

	if settings, ok := lt[lang]; ok {
		if settings.TabSpaceIndent > 0 {
			return settings.TabSpaceIndent
		}
	}

	// Fallback to default
	if settings, ok := lt["default"]; ok {
		if settings.TabSpaceIndent > 0 {
			return settings.TabSpaceIndent
		}
	}

	// Final fallback if nothing is configured
	return 4
}

type HotkeyFunctionsT map[string]string

func (hk HotkeyFunctionsT) Scan() []*hotkeyFunctionT {
	var hotkeysFunctions []*hotkeyFunctionT
	for hotkeys, function := range hk {
		keys := strings.SplitN(hotkeys, "::", 2)
		switch len(keys) {
		case 1:
			hotkeysFunctions = append(hotkeysFunctions, &hotkeyFunctionT{
				Function: function,
				Hotkey:   codes.KeyName(hotkeys),
			})

		case 2:
			hotkeysFunctions = append(hotkeysFunctions, &hotkeyFunctionT{
				Function: function,
				Prefix:   codes.KeyName(keys[0]),
				Hotkey:   codes.KeyName(keys[1]),
			})

		default:
			panic(hotkeys)
		}
	}
	return hotkeysFunctions
}

type hotkeyFunctionT struct {
	Function string
	Prefix   codes.KeyName
	Hotkey   codes.KeyName
}

type OpenAgentsT []struct {
	Name    string   `yaml:"Name"`
	Command []string `yaml:"Command"`
	Schemes []string `yaml:"Schemes"`
}

type AutoHyperlinkCustomRegexpT struct {
	Match string         `yaml:"Match"`
	Link  string         `yaml:"Link"`
	Rx    *regexp.Regexp `yaml:"-"`
}

func (oa *OpenAgentsT) MenuItems(scheme string) (apps []string, cmds [][]string) {
	for i := range *oa {
		if !lists.Match((*oa)[i].Schemes, scheme) && !lists.Match((*oa)[i].Schemes, "*") {
			continue
		}

		if !oa.isAvail((*oa)[i].Command[0]) {
			continue
		}

		apps = append(apps, (*oa)[i].Name)

		cmd := make([]string, len((*oa)[i].Command))
		copy(cmd, (*oa)[i].Command)
		cmds = append(cmds, cmd)
	}

	return apps, cmds
}

func (oa *OpenAgentsT) isAvail(exe string) bool {
	return which.Which(exe) != ""
}
