# Trace

[![CI](https://github.com/keeptrace/trace/actions/workflows/ci.yml/badge.svg)](https://github.com/keeptrace/trace/actions/workflows/ci.yml) [![Release](https://img.shields.io/github/v/release/keeptrace/trace)](https://github.com/keeptrace/trace/releases) [![License: MIT](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

**Git tracks what changed. Trace remembers why, so any AI coding agent can pick up where the last one stopped.**

When you move between Claude Code, Codex and your own editing, each one starts without knowing what the others did. Trace is a ledger they share. It works like Git, covers work that is not committed yet, and lets any agent pick up where another one stopped, even if that one ran out of credits halfway through a file.

## Onboard your agent

[![Onboard your agent](https://img.shields.io/badge/Onboard_your_agent-7dd3fc?style=for-the-badge)](https://keeptrace.dev/docs#onboard-your-agent)

The button opens the prompt with a copy button. Or copy it here. Paste it into Claude Code, Codex or another coding agent, and it sets Trace up for you:

```text
Set up Trace for me. Read https://keeptrace.dev/docs.md, install Trace if `git trace status` does not work, then follow that page whenever you change code in a Git repository.
```

To install it yourself, see [Install](#install).

## What you get

```console
$ git trace status
Unfinished tasks

! Task 7f3a01  interrupted · claude-code · 2 days ago

    Request    Users stay logged in after logout

    Plan       Rotate refresh tokens, reject old ones

  Changes

    What       Added refresh token rotation

    Why        Prevent reuse of expired sessions

    Files      src/auth.test.ts    +41
               src/auth.ts         +24     -3

  ! Interrupted, not recorded

    File       src/token.ts

  ○ Not started

    File       src/session.ts

git trace resume 7f3a01  continue this task
git trace show 7f3a01    see its files and reasons
```

Then tell any agent: **"check my trace and start what's left"**.

Trace is one small program plus a skill that teaches agents to use it. There is no service, no account, no setup per repository, and no AI call.

## Install

You need Git. On macOS, Linux, or Windows with Git Bash:

```sh
curl -fsSL https://github.com/keeptrace/trace/releases/latest/download/install.sh | sh
```

With npm, which also works in Windows terminals other than Git Bash:

```sh
npm install -g keeptrace
git trace install
```

With Go:

```sh
go install github.com/keeptrace/trace/cmd/git-trace@latest
git trace install
```

Each way you get the `git trace` command, and the skill in `~/.claude/skills/trace` for Claude Code and `~/.agents/skills/trace` for Codex. Other agents that read `~/.agents/skills` can use it too. To upgrade, run the same commands again. To remove the program and the skill, run `git trace uninstall`. If you used npm, also run `npm uninstall -g keeptrace`.

If you already have the program, you can also get only the skill, as a plugin or for other agents:

```sh
claude plugin marketplace add keeptrace/trace && claude plugin install git-trace@trace
npx skills add keeptrace/trace
```

The installer checks the download against the checksums of the release. [SECURITY.md](SECURITY.md) lists everything it puts on your machine and how to verify where a build came from.

## Use

Work with your agent as usual. It records by itself. You can ask it:

- "check my trace and start what's left"
- "who changed auth.ts, and why?"
- "why was commit 3f2c91a made?"

Or use it yourself:

| Command | What it does |
|---|---|
| `git trace status` | Shows unfinished tasks, and changes that nobody recorded |
| `git trace log [-p] [PATH]` | Lists recorded changes, with diffs if you add `-p` |
| `git trace show [COMMIT]` | Shows the requests and reasons behind a Git commit |
| `git trace diff [PATH]` | Shows changes that are not recorded yet |
| `git trace blame FILE` | Shows who last changed a file, what, why, and in which commit |
| `git trace commit -m WHAT -m WHY` | Records your own changes |

Git has no notion of a task, so Trace adds `start`, `resume` and `done`. Run `git trace help` for all options. In a terminal, output has colours and opens in your Git pager when it is long. Agents and scripts get a plain, shorter form. `NO_COLOR` and Git's `color.ui` turn colours off. Use `git trace help` rather than `git trace --help`, which Git turns into a search for a manual page.

## How it works

A task holds the request, the plan, what is pending, and a state:

| Sign | State | Meaning |
|---|---|---|
| `✓` | done | Nothing is left to do |
| `●` | in progress | An agent is working on it now |
| `!` | interrupted | The agent stopped before it finished |
| `○` | work left, or not started | This still has to be done |
| `?` | not recorded | Something changed, but nobody recorded why |

Under the task, each changed file has what changed and why. The agent opens the task before its first edit and records each piece of work as it finishes, so an interrupted session leaves a usable trail.

Records are ordinary Git commits in a separate repository inside `.trace`. That folder ignores itself, and Trace never touches your branches, staging area, stash or files. It is not inside `.git` because some agent sandboxes do not allow writing there.

Reasons are matched to your commits by file content, so they survive amend, rebase and squash as long as a file ends up with the content that was recorded.

## Limits

- Agents decide when to load a skill. If one does not record a change, it still shows up as not recorded, without a reason.
- If a file was edited again before you committed it, or only part of it was staged, `git trace show` says that no recorded reason matches.
- A task is called interrupted after 30 minutes without activity. Trace cannot see whether its agent is still running.
- With several open tasks, `git trace commit` without paths only records files that the task planned, and lists the rest.
- `git trace blame` works per file, not per line.

## Privacy

Everything stays on your machine, in plain text, in `.trace`: requests, reasons, and the contents of files as they were recorded. Nothing is sent or pushed. Files that Git ignores are left out, and so are untracked `.env`, `.env.*`, `*.pem` and `*.key` files. To delete the history of a repository, delete its `.trace` folder. `git clean -fdx` deletes it too.

## Contribute

Issues and pull requests are welcome. [CONTRIBUTING.md](CONTRIBUTING.md) explains how to build and test Trace, and what fits.

### Release

Raise `version` in `plugin.json`, `.claude-plugin/plugin.json`, `claude-plugin/.claude-plugin/plugin.json` and `npm/package.json`, merge that, and push a matching tag such as `v0.1.0`. GitHub then tests, builds and publishes the release, on GitHub and npm. It stops if the versions differ.

## License

[MIT](LICENSE)
