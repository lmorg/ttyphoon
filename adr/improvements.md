# Improvements

All improvements should consider if actions are blocking the UI -- particularly when loading in files externally where we are unsure of their file size. If so, we should consider lazy loading and using a CSS spinner to demonstrate that view is being loaded.

## Features

- [ ] Notes, Hex mode: should support editing and saving
- [ ] Spellcheck: user dictionaries:
  - [ ] global (across every document in every project)
  - [ ] workspace (specific to workspace name, ie terminal tab name)
- [ ] File list: support to move files by drag and dropping
- [ ] Notes: support for displaying video files
- [ ] Notes: support for audio playback
- [ ] Our custom menu should support ctrl+v / cmd+v to paste text to the usually hidden search input field
- [ ] Notes, git panel: hide and disable the commit toolbar button when there are no changes to commit and nothing to stage (clean work tree)

## Bugfixes

- [ ] Terminal: npm test causes flickering. Why?
- [ ] AI: Responses, menu options, all use `Service()` but I think `Model()` is more apt
- [ ] Languages: closing tags pairs should support overtyping. eg typing `(` auto completes with `)` but if you type `(` followed by `)` then you end up with `())`. Ideally the last `)` should overwrite the existing `)`
- [ ] Notes: when AI opens a document, that document should be added to document history for that workspace
- [ ] Window UI, titlebar: in macOS with the custom titlebar, sometimes resizing, dragging, double click to maximize and similar actions case the window to become highlighted as if you've dragged the caret to highlight text. This shouldn't happen

## Future ambitions

- [ ] Extensibility: plugin support (no idea how this would be implemented, what features would be available to plugins, etc)
- [ ] Notes, image: support for annotating images. Add text, highlights, ovals and rounded rectangles, with an option to export the annotations flattened onto a PNG while preserving the original image.
- [ ] AI: run agents inside a docker container. $GLOBAL, $PROJECT and $NOTES should all be mounted directories. Tools and MCP should still work but inside the docker container. We should use the dev containers specification

## Outstanding ADR work

These items retain the scope and priority in their ADRs. Proposed, deferred
and conditional ideas are not commitments to implement them.

- [ ] AI continuation: add MCP-specific semantic checkpoint adapters when needed; persisted recovery is a separate proposal ([ADR 0003](0003-max-step-continuation.md), [ADR 0041](0041-rerun-failed-ai-prompts-from-persisted-checkpoints.md)).
- [ ] LSP: consider incremental document sync, multi-file workspace edits or an explicit warning when edits are skipped, a definition picker, and completion ranking or cap improvements ([ADR 0016](0016-notes-lsp-integration-as-built.md), [ADR 0017](0017-notes-lsp-gaps-and-doc-drift.md)). Re-audit the historical findings before implementation.
- [ ] Terminal: make `RefreshInterval: 0` disable timer-based redraws as documented ([ADR 0020](0020-sleep-wake-hang-hardening.md)).
- [ ] AI: consider persisted checkpoints and safe, linked reruns of failed prompts ([ADR 0041](0041-rerun-failed-ai-prompts-from-persisted-checkpoints.md)).
- [ ] AI streams: specialize raw-block rendering; profile and consider SQLite connection reuse. Add instrumentation and synthetic large-stream regression coverage as described in the ADR ([ADR 0042](0042-large-ai-stream-footprint-and-ui-responsiveness.md)).
- [ ] Notes images: remove the legacy `GetImage` binding and its old extension check when it is safe to do so ([ADR 0047](0047-notes-images-are-streamed-by-the-asset-server.md)).
- [ ] Tooltips: migrate remaining native-title hover help to the shared overlay as controls are changed ([ADR 0063](0063-notes-tooltips-use-shared-overlay.md)).
- [ ] Git: consider separating stdout and stderr in the shared command runner ([ADR 0068](0068-separate-git-command-output-streams-proposal.md)).
- [ ] Web search: consider support for image results ([ADR 0073](0073-configurable-web-search-backends.md)).
- [ ] Terminal: consider the deferred Kitty graphics protocol features beyond the static-image subset ([ADR 0090](0090-kitty-graphics-static-images.md)).
- [ ] tmux: consider correlating control-mode replies by command number; bounded AI Bash waits are a lower-priority option ([ADR 0097](0097-cloned-pane-hang-diagnosis.md)).
- [ ] Terminal rendering: consider dirty-only redraws while the window is visible ([ADR 0099](0099-pause-terminal-rendering-when-hidden.md)).
- [ ] Notes: finish and verify separate windows that retain their original workspace context when the main workspace changes; Git and AI remain main-window-only ([ADR 0101](0101-notes-documents-in-separate-windows.md)).
- [ ] AI: validate the separately installed Copilot CLI on remaining platforms and compatible versions, and separately investigate a Claude Code terminal workflow ([ADR 0104](0104-ai-subscription-integrations.md)).
