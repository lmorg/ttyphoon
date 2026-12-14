# 0108 - Remote Notes and AI filesystem access

Date: 2026-12-12

## Status

Experimental remote Notes and AI filesystem routing is implemented using
system OpenSSH, an approved control master and SFTP. Live pane capture resolves
the remote home and project; Notes text and binary operations use captured
locations. Saved remote tabs retain a destination identity but no session ID or
pane environment, and wait for a matching approved pane. A separate remote
index and bounded polling reconcile known writes and external changes. Polling
rotates deterministically over configurable batches (16 watched documents by default) and
backs off disconnected locations before filesystem work. Remote rename/delete
reconciles the captured workspace's complete history, including folder
descendants and surviving cursor positions; post-mutation history errors
explicitly report that the file has already changed.

OSC 7 queues Notes refresh until the terminal read loop releases its mutex:
remote capture reads the pane environment through `GetEnvVars`, which acquires
that mutex. Capture startup, failures and ready state are logged without
logging the pane environment or credentials. Remote contexts do not probe the
reported working directory locally.

AI file tools use the owning pane and share `utils/filesystem.Filesystem` for
local and remote operations. Their search traverses SFTP in process rather than
executing remote `rg` or `grep`. Remote Git, Notes search, language services,
formatting and execution are unavailable. Detached Notes AI is unavailable.
`ProxyJump` is rejected; configured `ProxyCommand` programs are responsible for
their own intermediate connections and host-key checks.

Remote images are disabled rather than presenting SFTP path checks as
race-resistant confinement. Remote Markdown keeps text/headings/code, replaces
images with unavailable placeholders, omits raw HTML and leaves Mermaid
blocks as code rather than rendering potentially resource-bearing SVG. Remote HTML/image
previews, image paste/delete, filesystem AI attachments, generation and
reference-image reads fail explicitly. Local `$NOTES`/`$GLOBAL` assets remain
available in remote pane contexts. Remote staging and mutable-context cleanup
are removed; asset serving never removes its source. Explicit data URLs do not
read a filesystem and remain supported.

Filesystem tool invocations capture a workspace before approval and reuse it
for execution. Multi-file operations and image generation also capture once
when called directly. Provider errors do not fall back locally. AI search
reports unreadable files and invalid filters, limits scanned files to 16 MiB by default,
qualifies cached pages by root/location/local-or-remote, and clears previous
results before a new search. Regular remote AI path checks reject observable
symlink ancestors but do not prevent concurrent symlink swaps; they are not a
race-resistant project confinement boundary.

Operational limits are in `config.Config`: `Remote.Notes` controls capture,
polling, cleanup and reconnects; `Remote.Manager` controls readiness checks,
shutdown and diagnostics; `Remote.PromptTransport` controls askpass transport;
`Remote.HomeDiscovery` controls home output; and `AI.Directory`/`AI.Search`
control local and remote traversal and search sizes. Duration values use
`time.Duration` YAML strings; KB/MB sizes use binary units. Positive,
overflow-safe values are required. Defaults preserve the original limits.
These AI search settings did not previously exist; `Notes.MaxFileSizeMB` is
an independent editor limit.

Runtime readers use an atomic snapshot published only after a successful
configuration load. Failed loads restore the previous raw filesystem settings
and do not replace the snapshot. Operations capture their limits; polling
adopts an interval change after the next tick. The parent sends captured prompt
settings through the private askpass environment so the helper does not infer
them from its pane environment. Prompt transport deadlines do not cap the
authenticated human dialog wait.

SSH diagnostic buffers use a named `bytes.Buffer`, rather than embedding it,
so `io.Copy` cannot bypass the configured write cap through `Buffer.ReadFrom`.

Automated regressions cover the frontend and backend routing, including local
SSH fixtures, authentication and reconnection. Deployed-host SSH end-to-end
validation remains explicitly untested by agreement; it is not a completed
verification claim. Adversarial race-resistant confinement is not established.

SFTP channels use the approved control master and fail rather than opening a
new SSH connection if its socket disappears. Their creation context controls
the handshake; closing the channel ends its subprocess. Newly created files
and directories use server defaults and umask rather than an explicit creation
mode, as accepted for remote Notes. Standard SFTP rename may refuse to replace
an existing destination. The Notes file helper writes in place: interruption
can leave a partial file and errors explicitly report this possibility.
External-change conflict handling and symlink containment remain incomplete.

Remote home discovery runs a fixed `printf` command over the same approved
OpenSSH master and rejects missing or invalid results; it never substitutes
the application host's home. A cancelled project discovery closes its SFTP
channel to interrupt stalled filesystem requests.

## Context

Originally Notes and AI filesystem tools used the application's local filesystem.
OSC 7 reports the active terminal's working directory and host, but a directory
reported by a remote shell must not be interpreted as a local directory.

Notes combines project files with local workspace and global notes. The project
root was discovered by checking for `.git` or `project.ttyphoon` on the local
filesystem. Open documents, detached windows, recent files, search caches and
file indexes also need to distinguish identical paths on different hosts.

An OSC 7 host is terminal-supplied data, not proof of machine identity, and
does not provide an SSH username, port, alias or jump host. The remote shell's
`SSH_AUTH_SOCK` may point to a forwarded socket on the remote machine, not a
socket the local application can access.

## Decisions

### Locations and filesystem operations

- Treat the pane as local when its OSC 7 hostname is unset, `localhost`, or
  the application host's OS hostname. Otherwise use SSH, with the OSC 7
  hostname as the destination and the key for any per-host overrides.
- When the active pane is remote, `$PROJECT` refers to its remote project;
  `$GLOBAL` and `$NOTES` remain on the application host. Project discovery
  must check markers on the appropriate filesystem.
- On a remote pane, `$HOME` refers to the remote home directory and manually
  entered absolute paths refer to the remote filesystem. `$GLOBAL` and `$NOTES`
  continue to identify their local roots.
- Introduce a shared location-aware filesystem abstraction for the operations
  Notes and AI tools need. Local operations retain their existing behavior;
  remote operations use `github.com/pkg/sftp` where possible because it
  integrates well with the existing Go code. Ttyphoon starts system OpenSSH and
  connects its SFTP subsystem pipes to `sftp.NewClientPipe`.
- Support Notes file operations, including listing, reading, saving, creating,
  renaming and deleting files and directories, binary data, and Markdown
  assets. Adapt file history, dialogs, file indexes and change notifications to
  the location rather than passing remote paths to local APIs. Cross-location
  moves are unsupported for now and must report an error. Support for moving
  between locations is a future improvement.
- Apply the same location handling to AI tools that access project files,
  including reads, writes, edits, directory listing, search and applicable
  image tools. Preserve existing permission decisions and project confinement.
  Approval and error messages must identify the remote destination and path.
- AI operations continue to use their agent's owning pane, not the focused
  pane. Resolve its current location for each operation and capture that
  location for the duration of the operation.
- An open document and a detached window retain their originating location
  across pane or workspace changes. Document ownership, recent-file entries,
  search pages, indexes and other caches must include the connection identity
  and path, so equal paths on different machines do not collide.
- Do not fall back to a local path when a remote connection or operation fails.
  Apply the local-host rule above before choosing a filesystem.

### Authentication and sessions

- Resolve the OSC 7 hostname's effective OpenSSH configuration with `ssh -G`.
  Add a top-level `Remote.SSH` map to `config.Config`, keyed by that hostname.
  Each entry can override `User`, `Port` and `Address`; `Address` supplies the
  address to connect to, such as an IP address. Explicit overrides take
  precedence over OpenSSH configuration; unspecified values retain OpenSSH's
  values. Apply the same effective choices to the actual connection.
- Run `ssh -G` locally with the originating pane's reported environment:
  the active pane for Notes, or the owning pane for an AI operation. Capture
  the environment with the operation's context. Shell reports are snapshots
  and may be stale or missing; they can also contain remote paths and
  untrusted values. In particular, account for local command execution by
  `Match exec` and avoid assuming reported sockets or executables are local.
  The user accepts OpenSSH's `Match exec` behavior with this environment.
  Do not log the environment, and report inaccessible agent sockets clearly.
- `ssh -G` evaluates configuration but does not establish a connection or
  prove that the destination is a configured alias. It may execute `Match exec`
  commands.
- Use system OpenSSH for the SSH transport. Ttyphoon manages its subprocesses,
  authentication prompts and lifecycle. Use connection multiplexing to reuse
  the authenticated connection for SFTP and remote commands; the prompting and
  multiplexing integration must be validated on supported platforms.
- Reuse an authenticated SSH connection for subsequent operations, including
  when authentication required a password. Share it safely between concurrent
  operations and close it when no longer needed or when the application exits.
  Handle connection loss, cancellation and reconnection explicitly; do not
  blindly retry a mutation whose outcome is unknown.
- Support available local SSH agents and key authentication, and prompt for
  passwords when needed. Do not assume the pane's reported agent socket is
  locally reachable. Passwords and passphrases must not be logged, placed in
  command arguments, or stored in chat or terminal history.
- The password dialog includes an editable username prefilled from effective
  SSH configuration. Changing it aborts the old authentication without sending
  its password, reevaluates SSH configuration for the new user and reconnects.
  The submitted password is used once for the new account; later password
  challenges prompt again. A changed address or port requires new connection
  approval. Successful username overrides are app-session-only, and connection
  reuse remains qualified by the effective destination and environment.
  Passphrase and host-key confirmation prompts do not edit usernames.
- Verify server host keys using a known-hosts policy. Unknown keys require
  informed confirmation; reject changed keys rather than silently trusting
  them. Treat OSC 7 as untrusted input and ask for user approval before
  connecting, including to a host with a known key. Connection approval is
  separate from unknown host-key confirmation.

### Search

- Search currently traverses the captured filesystem through the shared API,
  using SFTP for remote workspaces, rather than invoking remote `rg`/`grep`.
  This supersedes the initial capability-dependent remote-command proposal;
  no local traversal substitutes for remote failures.
- Preserve filtering, exclusions, cancellation, batching and contextual
  results. Match processing and context reads use the same captured
  filesystem. Handle unusual filenames and distinguish no matches from
  traversal, open, read, close and filter errors.

### Indexes, watching and related services

- SFTP does not provide a standard filesystem watch. Reconcile remote indexes
  and open-document state by bounded polling, and update them immediately for
  known Ttyphoon writes. Surface stale or failed scans rather than implying
  external changes are always instantaneous. Preserve conflict handling for
  externally modified files.
- Initial implementation covers remote filesystem operations and search.
  Remote Git, language servers, formatters and code execution require separate
  integration and must be clearly unavailable for remote projects until
  supported; they must not accidentally run locally against a matching path.

## Details to resolve before implementation

- Ensure OpenSSH applies overrides consistently during configuration
  evaluation and connection setup, including conditional configuration,
  identity files and jump hosts, agent and password/passphrase prompts,
  host-key policy and connection reuse.
- Account for the fact that terminal output can misreport a local hostname,
  including `localhost`, or omit one, under the selected local-host rule.
- Define remote save guarantees, including server rename capabilities,
  permissions, disconnects during writes and external modification conflicts.
- Design remote symlink resolution and containment checks for AI tools and
  asset serving, including nonexistent paths and the limitations of checking
  paths separately from opening them. Do not weaken existing local safeguards.
- Determine polling limits and scheduling, interaction with offline sessions,
  prompt coordination and connection lifetime. Test the search implementation
  against captured SFTP/local filesystems and filenames with delimiters or
  newlines.

## Verification

Exercise local and remote roots together, identical paths on different hosts,
pane changes during operations, detached windows, connection failure and
reconnection, authentication and host-key rejection, external modifications,
AI permission and symlink boundaries, remote assets, and search portability.
Verify that unsupported remote services fail explicitly and that existing
local behavior remains unchanged.

The final regression pass also fixes cross-test Notes autosave timer leakage
and Bash 3 signed-byte encoding of non-ASCII OSC 7 paths. The complete frontend
suite passes, as do the remote filesystem, SSH-fixture and terminal race suites
and application builds.

Repository-wide Go validation still has pre-existing failures unrelated to
this change: the MCP registration scopes fixture omits the scopes it expects;
two configuration fixtures expect outdated timeout defaults or an invalid
lowercase LSP field; and the tmux workspace-notification fixture assumes
non-nil workspace configuration. Repository-wide vet also reports existing
lock-copy, unkeyed-literal, unreachable-code and cancellation warnings. These
are recorded rather than silently repaired or presented as passing checks.

Operational-setting regressions verify YAML overrides, restored defaults,
invalid/overflowing values and failed-reload preservation, plus custom
traversal, file/line, polling, diagnostic, home-output and askpass limits.
The affected configuration, AI file, remote and main-window race suites pass
with the two pre-existing configuration failures above explicitly excluded.
Affected-package vet and the repository Go build also pass.
