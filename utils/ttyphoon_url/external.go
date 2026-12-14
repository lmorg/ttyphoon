package ttyphoon_url

import (
	"fmt"
	"net/url"
	"strings"
)

const Scheme = "ttyphoon"

type ExternalURL struct {
	Action string
	Path   string
	URL    *url.URL
}

func ParseExternalURL(raw string) (*ExternalURL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("malformed external ttyphoon URL: %w", err)
	}
	if u == nil {
		return nil, fmt.Errorf("malformed external ttyphoon URL")
	}
	if !strings.EqualFold(u.Scheme, Scheme) {
		return nil, fmt.Errorf("external URL scheme must be %q", Scheme)
	}
	if u.Opaque != "" {
		return nil, fmt.Errorf("external ttyphoon URL must use authority form")
	}
	if u.User != nil {
		return nil, fmt.Errorf("external ttyphoon URL must not contain user information")
	}
	if u.Host == "" || u.Port() != "" {
		return nil, fmt.Errorf("external ttyphoon URL must have a host and no port")
	}
	if u.Fragment != "" {
		return nil, fmt.Errorf("external ttyphoon URL must not contain a fragment")
	}

	action := strings.ToLower(u.Hostname())
	if action == "" {
		return nil, fmt.Errorf("external ttyphoon URL is missing an action")
	}

	return &ExternalURL{
		Action: action,
		Path:   u.EscapedPath(),
		URL:    u,
	}, nil
}

func IsAllowedExternalURL(raw string) (*ExternalURL, bool, error) {
	external, err := ParseExternalURL(raw)
	if err != nil {
		return nil, false, err
	}
	return external, external.Action == "oauth" && external.Path == "/callback", nil
}

func FindExternalURL(args []string) (string, bool) {
	for _, arg := range args {
		external, err := ParseExternalURL(arg)
		if err == nil && external != nil {
			return arg, true
		}
	}
	return "", false
}
