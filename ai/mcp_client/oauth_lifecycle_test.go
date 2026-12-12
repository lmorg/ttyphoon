package mcp_client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lmorg/ttyphoon/ai/mcp_config"
	mcp_sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestOAuthDynamicRegistrationUsesClientCapabilities(t *testing.T) {
	tests := []struct {
		name          string
		grants        any
		responses     any
		grantTypes    []string
		responseTypes []string
		wantError     string
		discovery     string
	}{
		{name: "expensify", grants: []string{"authorization_code", "refresh_token"}, responses: []string{"code"}, grantTypes: []string{"authorization_code", "refresh_token"}, responseTypes: []string{"code"}},
		{name: "datadog", grants: []string{"authorization_code", "refresh_token", "urn:ietf:params:oauth:grant-type:jwt-bearer"}, responses: []string{"code", "token"}, grantTypes: []string{"authorization_code", "refresh_token"}, responseTypes: []string{"code"}},
		{name: "missing optional metadata", grantTypes: []string{"authorization_code"}, responseTypes: []string{"code"}},
		{name: "metadata unavailable", discovery: "none", grantTypes: []string{"authorization_code"}, responseTypes: []string{"code"}},
		{name: "openid discovery", discovery: "openid", grants: []string{"authorization_code", "refresh_token"}, responses: []string{"code"}, grantTypes: []string{"authorization_code", "refresh_token"}, responseTypes: []string{"code"}},
		{name: "no refresh", grants: []string{"authorization_code"}, responses: []string{"code"}, grantTypes: []string{"authorization_code"}, responseTypes: []string{"code"}},
		{name: "missing authorization grant", grants: []string{"client_credentials"}, responses: []string{"code"}, wantError: "required authorization_code grant"},
		{name: "missing code response", grants: []string{"authorization_code"}, responses: []string{"token"}, wantError: "required code response type"},
		{name: "empty grant list", grants: []string{}, responses: []string{"code"}, wantError: "required authorization_code grant"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			type registrationRequest struct {
				GrantTypes    []string `json:"grant_types"`
				ResponseTypes []string `json:"response_types"`
			}
			registrations := make(chan registrationRequest, 1)
			var base string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/.well-known/oauth-protected-resource":
					json.NewEncoder(w).Encode(map[string]any{
						"resource": base + "/mcp", "authorization_servers": []string{base},
						"grant_types_supported": []string{"client_credentials"}, "response_types_supported": []string{"token"},
					})
				case "/.well-known/oauth-authorization-server", "/.well-known/openid-configuration":
					if tt.discovery == "none" || (tt.discovery == "openid" && r.URL.Path != "/.well-known/openid-configuration") {
						http.NotFound(w, r)
						return
					}
					metadata := map[string]any{
						"issuer": base, "authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token",
						"registration_endpoint": base + "/register", "code_challenge_methods_supported": []string{"S256"},
					}
					if tt.grants != nil {
						metadata["grant_types_supported"] = tt.grants
					}
					if tt.responses != nil {
						metadata["response_types_supported"] = tt.responses
					}
					json.NewEncoder(w).Encode(metadata)
				case "/register":
					var registration registrationRequest
					if err := json.NewDecoder(r.Body).Decode(&registration); err != nil {
						t.Errorf("decode registration: %v", err)
					}
					registrations <- registration
					w.WriteHeader(http.StatusBadRequest)
					json.NewEncoder(w).Encode(map[string]string{"error": "invalid_request", "error_description": "fixture stop"})
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			base = server.URL

			handler, err := buildGoSDKAuthHandler(OAuthConfig{RedirectURI: "http://127.0.0.1:7700/"}, &mcp_config.OverrideT{}, OAuthUIHooks{})
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, base+"/mcp", nil)
			recorder := httptest.NewRecorder()
			recorder.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource"`, base))
			recorder.WriteHeader(http.StatusUnauthorized)
			err = handler.Authorize(context.Background(), req, recorder.Result())
			if tt.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantError) {
					t.Fatalf("Authorize error = %v, want %q", err, tt.wantError)
				}
				select {
				case <-registrations:
					t.Fatal("registration attempted for incompatible metadata")
				default:
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "fixture stop") {
				t.Fatalf("Authorize error = %v, want fixture registration error", err)
			}
			select {
			case got := <-registrations:
				if !reflect.DeepEqual(got.GrantTypes, tt.grantTypes) || !reflect.DeepEqual(got.ResponseTypes, tt.responseTypes) {
					t.Fatalf("registration = %+v, want grants %v responses %v", got, tt.grantTypes, tt.responseTypes)
				}
			default:
				t.Fatal("registration was not attempted")
			}
		})
	}
}

func TestOAuthCancelledSetupCanRetryAutomaticallyWithIssuerValidation(t *testing.T) {
	probe, err := StartOAuthCallbackServer("http://127.0.0.1:0/")
	if err != nil {
		t.Fatal(err)
	}
	redirect := "http://" + probe.listener.Addr().String() + "/"
	probe.Close()
	server := mcp_sdk.NewServer(&mcp_sdk.Implementation{Name: "OAuth fixture", Version: "1"}, nil)
	server.AddTool(&mcp_sdk.Tool{Name: "echo", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *mcp_sdk.CallToolRequest) (*mcp_sdk.CallToolResult, error) {
			return &mcp_sdk.CallToolResult{}, nil
		})
	handler := mcp_sdk.NewStreamableHTTPHandler(func(*http.Request) *mcp_sdk.Server { return server }, nil)
	var base string
	var rejectAuthorized atomic.Bool
	var rejectToken atomic.Bool
	var tokenIssued atomic.Bool
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/oauth-protected-resource":
			json.NewEncoder(w).Encode(map[string]any{"resource": base + "/mcp", "authorization_servers": []string{base}})
		case "/.well-known/oauth-authorization-server":
			json.NewEncoder(w).Encode(map[string]any{
				"issuer": base, "authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token",
				"registration_endpoint":            base + "/register",
				"response_types_supported":         []string{"code"},
				"grant_types_supported":            []string{"authorization_code", "refresh_token"},
				"code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"},
				"authorization_response_iss_parameter_supported": true,
			})
		case "/register":
			var registration struct {
				GrantTypes    []string `json:"grant_types"`
				ResponseTypes []string `json:"response_types"`
			}
			if err := json.NewDecoder(r.Body).Decode(&registration); err != nil {
				t.Errorf("decode DCR request: %v", err)
			} else if strings.Join(registration.GrantTypes, " ") != "authorization_code refresh_token" {
				t.Errorf("DCR grant_types = %v, want [authorization_code refresh_token]", registration.GrantTypes)
			} else if strings.Join(registration.ResponseTypes, " ") != "code" {
				t.Errorf("DCR response_types = %v, want [code]", registration.ResponseTypes)
			}
			w.WriteHeader(http.StatusCreated)
			json.NewEncoder(w).Encode(map[string]any{"client_id": "fixture-client", "token_endpoint_auth_method": "none", "redirect_uris": []string{redirect}})
		case "/token":
			if rejectToken.Load() {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]any{"error": "invalid_grant"})
				return
			}
			tokenIssued.Store(true)
			json.NewEncoder(w).Encode(map[string]any{"access_token": "fixture-token", "token_type": "Bearer", "expires_in": 3600})
		case "/mcp":
			if r.Header.Get("Authorization") != "Bearer fixture-token" || rejectAuthorized.Load() {
				w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource"`, base))
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			handler.ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()
	base = provider.URL
	config := &mcp_config.OAuthT{RedirectURI: redirect, TokenFile: filepath.Join(t.TempDir(), "token.json")}
	var manual atomic.Int32
	var authenticated atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	hooks := OAuthUIHooks{OpenBrowser: func(string) error { cancel(); return nil }, PromptCallbackURL: func() (string, error) {
		manual.Add(1)
		return "", errors.New("manual callback must never be used")
	}}
	hooks.OnAuthenticated = func() {
		if !tokenIssued.Load() {
			t.Error("authentication success reported before token exchange")
		}
		authenticated.Add(1)
	}
	redirectURL, err := url.Parse(redirect)
	if err != nil {
		t.Fatal(err)
	}
	occupied, err := net.Listen("tcp", redirectURL.Host)
	if err != nil {
		t.Fatal(err)
	}
	busyCtx, stopBusy := context.WithTimeout(context.Background(), time.Second)
	err = ConnectAndUseHttpContext(busyCtx, &mcp_config.OverrideT{}, "fixture", "server", base+"/mcp", config, hooks, nil,
		func(client *Client) error { return client.ListToolsContext(busyCtx) })
	stopBusy()
	occupied.Close()
	if err == nil || !strings.Contains(err.Error(), "automatic OAuth callback") || manual.Load() != 0 {
		t.Fatalf("busy callback port attempted a manual fallback: %v, prompts=%d", err, manual.Load())
	}
	cancelBrowser := hooks.OpenBrowser
	openFailure := errors.New("authorization window unavailable")
	hooks.OpenBrowser = func(string) error { return openFailure }
	err = ConnectAndUseHttpContext(context.Background(), &mcp_config.OverrideT{}, "fixture", "server", base+"/mcp", config, hooks, nil,
		func(client *Client) error { return client.ListTools() })
	if !errors.Is(err, openFailure) {
		t.Fatalf("browser opening failure was not propagated: %v", err)
	}
	hooks.OpenBrowser = cancelBrowser
	err = ConnectAndUseHttpContext(ctx, &mcp_config.OverrideT{}, "fixture", "server", base+"/mcp", config, hooks, nil,
		func(client *Client) error { return client.ListToolsContext(ctx) })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled setup returned %v", err)
	}
	if authenticated.Load() != 0 {
		t.Fatal("cancelled or failed setup reported authentication success")
	}
	var browser atomic.Int32
	hooks.OpenBrowser = func(raw string) error {
		browser.Add(1)
		authorization, err := url.Parse(raw)
		if err != nil {
			return err
		}
		callback := redirect + "?" + url.Values{"code": {"fixture-code"}, "state": {authorization.Query().Get("state")}, "iss": {base}}.Encode()
		response, err := http.Get(callback)
		if err != nil {
			return err
		}
		response.Body.Close()
		return nil
	}
	rejectToken.Store(true)
	err = ConnectAndUseHttpContext(context.Background(), &mcp_config.OverrideT{}, "fixture", "server", base+"/mcp", config, hooks, nil,
		func(client *Client) error { return client.ListTools() })
	if err == nil || authenticated.Load() != 0 {
		t.Fatalf("failed token exchange reported authentication success: %v", err)
	}
	rejectToken.Store(false)
	browser.Store(0)
	setupCtx, finishSetup := context.WithCancel(context.Background())
	var connected *Client
	err = ConnectAndUseHttpContext(setupCtx, &mcp_config.OverrideT{}, "fixture", "server", base+"/mcp", config, hooks, nil,
		func(client *Client) error { connected = client; return client.ListToolsContext(setupCtx) })
	finishSetup()
	if err != nil {
		t.Fatal(err)
	}
	defer connected.Close()
	if browser.Load() != 1 || manual.Load() != 0 {
		t.Fatalf("browser=%d manual=%d", browser.Load(), manual.Load())
	}
	if authenticated.Load() != 1 {
		t.Fatalf("authentication success notifications = %d, want 1", authenticated.Load())
	}
	if err := connected.ListTools(); err != nil {
		t.Fatalf("finishing setup killed the live MCP session: %v", err)
	}
	rejectAuthorized.Store(true)
	if err := connected.ListTools(); err == nil {
		t.Fatal("accepted a rejected fresh token")
	}
	if browser.Load() != 1 {
		t.Fatal("a rejected fresh token reopened browser authorization")
	}
	rejectAuthorized.Store(false)
	if err := connected.ListTools(); err != nil {
		t.Fatalf("authorization failure poisoned the session: %v", err)
	}
}

func TestOAuthCallbackIgnoresOldStateAndPreservesIssuer(t *testing.T) {
	callback, err := startOAuthCallbackServer("http://127.0.0.1:0/", "current")
	if err != nil {
		t.Fatal(err)
	}
	defer callback.Close()
	base := "http://" + callback.listener.Addr().String() + "/"
	for _, state := range []string{"old", "current"} {
		response, err := http.Get(base + "?" + url.Values{"code": {"code"}, "state": {state}, "iss": {"https://issuer.example"}}.Encode())
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if state == "old" && response.StatusCode != http.StatusBadRequest {
			t.Fatal("stale callback was accepted")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result, err := callback.WaitContext(ctx)
	if err != nil || result.State != "current" || result.Iss != "https://issuer.example" {
		t.Fatalf("callback lost state/issuer: %+v, %v", result, err)
	}
}

func TestOAuthCallbackReportsProviderDenial(t *testing.T) {
	callback, err := startOAuthCallbackServer("http://127.0.0.1:0/", "current")
	if err != nil {
		t.Fatal(err)
	}
	defer callback.Close()
	response, err := http.Get("http://" + callback.listener.Addr().String() + "/?state=current&error=access_denied")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := callback.WaitContext(ctx); err == nil || !strings.Contains(err.Error(), "access_denied") {
		t.Fatalf("provider denial returned %v", err)
	}
}
