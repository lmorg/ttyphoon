package ttyphoon_url

import "testing"

func TestParseExternalURL(t *testing.T) {
	tests := []struct {
		name       string
		raw        string
		wantAction string
		wantPath   string
		wantErr    bool
	}{
		{name: "oauth callback", raw: "ttyphoon://oauth/callback?code=a&state=b", wantAction: "oauth", wantPath: "/callback"},
		{name: "unknown action", raw: "ttyphoon://ai?prompt=hello", wantAction: "ai", wantPath: ""},
		{name: "wrong scheme", raw: "https://oauth/callback", wantErr: true},
		{name: "opaque URL", raw: "ttyphoon:oauth/callback", wantErr: true},
		{name: "userinfo", raw: "ttyphoon://user@oauth/callback", wantErr: true},
		{name: "port", raw: "ttyphoon://oauth:123/callback", wantErr: true},
		{name: "fragment", raw: "ttyphoon://oauth/callback#fragment", wantErr: true},
		{name: "missing action", raw: "ttyphoon:///", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseExternalURL(tt.raw)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParseExternalURL(%q) unexpectedly succeeded: %+v", tt.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseExternalURL(%q): %v", tt.raw, err)
			}
			if got.Action != tt.wantAction || got.Path != tt.wantPath {
				t.Fatalf("ParseExternalURL(%q) = action %q path %q, want %q %q", tt.raw, got.Action, got.Path, tt.wantAction, tt.wantPath)
			}
		})
	}
}

func TestIsAllowedExternalURL(t *testing.T) {
	tests := []struct {
		raw   string
		allow bool
	}{
		{raw: "ttyphoon://oauth/callback?code=a&state=b", allow: true},
		{raw: "ttyphoon://oauth/callback/", allow: false},
		{raw: "ttyphoon://oauth/other", allow: false},
		{raw: "ttyphoon://ai?prompt=hello", allow: false},
	}

	for _, tt := range tests {
		_, got, err := IsAllowedExternalURL(tt.raw)
		if err != nil {
			t.Fatalf("IsAllowedExternalURL(%q): %v", tt.raw, err)
		}
		if got != tt.allow {
			t.Fatalf("IsAllowedExternalURL(%q) = %t, want %t", tt.raw, got, tt.allow)
		}
	}
}

func TestFindExternalURL(t *testing.T) {
	args := []string{"/path/to/ttyphoon", "--flag", "ttyphoon://ai?prompt=hello"}
	raw, found := FindExternalURL(args)
	if !found || raw != "ttyphoon://ai?prompt=hello" {
		t.Fatalf("FindExternalURL() = %q, %t", raw, found)
	}
}
