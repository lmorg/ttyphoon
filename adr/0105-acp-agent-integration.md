# 0105 - Integrate external agents through ACP

## Status

Proposed, 2026-11-27. No ACP runtime is implemented by this record.

## Context

TTYphoon has an AI harness per workspace, API-backed Eino runtimes and a
Copilot SDK runtime. Users may also install other CLI agents and want to use
them through the AI panel without TTYphoon embedding or distributing those
agents.

The Agent Client Protocol (ACP) defines a client-to-agent interface, not a
model API or an in-process plugin ABI. A local agent runs as a separate
process and exchanges newline-delimited JSON-RPC over stdio. The agent owns
its model access, authentication, internal tools and potentially its session
store. Optional features depend on capabilities negotiated with that agent.

ADR 0104 requires the Copilot integration to enforce TTYphoon's tool policy.
That is possible because its SDK allows TTYphoon to constrain and register
tools. Generic ACP does not establish that level of control: an external
process can perform operations itself without requesting permission. Treating
ACP as just another provider with identical safeguards would be misleading.
This proposal introduces a **separately identified, opt-in external-agent trust
mode**; it does not relax the Copilot runtime's requirements. Acceptance of
this different trust model is a prerequisite for implementing the proposal.

## Proposed decision

### Configuration and process

- Add an explicitly configured `acp` AI service, selected through the existing
  service picker. Do not change the default or replace Eino or Copilot. Permit
  multiple named ACP services, each configured with an executable and argument
  array. These are user-supplied local programs or adapters, not downloaded,
  embedded or installed by TTYphoon. Do not execute agent commands via a shell.
- Add ACP-specific fields to the service configuration rather than interpreting
  arbitrary `Env` entries as commands. The following illustrates the proposed
  shape; the command and model are examples, not claims about a particular
  agent's CLI or model identifiers:

  ```yaml
  AI:
    Services:
      my-agent:
        Label: My external agent
        Provider: acp
        Models: [default]
        DefaultModel: default
        ACP:
          Command: /path/to/agent
          Args: [serve-acp]
  ```

- Continue to resolve `EnvFiles` and `Env` through the selected service's
  environment, without mutating the parent environment. A user-configured
  agent can read the environment passed to it: document this and do not pass
  another service's scoped credentials or MCP server credentials. Redact
  scoped secrets from errors and diagnostics.
- Resolve and launch the executable with explicit arguments, working directory
  and environment. Stdout is protocol-only; consume stderr separately with
  bounded, redacted diagnostics. Handle malformed JSON-RPC, unsupported
  versions, missing executables, early exits and timeouts as visible errors.
  Bound message and output sizes, and ensure the process and its resources are
  reaped on shutdown, cancellation and startup failure.
- Start with ACP v1 over local stdio. Negotiate version and capabilities
  rather than assuming optional methods exist. Evaluate the maintained
  community Go SDKs against the required protocol and lifecycle behavior;
  select and pin one only after verification. Do not add a remote transport,
  plugin marketplace, automatic installation or in-process plugin ABI in the
  initial implementation.

### Trust, permissions and tools

- Before first use of an ACP service, identify the configured executable and
  explicitly obtain user consent to run it with the user's OS permissions.
  Clearly distinguish external-agent mode in the service picker, settings and
  active panel. Explain that TTYphoon's tool toggles, permission scopes,
  iteration limits and subagent restrictions do **not** govern actions the
  agent performs independently. A process boundary is not a sandbox.
- Render `session/request_permission` as an agent request, including the
  operation and offered options; return the selected option ID, or the ACP
  cancelled outcome when the turn is cancelled. Only offer choices actually
  supplied by the agent. The agent owns the scope and persistence of any
  always-allow or always-reject decision. Do not map these decisions onto
  TTYphoon's per-prompt permission cache or auto-approve based on agent text.
- Do not advertise client filesystem or terminal capabilities until their
  implementations enforce TTYphoon's own checks for operations performed by
  TTYphoon, including path/root validation at use time, editor-buffer safety,
  command approval and cancellation. An agent's permission request is not a
  substitute for those checks. Disabling these capabilities does not stop the
  agent accessing files or starting processes itself.
- Start sessions with no TTYphoon MCP servers supplied. Agent-configured tools
  and MCP servers remain outside TTYphoon's control and must be disclosed.
  Exposing TTYphoon tools or configured MCP servers to an ACP agent is a later,
  separately reviewed feature: it must preserve the relevant approval and
  environment boundaries and must not imply that it controls the agent's
  other tools.
- Treat all agent-authored text, paths, URLs, diffs and metadata as untrusted.
  Do not let an agent manufacture actionable `ttyphoon://` permission or
  question links: controls and request IDs must be generated and scoped by
  TTYphoon. Sanitize Markdown/HTML and terminal control sequences; do not
  automatically open links or fetch remote content. Show destinations before
  user-approved external navigation.
- Provider terms, account entitlements and licensing remain the user's and
  agent provider's responsibility. The availability of an adapter, an
  installed CLI, or a non-commercial plugin does not establish permission to
  use a subscription through it. Do not extract credentials or impersonate a
  first-party client.

### Runtime and conversation ownership

- Add an ACP implementation behind `ai/agent/runtime.go` and route it from
  `runtime_factory.go`. Adapt the boundary where needed instead of pretending
  ACP is an Eino model. Keep existing service selection and the workspace,
  session and run ownership rules intact.
- Maintain one live ACP session per TTYphoon workspace session and ACP service
  identity, with only one active prompt per ACP session. Keep the process
  alive across prompts while needed; close sessions when supported and reap
  processes on reset, shutdown or failure. Resolve the live workspace project
  root for session creation. A changed root or launch configuration requires a
  new session, not reuse of an incompatible one.
- TTYphoon's SQLite history remains authoritative for its displayed
  transcript. ACP's session is authoritative for the agent's own conversation
  and may contain private state not represented in that transcript. Persist
  the association between workspace session, ACP service/launch identity,
  project root and opaque ACP session ID; never use an ID across services or
  roots. Do not claim that agent histories or tool state are interchangeable.
- On reconnect, use `session/resume` when advertised; otherwise use
  `session/load` when advertised. The latter replays history before its response:
  classify those updates as replay, not output of the next prompt, and do not
  persist duplicate blocks or execute replayed actions. Wait for the load
  response before sending a new prompt. Surface restore failures instead of
  silently starting over.
- If an agent cannot restore a session, offer an explicit new-session action.
  When switching services or starting over, explain that the previous agent's
  private context is unavailable. If the user chooses to carry context across,
  provide bounded recent TTYphoon user/assistant text as clearly labelled
  context in the new prompt; do not replay tool calls or simulate old agent
  turns. Avoid sending the current prompt twice. Do not send history to a new
  service without making that transfer clear to the user.
- Preserve request timeout and cancellation: send `session/cancel`, resolve
  outstanding interactions, and wait for the prompt response; if the agent does
  not stop within a bounded grace period, terminate and reap it. Surface the
  resulting lost-session state. Map stop reasons to the existing prompt
  outcomes without treating cancellation, errors or truncated work as success.
  Do not automatically replay a failed prompt after possible side effects.
- Noninteractive skill selection, summaries and TTYphoon subagents must not
  silently run an unrestricted external agent. Initially report those paths as
  unsupported for ACP; enable them only if a verified agent capability or a
  separately enforced mechanism supplies the necessary restrictions.

### UI and capability mapping

- Map message and thought chunks into the existing run-scoped typed stream
  writer. Map tool-call IDs and updates to independent blocks, retaining
  status, output, diffs and locations where supported. Plans, notices and
  subagent information should use the existing typed presentation where it
  fits. Persist output even when live panel emission is gated, as in ADRs
  0037 and 0038. Never mix replay or concurrent tool output into the current
  response.
- Implement ACP permission requests before exposing the service. Add form
  elicitation using the existing question UI where appropriate, extending it
  for supported schema types and multiple fields rather than forcing everything
  into one string. Validate against the supplied schema and preserve distinct
  accept, decline and cancel outcomes. Text fields allow free text; a schema
  enum is a restriction, so do not append an arbitrary write-in answer to an
  enum. Do not collect credentials in forms.
- URL elicitation and terminal authentication are optional and must not be
  advertised until implemented. For URL mode, show the full URL and host, ask
  consent, and open a secure external interaction; consent to open is not
  authentication success. For terminal authentication, use the configured
  agent program and base invocation plus the advertised arguments and
  environment, show the proposed launch, review unsafe environment overrides,
  and wait for a successful exit before reconnecting. Never interpolate agent
  arguments into a shell command. Cancellation or an unknown exit status is
  failure, not success. Do not apply Copilot-specific `gh` login behavior to
  arbitrary ACP agents.
- Respect advertised prompt content and configuration capabilities. A
  configured model is not necessarily a model identifier the agent accepts:
  use an advertised model selector when supported, or explicitly indicate that
  `default` means the agent's own choice. Report an unsupported non-default
  model or attachment rather than silently ignoring it. Agent modes, slash
  commands and other optional UI features can follow after the basic runtime;
  do not advertise client capabilities before they work.

## Delivery and verification

1. Build a deterministic fake stdio agent and settle process, configuration,
   session and consent boundaries before exposing the service.
2. Implement initialization, session creation, prompt streaming, permission
   requests, cancellation, typed persistence and basic authentication errors.
   Gate unsupported capabilities explicitly.
3. Add reconnect/load and user-directed history transfer, then structured
   elicitation and any optional authentication flow when its UI is ready.
   Client-side filesystem, terminal and MCP integration require separate
   implementation and policy review.
4. Document installation, configuration, trust, licensing, authentication and
   supported capabilities in `INSTALL.md` and `docs/` when implemented.

Tests must cover:

- Existing Eino and Copilot service selection and permission behavior remain
  unchanged; ACP is opt-in and its trust warning cannot be bypassed by service
  or workspace switching.
- Fake-agent protocol negotiation, missing capabilities, bad messages, bounded
  stderr, startup/exit failures, secret redaction, cancellation, timeouts and
  process cleanup. Check concurrent workspaces and scoped environments.
- Interleaved text, thoughts and tool-call IDs, hidden/history panel gating,
  persistence, final stop reasons, replay boundaries, and no duplicate current
  prompt or replayed side effects. Test resume, load, unsupported restoration,
  changed service/root and explicit history transfer.
- Permission option IDs, rejection and cancellation; form validation, free text,
  enum restrictions, decline, cancel and concurrent interaction scoping.
  Verify agent-supplied links cannot resolve application-owned requests.
- Unsupported model, attachments, noninteractive calls and unadvertised
  capabilities produce explicit errors rather than policy bypasses.
- An opt-in integration test with at least one separately installed ACP agent
  using an authorised account, plus a second independent implementation or
  adapter before claiming general interoperability. Record tested versions,
  platforms, capabilities and limitations; fake tests do not establish account
  access or provider policy compliance.

## Consequences

- One integration can support multiple independently installed agents without
  bundling their runtimes, but compatibility varies by agent and version.
- ACP gives users agent-native features, not TTYphoon tool-policy parity.
  Users must trust the configured executable and its own permission model.
- Persistent agent sessions and TTYphoon transcripts have different owners;
  restore, history transfer and failure recovery require explicit handling.
- Supporting optional capabilities and safe rendering increases UI, security
  and protocol maintenance costs. This proposal does not guarantee feature
  parity with the existing harness.

## References

- `ai/agent/runtime.go`, `runtime_factory.go`, `runtime_copilot.go`,
  `user_question.go`, `stream_writer.go` and `sessiondb/`
- ADRs 0002, 0008, 0037, 0038, 0041, 0077, 0102, 0103 and 0104
- [ACP overview](https://agentclientprotocol.com/protocol/v1/overview)
- [ACP transports](https://agentclientprotocol.com/protocol/v1/transports)
- [ACP session setup](https://agentclientprotocol.com/protocol/v1/session-setup)
- [ACP tool calls and permissions](https://agentclientprotocol.com/protocol/v1/tool-calls)
- [ACP elicitation](https://agentclientprotocol.com/protocol/v1/elicitation)
- [ACP authentication](https://agentclientprotocol.com/protocol/v1/authentication)
- [ACP security](https://agentclientprotocol.com/protocol/v1/security)
- [ACP community libraries](https://agentclientprotocol.com/libraries/community)
