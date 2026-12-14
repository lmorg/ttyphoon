# 9. Terminal environment variables come from shell reports

Date: 2026-09-06

## Status

Accepted

## Context

`Term.GetEnvVars()` backs the `envVars` and `interactive` tools, the latter using
it to resolve `$SHELL` for commands sent to the active terminal.

It originally returned `term._blockMeta.EnvVars` — the *current* block's snapshot.
That is unreliable, because `endOutputBlock` immediately allocates a fresh
`BlockMeta` for the next command. Once a command finished, `_blockMeta` pointed at
an empty placeholder and the tools saw nothing.

A Go process cannot inspect the live environment of an already-running child
shell; `os.Environ()` returns ttyphoon's own environment, not the shell's mutated
one. Nor can the environment be inferred from command *output*, which is
arbitrary text.

The shell integration must therefore report it explicitly. The environment
arrives on the `\033_begin;output-block;…` APC sequence and is stored on the
block by `beginOutputBlock`. Bash and Zsh report the working directory at the
prompt using OSC 7.

The bundled Bash and Zsh integrations now send the command line and a base64
encoded NUL-delimited snapshot of exported environment variables. Other shell
integrations must report their environment in the same output-block metadata to
support environment-preserving cloned panes; otherwise `EnvVars` remains empty.

## Decision

`GetEnvVars()` scans **rows** for the most recent block that actually carries
an environment snapshot, newest first:

1. the normal screen buffer, in reverse
2. then the scrollback buffer, in reverse

Rows retain their `*BlockMeta` pointer after the block ends, so the completed
block's data remains reachable even once `_blockMeta` has been replaced.

The method takes `term._mutex` and returns a **copy**, so callers cannot mutate
stored terminal metadata or race with terminal updates. It falls back to the
initial pane environment when no block has reported an environment.

TTYphoon caches each tmux pane's last reported working directory and only
`SSH_AGENT_PID` and `SSH_AUTH_SOCK`, as separate working-directory and
environment cache entries. Entries are keyed by tmux socket, server start
time, pane ID and pane process ID, and expire 365 days after the last change.
Missing variables are distinct from empty variables. Updates come from OSC 7
and output-block reports; unchanged reports avoid writes.
`Tmux.RestorePaneContext`, disabled by default, restores those values into
ttyphoon's initial tracked pane context only for existing panes identified at
attachment. Explicit pane creation seeds take precedence. It never mutates the
running shell. Shell reports received afterwards supersede restored values.
The option is opt-in because another client may change the shell while
ttyphoon is disconnected.

## Consequences

- The tools see the most recent environment the shell actually reported.
- **Bash and Zsh report the environment before a command runs.** Changes made
  by `export` or `unset` are therefore not cached until a subsequent command
  produces another report. Exiting ttyphoon before that report leaves the
  previous cached environment in place.
- Correctness depends on shell integration; absent reports leave the initial
  environment or an explicitly enabled cached value in place.
- The reverse scan is O(rows) worst case when no environment has been reported.

## Reference

- `virtualterm/term.go` — `GetEnvVars`, `cloneEnvVars`
- `virtualterm/apc_functions.go` — `beginOutputBlock`, `endOutputBlock`
- `types/term_row.go` — `BlockMeta.EnvVars`
- `tmux/pane_context.go` — persistent pane context and identity
- `integrations/shell.bash`, `integrations/shell.zsh` — prompt reports
