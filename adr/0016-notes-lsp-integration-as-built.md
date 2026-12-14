# 16. Notes LSP integration as built

Date: 2026-09-06

## Status

Accepted — records verified implementation state, audited 2026-09-06.

## Context

`ai-docs/LSP-steps.md` and `ai-docs/LSP.md` describe the Notes LSP integration,
but both predate later work and describe it as an MVP with constraints that no
longer hold. This record captures what the code actually does, verified against
`utils/lsp/`, `frontend.go`, `frontend/src/notes.js`, and the hotkey registry.

Doc drift and outstanding gaps are recorded separately in ADR 0017.

## Decision

Record the following as the verified baseline for future LSP work.

### Session model

One server process per `SessionKey{WorkspaceRoot, LanguageID}`
(`utils/lsp/manager.go`). Multiple languages can be active in one workspace.
Activation requires a `Notes.LSP.<language>` argv entry; language id is resolved
from Jupyter language metadata. Unconfigured file types silently have no LSP.

### Protocol coverage

Methods implemented across `utils/lsp/` include:

- **Lifecycle** — `initialize`, `initialized`, `shutdown`, `exit`,
  `$/cancelRequest`
- **Sync** — `didOpen`, `didChange`, `didSave`, `didClose`
- **Server notifications** — `publishDiagnostics`, `window/logMessage`,
  `$/progress`, dispatched through one unified listener
- **Language features** — `hover`, `completion`, `definition`, `references`, `formatting`,
  `rangeFormatting`, `codeAction`, `prepareRename`, `rename`, `documentSymbol`,
  `signatureHelp`, `semanticTokens/full`, `inlayHint`, `codeLens`,
  `resolveCodeLens`
- **Workspace** — `workspace/symbol`, `workspace/executeCommand`,
  `didCreateFiles`, `didRenameFiles`, `didDeleteFiles`

References were added after the original audit; see ADR 0019 for the Find
integration and text-search fallback.

### Document sync

Full-document sync only. `didChange` sends `contentChanges: [{text: <whole
document>}]` with no `range` field. Incremental sync remains unimplemented.

### Spellcheck language selection (2026-10-18)

Reserved-word exclusions load independently of code-LSP startup. The backend
prefers an exact configured language key, then resolves aliases from the selected
Jupyter runtime binding. Thus `docker`, `dockerfile`, and the Docker runtime
description share the configured Docker words. File-language resolution also
recognizes `Dockerfile` and `Dockerfile.*`, after custom path-pattern rules.

Each Jupyter block owns its exclusions, refreshed on initialization, cached
runtime restoration, and runtime selection. Late responses cannot overwrite a
newer selection or replacement block. Block exclusions never enter the main
Markdown document's exclusion set; both aspell and typos-LSP use the existing
spellcheck handle's case-insensitive filtering.

### Position encoding

`initialize` advertises `general.positionEncodings` for UTF-16 and UTF-8 plus the
legacy `offsetEncoding` field, parses the server's selection, and defaults to
UTF-16 when unspecified. Conversion is applied on **every** feature path — both
outbound request coordinates and inbound coordinates returned to the frontend
(diagnostics, definitions, symbols, semantic tokens, inlay hints, code lens).
Surrogate pairs are handled explicitly in `position_encoding.go`.

### Reliability

- Crash detection in the read loop triggers `restartWithBackoff`: 500ms initial,
  ×2 multiplier, capped at 30s, with **no maximum retry count**.
- `Notes.LspTimeouts` configures request deadlines per JSON-RPC method in
  positive integer milliseconds, for both language and spellcheck servers.
  Defaults preserve the previous deadlines: 8000ms for initialize, 400ms for
  shutdown, 1200ms for hover, completion, definition and signature help, and
  1500ms for the other requests. Reloaded settings apply to subsequent calls;
  caller cancellation can end one sooner. Unknown or invalid entries are
  rejected. Shutdown then sends an `exit` notification.
- Startup and attach failures surface as `NOTIFY_ERROR` notifications, not
  log-only, deduplicated per workspace+language.
- Completion responses are capped at 200 items and filtered for empty labels.

### Invocation surfaces

LSP actions are **not** mouse-only. Hotkeys registered in
`config/defaults.yaml` and wired through the renderer hotkey registry:

| Binding | Function | Description |
|---|---|---|
| `F4::F4` | `LspOptionsMenu` | LSP: options menu... |
| `F4::f` | `LspFormatDocument` | LSP: format document |
| `F4::j` | `LspJumpToSymbol` | LSP: jump to symbol... |
| `F4::w` | `LspJumpToWorkspaceSymbol` | LSP: jump to workspace symbol... |

These reach the frontend as runtime events (`notesRunLspFormatDocument`, etc.).
Because `commandPaletteItems()` enumerates `hotkeys.List()`, they also appear in
the command palette automatically — there are no hardcoded LSP palette entries.

The editor LSP options menu offers core actions including format document, go to
symbol, go to workspace symbol, signature help, code lens, rename symbol and
references, plus code actions grouped dynamically when the cursor position has
any.

The completion popup is fully keyboard-driven: `ArrowUp`/`ArrowDown` to move,
`Enter`/`Tab` to commit, `Escape` to dismiss, `Ctrl`/`Cmd+Space` to trigger, with
`Backspace`/`Delete` re-requesting.

### Go to definition from Monaco

Monaco's native definition gesture is enabled whenever the current editor has an
LSP definition provider: **Cmd+left-click on macOS** and **Ctrl+left-click on
Windows/Linux**. Monaco's `multiCursorModifier` is explicitly set to `alt`, so
the platform's command modifier remains available for definition navigation.
While that modifier is held over a word, Notes switches the cursor to a hand
and underlines the hovered word. Releasing the modifier or moving away clears
both; the underline indicates a potential target, not a confirmed definition.
The registered provider requests `textDocument/definition`; Monaco navigates
within the current model for same-file results.

For results in another file, `registerEditorOpener` routes the target URI and
position through Notes file resolution and `loadFile`, then restores the caret
and navigation history. It only handles opens from its own editor, allowing
other Monaco editors to use their own opener. Non-local or unindexed targets
remain visible as warnings rather than opening an empty Monaco model.

### Diagnostics rendering

Rendering is deferred while typing: the handler returns early if a change timer
is pending or if less than `LSP_DIAGNOSTIC_RENDER_IDLE_MS` (220ms) has elapsed
since the last input. The current file's diagnostics cache and visible chrome are
cleared on input and reload before repaint.

## Consequences

- The MVP framing in `ai-docs/LSP-steps.md` and `LSP.md` is obsolete for hotkeys,
  keyboard navigation, and invocation surfaces. Treat this ADR as authoritative
  and those documents as historical.
- Adding an LSP action means registering a hotkey function in
  `renderer_webkit/hotkeys.go`, which gets command-palette presence for free.
- Monaco definition clicks use its native platform-aware Cmd/Ctrl gesture;
  cross-file navigation must be routed through Notes rather than Monaco's
  standalone model opener.
- Full sync means every keystroke burst sends the whole document. Acceptable at
  current file sizes; the first thing to revisit if large files feel slow.
- Unlimited restart backoff means a permanently broken server retries forever at
  30s intervals without a terminal "giving up" notification.

## Reference

- `utils/lsp/` — 22 test files covering transport framing, correlation, encoding
  conversion, workspace edits, symbols, and an in-memory fake-server integration
  test
- `frontend.go` — `NotesLsp*` bridge methods, `notesLspServerFor`,
  `notifyLspStartError`
- `frontend/src/notes.js` — request orchestration and overlay rendering
- `window/backend/renderer_webkit/hotkeys.go`, `command_palette.go`
- `config/defaults.yaml` — `Hotkeys.Functions` F4 bindings
