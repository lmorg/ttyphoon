# 0107 - Custom ttyphoon URLs for MCP OAuth

## Status

Accepted and implemented, 2026-11-27.

## Context

TTYphoon currently defaults MCP OAuth to a loopback HTTP redirect:
`http://127.0.0.1:7700/`. This is appropriate for MCP native-app OAuth and
is compatible with loopback listeners and RFC 8252 private-use redirect
recommendations. It remains the default.

Not every authorization server accepts an HTTP loopback redirect. NetSuite,
for example, can require an HTTPS or custom/private-use URI in an integration
record and then return `invalid_redirect_uri` when its DCR matching rules reject
the loopback URI. MCP OAuth uses OAuth authorization-code and dynamic client
registration machinery; those flows do not prescribe that every desktop client
must use HTTP loopback. A custom redirect URI is valid OAuth redirect metadata
when the authorization server explicitly registers and accepts it.

TTYphoon should support such providers without changing the default. The
existing OS support record ([0106](0106-os-support-for-ttyphoon-urls.md)) is a
prerequisite for routing a custom scheme callback to the desktop app.

## Decision

- Preserve `http://127.0.0.1:7700/` as `OAuthConfig.RedirectURI`'s default.
- Continue starting the loopback callback listener and using the existing
  authorization-fetcher path whenever the configured redirect URI is an HTTP
  loopback URI.
- Add explicit support for an MCP OAuth redirect URI using a private/custom
  scheme. The first supported URI is exactly:

  ```text
  ttyphoon://oauth/callback
  ```

- Expose the callback choice through the existing `oauth.redirectUri`
  server configuration field. Custom-scheme support is opt-in:

  ```json
  {
    "mcp": {
      "servers": {
        "netsuite": {
          "type": "http",
          "url": "https://account.suitetalk.api.netsuite.com/services/mcp/v1/suiteapp/com.netsuite.mcpstandardtools",
          "oauth": {
            "redirectUri": "ttyphoon://oauth/callback"
          }
        }
      }
    }
  }
  ```

- Do not silently fall back from a configured custom scheme to loopback. The
  registered redirect URI is part of the authorization and DCR requests and
  must remain identical in every request. A configuration or OS-routing failure
  is visible and actionable.
- When a custom redirect URI is selected, do not start an HTTP callback server.
  Register the exact custom URI in dynamic client registration metadata and
  send the exact URI in the authorization-code exchange.
- Require OS support from ADR 0106 before enabling this callback mode. At startup
  or before opening the authorization page, report the custom scheme as
  unavailable if ttyphoon is not packaged and registered to receive it.
- Route `ttyphoon://oauth/callback?...` through the external URL allowlist from
  ADR 0106 to the active MCP OAuth handler. The handler must not accept generic
  `ttyphoon://oauth/...` paths.
- Require an active authorization attempt with matching CSRF `state`, a present
  authorization `code`, and no malformed callback parameters. Preserve RFC 9207
  `iss` handling and existing issuer validation. Reject stale, duplicate,
  unknown-attempt and mismatched-state callbacks without starting or extending
  an authorization flow.
- Preserve PKCE, setup cancellation, the two-minute callback wait, token
  persistence and failed-load rollback. A custom-scheme callback has the same
  result shape and exchange lifecycle as the loopback callback; only the
  callback transport and OS routing differ.
- Keep the loopback callback server and custom-scheme callback paths independent.
  A custom callback must not register or occupy a loopback port.
- Continue to use dynamic client registration by default. Pre-registered
  client credentials remain supported and can be used by providers that do not
  support DCR or that require an integration record.
- When configuring NetSuite or another provider that maps DCR clients to
  integration records, the exact redirect URI and DCR `client_name` must match
  the provider's integration settings. TTYphoon's DCR metadata continues to use
  the application name as `client_name`.
- Keep the built-in/external browser setting independent from callback mode.
  Both browsers may open the authorization page; the custom callback is delivered
  to the OS and then routed into TTYphoon.

## Specification and provider compatibility

Loopback remains the preferred and default native-app redirect. OAuth 2.0
native-app guidance in RFC 8252 permits private-use URI schemes when loopback
is unavailable or the provider requires them. RFC 7591 dynamic client
registration accepts `redirect_uris` and requires the authorization server to
honor the exact redirect used by the client.

MCP delegates callback semantics to the configured OAuth provider rather than
requiring a TTYphoon-specific URI form. The provider must advertise a
registration endpoint or accept pre-registered credentials, and it must support
the selected redirect URI. TTYphoon may therefore improve compatibility, but
it cannot make a provider accept an HTTP loopback or private-scheme callback
that the provider explicitly rejects.

Private/custom URI schemes are not origin-bound in the way `https://` origins
are. The OS may allow another application to register or receive the scheme.
Security therefore depends on exact callback allowlisting, random OAuth state,
PKCE, issuer handling and active-attempt checks. TTYphoon must never accept
authorization data from a callback with unknown state or from an inactive
attempt.

## Consequences

Servers such as NetSuite can use `ttyphoon://oauth/callback` instead of an
HTTP callback only if their integration and DCR configuration accept that exact
URI. HTTPS redirect URIs on a TLS-serving proxy remain a provider-specific
alternative and are not added by this record.

The default remains unchanged, preserving current behavior and avoiding an OS
registration dependency for ordinary OAuth providers. Custom-scheme support
requires an additional packaged-app integration and may fail after browser
authorization if scheme registration or relaunch handling is incomplete.

Providers that support loopback, HTTPS and custom schemes can choose which mode
TTYphoon advertises through `redirectUri`. The DCR and authorization requests
must use only that selected value.

## Reference

- [OS support for ttyphoon:// URLs](0106-os-support-for-ttyphoon-urls.md)
- [MCP OAuth login window](0094-mcp-oauth-login-window.md)
- [MCP OAuth failures must be retryable](0078-mcp-oauth-failures-must-be-retryable.md)
- [MCP OAuth configuration](../ai/mcp_config/options.md)
