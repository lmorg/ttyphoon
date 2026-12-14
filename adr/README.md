# Architecture Decision Records

Decisions and hard-won knowledge for ttyphoon, recorded so future work can build
on them rather than rediscover them.

Each record uses: **Status**, **Context**, **Decision**, **Consequences**,
**Reference**.

`0000-high-level-project-context.md` provides a high level architectural description of the project and should be read to provide context required for all other ADRs.

## Index

| # | Title | Area |
|---|---|---|
| [0001](0001-tool-failures-must-not-abort-the-agent-run.md) | Tool failures must not abort the agent run | AI runtime |
| [0002](0002-tool-permission-scopes.md) | Tool permission scopes are per-invocation or per-prompt | AI permissions |
| [0003](0003-max-step-continuation.md) | Resume the agent after max-step exhaustion | AI runtime |
| [0004](0004-ai-request-timeout-configuration.md) | AI request timeout is global configuration | Config |
| [0005](0005-ai-panel-emit-gating.md) | AI panel emits are gated on what is actually on screen | AI panel |
| [0006](0006-parallel-subagent-output-buffering.md) | Parallel sub-agent output is buffered, not streamed | Sub-agents |
| [0007](0007-ttyphoon-uri-interaction-links.md) | Interactive `ttyphoon://` links for agent-to-user round trips | UI protocol |
| [0008](0008-ask-user-tool.md) | `askUser` tool for blocking clarification | AI tools |
| [0009](0009-terminal-env-vars-from-output-blocks.md) | Terminal environment and cached pane context come from shell reports | Terminal |
| [0010](0010-wails-shared-state-synchronisation.md) | Wails-facing shared state must be explicitly synchronised | Concurrency |
| [0011](0011-execution-limits-visibility.md) | Report harness limits; do not invent provider limits | AI settings |
| [0012](0012-system-prompt-conventions.md) | System prompts state their context and constraints | Prompts |
| [0013](0013-wails-binding-checklist.md) | Adding a Wails binding requires three coordinated edits | Frontend |
| [0014](0014-test-baseline-and-verification.md) | Known test baseline and verification commands | Testing |
| [0015](0015-pane-maximize-background-stretch.md) | Pane maximize stretches the background pane | Layout |
| [0016](0016-notes-lsp-integration-as-built.md) | Notes LSP integration as built | LSP |
| [0017](0017-notes-lsp-gaps-and-doc-drift.md) | Notes LSP gaps and documentation drift | LSP |
| [0018](0018-lsp-monaco-provider-rendering.md) | Semantic tokens and inlay hints render through Monaco providers | LSP |
| [0019](0019-lsp-references-find-mode.md) | LSP references use a dedicated Find result mode | LSP |
| [0020](0020-sleep-wake-hang-hardening.md) | Sleep/wake hang hardening | Concurrency |
| [0021](0021-editor-navigation-must-target-the-live-surface.md) | Editor navigation must target the live editor surface | LSP |
| [0022](0022-workspace-symbols-server-side-search.md) | Workspace symbols must be searched server-side | LSP |
| [0023](0023-single-flight-async-initialisation.md) | Single-flight async initialisation | Concurrency |
| [0024](0024-dismiss-menu-before-dispatching-selection.md) | Dismiss a menu before dispatching its selection | UI |
| [0025](0025-subagent-tool-robustness.md) | Sub-agent tool robustness and unique notification IDs | AI |
| [0026](0026-subagent-tool-delegation.md) | Sub-agent tool delegation | AI |
| [0027](0027-shared-single-line-text-prompt.md) | Reuse the note modal as a shared single-line text prompt | Frontend |
| [0028](0028-go-backed-notes-table-sorting.md) | Reuse the Go table engine for Notes table sorting and filtering | Tables |
| [0029](0029-ai-image-attachments-render-in-the-stream.md) | AI image attachments render as Markdown images in the stream | AI panel |
| [0030](0030-native-tool-arguments-accept-plain-json.md) | Native tools accept plain JSON arguments | AI runtime |
| [0031](0031-ai-settings-history-stays-bounded.md) | AI Settings history stays bounded regardless of what produced it | AI panel |
| [0032](0032-image-tool-sandboxing-and-provider-shapes.md) | Image tool sandboxing, and OpenRouter's different edit shape | AI tools |
| [0033](0033-ai-settings-ordering-is-not-uniform.md) | AI Settings ordering is deliberately not uniform | AI panel |
| [0034](0034-pin-to-viewport-toolbars-avoid-sticky.md) | Pin-to-viewport toolbars use scroll-synced transform, not `sticky` | Frontend |
| [0035](0035-ai-output-explicit-follow-mode.md) | AI output uses explicit follow mode | AI panel |
| [0036](0036-multiple-notes-surfaces-with-shared-workspace-services.md) | (design reverted) Multiple Notes surfaces with shared workspace services | Notes |
| [0037](0037-ai-stream-is-addressable-blocks-in-sqlite.md) | The AI stream is a set of addressable blocks persisted in sqlite | AI panel |
| [0038](0038-typed-stream-blocks-must-honour-panel-scope.md) | Typed stream blocks must honour workspace and prompt scope | AI panel |
| [0039](0039-remove-legacy-markdown-compatibility-layer.md) | Remove the legacy Markdown transcript compatibility layer | AI panel |
| [0040](0040-transient-model-stream-disconnects-use-checkpoint-retry.md) | Transient model stream disconnects use checkpoint retry | AI runtime |
| [0041](0041-rerun-failed-ai-prompts-from-persisted-checkpoints.md) | Rerun failed AI prompts from persisted checkpoints | AI runtime |
| [0042](0042-large-ai-stream-footprint-and-ui-responsiveness.md) | Large AI streams must preserve UI responsiveness | AI panel |
| [0043](0043-adjusted-terminal-cells-centre-glyphs.md) | Adjusted terminal cells centre glyphs | Terminal |
| [0044](0044-ansi-parser-recovery-and-synchronized-output.md) | ANSI parser recovery and synchronized output | Terminal |
| [0045](0045-bundled-terminal-fonts-load-through-css.md) | Bundled terminal fonts load through CSS | Terminal |
| [0046](0046-markdown-images-are-container-capped.md) | Markdown images are container-capped | Notes |
| [0047](0047-notes-images-are-streamed-by-the-asset-server.md) | Notes images are streamed by the asset server | Notes |
| [0048](0048-save-rendered-code-blocks.md) | Save rendered code blocks to disk | Notes |
| [0049](0049-collapsed-ai-tool-output.md) | Collapse AI tool output by default | AI panel |
| [0050](0050-nested-subagent-output-uses-typed-blocks.md) | Nested subagent output uses typed stream blocks | AI panel |
| [0051](0051-structured-native-tool-inputs.md) | Native tools can declare structured inputs | AI tools |
| [0052](0052-reusable-graph-rendering.md) | Reusable graph rendering package | Graphs |
| [0053](0053-ai-graph-generation-tool.md) | AI graph tool uses the shared tabular renderer | AI tools |
| [0054](0054-persisted-graphs-for-notes-tables.md) | Persisted graphs for Notes tables | Notes |
| [0055](0055-chart-numeric-cell-normalization.md) | Normalize formatted numeric chart cells | Graphs |
| [0056](0056-shell-tools-separate-tty-and-script-execution.md) | One Bash tool executes commands in cloned terminal panes | AI tools |
| [0057](0057-xml-structured-notes-view.md) | XML uses source-preserving structured Notes View | Notes |
| [0058](0058-notes-file-index-scan-once-then-watch.md) | Notes file list is a Go-owned index: scan once, then watch | Notes |
| [0059](0059-notes-layout-sizing-persistence.md) | Notes layout sizing and persistence | Layout |
| [0060](0060-notes-log-level-filters.md) | Notes log filters are independent by level | Notes |
| [0061](0061-fontawesome-face-fallbacks.md) | Font Awesome uses separate regular and solid faces | Frontend |
| [0062](0062-notes-git-worktree-panel.md) | Notes Git panel is scoped to the current project root | Notes |
| [0063](0063-notes-tooltips-use-shared-overlay.md) | Notes uses the shared tooltip instead of native webview tooltips | Notes |
| [0064](0064-notes-file-mutation-navigation.md) | Notes file mutations preserve document navigation | Notes |
| [0065](0065-shared-documents-directory.md) | Shared application documents directory | Storage |
| [0066](0066-end-key-name-must-reach-terminal-encoding.md) | End key names must reach terminal encoding | Terminal |
| [0067](0067-terminal-hover-is-scoped-to-pointer-presence.md) | Terminal hover is scoped to pointer presence | Terminal |
| [0068](0068-separate-git-command-output-streams-proposal.md) | Proposal: separate Git command output streams | Git |
| [0069](0069-notes-spellcheck-suggestions-open-on-right-click.md) | Notes spellcheck suggestions open on right-click | Notes |
| [0070](0070-notes-markup-lives-in-notes-html.md) | Keep static Notes markup in `notes.html` | Frontend |
| [0071](0071-git-package-owns-action-execution-policy.md) | Git package owns action execution policy | Git |
| [0072](0072-interactive-pane-actions-use-one-shot-uuid-callbacks.md) | Interactive pane actions use one-shot UUID callbacks | Terminal |
| [0073](0073-configurable-web-search-backends.md) | Web search supports configurable DuckDuckGo and SearXNG backends | AI tools |
| [0074](0074-notes-history-is-scoped-to-workspace-names.md) | Notes history follows tmux window names; recents derive from history | Notes |
| [0075](0075-inputbox-drafts-are-separate-from-history.md) | Inputboxes persist complete drafts separately from submitted history | Inputboxes |
| [0076](0076-inputbox-history-restores-complete-submissions.md) | Inputbox history restores complete submissions or individual text fields | Inputboxes |
| [0077](0077-ai-filesystem-tools-use-the-live-project-root.md) | AI filesystem tools resolve the owning pane's live project root | AI tools |
| [0078](0078-mcp-oauth-failures-must-be-retryable.md) | MCP OAuth cancellation, registration and retries preserve usable state | MCP |
| [0079](0079-document-printing-uses-isolated-snapshots.md) | Document printing uses isolated snapshots and platform backends | Printing |
| [0080](0080-reporting-terminal-capabilities.md) | Reporting terminal capabilities and tmux query-response ownership | Terminal |
| [0085](0085-wails-v3-migration.md) | (deprecated; superseded by 0092) Wails v3 migration | Frontend |
| [0087](0087-native-ci-release-artifacts.md) | Build versioned release artifacts on native CI runners | CI/CD |
| [0088](0088-ai-prompt-status-and-historical-disclosures.md) | Persist AI prompt outcomes and collapse historical stream details | AI panel |
| [0089](0089-osc8-terminal-hyperlinks.md) | OSC 8 terminal hyperlinks reuse Go hyperlink actions | Terminal |
| [0090](0090-kitty-graphics-static-images.md) | Kitty graphics static-image subset and deferred protocol features | Terminal |
| [0091](0091-notes-markdown-middle-click-opens-wails-window.md) | Open Notes Markdown web links in a Wails window on middle-click | Notes |
| [0092](0092-wails-window-packages-and-feature-bindings.md) | Organize Wails code by window and feature | Frontend |
| [0093](0093-approved-on-demand-mcp-startup.md) | Approved on-demand startup of configured MCP servers | AI tools |
| [0094](0094-mcp-oauth-login-window.md) | Select built-in or external browser for MCP OAuth login | MCP |
| [0095](0095-formatted-rendered-selection-copy.md) | Rendered selections share Go-backed clipboard formats | Notes |
| [0096](0096-social-s3-clipboard-image-uploads.md) | Social S3 uploads provide shareable clipboard image URLs | Social / Clipboard |
| [0097](0097-cloned-pane-hang-diagnosis.md) | (proposed) Cloned panes that hang blank: diagnosis and proposed fixes | Terminal / Concurrency |
| [0098](0098-backend-logging-conventions.md) | Backend logging conventions: `log` package with `[level] area:` prefixes | Cross-cutting / Diagnostics |
| [0099](0099-pause-terminal-rendering-when-hidden.md) | Pause terminal rendering while the window is hidden | Rendering / Performance |
| [0100](0100-notes-multiple-open-documents.md) | Notes: multiple open documents | Notes |
| [0101](0101-notes-documents-in-separate-windows.md) | (in progress) Notes documents in separate windows | Notes |
| [0102](0102-feature-scoped-environment-files.md) | Feature-scoped environment files | Config / Environment |
| [0103](0103-ai-prompt-dialog-session-selection.md) | AI prompt dialogs select workspace sessions | AI sessions |
| [0104](0104-ai-subscription-integrations.md) | (partially implemented) Integrate supported AI subscriptions | AI runtime |
| [0105](0105-acp-agent-integration.md) | (proposed) Integrate external agents through ACP | AI runtime |
| [0106](0106-os-support-for-ttyphoon-urls.md) | OS support for ttyphoon:// URLs | Desktop integration |
| [0107](0107-custom-urls-for-mcp-oauth.md) | Custom ttyphoon:// URLs for MCP OAuth | MCP OAuth |

## Recurring themes

**Distinguish recoverable from terminal.** A tool that fails, is denied, or is
disabled should inform the model and let the run continue. Only cancellation and
timeout should end it. (0001, 0002)

**Persistence and presentation are separate concerns.** The transcript is always
written; emitting to the panel is conditional on what the user is actually
looking at. (0005, 0037)

**Mutex-safe is not the same as correctly serialised.** Garbled output usually
means several logical writers share one sink, not a data race. (0006, 0010, 0037)

**A new transport must inherit the old transport's gating.** Adding a second
emit path beside an existing one, without routing it through the same
suppression predicate, reintroduces every bug the predicate existed to prevent.
(0038)

**Date-stamp compatibility layers when you add them.** A shim kept for one
reason spreads across every layer it touches, and none of those layers records
why it is still there. (0039)

**Retry transport failures through state, never by replaying side effects.** A
provider stream can fail after tools have already run; retry the checkpoint,
not the original request. (0040)

**Rerun failures as new linked requests, never as tool replay.** Preserve the
failed audit trail and let the model verify state before taking side effects.
(0041)

**Bound the UI by frames, not tokens.** Large streams must coalesce rendering
and transport work without dropping durable output. (0042)

**Give each writer its own addressable sink.** Serialising writes onto one
append-only buffer orders the bytes but not the logical blocks; the fix is to
stop sharing the sink, not to add another lock. (0037)

**Prefer `Unknown` to a plausible guess.** Displayed values are used to reason
about failures; a wrong one is worse than an absent one. (0011)

**Scope is explicit.** Invocation, prompt, run, and session are different
lifetimes and must not be conflated. (0002, 0003, 0005)

**Symmetrical-looking features are often asymmetric underneath.** Copy-pasted
implementations drift, and identical code can still behave differently when the
context it runs in is not identical. (0015)

**"OpenAI-compatible" is a spectrum, not a boolean.** Two providers claiming
the same API can implement genuinely different request shapes for the same
feature; branch by provider explicitly rather than papering over it with a
generic retry. (0032)

**The same query can have two correct orders.** A shared data-loading function
can have callers with genuinely different, both-correct requirements (context
reconstruction vs. display); don't assume one caller's order is "the" order.
(0033)

**CSS features that look equivalent aren't, in a WebView.** `position: sticky`
and a scroll-synced `transform` can look identical when static, but only one
of them was actually free of repaint side effects in this renderer; prefer
the compositor-only property when a container has translucent backgrounds.
(0034)

**Automatic scrolling must yield to user intent.** A live output surface may
follow the newest content by default, but user scrolling pauses that behavior
until an explicit "Latest" action resumes it. (0035)

**Duplicate views do not imply duplicate ownership.** Document-sensitive state
belongs to each Notes surface, while workspace services such as AI sessions and
global logs retain one authoritative owner and are referenced by focused
surfaces. (0036)

**Verify docs against code before relying on them.** Planning documents describe
intent at a point in time; they drift in both directions, claiming features that
were never built and denying ones that since were. (0016, 0017)

**Search state belongs to the invocation, not the selected result.** Opening a
file from a search result must not silently change what the result list means.
(0019)

**A hidden fallback surface makes "wrong target" bugs silent.** Successfully
manipulating an invisible element raises no error, so the feature looks broken
rather than misdirected. Compare against the sibling code path that works. (0021)

**Probe the server before blaming its configuration.** Identical symptoms — a
feature that renders nothing — traced to a missing gopls setting in one case and
a malformed client request in another. Measure, don't infer. (0018, 0022)

**A truthy guard before an `await` does not serialise anything.** Memoise the
promise, not the result — and never let `void asyncFn()` swallow the failure.
(0023)

**An `await` can be load-bearing.** Code that is only correct because every
caller happens to suspend first will break when an unrelated call is removed.
Order operations explicitly rather than relying on timing. (0024)

**Wall-clock timestamps are not identifiers.** Any loop creating more than one
item per millisecond will collide — and code that matches on the "unique" value
then corrupts unrelated state. (0025)

**An unimplemented interface assertion fails silently and forever.** `x.(iface)`
returning false is indistinguishable from "feature disabled". Put a
`var _ Iface = (*T)(nil)` guard at the assertion site. (0026)
