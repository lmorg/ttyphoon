# GitHub Copilot setup

TTYphoon can use GitHub Copilot through the Copilot SDK and a separately
installed Copilot CLI. You need a GitHub account with Copilot access; if
access is provided by an organisation, its policies must permit Copilot CLI
and the selected model. A VS Code sign-in does not necessarily sign in the
CLI.

## 1. Install the CLI

Install the [GitHub Copilot CLI](https://docs.github.com/en/copilot/how-tos/copilot-cli/set-up-copilot-cli/install-copilot-cli)
separately. TTYphoon's SDK v2.0.3 integration has been tested with CLI
v1.0.116 on macOS ARM. For example, with Node.js 22 or later:

```sh
npm install -g @github/copilot@1.0.116
copilot --version
```

GitHub also provides Homebrew and other installation methods. Those may install
a newer version; compatibility with other CLI versions and platforms has not
yet been verified.

TTYphoon looks for `copilot` on its process `PATH`. If it is installed elsewhere,
set `COPILOT_CLI_PATH` to the executable path in TTYphoon's environment or in
the Copilot service's `Env` settings. A graphical application may inherit a
different `PATH` from your terminal.

## 2. Sign in

The tested subscription sign-in uses the separately installed
[GitHub CLI](https://cli.github.com/) (`gh`). In a terminal, run:

```sh
gh auth status
```

If you are not signed in to the intended GitHub account, run:

```sh
gh auth login
```

Follow the prompts to choose the GitHub host and browser-based authentication.
Complete GitHub's authorization and any organisation SSO prompts, then return
to the terminal and check `gh auth status` again. You do not need to create an
API key or enter a token into TTYphoon. GitHub CLI handles its own credential
storage; its documentation describes its secure-store and fallback behaviour.

When TTYphoon sends a Copilot request, it starts the Copilot CLI as a child
process. The CLI can use the existing GitHub CLI login as a fallback. If the
Copilot session is not signed in and `gh` is available on the service's
`PATH`, TTYphoon opens and focuses a new terminal pane running `gh auth login`.
Complete the prompts there; TTYphoon waits for the command to finish and
retries the request once on success. If the pane closes before reporting
completion, TTYphoon checks authentication again and retries if sign-in
succeeded. A failed or cancelled login is reported instead.

The login pane uses the service's `PATH`, `HOME`, `XDG_CONFIG_HOME`,
`GH_CONFIG_DIR` and `GH_HOST` settings so that the Copilot process can find the
same login. The login command does not inherit GitHub token environment
variables from the pane. If `gh` or an interactive pane is unavailable,
sign in separately or configure supported credentials. Noninteractive
requests do not open a login pane. The request timeout still applies while
waiting; if it expires, the login pane may remain open.

The Copilot CLI also supports its own interactive `/login` flow. However,
TTYphoon currently gives its child process a temporary `COPILOT_HOME`, so
reuse of a separate Copilot CLI login has not been verified. Use the GitHub
CLI route above for the tested setup. Direct Microsoft Entra sign-in has not
been verified in TTYphoon either.

Copilot CLI can also read supported token environment variables. They can take
precedence over the GitHub CLI login, so an unrelated `GH_TOKEN`,
`GITHUB_TOKEN`, or `COPILOT_GITHUB_TOKEN` may select different credentials or
cause an authentication failure. See GitHub's
[authentication documentation](https://docs.github.com/en/copilot/how-tos/copilot-cli/set-up-copilot-cli/authenticate-copilot-cli)
for precedence, storage, and sign-out details. Do not paste credentials into
prompts or configuration examples.

## 3. Select Copilot in TTYphoon

Build and start a TTYphoon version containing the Copilot integration. Open
the command palette, choose **AI: Change AI Model**, and select
**GitHub Copilot: auto**. You can also choose the model in an AI prompt dialog.
Send a simple prompt to check the connection.

The model picker uses configured models, not dynamically discovered models.
Only `auto` is supplied by default; account access and model availability are
controlled by GitHub and any applicable organisation policies.

To select Copilot by default, add the following to a user YAML configuration
file and restart TTYphoon:

```yaml
AI:
  DefaultService: copilot
```

See the [configuration reference](Configuration.md#files-and-locations) for
where user YAML files are read. To set an explicit CLI path or configure
additional model identifiers, define the service:

```yaml
AI:
  Services:
    copilot:
      Label: GitHub Copilot
      Provider: copilot
      Models: [auto]
      DefaultModel: auto
      Env:
        COPILOT_CLI_PATH: /path/to/copilot
```

## Troubleshooting

- **Executable not found:** check `copilot --version` in a terminal and ensure
  that the CLI is on TTYphoon's `PATH`, or set `COPILOT_CLI_PATH`.
- **Authentication fails:** check `gh auth status`, the account's Copilot
  access, organisation policy, and whether token environment variables are
  overriding the intended login. TTYphoon may not inherit the same environment
  as your terminal.
- **Model unavailable:** try `auto` and check account and organisation
  entitlements. A model configured in the picker is not guaranteed to be
  available.

TTYphoon keeps its own workspace conversation history and imports recent
prompts and answers without replaying tool calls. Its tool permissions still
apply; the child process is not a security sandbox. See the
[AI configuration reference](Configuration.md#github-copilot) for
continuation limits and other settings.
