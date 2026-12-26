# agentwatch

A local web page that shows what your Claude Code agents are doing, and the code they are changing, live.

## Install

Needs Linux, git and Go 1.27 or newer. The [GitHub CLI](https://cli.github.com) `gh` is optional, for checks and pull
requests.

    go install github.com/okuzlu/agentwatch@latest

## Run

    agentwatch

Open the link it prints. The link holds a login token that is new on every start.

## What it shows

- **Orbit:** all your agents in one picture, with the places they work at around them: code, tests, GitHub, servers, the
  web and you. Each card shows the real work: lines being changed, commands and their output, commits and checks. The film
  camera follows the action; click an agent to stay with it. "Replay" plays recent steps with long pauses cut short.
- **Steps:** what one agent did, in plain words. Click a step for its input and output.
- **Code:** what changed in the repository since the session started. New lines are highlighted for a few seconds.

Commits and pushes come from git's own log. Checks and pull requests come from GitHub, through your `gh` login. Where a
command works, such as on a server, is read from its text and can be wrong. How far a running test or command has got
isn't known, so it only shows as running.

The code panel compares files on disk using git, so it also catches changes made through shell commands. It shows
changes in a repository, not proof of who made them. If other listed sessions were in the same repository, the page
says so. Files that were already uncommitted when the session started are included, and so are changes made after a
session closed.

Replay covers up to the last 300 steps of each agent.

## Safety

- Listens on 127.0.0.1 only and needs the login link. Requests from other sites are refused.
- Read-only. It writes nothing and controls no agents.
- Asks GitHub only about repositories your agents are working in, and only while the page is open. `-github=false` turns
  this off; then it makes no outside requests.
- Never runs programs named in a repository's git config (filters, external diffs, fsmonitor).
- Hides files such as `.env` and masks common secret patterns. **Masking can miss secrets**, so don't share the page.

## Options

    -port 23100     port on 127.0.0.1
    -window 24h     show sessions active within this time
    -github=false   don't ask GitHub about checks and pull requests
    -claude-dir     Claude Code folder, default ~/.claude

Linux only for now. Claude Code's session files are undocumented, so an update can break parts of this.

## Third-party

The fonts Inter and Plus Jakarta Sans are under the SIL Open Font License. The GitHub mark in `web/orbit.js` is from
GitHub's [Octicons](https://github.com/primer/octicons) (MIT). See `licenses/`.

## License

[MIT](LICENSE)
