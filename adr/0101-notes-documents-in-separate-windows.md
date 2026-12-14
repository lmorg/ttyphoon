# 0101 - Notes documents in separate windows

Date: 2026-11-16

## Status

Implementation in progress. The user chose Notes feature parity except for
the main-window-only Git and AI Tools tabs, both
**Open in new window** and **Move to new window**, and session-only detached
windows that are not restored after restart. Transactional Move is exposed for
the safe case described in stage 3. Open is available from the file-list
context menu; it focuses the existing owner or opens an unowned file in a
Notes-only window bound to the source window's context.

## Context

Notes supports multiple documents, tabs and recursive split views in one
window ([ADR 0100](0100-notes-multiple-open-documents.md)). A separate OS
window would allow a document to remain visible while the main window switches
workspaces. Its project and file must continue to refer to the original
workspace rather than the newly selected one.

The sidebar subtitle displays the active pane's most recent OSC 7 host. A
detached Notes window captures the source host at opening or move time, just
as it captures the source workspace; later main-window host changes do not
retarget it. The subtitle is hidden until a host has been reported, and its
recent-files menu remains available.

The previous `experiment/notes-new-window` attempt is described in ADR 0100:
each Wails window had a separate JavaScript realm and a separate `WApp`. This
avoided frontend singleton state but duplicated backend services, including
language servers, and required UI emissions to be scoped across many files.
The attempt predated ADR 0100's document/view separation and reference-counted
LSP and typos documents; those are useful foundations, not a complete
multi-window solution.

Today the main renderer derives Notes context from the active terminal or tmux
pane. A context change causes `refreshFiles` to close background tabs and
restore the selected workspace's layout. `WApp` also holds mutable current
project and UI state. For example, `GetFile` and LSP bindings resolve paths
against the current context, while `SaveFile` can take an explicit project.
Simply ignoring workspace-change events in the new webview would therefore
still leave backend operations at risk of targeting the wrong project.

## Proposed direction

### Window and context

- Add a Notes-only Wails window which reuses the existing Notes document and
  view pipeline rather than a reduced second editor. It must not start another
  terminal or inherit main-window startup and rendering lifecycle actions.
- Additional documents opened in a detached window use that window's captured
  originating context.
- Capture an immutable originating file context when opening or moving a
  document: project root, workspace identity and Notes roots. Preserve it
  across main-workspace changes. Context-sensitive operations must receive or
  resolve the correct context explicitly, including file reads and writes,
  binary files, asset and Markdown resolution, file watching, LSP and typos,
  execution, Git and any file navigation the window exposes.
- Use a stable document identity that distinguishes identical `$PROJECT`
  paths in different projects. Preserve the actual file and project
  association across workspace switches, renames and deletes; do not silently
  fall back to the currently active project.
- Isolate window-local state and requests from global backend state. In
  particular, audit shared Markdown base directories, file-index requests and
  cancellation, Git watches, dialogs and history. The main workspace must
  continue to behave as before.

### Document ownership

Offer both **Move to new window** and **Open in new window**, with one editable
document owner across windows rather than independent editable copies. Move
transfers the existing owner. Open creates a window for a document that is not
already owned; if another window owns it, focus that owner. A Monaco model
cannot be shared directly across webview JavaScript realms, and LSP reference
counts alone do not synchronize their contents or undo histories. Go should
coordinate window ownership and the transfer transaction, not serialize
Monaco's undo/redo history; if a move cannot preserve that renderer-owned
state, block it rather than silently recreating the document.

The move must be transactional: retain the source until the destination is
ready and ownership is transferred, and surface errors without losing state.
If any document state cannot be safely transferred, block the move with a
clear explanation rather than discarding it or silently saving and reopening.
Define how dirty, conflicted or deleted documents, editor state, undo history,
active Jupyter runs, pending saves and multiple split views transfer.

Later, simultaneous editable copies could use a shared document authority or
an explicit synchronization and conflict protocol. Disk autosave or
reference-counted LSP registrations alone are not sufficient.

### Shared services and lifecycle

- Share backend services such as the LSP manager and document stores across
  windows, with ownership and cleanup tracked per window. UI operations and
  window-specific events must be routed to their intended window; broadcasts
  such as diagnostics and file changes must be filtered by document and
  context. Audit application-wide events before adding another frontend.
- A detached window closing must not stop servers, kernels, watchers or other
  resources still used by another window. In particular, the existing
  frontend unload handler calls `NotesLspStopAll`; replace or scope that
  behaviour as part of multi-window support. Clean up registrations on normal
  close and unexpected window loss.
- Closing, hiding, application shutdown and unsaved or conflicting changes need
  explicit handling. Do not lose data if a window fails to open, a save fails,
  or a close is cancelled. Detached Notes windows are session-only: do not
  restore them, their documents, or their positions after app restart. They
  must remain bound to their original context across workspace changes during
  the current session.

## Suggested implementation stages

1. **Foundation implemented:** define window identity, captured file context and
   document ownership. Context-specific file operations, Markdown assets,
   snapshots and watches are available. Backend tests cover distinct project
   contexts and per-window ownership.
2. **Runtime foundation implemented:** add a Notes-only entry point using the
   existing Notes pipeline, without starting the terminal. Detached documents
   do not participate in workspace tab persistence; closing a window releases
   its document ownership and watches. The Open API and file-list action focus
   an existing owner or create a Notes-only window using the source window's
   captured context. The detached entry point initializes the shared popup
   menu so document-tab context menus work without a terminal. Its HTML also
   supplies the Notes status bar normally created by the main-window shell;
   detached startup and move readiness are tested against that actual HTML.
   Both entries load the shared menu stylesheet. Terminal and Notes theme
   updates also use the same popup-theme generator, so detached menus receive
   the opaque background, colors, font and 12px size without terminal startup.
3. **Implemented for all document types, with safe-state restrictions:** Move
   is transactional. The source remains
   frozen and owns the document while a destination loads it and registers its
   file watch; ownership transfers only after destination readiness. Failure,
   destination closure and timeout cancel the move and retain source ownership.
   The UI supports clean documents of any file type, with no unresolved file
   state, pending edit-mode document timers, or multiple split-view membership.
   Editable modes require no buffer change history because undo state cannot be
   transferred; the standard editor's view state is restored. Other view and
   Run state need not be transferred. Run output and active runs are not
   transferred; closing the source document stops its runs. Git, log and AI
   tool-panel state is not transferred. Desktop verification remains pending.
4. **Partially implemented:** LSP and spelling document lifecycle uses the
   captured window context; diagnostics are tagged for each owning window and
   filtered by the renderer; backend registrations are released when a detached
   window closes. The Git Tools tab is main-window-only: detached Notes hides
   its tab and pane, blocks activation, and does not initialize its controller
   or subscribe to its status events. Detached Git Tools parity is not required.
   Notebook execution and formatting now use the detached window's
   captured project; run events carry a window ID, runs are cancelled on window
   close, and detached Notes does not offer actions that send code to the main
   terminal. History and recent files use the captured workspace context;
   project/document caches and note-location resolution use the captured roots.
   Streamed grep searches use the captured project root; batches, errors and
   completion events carry window and request IDs, and superseded or closing
   window searches are cancelled. The renderer ignores events from another
   window or request. AI is intentionally unsupported in detached Notes: AI
   controls and document actions are hidden, detached Notes does not call the
   main renderer's terminal-bound agent, and it does not subscribe to AI events.
   The shared popup controller runs in local-only mode in detached Notes and
   does not subscribe to main-terminal menus or command-palette broadcasts.
   Cmd+P opens a renderer-local Notes palette using that window's commands and
   file list. Function keys are not forwarded to the main terminal's hotkey
   handler. Link and file-list action menus execute clipboard, browser and
   file actions locally rather than invoking main-renderer callbacks; shell
   and configured command actions are not exposed. Loading progress uses the
   detached status area instead of main-terminal sticky notifications.
   Save-image and save-code dialogs attach
   to their originating Notes window; detached save-code dialogs default to that
   window's captured project root. Printing resolves the requesting Notes
   window explicitly, including the native macOS window rather than whichever
   window is active when printing starts. Markdown-modal events are filtered
   by window ID. Git Tools actions, including worktrees, tags and branches, are
   available only in the main window.
   Main-window file navigation, file actions, LSP commands and document-tab
   commands carry a window ID and are ignored by detached Notes; detached
   renderers also ignore unscoped file-change notifications.
   Remaining verification is desktop-focused: dialog parenting, keyboard/menu
   routing, printing and lifecycle/context isolation across simultaneous windows.
   The file-list Open action and restricted document-tab Move action are
   exposed; keep additional entry points gated until their routing and
   supported behavior are verified.
5. **Session-only behavior implemented, desktop verification pending:** do not
   restore detached Notes windows after app restart. Verify startup, close,
   shutdown and workspace-switch behavior on supported desktop platforms.
   Closing or moving away the final document closes a detached Notes window;
   a failed save keeps the document and window open. The main window remains
   open with a "No file open" editor placeholder and no document-mode tabs,
   while retaining the New and history controls.

## Verification

- Open or move a document from project A, switch the main window to project B,
  and continue editing, saving, finding and using LSP in A. Test identical
  relative paths in both projects and verify neither reads nor writes cross
  projects.
- Exercise repeated workspace switches and multiple detached windows, including
  `$NOTES`, `$GLOBAL` and `$PROJECT` files; check that each retains its
  original context and document.
- Test transfer and closure with dirty files, save failures, conflicts, deleted
  and renamed files, multiple split views, active runs, failed window creation
  and cancelled closes. Verify no edits disappear or are overwritten.
- Verify duplicate-open behaviour, window-scoped menus and notifications, and
  correct LSP/typos registrations and cleanup when one window closes while
  another remains open. Test external changes and relevant Notes features in
  both windows.
- Test the supported desktop platforms and main-window close/hide and
  application shutdown behaviour. Confirm detached Notes windows are not
  restored after app restart, and existing single-window tests and behaviour
  remain intact.

## Consequences

- Pinned context makes detached windows independent of workspace changes, but
  requires auditing APIs that currently assume one active project.
- Shared services avoid duplicate language servers, but require careful event
  routing and per-window resource ownership.
- Single editable ownership avoids cross-window buffer conflicts initially,
  at the cost of limiting simultaneous views and requiring a safe transfer.

## References

- [ADR 0100: Notes multiple open documents](0100-notes-multiple-open-documents.md)
- [ADR 0091: Notes web link windows](0091-notes-markdown-middle-click-opens-wails-window.md)
- [ADR 0092: Wails window packages and feature bindings](0092-wails-window-packages-and-feature-bindings.md)
- `frontend/src/notes.js`, `frontend/src/notes_document.js`
- `window/frontend/main/window.go`, `window/frontend/main/service.go`,
  `window/frontend/main/files.go`, `window/frontend/main/lsp.go`
- `window/backend/renderer_webkit/notes.go`
