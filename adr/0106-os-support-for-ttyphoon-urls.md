# 0106 - OS support for ttyphoon URLs

## Status

Accepted and implemented, 2026-11-27.

## Context

TTYphoon already uses `ttyphoon://` URLs as application-internal links for AI
prompts, tool permissions and user questions. Rendering and JavaScript
interception keep these links inside the app. The scheme is not currently
registered with any operating system, so a link opened by a browser or another
application has no reliable way to reach TTYphoon.

Some features, notably OAuth authorization callbacks, require the browser to
return control to the desktop app. TTYphoon's Go process must receive that
callback even if the app was launched or relaunched by the operating system.
The URL-routing mechanism must preserve TTYphoon's existing single-instance
behavior and must not turn arbitrary external links into executable actions.

## Decision

- Register the `ttyphoon` URL scheme with all supported desktop platforms:
  macOS through `CFBundleURLTypes`, Windows through the application protocol
  registration in its installer/packaging, and Linux through the desktop entry
  and `x-scheme-handler/ttyphoon` MIME association.
- On macOS and Linux, register the scheme through the packaged application;
  raw development binaries are not guaranteed to be registered with the desktop
  environment. Windows registration must be performed by the installer and
  removed when the application is uninstalled.
- Keep `ttyphoon://` as the scheme for external links. Existing internal
  Markdown links keep their current hosts and query parameters.
- Add a Go-side external URL receiver behind the Wails application lifecycle.
  Handle the URL both when it launches the first app instance and when
  another process relays it to an existing instance. Use the Wails
  `ApplicationLaunchedWithUrl` event and the single-instance launch callback
  where supported; platform-specific handlers must normalize both paths into
  the same receiver.
- Keep a strict allowlist of externally permitted top-level hosts. Initially
  the only allowed host is `oauth`, and the only permitted OAuth path is
  `/callback` for the redirect shape `ttyphoon://oauth/callback?...`.
- Parse external URLs before dispatch. Require the `ttyphoon` scheme, reject
  malformed URLs and unexpected authorities, ports, or user-info, and dispatch
  only on an exact host/path allowlist entry. Do not use a generic host or
  path-prefix fallback.
- Route an allowed external URL to the focused Go implementation responsible
  for that namespace. A namespace handler must perform its own validation,
  including OAuth state and active-attempt checks.
- Reject every external top-level item not in the allowlist, including existing
  internal-only namespaces such as `ai`, `ai-tool-permission`, and
  `ai-user-question`. Emit a warning notification using the rejected host:
  `External ttyphoon action "ai" is not allowed`. Do not silently open or
  execute the URL.
- Preserve the internal JavaScript handling for links already rendered by
  TTYphoon. `preventDefault()` and dispatch of existing CustomEvents must happen
  in the webview so these clicks never become external OS launches. External
  scheme handling must not broaden or bypass those frontend handlers.
- Add tests for fresh launch, existing-instance relay, malformed URLs,
  allowlisted OAuth callbacks, every existing internal namespace, unknown hosts,
  unexpected paths and malformed callback parameters.

## Consequences

The browser and other desktop applications can start or focus TTYphoon and
deliver a callback URL. This makes custom-scheme OAuth callbacks possible
without relying only on a loopback HTTP listener.

External URL handling is platform packaging as well as application logic:
macOS bundle metadata, Windows installer behavior and Linux desktop integration
must be maintained and tested. Scheme registration is not a sandbox. A local
application can claim or receive a private scheme on supported platforms.

The allowlist deliberately blocks internal AI actions from external launches.
Adding a future namespace requires an explicit ADR-level or code-review decision,
an exact parser entry and tests; merely adding a `ttyphoon://` link must not
automatically expose it to OS-triggered launches.

## Reference

- [Interactive ttyphoon:// links](0007-ttyphoon-uri-interaction-links.md)
- [MCP OAuth login window](0094-mcp-oauth-login-window.md)
- [Wails window packages and feature bindings](0092-wails-window-packages-and-feature-bindings.md)
- [Custom scheme MCP OAuth callbacks](0107-custom-urls-for-mcp-oauth.md)
