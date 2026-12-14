// Package remote resolves the SSH destination for a terminal's OSC 7 host.
package remote

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/lmorg/ttyphoon/config"
)

// Destination describes a local pane or the effective OpenSSH destination.
// Connections must use Host, the resolved options and the same pane environment so
// OpenSSH can apply its configuration to the original destination.
type Destination struct {
	Host       string
	Remote     bool
	User       string
	Address    string
	Port       int
	sshOptions []string
	resolved   bool
}

// Resolve uses the OSC 7 host and the originating pane's reported environment.
// A local destination does not invoke OpenSSH.
func Resolve(ctx context.Context, host string, environment map[string]string) (Destination, error) {
	hostname, _, err := ClassifyHost(host)
	if err != nil {
		return Destination{}, err
	}
	return resolve(ctx, hostname, environment, config.Config.Remote.SSH[hostname], "")
}

// ResolveForUser reevaluates OpenSSH configuration for an explicitly chosen user.
func ResolveForUser(ctx context.Context, host string, environment map[string]string, user string) (Destination, error) {
	if err := ValidateUser(user); err != nil {
		return Destination{}, err
	}
	hostname, _, err := ClassifyHost(host)
	if err != nil {
		return Destination{}, err
	}
	override := config.Config.Remote.SSH[hostname]
	override.User = user
	return resolve(ctx, hostname, environment, override, "")
}

func ValidateUser(user string) error {
	if user == "" || strings.ContainsFunc(user, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return errors.New("SSH username must be nonempty and contain no whitespace or control characters")
	}
	return nil
}

// ClassifyHost identifies the OSC 7 host without invoking OpenSSH.
func ClassifyHost(host string) (string, bool, error) {
	if invalidHost(host) {
		return "", false, fmt.Errorf("invalid OSC 7 hostname %q", host)
	}
	hostname := (&url.URL{Host: host}).Hostname()
	if host != "" && hostname == "" {
		return "", false, errors.New("invalid OSC 7 hostname")
	}
	isRemote, err := classifyHostname(hostname)
	return hostname, isRemote, err
}

func classifyHostname(hostname string) (bool, error) {
	if invalidHost(hostname) {
		return false, fmt.Errorf("invalid OSC 7 hostname %q", hostname)
	}
	if hostname == "" || strings.EqualFold(hostname, "localhost") {
		return false, nil
	}
	localHost, err := os.Hostname()
	if err != nil {
		return false, fmt.Errorf("determine local hostname: %w", err)
	}
	return !strings.EqualFold(hostname, localHost), nil
}

func resolve(ctx context.Context, host string, environment map[string]string, override config.RemoteSSHConfig, sshPath string) (Destination, error) {
	destination := Destination{Host: host}
	isRemote, err := classifyHostname(host)
	if err != nil {
		return Destination{}, err
	}
	if !isRemote {
		return destination, nil
	}
	if invalidOption(override.User) || invalidOption(override.Address) {
		return Destination{}, errors.New("invalid Remote.SSH user or address")
	}
	if override.Port != nil && (*override.Port < 1 || *override.Port > 65535) {
		return Destination{}, errors.New("Remote.SSH port must be between 1 and 65535")
	}

	options := make([]string, 0, 6)
	if override.User != "" {
		options = append(options, "-o", "User="+override.User)
	}
	if override.Port != nil {
		options = append(options, "-o", "Port="+strconv.Itoa(*override.Port))
	}
	if override.Address != "" {
		options = append(options, "-o", "HostName="+override.Address)
	}

	env := make([]string, 0, len(environment))
	for key, value := range environment {
		if key == "" || strings.ContainsAny(key, "=\x00") || strings.ContainsRune(value, 0) {
			return Destination{}, errors.New("invalid pane environment")
		}
		env = append(env, key+"="+value)
	}
	slices.Sort(env)
	if sshPath == "" {
		sshPath, err = exec.LookPath("ssh")
		if err != nil {
			return Destination{}, fmt.Errorf("find OpenSSH: %w", err)
		}
	}
	args := append([]string{"-G", "-N"}, options...)
	args = append(args, "--", host)
	cmd := exec.CommandContext(ctx, sshPath, args...)
	cmd.Env = env
	output, err := cmd.Output()
	if err != nil {
		var exitError *exec.ExitError
		if errors.As(err, &exitError) && len(exitError.Stderr) > 0 {
			values := make([]string, 0, len(environment))
			for _, value := range environment {
				values = append(values, value)
			}
			return Destination{}, fmt.Errorf("resolve SSH configuration for %q: %w: %s", host, err, redactValues(string(exitError.Stderr), values))
		}
		return Destination{}, fmt.Errorf("resolve SSH configuration for %q: %w", host, err)
	}
	values := make(map[string]string, 3)
	for line := range strings.SplitSeq(string(output), "\n") {
		key, value, ok := strings.Cut(line, " ")
		if ok && (key == "hostname" || key == "user" || key == "port" || key == "proxyjump") {
			values[key] = strings.TrimSpace(value)
		}
	}
	port, err := strconv.Atoi(values["port"])
	if err != nil || port < 1 || port > 65535 || values["hostname"] == "" || values["user"] == "" ||
		invalidOption(values["hostname"]) || invalidOption(values["user"]) {
		return Destination{}, fmt.Errorf("ssh -G returned incomplete or invalid configuration for %q", host)
	}
	if jump := values["proxyjump"]; jump != "" && !strings.EqualFold(jump, "none") {
		return Destination{}, errors.New("SSH ProxyJump is not yet supported for remote connections")
	}
	destination.Remote = true
	destination.Address = values["hostname"]
	destination.User = values["user"]
	destination.Port = port
	destination.sshOptions = options
	destination.resolved = true
	return destination, nil
}

func redactValues(message string, values []string) string {
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	for _, value := range values {
		if value != "" {
			message = strings.ReplaceAll(message, value, "[REDACTED]")
		}
	}
	return strings.TrimSpace(message)
}

func invalidHost(host string) bool {
	return strings.HasPrefix(host, "-") || strings.ContainsAny(host, " \t\r\n\x00/\\@")
}

func invalidOption(value string) bool {
	return strings.ContainsAny(value, " \t\r\n\x00")
}
