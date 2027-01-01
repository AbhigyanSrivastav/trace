# Trace

Trace is a ledger that coding agents keep for each other. Git stores what changed. Trace stores which agent changed it, for which prompt, why, and what is still unfinished, including work that was never committed.

It is one program and one skill. There are no hooks, no setup per repo, and no AI calls.

## Install

Needs Git, and Go to build it. From this folder:

```bash
go run . install
```

This puts the program in `~/.trace/trace` and the skill in `~/.claude/skills/trace` (Claude Code) and `~/.agents/skills/trace` (Codex). Then open any git repo with either agent and work as usual.

`go run . uninstall` removes all three. Recorded history stays in each repo.

## Use

You talk to your agent:

- "check my trace and start what's left"
- "who changed auth.ts, and why?"
- "why was commit 3f2c91a made?"

Or run it yourself. Use the full path, because macOS has an unrelated `/usr/bin/trace`.

| Command | Shows |
|---|---|
| `~/.trace/trace status` | Unfinished tasks with the state of each file, then finished ones |
| `~/.trace/trace blame FILE` | Who last changed a file, what, why, and the commit it is in |
| `~/.trace/trace log PATH` | The recorded diffs, and any half-finished change |
| `~/.trace/trace show COMMIT` | The prompts and reasons behind a git commit |

Agents also use `start`, `record`, `done` and `resume`. Run `~/.trace/trace` for their arguments.

## How it works

A task is the parent: your prompt, the agent's plan, what is pending, and a state. Its children are files, each with what changed, why, and its own state: done, in progress, interrupted or not started. Any agent can resume a task that another one started.

The agent names the files it expects to change before its first edit, and records each file when it is done. So if a session dies, for example because credits ran out, the next agent sees where it stopped. Trace works out file states, diffs, times and related files by itself.

Every record is a normal Git commit with its own SHA, in a separate Git repo in the `.trace` folder. That folder ignores itself, and your branches, staging area and files are not touched. It is not inside `.git` because Codex's sandbox does not let commands write there.

Reasons are matched to your commits by file content. They are still found after an amend, a rebase or a squash, as long as the file ends up with the recorded content.

## Limits

- Recording depends on the agent following the skill. If it does not, the change still shows up as "not recorded", without a reason. If exactly one task is open, Trace says the change probably belongs to it.
- If a file was edited again before the commit, or only partly staged, `show` says that no recorded reason matches.
- A task without activity for 30 minutes is called interrupted. Trace cannot tell whether its agent is still running.
- Files ignored by Git are not recorded, and neither are likely secrets: `.env`, `.env.*`, `*.pem` and `*.key`.
- Prompts, reasons and file contents are stored in plain text in `.trace` on this machine. They are not pushed, and clones and other worktrees do not see them. `git clean -fdx` deletes them.
- The first `start` in a repo stores a compressed copy of every file, so it takes longer and uses disk space.
