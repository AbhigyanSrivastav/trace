package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/keeptrace/trace"
)

type fixture struct {
	*testing.T
	dir string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	f := fixture{t, t.TempDir()}
	t.Chdir(f.dir)
	f.as("", "")
	f.git("init", "-q")
	f.git("config", "user.name", "Dana")
	f.git("config", "user.email", "dana@example.com")
	f.write("old.txt", "one\n")
	f.commit("base", ".")
	return f
}

// as sets who runs the next commands. No agent means a person.
func (f fixture) as(agent, session string) {
	f.Helper()
	f.Setenv("AI_AGENT", "")
	for _, a := range agents {
		for _, name := range append(a.marks, a.session) {
			if name != "" {
				f.Setenv(name, "")
			}
		}
	}
	before := person
	person = func() bool { return true }
	f.Cleanup(func() { person = before })
	switch agent {
	case "claude-code":
		f.Setenv("CLAUDE_CODE_SESSION_ID", session)
	case "codex":
		f.Setenv("CODEX_THREAD_ID", session)
	}
}
func (f fixture) git(args ...string) string {
	f.Helper()
	out, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		f.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}
func (f fixture) commit(message string, paths ...string) {
	f.Helper()
	f.git(append([]string{"add", "-A", "--"}, paths...)...)
	f.git("commit", "-qm", message)
}
func (f fixture) head() string { return strings.TrimSpace(f.git("rev-parse", "--short", "HEAD")) }
func (f fixture) write(name, text string) {
	f.Helper()
	path := filepath.Join(f.dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		f.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		f.Fatal(err)
	}
}
func (f fixture) remove(name string) {
	f.Helper()
	if err := os.Remove(filepath.Join(f.dir, name)); err != nil {
		f.Fatal(err)
	}
}
func (f fixture) trace(args ...string) string {
	f.Helper()
	var out bytes.Buffer
	defer func() {
		f.Helper()
		if err := recover(); err != nil {
			f.Fatalf("git trace %q: %v\n%s", args, err, out.String())
		}
	}()
	run(args, view{Writer: &out})
	return out.String()
}
func (f fixture) start(args ...string) (id, out string) {
	f.Helper()
	out = f.trace(append([]string{"start", "-m"}, args...)...)
	return regexp.MustCompile(`^task (\w+)`).FindStringSubmatch(out)[1], out
}
func (f fixture) has(got string, want ...string) {
	f.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			f.Fatalf("missing %q in:\n%s", w, got)
		}
	}
}
func (f fixture) lacks(got string, unwanted ...string) {
	f.Helper()
	for _, w := range unwanted {
		if strings.Contains(got, w) {
			f.Fatalf("unexpected %q in:\n%s", w, got)
		}
	}
}
func (f fixture) fails(want string, args ...string) {
	f.Helper()
	defer func() {
		f.Helper()
		err, ok := recover().(failure)
		if !ok {
			f.Fatalf("git trace %q should fail with a clear message, got %v", args, err)
		}
		f.has(string(err), want)
	}()
	run(args, view{Writer: &bytes.Buffer{}})
}

func TestFinishedWork(t *testing.T) {
	f := newFixture(t)
	f.as("claude-code", "a82f31c0-1111")
	id, _ := f.start("secure the login", "-m", "rotate tokens")
	f.write("src/auth.ts", "a\nb\n")
	f.write("src/with space é.txt", strings.Repeat("large\n", 10000))
	f.write(".env", "SECRET=1")
	f.remove("old.txt")
	t.Chdir(filepath.Join(f.dir, "src")) // Paths are relative to the caller, as in git.
	f.has(f.trace("diff"), "-one", "new file: src/auth.ts", "new file: src/with space é.txt")
	out := f.trace("commit", "auth.ts", "-m", "Rotate tokens", "-m", "Stop reuse")
	f.has(out, "[task "+id+"] Rotate tokens", "src/auth.ts (+2 -0)", "changed but not recorded: old.txt, src/with space é.txt")
	f.lacks(out, ".env", ".trace")
	// Without paths, everything that changed is recorded.
	out = f.trace("commit", "--done", "-m", "Cleanup", "-m", "Unused", "--pending", "integration tests")
	f.has(out, "old.txt (+0 -1), src/with space é.txt (+10000 -0)")
	f.lacks(out, "not recorded", "without a reason")

	f.has(f.trace("blame", "auth.ts"), "file: src/auth.ts", "agent: claude-code", "what: Rotate tokens\nwhy: Stop reuse", "session: a82f31c0", "status: uncommitted", "lines: +2 -0", "related: old.txt, src/with space é.txt", "secure the login", "pending: integration tests")
	f.has(f.trace("blame", "../old.txt"), "lines: +0 -1", "why: Unused")
	out = f.trace("log", "-p", "auth.ts")
	f.has(out, "Rotate tokens. Why: Stop reuse", "+b", "[task "+id+"]")
	f.lacks(out, "Cleanup")
	if got := f.trace("log", "-n", "1"); strings.Contains(got, "Rotate") || !strings.Contains(got, "Cleanup") {
		t.Fatal(got)
	}
	record := strings.Fields(f.trace("log", "auth.ts"))[0]
	f.has(f.trace("show", record), "Rotate tokens", "+b")
	f.has(f.trace("show", id), "secure the login", "plan: rotate tokens", "[recorded] claude-code: Rotate tokens. Why: Stop reuse\n    src/auth.ts (+2 -0)")
	t.Chdir(f.dir)
	f.has(f.trace("status"), "[work left]", "secure the login", "pending: integration tests")

	f.as("codex", "codex-1")
	next, out := f.start("next", "src/auth.ts", "new.go")
	f.has(out, "unfinished: "+id+", claude-code", "git trace resume "+id, "src/auth.ts: claude-code, just now. Rotate tokens")
	f.lacks(out, "new.go")
	f.has(f.trace("resume", id), "claude-code stopped here just now. What is left")
	f.trace("done")
	out = f.trace("status")
	f.has(out, "task "+id+" [done] codex")
	f.lacks(out, next, "plan:") // The unused task is dropped, and finished work is short.

	if got := f.git("status", "--short"); strings.Contains(got, ".trace") || strings.Contains(got, "A ") {
		t.Fatalf("user's repo was touched:\n%s", got)
	}
}

// People use the same commands, and do not have to start a task first.
func TestPerson(t *testing.T) {
	f := newFixture(t)
	for _, args := range [][]string{{"status"}, {"log"}, {"show"}, {"diff"}, {"blame", "old.txt"}, {"resume"}, {"done"}} {
		f.has(f.trace(args...), "No Trace records")
	}
	if _, err := os.Stat(".trace"); err == nil {
		t.Fatal("reading created a history")
	}
	f.write("old.txt", "one\ntwo\n")
	f.write("new.txt", "x\n")
	f.has(f.trace("commit", "-m", "Second line"), "Second line", "new.txt (+1 -0), old.txt (+1 -0)")
	f.has(f.trace("blame", "old.txt"), "agent: Dana", "what: Second line", "[done]")
	f.fails("nothing to record", "commit", "-m", "again")
	f.write("-odd", "x\n")
	f.has(f.trace("commit", "-m", "Odd name", "--", "-odd"), "-odd (+1 -0)")
	f.trace("start", "--agent", "cursor", "-m", "other agent")
	f.write("new.txt", "y\n")
	f.has(f.trace("commit", "--agent", "cursor", "--done", "-m", "Y"), "new.txt")
	f.has(f.trace("log", "-n", "1"), "cursor")
}

// An agent must never be recorded under the person's name.
func TestAgentIsNotThePerson(t *testing.T) {
	f := newFixture(t)
	person = func() bool { return false }
	f.write("old.txt", "nobody\n")
	f.fails("Add --agent NAME", "commit", "-m", "Change")
	f.trace("commit", "--agent", "brand-new", "-m", "Change")
	f.write("old.txt", "before a refused start\n")
	entries := len(open().history())
	f.fails("Add --agent NAME", "start", "-m", "Refused")
	if len(open().history()) != entries {
		t.Fatal("a refused start changed the history")
	}
	f.trace("commit", "--agent", "brand-new", "-m", "Change")
	f.has(f.trace("blame", "old.txt:1"), "by: brand-new · ")
	f.as("claude-code", "1")
	f.trace("start", "--agent", "Claude Code", "-m", "Same agent, written differently")
	f.write("old.txt", "named\n")
	f.trace("commit", "--agent", "claude", "--done", "-m", "Named")
	f.has(f.trace("blame", "old.txt:1"), "by: claude-code · ", "request: Same agent")
	f.as("", "")
	f.Setenv("AI_AGENT", "My Agent")
	f.start("named by a variable")
	f.has(f.trace("done", "--agent", "My Agent"), "done")
	// Until v0.1.6, a name was stored as it was written.
	id := newID()
	open().commit(Entry{Kind: "start", Task: id, Agent: "gemini", Prompt: "older"})
	f.has(f.trace("done", "--agent", "gemini"), id)
	for _, c := range [][2]string{
		{"ANTIGRAVITY_CONVERSATION_ID", "antigravity"}, {"ANTIGRAVITY_AGENT", "antigravity"}, {"OPENCODE", "opencode"}, {"CURSOR_AGENT", "cursor"},
		{"GEMINI_CLI", "gemini-cli"}, {"COPILOT_CLI", "copilot"}, {"CODEX_SANDBOX", "codex"}, {"CLAUDECODE", "claude-code"}, {"AI_AGENT", "1"},
	} {
		f.as("", "")
		person = func() bool { return false }
		f.Setenv(c[0], "1")
		f.write("old.txt", c[0]+"\n")
		f.trace("commit", "-m", "Change", "-m", "Asked")
		f.has(f.trace("blame", "old.txt:1"), "by: "+c[1]+" · ")
	}
}

// What an interrupted command had staged must not end up in the next record.
func TestInterruptedRecord(t *testing.T) {
	f := newFixture(t)
	f.as("codex", "1")
	f.write("a.txt", "1\n")
	f.write("b.txt", "1\n")
	f.trace("commit", "-m", "First", "a.txt")
	f.write("a.txt", "2\n")
	open().own("add", "a.txt")
	out := f.trace("commit", "-m", "Mine", "b.txt")
	f.has(out, "b.txt (+1 -0)", "not recorded: a.txt")
	f.lacks(out, "a.txt (")
	f.has(f.trace("status"), "a.txt")
	if err := os.Symlink("b.txt", "link.txt"); err == nil {
		f.trace("commit", "-m", "Link", "link.txt")
		f.fails("no recorded lines", "blame", "link.txt:1")
	}
}

// Someone tries it in a repo they have just created.
func TestNoCommitYet(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	f := fixture{t, dir}
	f.as("", "")
	f.git("init", "-q")
	f.git("config", "user.name", "Dana")
	f.git("config", "user.email", "dana@example.com")
	f.trace("start", "-m", "Nothing changed yet")
	f.has(f.trace("show"), "No git commits and no recorded changes yet")
	f.trace("done")
	f.write("a.txt", "a\n")
	f.write("b.txt", "b\n")
	f.has(f.trace("commit", "-m", "First file", "a.txt"), "a.txt (+1 -0)", "changed but not recorded: b.txt")
	f.has(f.trace("status"), "First file", "author unknown: b.txt")
	f.has(f.trace("show"), "latest recorded task", "First file", "a.txt (+1 -0)")
	f.has(f.trace("show", "HEAD"), "First file")
	f.has(f.trace("log"), "First file")
	f.has(f.trace("blame", "a.txt"), "status: uncommitted")
	f.has(f.trace("diff"), "new file: b.txt")
	f.commit("one", "a.txt")
	f.lacks(f.trace("show"), "No git commits")
}

func TestErrorsAndHelp(t *testing.T) {
	f := newFixture(t)
	f.has(f.trace(), "git trace commit")
	f.has(f.trace("commit", "-h"), "git trace commit")
	f.has(f.trace("--version"), "git-trace ")
	f.fails("not a trace command", "push")
	f.fails("unknown option --graph", "log", "--graph")
	f.fails("missing value after -m", "commit", "-m")
	f.fails("commit needs a message", "commit")
	f.fails("start needs the request", "start")
	f.trace("start", "-m", "x")
	f.fails("nothing to record", "commit", "-m", "x")
	f.fails("no task nope", "commit", "--task", "nope", "-m", "x")
	f.fails("not a git commit, a record or a task", "show", "nope")
	f.fails("outside this repository", "blame", filepath.Join(f.dir, "..", "x"))
	f.fails("no file typo.txt. Nothing was recorded", "commit", "-m", "x", "typo.txt")
	f.lacks(f.trace("log"), "typo")
	t.Chdir(t.TempDir())
	f.fails("not inside a git repository", "status")
}

func TestMistypedCommand(t *testing.T) {
	for name, want := range map[string]string{
		"logs": "log", "stauts": "status", "comit": "commit", "diffs": "diff", "instal": "install",
		"push": "", "ls": "", "x": "", "history": "",
	} {
		if got := closest(name); got != want {
			t.Errorf("closest(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestReasonsBehindCommits(t *testing.T) {
	f := newFixture(t)
	f.as("claude-code", "1")
	a, _ := f.start("first prompt", "-m", "the plan")
	f.write("a.txt", "1\n")
	f.trace("commit", "-m", "Draft", "-m", "Get going")
	f.write("a.txt", "1\n2\n")
	f.write("b.txt", "b\n")
	f.trace("commit", "a.txt", "-m", "Second line", "-m", "Was missing")
	f.trace("commit", "--done", "-m", "Helper", "-m", "Used by a")
	f.commit("one", "a.txt")
	out := f.trace("show")
	// The draft was never committed by itself, but it is part of this commit.
	f.has(out, "commit "+f.head()+" one", "task "+a+" [done] claude-code", "request: first prompt", "plan: the plan", "Draft. Why: Get going", "Second line. Why: Was missing")
	f.lacks(out, "b.txt", "no recorded reason")
	f.has(f.trace("blame", "a.txt"), "status: committed in "+f.head())
	f.has(f.trace("blame", "b.txt"), "status: uncommitted")

	f.as("codex", "2")
	b, _ := f.start("second prompt")
	f.write("a.txt", "3\n")
	f.trace("commit", "--done", "-m", "Replaced", "-m", "Simpler")
	f.remove("old.txt")
	f.write("hand.txt", "by hand\n")
	f.commit("two", ".")
	out = f.trace("show", "HEAD")
	f.has(out, "task "+b, "Replaced", "task "+a, "Helper", "no recorded reason matches: hand.txt, old.txt")
	f.lacks(out, "Draft")

	// New SHAs, same content: squash both commits into one.
	f.git("reset", "-q", "--soft", "HEAD~2")
	f.git("commit", "-qm", "squashed")
	f.has(f.trace("show"), "Draft", "Second line", "Replaced", "Helper")
	for _, record := range strings.Split(f.trace("blame", "a.txt"), "\n\n") {
		f.has(record, "status: committed in "+f.head())
	}
}

// The agent's credits run out after it recorded one file and changed another.
func TestInterruptedWorkIsResumed(t *testing.T) {
	f := newFixture(t)
	f.as("claude-code", "first")
	id, _ := f.start("split the parser", "lexer.go", "parser.go", "parser_test.go", "--pending", "lexer, parser, tests")
	f.write("lexer.go", "lexer\n")
	f.trace("commit", "-m", "New lexer", "-m", "First half of the split", "--pending", "parser, tests")
	f.write("parser.go", "half\n")
	f.has(f.trace("status"), "task "+id+" [in progress] claude-code", "pending: parser, tests", "[recorded] claude-code: New lexer. Why: First half of the split\n    lexer.go (+1 -0)",
		"[in progress, not recorded] parser.go", "[not started] parser_test.go")

	f.as("codex", "second")
	out := f.trace("resume")
	f.has(out, "claude-code was active on this", "pending: parser, tests", "New lexer. Why: First half", "[in progress, not recorded] parser.go (+1 -0)")
	f.write("parser.go", "half\nrest\n")
	f.has(f.trace("diff", "parser.go"), "+rest")
	// The first session turns out to be alive.
	f.as("claude-code", "first")
	f.fails("codex has continued task "+id, "commit", "-m", "Mine")
	f.as("codex", "second")
	f.trace("commit", "--done", "-m", "Second half", "-m", "Claude was cut off")
	// Codex is credited with its own line only.
	newest, older, _ := strings.Cut(f.trace("blame", "parser.go"), "\n\n")
	f.has(newest, "agent: codex", "session: second", "lines: +1 -0")
	f.has(older, "not recorded, probably from task "+id)
	f.lacks(older, "why:")
	f.has(f.trace("blame", "lexer.go"), "agent: claude-code", "session: first")
	f.has(f.trace("show", id), "First half", "[recorded] codex: Second half. Why: Claude was cut off\n    parser.go (+1 -0)")
	f.lacks(f.trace("show", id), "not started")
}

// A half-written file that the next agent does not mention must not get another file's reason.
func TestLeftoversStayWithoutAReason(t *testing.T) {
	f := newFixture(t)
	f.as("claude-code", "first")
	id, _ := f.start("two files")
	f.write("half.txt", "half\n")
	f.as("codex", "second")
	f.trace("resume")
	f.write("other.txt", "x\n")
	f.has(f.trace("commit", "--done", "-m", "Other", "-m", "Asked"), "without a reason: half.txt", "--task "+id)
	f.lacks(f.trace("blame", "half.txt"), "what:")
	f.trace("commit", "--task", id, "--done", "-m", "Checked", "-m", "Was complete", "half.txt")
	f.has(f.trace("blame", "half.txt"), "what: Checked", "nothing new since the entry before it")
}

// Once a later task has recorded a leftover file, a finished task must not call it interrupted any more.
func TestLeftoversRecordedByALaterTask(t *testing.T) {
	f := newFixture(t)
	f.as("claude-code", "first")
	a, _ := f.start("first task")
	f.write("half.txt", "half\n")
	f.write("never.txt", "x\n")
	f.as("codex", "second")
	b, _ := f.start("second task")
	f.write("half.txt", "half\nrest\n")
	f.trace("commit", "--done", "-m", "Finished it", "-m", "Was cut off", "half.txt")
	// The first task is still open, so whoever resumes it must check the file.
	f.has(f.trace("show", a), "not recorded] half.txt")
	out := f.trace("done", "--task", a)
	f.has(out, "without a reason: never.txt")
	f.lacks(out, "half.txt")
	f.has(f.trace("show", a), "[recorded later by task "+b+"] half.txt", "[reason not recorded] never.txt")
	// The history itself stays as it was.
	f.has(f.trace("blame", "half.txt"), "Finished it", "not recorded, probably from task "+a)
}

// Changes by an unknown author leave the overview once a task has recorded all their files.
func TestUnknownChangesRecordedLater(t *testing.T) {
	f := newFixture(t)
	f.write("x.txt", "x\n")
	f.write("y.txt", "y\n")
	f.as("claude-code", "1")
	f.start("first")
	f.trace("commit", "-m", "Checked x", "-m", "Asked", "x.txt")
	f.has(f.trace("status", "--all"), "author unknown")
	f.trace("commit", "--done", "-m", "Checked y", "-m", "Asked", "y.txt")
	f.lacks(f.trace("status", "--all"), "author unknown")
}

func TestUnknownAuthors(t *testing.T) {
	f := newFixture(t)
	f.write("old.txt", "before\n")
	f.as("claude-code", "1")
	a, out := f.start("first", "old.txt")
	// Changes from before the first use are not credited to the first agent.
	f.has(out, "old.txt: not recorded, author unknown")
	f.as("codex", "2")
	b, _ := f.start("second")
	f.write("who.txt", "x\n")
	f.has(f.trace("status"), "author unknown: who.txt")
	f.as("gemini", "")
	f.trace("start", "--agent", "gemini", "-m", "third")
	f.has(f.trace("blame", "who.txt"), "author unknown, while these tasks were open: ", a, b)
}

// Parallel subagents share one session ID.
func TestParallelTasksInOneSession(t *testing.T) {
	f := newFixture(t)
	f.as("claude-code", "one")
	a, _ := f.start("first", "a.txt")
	b, out := f.start("second", "b.txt")
	f.has(out, "unfinished: "+a)
	f.write("a.txt", "a\n")
	f.write("b.txt", "b\n")
	f.write("c.txt", "c\n")
	out = f.trace("status")
	f.has(out, a+" [in progress]", b+" [in progress]", "[in progress, not recorded] a.txt", "[in progress, not recorded] b.txt", "author unknown: c.txt")
	f.fails("several open tasks, add --task with one of: "+a, "commit", "-m", "A")
	// Without paths, only planned files are safe to credit while another task is open.
	out = f.trace("commit", "--task", a, "--done", "-m", "A", "-m", "Asked")
	f.has(out, " a.txt (+1 -0)\n", "left out, because another task is open: b.txt, c.txt")
	c, _ := f.start("third, which turns out to be the second")
	f.trace("resume", b)
	out = f.trace("status")
	f.has(out, a+" [done]", b+" [in progress]")
	f.lacks(out, c)
	f.write("d.txt", "d\n")
	f.trace("commit", "--task", c, "-m", "D", "-m", "Still at work after all", "d.txt")
	f.has(f.trace("status"), c+" [in progress]")
	f.write("e.txt", "e\n")
	f.fails("another task is open, so these may not be yours: e.txt", "commit", "--task", c, "-m", "E")
}

func TestStates(t *testing.T) {
	work := Task{ID: "a", open: true, active: time.Now(), planned: []string{"x", "y"},
		entries: []Entry{{Kind: "unrecorded", Files: []File{{Path: "x"}}}}}
	if got := work.children(false); work.state() != "in progress" || got[0].state != "in progress, not recorded" || got[1].state != "not started" {
		t.Fatalf("%s %+v", work.state(), got)
	}
	work.active = time.Now().Add(-2 * idle)
	if got := work.children(false); work.state() != "interrupted" || got[0].state != "interrupted, not recorded" {
		t.Fatalf("%s %+v", work.state(), got)
	}
}

// File IDs must match the user's repo, whatever its object format and line endings, and even before its first commit.
func TestRepoVariants(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		dir := t.TempDir()
		t.Chdir(dir)
		f := fixture{t, dir}
		f.as("claude-code", "1")
		f.git("init", "-q", "--object-format="+format)
		f.git("config", "core.autocrlf", "true")
		f.write("a.txt", "a\r\n") // No commit yet.
		f.trace("start", "-m", "x")
		f.write("b.txt", "b\r\n")
		f.trace("commit", "--done", "-m", "B")
		f.git("add", "-A")
		f.git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "c")
		f.has(f.trace("show"), "B", "b.txt", "[not recorded, author unknown] a.txt")
		f.lacks(f.trace("status"), "changed but not recorded")
	}
}

// In a terminal, everything fits the width, each reason is printed once, and recorded text cannot control the terminal.
func TestTerminal(t *testing.T) {
	f := newFixture(t)
	f.as("claude-code", "1")
	long := strings.Repeat("a long request with many words ", 20) + "\x1b[2J"
	id, _ := f.start(long, "-m", long, "--pending", long, "later.txt")
	for i := range 12 {
		f.write(fmt.Sprintf("some/deeply/nested/folder/with/a/long/name/file%d.txt", i), "x\n")
	}
	f.trace("commit", "-m", "One reason", "-m", long)
	f.write("half.txt", "x\n")
	for _, width := range []int{40, 100} {
		for _, args := range [][]string{{"status"}, {"log"}, {"show", id}, {"blame", "some/deeply/nested/folder/with/a/long/name/file1.txt"}, {"resume", id}} {
			var text bytes.Buffer
			run(args, view{Writer: &text, pretty: true, width: width})
			out := text.String()
			f.lacks(out, "\x1b")
			if args[0] != "blame" {
				f.has(out, "One reason")
			}
			if strings.Count(out, "One reason") > 1 {
				t.Fatalf("repeated reason:\n%s", out)
			}
			for _, line := range strings.Split(out, "\n") {
				if n := len([]rune(line)); n > width && strings.Contains(strings.TrimSpace(line), " ") && args[0] == "status" {
					t.Fatalf("%v: %d characters in %d columns: %q", args, n, width, line)
				}
			}
		}
	}
	f.has(f.trace("log"), "and 2 more")
	var text bytes.Buffer
	run([]string{"status"}, view{Writer: &text, pretty: true, color: true, width: 80})
	f.has(text.String(), "\x1b[2m    What\x1b[0m       One reason", "Not started", "In progress, not recorded", "and 4 more")
	text.Reset()
	run([]string{"log"}, view{Writer: &text, pretty: true, width: 100})
	f.has(text.String(), "● Task "+id+"  in progress", "\n│\n├ Change  ", "\n│\n│   What       One reason\n│\n│   Why        a long request", "\n│\n│   Files      some/")
	text.Reset()
	run([]string{"status"}, view{Writer: &text, pretty: true, width: 80})
	f.has(text.String(), "\n\n    Request    a long", "\n\n    Plan       a long", "\n\n    Pending    a long")
	text.Reset()
	run([]string{"show", id}, view{Writer: &text, pretty: true, width: 80})
	f.has(text.String(), "\n\n  Changes\n\n    What       One reason")
	if strings.Count(text.String(), "Changes\n") != 1 {
		t.Fatalf("one heading per task:\n%s", text.String())
	}
	f.lacks(f.trace("show", id), "Changes")
	text.Reset()
	run([]string{"status"}, view{Writer: &text, pretty: true, width: 80})
	// The commands it suggests can be pasted.
	f.has(text.String(), "git trace resume "+id, "git trace show "+id)
	text.Reset()
	run([]string{"start", "-m", "Another"}, view{Writer: &text, pretty: true, width: 80})
	f.has(text.String(), "\n\n    Request    Another", "instead:\n  git trace resume "+id)
}

// Only a task with nothing left may say done or carry a tick. Clearing the note is enough to change that.
func TestDoneMeansNothingLeft(t *testing.T) {
	f := newFixture(t)
	f.as("claude-code", "1")
	pretty := func(args ...string) string {
		var text bytes.Buffer
		run(args, view{Writer: &text, pretty: true, width: 80})
		return text.String()
	}
	id, _ := f.start("first")
	f.write("a.txt", "x\n")
	f.has(pretty("commit", "-m", "A", "-m", "Asked"), "● Task "+id+"  in progress · change recorded")
	f.write("a.txt", "y\n")
	f.has(pretty("commit", "--done", "-m", "B", "-m", "Asked", "--pending", "tests"), "○ Task "+id+"  work left · change recorded", "Pending    tests")
	for _, args := range [][]string{{"status"}, {"show", id}, {"blame", "a.txt:1"}, {"done", "--task", id, "--pending", "tests"}} {
		out := pretty(args...)
		f.has(out, "work left", "tests")
		f.lacks(out, "done", "Done", "✓", "inished task ")
		f.lacks(f.trace(args...), "done", "finished")
	}
	f.as("codex", "2")
	f.has(pretty("done", "--task", id), "✓ Task "+id+"  done")
	f.has(pretty("status"), "Done\n", "✓ Task "+id)
	f.lacks(pretty("show", id), "work left", "Pending")
	f.lacks(pretty("status"), "Unfinished", "git trace resume")
}

// People see each request once, with every change below it, also when two changes touch the same file.
func TestChangesGroupedByTask(t *testing.T) {
	f := newFixture(t)
	f.as("claude-code", "1")
	first, _ := f.start("first request")
	f.write("a.txt", "1\n")
	f.trace("commit", "-m", "One", "-m", "Because")
	f.write("a.txt", "2\n")
	f.trace("commit", "--done", "-m", "Two", "-m", "Because")
	second, _ := f.start("second request")
	f.write("b.txt", "1\n")
	f.trace("commit", "--done", "-m", "Three", "-m", "Because", "--pending", "tests")
	pretty := func(args ...string) string {
		var text bytes.Buffer
		run(args, view{Writer: &text, pretty: true, width: 80})
		return text.String()
	}
	inOrder := func(text string, parts ...string) {
		t.Helper()
		at := 0
		for _, part := range parts {
			i := strings.Index(text[at:], part)
			if i < 0 {
				t.Fatalf("missing %q after the parts before it:\n%s", part, text)
			}
			at += i + len(part)
		}
	}
	inOrder(pretty("log"), "○ Task "+second, "Change  ", "Three", "│ Moments earlier", "✓ Task "+first, "├ Change 2 of 2", "Two", "├ Change 1 of 2", "One")
	for _, line := range strings.Split(strings.TrimSpace(pretty("log", "-p")), "\n") {
		if !strings.ContainsAny(line[:min(len(line), 3)], "│├○✓") {
			t.Fatalf("the line of time is broken at %q", line)
		}
	}
	for d, want := range map[time.Duration]string{time.Second: "Moments", time.Minute: "1 minute", 47 * time.Hour: "47 hours", 72 * time.Hour: "3 days"} {
		if got := gap(d); got != want {
			t.Fatalf("%s: %s", d, got)
		}
	}
	if n := strings.Count(pretty("log"), "first request"); n != 1 {
		t.Fatalf("request shown %d times", n)
	}
	inOrder(pretty("log", "-n", "2"), second, first, "Change 2 of 2", "Two")
	f.lacks(pretty("log", "-n", "2"), "Change 1 of 2")
	f.lacks(pretty("log", "b.txt"), first)
	inOrder(pretty("log", "-p", "a.txt"), "Two", "+2", "One", "+1")
	inOrder(pretty("show", first), "Change 1 of 2", "One", "Change 2 of 2", "Two")
	inOrder(f.trace("show", first), "One", "Two")
	inOrder(pretty("status"), "○ 1 with work left   ✓ 1 done", "Unfinished tasks", second, "Pending    tests", "Request    second request", "Done", "✓ Task "+first, "git trace resume "+second)
}

// A change that nobody explained has no task, so there is no ID to suggest.
func TestLineBlame(t *testing.T) {
	f := newFixture(t)
	f.write("old.txt", "one\ntwo\nthree\nfour\nfive\n")
	f.commit("base", "old.txt")
	f.as("codex", "1")
	// Without an open task, each record opens its own.
	f.write("old.txt", "ONE\ntwo\nthree\nfour\nfive\n")
	f.trace("commit", "-m", "First line", "-m", "Reason one", "old.txt")
	f.write("old.txt", "ONE\ntwo\n\tTHREE\nfour\nfive\n")
	f.trace("commit", "-m", "Third line", "-m", "Reason three", "old.txt")
	f.commit("both", "old.txt")
	f.has(f.trace("show", "HEAD"), "First line. Why: Reason one", "Third line. Why: Reason three")
	// A record keeps its own diff, and its start entry has none.
	f.has(f.trace("log", "-p"), "+ONE", "+\tTHREE")

	f.has(f.trace("blame", "old.txt:1"), "line 1: ONE", "by: codex", "what: First line", "why: Reason one", "request: First line")
	f.has(f.trace("blame", "old.txt:2"), "from before Trace")
	f.has(f.trace("blame", "old.txt:3"), "what: Third line", "why: Reason three")
	f.fails("old.txt has 5 lines", "blame", "old.txt:6")
	// Line numbers are those of the file itself, also when git shows a converted text.
	f.write(".gitattributes", "old.txt diff=short\n")
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config"), []byte("[diff \"short\"]\n\ttextconv = head -n 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	f.git("config", "--file", filepath.Join(f.dir, ".trace", "git", "config"), "include.path", filepath.ToSlash(filepath.Join(home, "config")))
	f.has(f.trace("blame", "old.txt:3"), "what: Third line")
	f.lacks(f.trace("blame", "old.txt"), "line 1") // Agents keep the short history of the file.

	f.write("old.txt", "ONE\ntwo\n\tTHREE\nFOUR\nfive\n")
	f.has(f.trace("blame", "old.txt:4"), "changed now, not recorded yet")
	f.start("something else") // Keeps the change apart, without a reason.
	f.has(f.trace("blame", "old.txt:4"), "not recorded, author unknown")
	f.trace("commit", "--done", "-m", "Fourth line", "-m", "Explained later", "old.txt")
	f.has(f.trace("blame", "old.txt:4"), "what: Fourth line", "why: Explained later")

	f.remove("old.txt")
	f.write("new.txt", "ONE\ntwo\n\tTHREE\nFOUR\nfive\n")
	f.trace("commit", "-m", "Rename", "-m", "Better name", "old.txt", "new.txt")
	f.has(f.trace("blame", "new.txt:1"), "what: First line")
	f.has(f.trace("blame", "new.txt:2"), "from before Trace")
	f.has(f.trace("blame", "old.txt"), "what: Rename") // A deleted file has no lines, but a history.

	var text bytes.Buffer
	run([]string{"blame", "new.txt"}, view{Writer: &text, pretty: true, width: 60})
	f.has(text.String(), "Line 1  codex", "Why        Reason one", "  1  ONE", "  3      THREE", "Add :12 to the file name")
	if runtime.GOOS == "windows" {
		return // File names cannot contain a colon there.
	}
	// A file whose name ends like a line number is still a file.
	f.write("notes:7", "x\n")
	f.trace("commit", "-m", "Notes", "-m", "Needed", "notes:7")
	f.has(f.trace("blame", "notes:7"), "file: notes:7")
	f.remove("notes:7")
	f.trace("commit", "-m", "Removed notes", "notes:7")
	f.has(f.trace("blame", "notes:7"), "what: Removed notes")

	// Git puts quotes around such a name.
	quoted := `with"quote.txt`
	f.write(quoted, "x\n")
	f.start("sweeps the change up first")
	f.trace("commit", "--done", "-m", "Quoted", "-m", "Explained later", quoted)
	f.has(f.trace("blame", quoted+":1"), "what: Quoted")
	f.commit("quoted", quoted)
	f.has(f.trace("show", "HEAD"), "Explained later")
}

func TestNoTaskToSuggest(t *testing.T) {
	f := newFixture(t)
	f.trace("start", "-m", "first")
	f.trace("done")
	f.write("stray.txt", "x\n")
	f.trace("start", "-m", "second")
	f.trace("done")
	var text bytes.Buffer
	run([]string{"status"}, view{Writer: &text, pretty: true, width: 80})
	f.has(text.String(), "? Older changes without a reason: 1 (git trace status --all)")
	f.lacks(text.String(), "git trace show", "No recorded work")
}

func TestNarrowTerminal(t *testing.T) {
	f := newFixture(t)
	f.write("src/authentication.ts", strings.Repeat("old\n", 120))
	f.trace("commit", "-m", "First")
	f.write("src/authentication.ts", strings.Repeat("new\n", 345))
	f.trace("commit", "-m", "Second")
	for width := 30; width <= 50; width++ {
		for _, command := range []string{"show", "log"} {
			args := []string{command}
			if command == "show" {
				args = append(args, strings.Fields(f.trace("status"))[2])
			}
			var text bytes.Buffer
			run(args, view{Writer: &text, pretty: true, width: width})
			f.has(text.String(), "+345", "-120")
			for _, line := range strings.Split(text.String(), "\n") {
				if strings.Contains(line, "+345") && len([]rune(line)) > width {
					t.Fatalf("%s: %d characters in %d columns: %q", command, len([]rune(line)), width, line)
				}
			}
		}
	}
}

// Claude's directory does not accept a skill that allows its own commands.
func TestClaudePluginSkill(t *testing.T) {
	b, err := os.ReadFile("../../claude-plugin/skills/trace/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	want := regexp.MustCompile(`(?m)^allowed-tools:.*\r?\n`).ReplaceAllString(string(trace.Skill), "")
	if string(b) != want {
		t.Fatal("run: grep -v '^allowed-tools:' skills/trace/SKILL.md > claude-plugin/skills/trace/SKILL.md")
	}
}

func TestInstall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", t.TempDir())
	if err := os.MkdirAll(filepath.Join(home, ".gemini", "config"), 0755); err != nil {
		t.Fatal(err)
	}
	f := fixture{t, home}
	f.has(f.trace("install"), "Skill installed in ~", "Git cannot find git-trace yet. Add ")
	f.trace("install")
	for _, p := range skillFiles() {
		if b, err := os.ReadFile(p); err != nil || !bytes.Equal(b, trace.Skill) {
			t.Fatal("skill not installed")
		}
	}
	mine := filepath.Join(filepath.Dir(skillFiles()[0]), "notes.txt")
	if err := os.WriteFile(mine, nil, 0600); err != nil {
		t.Fatal(err)
	}
	f.trace("uninstall")
	if _, err := os.Stat(mine); err != nil {
		t.Fatal("removed a file of the user")
	}
	if _, err := os.Stat(filepath.Dir(skillFiles()[1])); !os.IsNotExist(err) {
		t.Fatal("skill left behind")
	}
	if err := os.MkdirAll(filepath.Dir(skillFiles()[1]), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillFiles()[1], []byte("mine"), 0600); err != nil {
		t.Fatal(err)
	}
	f.fails("a different skill", "install")
	if b, _ := os.ReadFile(skillFiles()[1]); fmt.Sprintf("%s", b) != "mine" {
		t.Fatal("replaced someone else's skill")
	}
	if _, err := os.Stat(skillFiles()[0]); err == nil {
		t.Fatal("half installed")
	}
}
