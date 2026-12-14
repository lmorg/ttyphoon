# 0109 - Progressive local and remote file trees

Date: 2026-12-14

## Status

Implemented for local and remote Notes indexes.

## Decision

Use one directory walker for local and SFTP-backed Notes indexes. A job reads
one directory, not an entire subtree. A fixed worker pool consumes a breadth-
first queue; user-expanded directories take priority over background work.
Do not create a goroutine for every discovered directory.

`Notes.FileIndex.ScanConcurrency` defaults to 10. A process-wide read budget is
shared by all roots, windows and local/remote index instances. Reloads govern
new read admissions; existing filesystem calls are not interrupted. Each scan
also bounds its workers. Preserve exclusions, system-file filtering, no
recursive symlink following and the existing 5,000-entry cap.

Publish completed immediate directory listings, including empty directories,
while the remaining tree scans in the background. Batch progress using
`Notes.FileIndex.ProgressInterval` (default 75ms). Explicit directory records
distinguish pending, loading, loaded and failed folders. New pending folders
start collapsed; user expansion/collapse choices survive progress updates.
Expanding a pending folder prioritizes its queued read, without launching a
second traversal or another connection.

Keep the last complete file index separate from a scan's preview. Snapshots
include the current preview so a newly attached window can catch up. Events
carry location/root, scan generation, revision and directory deltas. Reject
missing or out-of-order batches by fetching the current preview snapshot,
without requesting a rescan. A per-scan sequence distinguishes gaps from
revisions belonging to other roots. Reject
cancelled or superseded progress under the index lock. A successful scan
atomically replaces the complete snapshot; cancellation discards its preview,
and failures remain explicit without replacing the complete cache. Directory
errors must not prevent independent sibling directories from being discovered.

The frontend merges previews over the complete cache, coalesces renders, and
never treats an incomplete listing as an authoritative deletion. Final
snapshots include explicit directory paths so empty folders remain visible.
Whole-project filename filtering still works as the background index fills;
this is not an exclusively lazy tree.

## Constraints

Concurrency primarily hides independent I/O latency; it cannot speed up a
single enormous or stalled directory listing. Cancellation stops new jobs but
cannot necessarily interrupt an in-flight local or SFTP ReadDir. The global
budget continues counting those calls until they return. No remote shell
commands, additional SSH sessions or symlink-confinement claims are introduced.
Native watcher readiness still precedes the initial indexed scan; on Linux,
installing recursive watches has its own traversal cost.

Retain watcher reconciliation and complete-cache version semantics from ADR
0058. Progress uses revisions and scan generations rather than advancing the
complete file-set version. Incremental watcher reconciliation must also keep
explicit directory records consistent.

## Validation

Cover early sibling publication with a blocked branch, global concurrency
across simultaneous scans, expansion priority, exclusions/caps/errors,
cancellation and stale-generation rejection. Exercise the same walker through
local and remote filesystem adapters. Frontend regressions cover empty and
pending folders, expansion preservation, progress deltas and finalization.
Deployed-host SSH end-to-end testing remains outside automated validation.

Verification: all 426 Notes frontend tests pass. The affected configuration,
Notes utility and main-window race suites pass with the two previously
documented configuration baseline failures excluded. Affected-package vet,
frontend binding generation, the frontend production build and the repository
Go build pass. Existing Vite chunk warnings and macOS linker warnings remain.
