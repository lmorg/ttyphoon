# Remote Notes and AI filesystems

Remote Notes and AI filesystem support is experimental. It uses a separate
SSH connection from the application to the host reported by the terminal;
it does not reuse the interactive shell's connection. Test it with
non-sensitive data and keep backups. Remote image workflows are disabled;
see the limitations below before relying on project boundaries.

## Connecting

The active terminal pane must report its host and working directory using
OSC 7. A missing host, `localhost`, or the application's own OS hostname
is treated as local; any other host is treated as remote. OSC 7 is supplied
by the terminal and does not prove a host's identity or specify an SSH
username or port. In particular, a remote shell that reports `localhost`
will be treated as local.

TTYphoon resolves the reported hostname with system OpenSSH (`ssh -G`) and
opens an approved SSH control connection with SFTP. The server must support
SFTP and the command used to discover the remote login home. You do not need
a TTYphoon or SSH configuration entry if OpenSSH can resolve the hostname and
its default user and port are correct. To override them, see
[Remote SSH configuration](Configuration.md#remote-ssh).

TTYphoon asks for connection approval even for a known host, and asks
separately before trusting an unknown host key. Check the displayed destination
and host-key fingerprint. Changed host keys are rejected. Password and key
passphrase prompts are separate from host-key confirmation. The password
dialog has Username and Password labels beside the input fields and lets you
edit the prefilled SSH username; changing it restarts
authentication for the chosen account. A successful chosen username is reused
for that host for the app session, not saved to configuration.

OpenSSH is run using the originating pane's reported environment, which can
be missing, stale, or contain remote-only values. In particular, a forwarded
`SSH_AUTH_SOCK` may not be reachable from the application host. OpenSSH
configuration such as `Match exec` and `ProxyCommand` can run local commands.
`ProxyJump` is not currently supported; a configured `ProxyCommand` is
responsible for verifying its own intermediate hosts.

Remote context capture defaults to a 30-second timeout, including time spent waiting
for approval and authentication. If the context is offline, check the Notes
status and backend logs for the connection error, verify the host and SSH
settings, and try again. A restored remote tab remains offline until an
approved matching pane context is available. Adjust this deadline with
`Remote.Notes.CaptureTimeout`; the other filesystem timeouts and limits are
documented under [Remote filesystem tuning](Configuration.md#remote-filesystem-tuning).

## Paths and file operations

For a remote pane, `$PROJECT` is the remote project root, `$HOME` is the
remote login home, and manually entered absolute paths refer to the remote
filesystem. `$NOTES` and `$GLOBAL` remain local. The project root is found by
searching upward from the reported directory for `.git` or a
`project.ttyphoon` directory, stopping at the remote home or filesystem root;
without a marker, the reported directory is used.

Notes can list, open, edit, save, create, rename and delete remote files and
directories over SFTP. Open documents and detached windows retain their
captured location when the active pane changes. Moving files between locations
is not supported. An SFTP server may refuse to rename over an existing file.
New files and directories use the server's default permissions and umask.

Remote saves write in place. A failed or interrupted save can leave a partial
file; after a disconnect, check the remote file before retrying a change.
Changes made through TTYphoon refresh the project index, while external
changes are detected by polling rather than a filesystem watch. Each pass
selects at most 16 open remote files by default in a stable round-robin order, so larger
sets are checked over successive passes rather than starving later files.
Disconnected locations back off before retrying. The project index is limited
to 5,000 entries. Updates can be delayed or incomplete; do not rely on polling
as a substitute for backups or conflict checking. `Remote.Notes` configures
the polling interval, batch size, operation deadlines, retry backoff and polled
file size limit. Successful remote rename
and deletion operations update the captured workspace's history, including
folder descendants and surviving cursor positions. If history reconciliation
fails, the error states that the remote file has already changed.

Local and remote trees share a concurrent background walker, with a default
global limit of ten directory reads. Completed directory listings appear
progressively; pending folders can be expanded to prioritize their queued
reads. Empty folders are shown, and failed folders show an error without
preventing independent siblings from loading. Configure concurrency and
progress batching under
[`Notes.FileIndex`](Configuration.md#file-tree-indexing).

AI file tools can read, write, list, search, patch, insert, create, rename and
delete through the owning agent pane's remote workspace. Each tool invocation
captures its workspace before filesystem-tool approval and reuses it for
execution, including multi-file operations. Workspace failures are reported,
not redirected to a matching local path. AI file search
traverses the filesystem through SFTP rather than running `rg` on the server;
it defaults to a 5,000-entry limit, a 16 MiB scanned-file limit and a 10 MiB
line limit, and skips symlink entries. Configure these with `AI.Search`.
`AI.Directory.MaxEntries` independently controls directory listing traversal.
Unreadable files and invalid filters produce explicit errors. Cached search
pages are qualified by project root and filesystem location; requesting a page
after switching locations requires a new search. A failed new search clears
the previous results. Notes project search is separate and is unavailable for
remote Notes. AI is unavailable in detached Notes windows.

## Images and previews

Remote Markdown text, headings and code still render, but images appear as
unavailable placeholders, embedded raw HTML is omitted and Mermaid blocks
remain code rather than rendering resource-bearing SVG. Remote HTML and
image previews are unavailable. Clipboard image paste (including creating a
new remote file), image deletion, AI filesystem image attachments, image
generation and reference-image reads are also unavailable for remote
workspaces. Explicit image data URLs do not read a filesystem and remain
supported.

These features are disabled because SFTP cannot provide directory-handle-based,
race-resistant asset confinement. There is no remote asset staging or
temporary-file cleanup based on mutable pane context, and serving an asset
never deletes its source file. Local `$NOTES` and `$GLOBAL` image assets remain
available when the active pane is remote.

## Important limitations

- Remote Git integration, Notes project search, language servers, formatting,
  execution and local file actions are unavailable for remote Notes.
- Regular remote AI filesystem operations reject observable symlink ancestors,
  but checking paths before opening them is not race-resistant. Concurrent
  symlink swaps can defeat these checks. Do not rely on the project root as a
  security boundary on a remote host. Disabling remote image workflows does
  not change this limitation of regular SFTP file access.
- Automated regressions cover local SSH fixtures, authentication, captured
  locations, file operations and reconnection. SSH end-to-end validation
  against a deployed host remains explicitly untested; passing fixture tests
  does not establish real-host behavior.
