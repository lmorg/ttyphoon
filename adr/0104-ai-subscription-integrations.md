# 0104 - Integrate supported AI subscriptions

## Status

Copilot runtime implemented; cross-platform release and signing validation
remain open. Claude subscription integration remains a separate proposal.

## Context

TTYphoon's AI services currently use Eino with OpenAI, Anthropic, or Ollama
model adapters. Users may also have access to AI through subscriptions, such
as GitHub Copilot or Claude, and want to use supported subscription-backed
workflows from TTYphoon. A subscription, an API account, and a model served by
another provider are distinct: access to one does not imply access to another.

The existing runtime boundary in `ai/agent/runtime.go` is a starting point,
but its messages use Eino types, and tool permission enforcement, typed stream
blocks, continuation and other behaviour are coupled to the Eino runtime.
Adding a subscription runtime is therefore more than adding a model name or
an API-key setting.

## Proposed direction

### GitHub Copilot

Investigate the supported Copilot SDK as the first integration. Its Go SDK
provides an agent runtime and supported GitHub authentication; it is not merely
an OpenAI-compatible model endpoint. Keep Eino available for existing services.

- Require a separately installed, SDK-compatible Copilot CLI instead of
  embedding it in TTYphoon. Run it as an SDK-managed child process for crash
  isolation; it is not a security sandbox. Document installation and version
  compatibility and verify supported platforms before release.
- Keep TTYphoon's workspace session history authoritative across services.
  When switching to Copilot, include the existing prompt/answer history without
  replaying tool calls. Do not silently substitute the SDK's own session store
  for TTYphoon's history. Define SDK session creation, storage and cleanup
  explicitly before exposing the service.
- Add an explicitly selected Copilot service/runtime rather than changing the
  default for existing configurations. Do not treat Copilot model names as
  direct OpenAI or Anthropic API credentials.
- Use only supported SDK authentication, such as a user's existing supported
  GitHub or Copilot CLI sign-in. Account availability, organisation policies,
  enabled models, quotas, and billing are controlled by GitHub and the account
  administrator. Do not assume VS Code credentials are accessible or that
  every subscription permits the same models or clients.
- Adapt the runtime boundary as needed. Register TTYphoon tools through the
  SDK and retain TTYphoon's enabled/disabled states and permission scopes. Any
  SDK built-in tools, extensions, MCP servers, or other execution paths must
  be disabled or brought under equivalent explicit approval; if that cannot be
  guaranteed, do not expose the integration as a TTYphoon AI service.
- Map supported streaming, tool activity, errors and cancellation into
  TTYphoon's existing workspace-scoped panel and persistent stream history.
  Preserve user questions, skill selection, subagent restrictions and
  prompt/session permission boundaries where supported. Surface unsupported
  capabilities explicitly instead of pretending they work or silently
  bypassing policy.
- Define session ownership, restoration and cross-runtime history before
  implementation. Switching services must not silently merge incompatible
  session formats, duplicate tool calls, or replay side effects. Keep the
  existing Eino and session-selection behaviour intact.
- Evaluate runtime distribution, supported platforms, version compatibility,
  process lifecycle, resource usage and failure isolation. An in-process
  runtime is not a sandbox. Follow the selected SDK version's supported
  packaging and authentication guidance.

#### Configuration

Reuse `config.Config.Ai.ServicesYaml` and the existing `AIServiceT` fields,
adding `copilot` as a supported provider selecting the new runtime:

```yaml
AI:
  Services:
    copilot:
      Label: GitHub Copilot
      Provider: copilot
      Models: [auto]
      DefaultModel: auto
```

No new authentication field or API key is needed for an existing supported
GitHub CLI sign-in. Existing
`EnvFiles` and `Env` settings can supply service-scoped process environment
overrides without mutating TTYphoon's environment. Users may select this
service through the existing picker or set `AI.DefaultService` to the service
key `copilot`; do not change other users' defaults.

The existing picker uses the configured `Models` list. The live spike verified
`auto` for one account, not every account or model. Dynamic model discovery
remains unresolved; do not infer availability from an empty SDK model list.

#### Initial feasibility investigation

An isolated, credential-free spike used Go SDK v2.0.3 and its bundler on
macOS arm64. The SDK-managed child process started and stopped successfully.
In `ModeEmpty`, a session with an empty tool allowlist exposed no tools, and
one allowing a named custom tool exposed only that tool. Replacing custom
tools using a `custom:*` allowlist likewise exposed only the registered custom
tool. The SDK's experimental conversation import also preserved an imported
user/assistant pair in order without sending a model request.

An authenticated spike using the same SDK and bundled runtime completed a
generic prompt with `auto` and streamed a text delta. The SDK reported GitHub
CLI authentication and non-BYOK model usage. A separate harmless custom-tool
test showed one permission request and no execution when denied, and one
permission request and one execution when approved; managed-approval requests
were not automatically approved. Existing TTYphoon permission tests also passed
independently.

Model discovery returned zero entries through the SDK's client list, uncached
server list and session list, including after a successful `auto` turn. The
cause is unknown; an empty list in this test does not establish that the account
lacks model access.

#### Implemented runtime

The `copilot` provider runs the separately installed Copilot CLI in a child process with
config discovery disabled, an empty built-in agent list and only registered
TTYphoon custom tools. It validates tool metadata and rejects unexpected SDK
permission requests and managed-approval requests. Each custom invocation
passes through TTYphoon's existing permission, decoding and stream handling;
custom definitions explicitly override matching Copilot built-ins (such as
`grep`) so the TTYphoon tool remains the only exposed implementation.
SDK built-in subagent invocations are rejected. Starting a configured MCP
server refreshes the registered tools. TTYphoon subagents receive only the
existing delegable, always-allowed tools and cannot recurse or start MCP.

Each request creates a temporary SDK session and imports recent TTYphoon
user/assistant history through the SDK's experimental history import, without
tool calls. The session, process and temporary session directory are cleaned
up after the request; cleanup failures are reported. TTYphoon remains the
authoritative history. Skill selection and tool-output summaries use
history-free, toolless sessions. The CLI is found on the service environment's
`PATH`, or can be specified explicitly with `COPILOT_CLI_PATH`.

When an interactive request has an unauthenticated SDK session, TTYphoon can
run `gh auth login` in a focused cloned terminal pane, wait for its callback,
then start a fresh SDK session and retry once. If the pane closes before
completion, the fresh session checks whether sign-in nevertheless succeeded.
The pane receives the service's
GitHub CLI configuration paths and host without copying token variables.
Noninteractive calls fail without opening panes. Cancellation, pane failures
and missing `gh` are surfaced; the request timeout also covers sign-in.

The SDK has no equivalent model-iteration limit, so `MaxIterations` bounds
tool calls per continuation window. After `MaxContinuations` windows, the
interactive agent asks whether to continue; noninteractive subagents stop at
the tool limit. This differs from Eino's model-step limit.

Unit and race tests cover input conversion, permission decisions, cancellation
and continuation choices. Opt-in authenticated macOS arm64 tests exercised
history import, streaming, interactive approval and denial, real MCP startup
and a newly registered tool, toolless subagents, skill selection, summaries,
image input and unavailable-model errors. These tests do not establish parity
for every SDK execution path or platform. Release signing, other platforms,
failure recovery and ongoing SDK compatibility remain to be verified.

The earlier spike used an embedded runtime, but the distribution decision has
changed: builds do not embed or install the CLI. The standalone npm CLI
v1.0.116 has been verified with SDK v2.0.3 on macOS arm64; other platforms and
versions remain to be verified.

### Claude subscriptions

A Claude subscription is not interchangeable with Claude API access. As of
this proposal, Anthropic's published policy does not permit third-party apps
to offer Claude.ai login or collect, store, or intermediate Claude.ai
credentials. Do not extract desktop or browser credentials, reuse private
session tokens, or emulate a first-party client.

Separately investigate whether launching the **unmodified Claude Code CLI** in
a terminal is useful and permitted under Anthropic's current terms and the
user's own agreement. The CLI handles its own sign-in and is a separate
terminal workflow, not automatically a TTYphoon model adapter or a promise of
TTYphoon AI-panel, session, or tool-permission parity. Respect Anthropic's
conditions for hosting Claude Code, including authentication and billing
requirements. Recheck the policy before implementation or distribution.

Claude models offered through Copilot, if available and enabled, use the
Copilot account and policies; they do not use or imply access to a Claude
subscription.

## Verification before shipping

- Test that choosing an existing Eino service retains its current model,
  credential, session and tool behaviour.
- With a fake SDK/runtime, cover authentication and startup failures, model
  unavailability, streamed text and tool events, cancellation, session
  switching, recovery and cleanup.
- Verify disabled and approval-gated tools cannot execute through any SDK
  path without the applicable TTYphoon permission. Test permission denial,
  cancellation and subagent restrictions.
- Verify secrets are not logged, included in prompts or stored in TTYphoon
  session history. Fail explicitly when authentication, model access or a
  required capability is unavailable.
- Run an opt-in live test with an authorised account and supported runtime.
  Document any platform, account, model, policy and billing prerequisites;
  mocked tests do not establish live subscription access.

## Consequences

- Subscription-backed workflows can be considered without replacing
  API-backed services or bypassing provider and administrator policies.
- A second agent runtime introduces dependency, packaging, event and session
  coordination costs and requires continued SDK and release validation.
- Terminal-hosted Claude Code would have its own session and permission
  behaviour. It must not be presented as equivalent to the TTYphoon AI agent
  unless those boundaries are separately addressed.

## References

- `ai/agent/runtime.go`, `runtime_factory.go`, `runtime_eino.go` - current
  runtime boundary, selection and Eino implementation
- `ai/agent/tools.go`, `agent.go` - tool states and permission scopes
- `ai/agent/sessiondb/` - workspace sessions and stream persistence
- ADR 0002 - tool permissions
- ADR 0037 and 0038 - stream persistence and workspace/prompt scope
- ADR 0083 - skill invocation
- ADR 0102 - service-scoped environment and credentials
- ADR 0103 - prompt-dialog session selection
- [Copilot SDK](https://github.com/microsoft/copilot-sdk)
- [Go SDK v2.0.3](https://github.com/microsoft/copilot-sdk/tree/v2.0.3/go)
- [Copilot runtime process isolation](https://github.com/microsoft/copilot-sdk/blob/v2.0.3/docs/setup/in-process-runtime.md)
- [Copilot CLI licence](https://github.com/github/copilot-cli/blob/main/LICENSE.md)
- [Copilot SDK authentication](https://github.com/microsoft/copilot-sdk/blob/main/docs/auth/README.md)
- [Anthropic legal and compliance guidance](https://code.claude.com/docs/en/legal-and-compliance)
