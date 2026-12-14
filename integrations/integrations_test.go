package integrations

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestIntegrationFileEnding(t *testing.T) {
	for f, b := range integrations {
		if b[len(b)-1] != '\n' {
			t.Errorf(`Integration '%s' wasn't terminated with line feed (\n)`, f)
		}
	}
}

func TestShellPromptReportsWorkingDirectory(t *testing.T) {
	for _, shell := range []string{"bash", "zsh"} {
		t.Run(shell, func(t *testing.T) {
			path, err := exec.LookPath(shell)
			if err != nil {
				t.Skipf("%s is not installed", shell)
			}
			dir := filepath.Join(t.TempDir(), "spaces;#?% λ'\n")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			script := `source "$1"; cd "$2"; printf 'TESTMARK'; false; _output_block_end`
			command := exec.Command(path, "-c", script, shell, "shell."+shell, dir)
			command.Env = append(os.Environ(), "HOSTNAME=ttyphoon-test")
			output, err := command.CombinedOutput()
			if err != nil {
				t.Fatalf("run shell integration: %v: %s", err, output)
			}
			matches := regexp.MustCompile(`\x1b\]7;(file://[^\x1b]*)\x1b\\`).FindAllSubmatch(output, -1)
			if len(matches) == 0 {
				t.Fatalf("no OSC 7 report in %q", output)
			}
			uri, err := url.Parse(string(matches[len(matches)-1][1]))
			if err != nil || uri.Path != dir || uri.Host != "ttyphoon-test" || uri.RawQuery != "" || uri.Fragment != "" {
				t.Fatalf("reported URI = %q, err = %v; want path %q", matches[len(matches)-1][1], err, dir)
			}
			if !strings.Contains(string(output), "\x1b_end;output-block;{\"ExitNum\":1}\x1b\\") {
				t.Fatal("prompt hook did not preserve the command exit status")
			}
		})
	}
}
