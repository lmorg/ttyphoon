# Notes tab and split-view shortcuts

These shortcuts work when Notes has focus. Cmd is the Command key and Option
is the Alt key. Document-tab and split-view shortcuts do not run while a Notes
dialog or fullscreen image is open.

| Shortcut | Action |
|---|---|
| `Cmd+Shift+]` | Next document tab |
| `Cmd+Shift+[` | Previous document tab |
| `Cmd+W` | Close the active document tab |
| `Cmd+Shift+T` | Reopen the most recently closed document tab |
| `Cmd+\` | Split the focused view to the right |
| `Cmd+Option+Arrow` | Focus the neighbouring view in that direction |
| `Ctrl+Tab` / `Ctrl+Shift+Tab` | Next / previous Notes mode tab (View, Edit, etc.) |

If there is no neighbouring view in the requested direction, the focus shortcut
is left to the editor. Closing a dirty tab saves it first; if saving fails, the
tab stays open.

For a Git-tracked project file in the main window, **History** appears after
**Meta**. It lists commits reachable from the current HEAD, following renames,
with separate date and time columns, a short hash, message and committer. Hover
over the committer for their email. Click a hash to compare against that commit,
or right-click it for the same actions as the Git commit log. Detached Notes
windows do not offer this mode. Click a column heading to sort, or right-click
the table and choose **SQL filter...** to filter rows with a SQL WHERE expression.
The `Email` field is available in filters even though it is not shown as a
column. Click the filter beneath the table to edit or clear it.

Closing the last document in a detached Notes window closes that window.
The main window stays open: when it has no document, its editor area displays
**No file open** and hides the View/Edit/Run and other mode tabs. The New
and history controls remain available.

The sidebar shows the active terminal pane's OSC 7 host beneath the workspace
name, when reported. Detached Notes windows retain the host captured when they
were opened. Click the host or the status bar to open recent files. For
experimental remote file access and its limitations, see
[Remote Notes and AI filesystems](Remote-Notes.md).

The document tab context menu also offers **Close tab**, **Split right**, and
**Split down**. Middle-click closes a tab. The command palette offers the tab
navigation, close, reopen and split commands, including Split down.

In a detached Notes window, `Cmd+P` opens a Notes-only command palette for
document tabs, split views, saving, printing and opening files from that
window's captured workspace. It does not expose terminal, workspace-switching,
Git or AI commands. Application function-key hotkeys are not forwarded to the
main terminal from detached Notes; editor-local shortcuts remain available.

Detached Notes link menus offer clipboard and default-application actions.
File links also offer editing, renaming and deletion in the originating
window. Terminal and configured shell-command link actions are not offered.
Printing and loading-progress messages stay in the originating Notes window.

Dragged document tabs have four rounded corners, a border on every edge and
75% opacity; tabs in the tab bar keep their usual style.

Drag a document tab onto a pane's left, right, top or bottom edge to move it
into a new split on that side of the existing tab group. The outer quarter of
the pane activates an accent-coloured preview of the new half-pane; at corners,
the nearest proportional edge wins. Dropping there creates the split and
removes the tab from its original tab bar. An emptied source pane closes.
Dragging a pane's only tab onto its own edge does nothing. Dropping on a tab
bar still reorders or moves the tab without splitting, including at the top
and left edges.

For editor Vim keys, see [Vim-Editor-Keys.md](Vim-Editor-Keys.md). Configurable
application hotkey defaults are listed in [defaults.yaml](../config/defaults.yaml);
this page is not a complete reference for every application shortcut.
