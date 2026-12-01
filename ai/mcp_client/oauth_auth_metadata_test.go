package mcp_client

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lmorg/ttyphoon/ai/mcp_config"
	"github.com/lmorg/ttyphoon/config"
	oauthex "github.com/modelcontextprotocol/go-sdk/oauthex"
)

func TestOAuthHandlerUsesAIWideEnvironment(t *testing.T) {
	t.Setenv("TTYPHOON_MCP_OAUTH_ENABLE_PRM_SHIM", "true")
	path := filepath.Join(t.TempDir(), "oauth.vars")
	write := func(value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("TTYPHOON_MCP_OAUTH_ENABLE_PRM_SHIM="+value+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	previous := config.Config.Ai.EnvFiles
	config.Config.Ai.EnvFiles = []string{path}
	t.Cleanup(func() { config.Config.Ai.EnvFiles = previous })
	build := func() *gosdkOAuthHandler {
		t.Helper()
		handler, err := buildGoSDKAuthHandler(OAuthConfig{RedirectURI: "http://127.0.0.1:7700/"}, &mcp_config.OverrideT{}, OAuthUIHooks{})
		if err != nil {
			t.Fatal(err)
		}
		return handler.(*gosdkOAuthHandler)
	}
	write("")
	first := build()
	if first.forcePRMShim {
		t.Fatal("empty AI-wide value did not override the host")
	}
	t.Setenv("TTYPHOON_MCP_OAUTH_ENABLE_PRM_SHIM", "false")
	write("yes")
	second := build()
	if !second.forcePRMShim || first.forcePRMShim {
		t.Fatal("new OAuth handler did not use the updated AI-wide value")
	}
	if os.Getenv("TTYPHOON_MCP_OAUTH_ENABLE_PRM_SHIM") != "false" {
		t.Fatal("OAuth environment resolution changed the host")
	}
	config.Config.Ai.EnvFiles = nil
	t.Setenv("TTYPHOON_MCP_OAUTH_ENABLE_PRM_SHIM", " ON ")
	if !build().forcePRMShim {
		t.Fatal("OAuth handler did not preserve the host fallback")
	}
	config.Config.Ai.EnvFiles = []string{filepath.Join(t.TempDir(), "missing.vars")}
	if _, err := buildGoSDKAuthHandler(OAuthConfig{RedirectURI: "http://127.0.0.1:7700/"}, &mcp_config.OverrideT{}, OAuthUIHooks{}); err == nil || !strings.Contains(err.Error(), "resolve AI environment") {
		t.Fatalf("missing AI environment file was not reported: %v", err)
	}
}

func TestBuildDynamicClientRegistrationMetadata_UsesScopes(t *testing.T) {
	cfg := OAuthConfig{
		RedirectURI: "http://127.0.0.1:7700/",
	}

	md := buildDynamicClientRegistrationMetadata(cfg)
	if md == nil {
		t.Fatalf("buildDynamicClientRegistrationMetadata() returned nil")
	}
	if md.Scope != "offline_access read:jira-user read:jira-work" {
		t.Fatalf("metadata.Scope = %q", md.Scope)
	}
}

func TestBuildDynamicClientRegistrationMetadata_EmptyScopes(t *testing.T) {
	cfg := OAuthConfig{RedirectURI: "http://127.0.0.1:7700/"}

	md := buildDynamicClientRegistrationMetadata(cfg)
	if md == nil {
		t.Fatalf("buildDynamicClientRegistrationMetadata() returned nil")
	}
	if md.Scope != "" {
		t.Fatalf("metadata.Scope = %q, want empty", md.Scope)
	}
}

func TestBuildDynamicClientRegistrationMetadata_CustomRedirect(t *testing.T) {
	cfg := OAuthConfig{RedirectURI: "ttyphoon://oauth/callback"}

	md := buildDynamicClientRegistrationMetadata(cfg)
	if md == nil {
		t.Fatalf("buildDynamicClientRegistrationMetadata() returned nil")
	}
	if len(md.RedirectURIs) != 1 || md.RedirectURIs[0] != cfg.RedirectURI {
		t.Fatalf("metadata.RedirectURIs = %v, want %q", md.RedirectURIs, cfg.RedirectURI)
	}
}

func TestApplyDynamicRegistrationScopes(t *testing.T) {
	metadata := &oauthex.ClientRegistrationMetadata{
		RedirectURIs: []string{"ttyphoon://oauth/callback"},
		Scope:        "configured-fallback",
	}
	handler := &gosdkOAuthHandler{dynamicRegistrationMetadata: metadata}

	handler.applyDynamicRegistrationScopes([]string{"mcp"})
	if metadata.Scope != "mcp" {
		t.Fatalf("DCR scope = %q, want mcp", metadata.Scope)
	}

	handler.applyDynamicRegistrationScopes(nil)
	if metadata.Scope != "mcp" {
		t.Fatalf("missing advertised scopes discarded DCR scope: %q", metadata.Scope)
	}
}

func TestLogOAuthRequestMetadataAllowlist(t *testing.T) {
	var output bytes.Buffer
	oldOutput := log.Writer()
	oldFlags := log.Flags()
	oldPrefix := log.Prefix()
	log.SetOutput(&output)
	log.SetFlags(0)
	log.SetPrefix("")
	t.Cleanup(func() {
		log.SetOutput(oldOutput)
		log.SetFlags(oldFlags)
		log.SetPrefix(oldPrefix)
	})

	req, err := http.NewRequest(http.MethodPost, "https://auth.example/register", io.NopCloser(
		strings.NewReader(`{"redirect_uris":["ttyphoon://oauth/callback"],"client_name":"Ttyphoon","application_type":"native","scope":"mcp","client_secret":"never-log-this"}`),
	))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	logOAuthRequestMetadata(req)

	got := output.String()
	if !strings.Contains(got, "redirect_uris=[ttyphoon://oauth/callback]") ||
		!strings.Contains(got, "client_name=Ttyphoon") ||
		!strings.Contains(got, "application_type=native") ||
		!strings.Contains(got, "scope=mcp") {
		t.Fatalf("missing DCR trace fields: %q", got)
	}
	if strings.Contains(got, "never-log-this") || strings.Contains(got, "client_secret") {
		t.Fatalf("DCR trace leaked a secret: %q", got)
	}

	body, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "never-log-this") {
		t.Fatalf("request body was not restored after metadata logging")
	}
}

func TestLogSafeOAuthResponseFieldsIncludesDCRAndOAuthErrors(t *testing.T) {
	var output bytes.Buffer
	oldOutput := log.Writer()
	oldFlags := log.Flags()
	oldPrefix := log.Prefix()
	log.SetOutput(&output)
	log.SetFlags(0)
	log.SetPrefix("")
	t.Cleanup(func() {
		log.SetOutput(oldOutput)
		log.SetFlags(oldFlags)
		log.SetPrefix(oldPrefix)
	})

	resp := &http.Response{
		StatusCode: http.StatusBadRequest,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(
			`{"error":"invalid_redirect_uri","error_description":"Redirect URI is not valid.","client_name":"Ttyphoon","redirect_uris":["ttyphoon://oauth/callback"],"application_type":"native","client_secret":"never-log-this"}`,
		)),
	}
	logSafeOAuthResponseFields(resp)

	got := output.String()
	if !strings.Contains(got, "error=invalid_redirect_uri") ||
		!strings.Contains(got, "error_description=Redirect URI is not valid.") ||
		!strings.Contains(got, "client_name=Ttyphoon") ||
		!strings.Contains(got, "redirect_uris=[ttyphoon://oauth/callback]") ||
		!strings.Contains(got, "application_type=native") {
		t.Fatalf("missing OAuth/DCR response fields: %q", got)
	}
	if strings.Contains(got, "never-log-this") || strings.Contains(got, "client_secret") {
		t.Fatalf("OAuth response logging leaked a secret: %q", got)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "invalid_redirect_uri") {
		t.Fatal("response body was not restored after safe field logging")
	}
}

func TestEnsureAuthorizationRequestScopes_AddsScopeWhenMissing(t *testing.T) {
	raw := "https://auth.example.com/authorize?response_type=code&client_id=abc"
	got := ensureAuthorizationRequestScopes(raw, []string{"offline_access", "read:jira-work"})

	u, err := url.Parse(got)
	if err != nil {
		t.Fatalf("parse result URL: %v", err)
	}
	if u.Query().Get("scope") != "offline_access read:jira-work" {
		t.Fatalf("scope = %q", u.Query().Get("scope"))
	}
}

func TestEnsureAuthorizationRequestScopes_KeepsExistingScope(t *testing.T) {
	raw := "https://auth.example.com/authorize?scope=existing%3Ascope&client_id=abc"
	got := ensureAuthorizationRequestScopes(raw, []string{"offline_access", "read:jira-work"})

	u, err := url.Parse(got)
	if err != nil {
		t.Fatalf("parse result URL: %v", err)
	}
	if u.Query().Get("scope") != "existing:scope" {
		t.Fatalf("scope = %q, want %q", u.Query().Get("scope"), "existing:scope")
	}
}
