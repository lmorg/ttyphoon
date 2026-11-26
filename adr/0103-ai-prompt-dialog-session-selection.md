# 103. AI prompt dialogs select workspace sessions

## Status

Accepted.

## Context

AI prompt dialogs need to target the same workspace sessions as the AI panel,
without requiring a separate trip to the panel before submitting a request.
The effort decision in ADR 0081 is independent of session selection.

## Decision

- Ask, explain, skill, and URI prompt dialogs offer a `Session` list sourced
  from the workspace's AI panel sessions. Session labels include IDs so
  duplicate names remain distinguishable.
- The current session is first and is the default. A separator follows it,
  then `New session`. When other sessions exist, another separator precedes
  them. Other sessions retain the database order: most recently updated
  first, with descending session ID as a tie-breaker. Selecting a session
  alone does not update its timestamp.
- The shared inputbox uses `-` for menu separators, which are not selectable
  and cannot be restored as a selection from a draft or history. Invalid or
  unavailable values fall back to the first selectable option, the current
  session in this list.
- A submitted existing-session choice activates that session. `New session`
  creates and activates an unnamed session only when the prompt is submitted;
  the existing session-history mechanism names it from the prompt. Cancel and
  Save Draft do not change sessions. Creating or switching sessions from the
  dialog is rejected while an AI request is running in that workspace.

## Consequences

- The selected session supplies conversation history and receives the new
  request and its output.
- Session selection in a saved draft or prompt history is restored only while
  its label remains available; otherwise the current session is used.

## References

- `ai/ui.go` and `window/backend/renderer_webkit/ai.go` - prompt dialogs
- `ai/agent/sessiondb/session_db.go` - session ordering and prompt-derived names
- `frontend/src/inputbox.js` and `frontend/src/popup_menu.js` - list controls
- ADR 0033 - session update ordering
- ADR 0076 - inputbox history restoration
