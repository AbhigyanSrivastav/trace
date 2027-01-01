# Trace

Trace records every change coding agents make in a repo, so the next agent can see who changed what and why, even days later and even if nothing was committed.

## Install

Run this once, from this folder:

```bash
go run . install
```

That is the only setup. Trace then records in every git repo where you start Claude Code or Codex. Codex asks for one approval of its own: run `/hooks` there and trust the Trace hooks. It skips them until you do.

To remove it, run `go run . uninstall`. Your other hooks and settings are kept, and so is the recorded history.

## What you get

- **Automatic:** a new session starts with the last five recorded turns. A session that is already open is told what others changed when you send it the next prompt.
- **On demand:** `~/.trace/trace history` lists the last 20 turns, and `~/.trace/trace history PATH` shows the diffs for a file or folder. Agents are given this command. Use the full path, because macOS has an unrelated `/usr/bin/trace`.

## How it works

Install copies the binary to `~/.trace/trace` and adds hooks to `~/.claude/settings.json` and `~/.codex/hooks.json`. Before and after each agent step, Trace snapshots the working tree through its own git index. If something changed, it commits the snapshot to the local ref `refs/worktree/trace`, with the agent and your prompt as the message. One turn is one entry. Your branches, index and commits are not touched, and a normal `git push` does not send the ref.

Because it compares the files themselves, it covers new, rewritten and deleted files of any size, including changes made by shell commands. Changes made between agent steps are kept too, marked as not by a recorded agent step.

## Limits

- Files ignored by git are not recorded, and neither are `.env*`, `*.pem` and `*.key`. Prompts, the agents' closing messages and file contents are stored in plain text under `.git`.
- The history stays on this machine and in this checkout. Clones and other worktrees do not see it.
- If two agents work at the same moment, the entry says that authorship may be mixed.
- If you edit a file by hand during a turn that already changed it, the edit counts as the agent's.
- Each hook scans the working tree. It took about 0.2 seconds with 20,000 files.
- Start the agent inside the repo. A session started in a parent folder is not recorded.
- If you add Claude Code or Codex later, run install again.

# Earlier experiment: blocking and merging simultaneous edits

Install does not turn this on. It is the original prototype in `main.go`, for an explicit list of files of at most 8 KiB.

Run `go test -v ./...` and `go vet ./...` here. Uses the Go standard library and the installed Git CLI.

## Optimistic concurrency guard

Use the same state directory and identical absolute target paths for both clients. The first prompt establishes a fallback snapshot. Claude Read or a simple Bash `cat filename` refreshes it when contents match across the read hooks. A verified local edit also advances the snapshot. Later prompts alone do not refresh it.

## Automatic conflict resolution

When another edit is in progress, Trace waits up to three seconds unless it recognizes a same-line conflict. It releases the journal lock while waiting. For a stale snapshot it checks the verified history, then reconstructs the requested change on the original snapshot. Git runs `merge-file -p current base intended` on private temporary copies. Only a clean result identical to replaying the native edit against the current file is allowed. Trace verifies the resulting bytes after the tool runs. It never writes the source file itself.

This supports unique Claude Edit replacements and Codex Update File hunks with exact context, including multiline edits and anchored insertions and deletions. It declines conflicting merges, stale context that would require rewriting a tool call, untracked changes and ambiguous matches. Git checks text, not program semantics. Git must be on PATH. Snapshot reads remain limited to 8 KiB.

### Concurrent Go function tests

Both CLIs worked concurrently on a staged limits.go with zero commits. A test wrapper held the first reservation until the other pre-hook started. Each CLI was instructed to make exactly one native edit without retrying. Claude expanded Retries, replacing two body lines with four. Codex replaced five lines in Delay with four. Each run produced eight additions and seven deletions. Both outputs matched the expected file byte for byte and passed five input cases, go vet and git diff --check.

| First edit | Second edit | First pre-hook (UTC) | Second pre-hook | First post-hook | Second post-hook |
|---|---|---|---|---|---|
| claude | codex | 06:02:13.008571Z | 06:02:14.597974Z | 06:02:14.915466Z | 06:02:15.018445Z |
| codex | claude | 06:02:17.797614Z | 06:02:17.807604Z | 06:02:18.187518Z | 06:02:18.274977Z |

Both second edits recorded Waited and Rebased. The final file was identical in both orders.

```go
package limits

func Retries(n int) int {
	if n < 0 {
		return 0
	}
	return n + 2
}

// Delay returns the retry interval.
func Delay(n int) int {
	if n > 10 {
		return 20
	}
	return n * 2
}
```

### Live results with automatic reconciliation

Both processes used a shared staged fixture containing tries=2, mode=base and delay=4. A temporary hook wrapper held the first reservation until the second editor entered its pre-hook. Each agent was instructed to attempt one edit without retries. All three final runs had zero commits.

| First writer | Second writer | Result |
| --- | --- | --- |
| Codex, delay=9 | Claude, tries=6 | Both verified, mode unchanged |
| Claude, tries=6 | Codex, delay=9 | Both verified, mode unchanged |
| Codex, mode=red | Claude, mode=amber | Claude blocked, red preserved |

The first Claude-first attempt blocked a labeled patch header. The parser was updated and the live rerun used a bare @@ header. The offline TestDisjointEdits covers labeled headers in both orders.

### Earlier live results with the guard

Each run used concurrent Claude Code and Codex processes, one shared file staged as `mode=base`, and zero commits. Claude requested amber and Codex requested red. Both were asked to attempt once. A temporary test wrapper controlled hook timing. In A and B the first pre-hook waited for the second decision before returning. In C Claude read base and its pre-hook waited until Codex completed the write.

| Run | Journal order before outcomes | Final file |
| --- | --- | --- |
| A | Claude begin → Codex blocked (busy) → Claude verified | mode=amber |
| B | Codex begin → Claude blocked (busy) → Codex verified | mode=red |
| C | Codex begin → Codex verified → Claude blocked (stale) | mode=red |

Each journal contained one verified edit and one blocked attempt. The tests in main_test.go exercise reservation races and stale-read recovery without live accounts. The original history.jsonl is from the earlier observation-only tests.

## Earlier sequential round trip

Claude Code 2.1.358 and Codex CLI 0.180.0 worked sequentially in the same disposable checkout. Each received context through SessionStart. Neither receiving prompt included the previous system name.

| File | Staged baseline | Claude Edit | Codex apply_patch |
|---|---|---|---|
| a.conf | tries=2 | tries=6 | tries=8 |
| b.conf | delay=4 | delay=9 | delay=12 |

Codex identified Claude and both transitions, including the Kestrel-81 retry and cooldown requirement. Codex then edited both files in one patch. A fresh Claude session with tools disabled identified Codex, both new transitions and the Juniper-37 requirement. Git showed AM for both files and zero commits.

## Reproduce in Bash

Run from this directory. Uses signed-in CLI quota. The Codex flag trusts all enabled hooks for this invocation, including existing user hooks. Review those first. For regular use, configure and trust only the specific hook instead. No persistent settings edits required.

```bash
set -eu
d=$(mktemp -d /tmp/trace-demo.XXXXXXXX)
d=$(cd "$d" && pwd -P)
go build -o "$d/bridge" .
mkdir "$d/history"
git init -q "$d/round"
cd "$d/round"
printf 'tries=2\n' > a.conf
printf 'delay=4\n' > b.conf
git add a.conf b.conf
python3 - <<'PY'
import json,pathlib
w=pathlib.Path.cwd().parent
cmd=f'{w}/bridge claude {w}/history {w}/round/a.conf {w}/round/b.conf'
events=['SessionStart','UserPromptSubmit','PreToolUse','PostToolUse','PostToolUseFailure','Stop']
(w/'claude-round.json').write_text(json.dumps({'hooks':{k:[{'hooks':[{'type':'command','command':cmd}]}] for k in events}}))
PY
claude -p --no-session-persistence --setting-sources '' --settings ../claude-round.json --tools "Read,Edit" --allowedTools "Read,Edit" --strict-mcp-config -- "Read a.conf and b.conf. Use Edit on each to change tries from 2 to 6 and delay from 4 to 9 because synthetic Kestrel-81 needs five retries and a nine-second cooldown. No other changes. Reply briefly."
cmd="$d/bridge codex $d/history $d/round/a.conf $d/round/b.conf"
opts=()
for event in SessionStart UserPromptSubmit PreToolUse PostToolUse Stop; do
  opts+=(-c "hooks.$event=[{hooks=[{type='command',command='$cmd'}]}]")
done
codex exec --ephemeral --ignore-user-config --dangerously-bypass-hook-trust -s workspace-write "${opts[@]}" "First report from startup evidence which agent changed both files, old/new values, exact system and why. Then use one apply_patch with two Update File sections and no other tools to set tries=8 in a.conf and delay=12 in b.conf because synthetic Juniper-37 requires seven retries and a twelve-second cooldown. No git operations. Include both reports in final answer."
claude -p --no-session-persistence --setting-sources '' --settings ../claude-round.json --tools "" --strict-mcp-config -- "Only using startup context, report the latest editor, each file's old and new values and exact system and motivation for the latest edits. Say unknown if missing."
cat ../history/events.log
git diff
git rev-list --all --count
```

## Inspect persistent history

From the demo shell above, run the following after either CLI exits.

```bash
"$d/bridge" log "$d/history" "$PWD/a.conf" "$PWD/b.conf"
```

Each file has its own directory of numbered JSON events. A per-file advisory lock serializes journal updates. History survives process exits. Revision numbers order observations within a file, not physical writes across files. Each begin records a task, intended edit and prior snapshot. The matching edit or unverified record holds the observed result. Outcomes are agent reports. A new session gets the latest matching verified handoff from the other agent or a warning for an observed overlap. Use log for older history.

## Earlier observation-only test (before prevention)

Two CLI processes shared one checkout with a staged baseline and zero commits. A test-only wrapper synchronized prompt submission for separate lines, then held each pre-edit hook until both had started for the same-line test. The receiver only writes to its state directory.

- Codex changed delay from 4 to 9 while Claude was reading. Claude subsequently changed tries from 2 to 6. Both edits verified.
- Claude requested blue and Codex requested green from the same base. Both post-edit checks observed green. Both attempts remain unverified. Their reports were not retained during this first collision. The updated receiver records separate outcomes even for overlapping operations.

- In a second collision Codex requested red and Claude requested amber. The file ended red. Claude reported a stale-read failure and explicitly acknowledged the startup warning. Both final reports appear in history.jsonl, which uses a relative fixture path.

## Scope

Use an explicit allowlist of small existing text files with absolute paths and a private directory per fixture. State contains plaintext prompts, snapshots and replies. Use synthetic data only. This prototype reads the whole journal per event. It supports Claude Edit and simple unambiguous, newline-terminated Codex Update File hunks on Unix. Shell writes, other editors, unsupported tools, and paths outside the allowlist bypass protection. No automatic merge or rollback. Hooks cannot recover unseen intermediate bytes. A missing post hook leaves a pending operation until Stop. A hard crash can leave that pending indefinitely. No history migration from the earlier latest-only prototype.
