package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

type fixture struct {
	*testing.T
	dir string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	f := fixture{t, t.TempDir()}
	t.Chdir(f.dir)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	t.Setenv("CODEX_THREAD_ID", "")
	f.git("init", "-q")
	f.write("old.txt", "one\n")
	f.git("add", "-A")
	f.git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "base")
	return f
}
func (f fixture) git(args ...string) string {
	f.Helper()
	out, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		f.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}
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
func (f fixture) trace(args ...string) string {
	f.Helper()
	var out bytes.Buffer
	run(args, &out)
	return out.String()
}
func (f fixture) start(agent, asked string, more ...string) (id, out string) {
	f.Helper()
	out = f.trace(append([]string{"start", agent, asked, "the plan"}, more...)...)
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
		if err := recover(); err == nil {
			f.Fatalf("trace %v should fail", args)
		} else if msg, ok := err.(string); ok {
			f.has(msg, want)
		}
	}()
	f.trace(args...)
}

func TestFinishedWork(t *testing.T) {
	f := newFixture(t)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "a82f31c0-1111")
	id, _ := f.start("claude-code", "secure the login", "src/auth.ts")
	f.write("src/auth.ts", "a\nb\n")
	f.write("src/big.txt", strings.Repeat("large\n", 10000))
	f.write(".env", "SECRET=1")
	if err := os.Remove("old.txt"); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(f.dir, "src")) // Paths are relative to the caller.
	out := f.trace("record", id, "auth.ts", "Rotate tokens", "Stop reuse")
	f.has(out, "ok", "changed but not recorded", "old.txt", "src/big.txt")
	f.lacks(out, ".env", ".trace")
	if got := f.trace("done", id, "../old.txt,big.txt", "Cleanup", "Unused", "-pending", "integration tests"); got != "ok\n" {
		t.Fatal(got)
	}

	f.has(f.trace("blame", "auth.ts"), "file: src/auth.ts", "agent: claude-code", "session: a82f31c0", "status: uncommitted", "lines: +2 -0",
		"what: Rotate tokens\nwhy: Stop reuse", "related: old.txt, src/big.txt", "secure the login", "pending: integration tests")
	f.has(f.trace("log", "auth.ts"), "Rotate tokens", "+b")
	f.has(f.trace("blame", "../old.txt"), "lines: +0 -1", "why: Unused")
	t.Chdir(f.dir)
	f.has(f.trace("status"), "[done, follow-up pending]", "plan: the plan", "pending: integration tests", "src/auth.ts (+2 -0) [done] claude-code: Rotate tokens. Why: Stop reuse")

	t.Setenv("CODEX_THREAD_ID", "codex-1")
	next, out := f.start("codex", "next", "src/auth.ts", "new.go")
	f.has(out, "unfinished: "+id, "trace resume codex "+id, "src/auth.ts: claude-code, 0m ago. Rotate tokens")
	f.lacks(out, "new.go")
	f.trace("resume", "codex", id)
	f.trace("done", id)
	out = f.trace("status")
	f.has(out, "task "+id+" [done]")
	f.lacks(out, next, "plan:") // The unused task is dropped, and finished work is short.

	if got := f.git("status", "--short"); strings.Contains(got, ".trace") || strings.Contains(got, "A ") {
		t.Fatalf("user's repo was touched:\n%s", got)
	}
	f.commit("auth", "src/auth.ts")
	f.has(f.trace("blame", "src/auth.ts"), "status: committed in "+f.head())
	f.has(f.trace("blame", "old.txt"), "status: uncommitted")
}

func (f fixture) commit(message string, paths ...string) {
	f.Helper()
	f.git(append([]string{"add", "-A", "--"}, paths...)...)
	f.git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", message)
}
func (f fixture) head() string { return strings.TrimSpace(f.git("rev-parse", "--short", "HEAD")) }

func TestReasonsBehindCommits(t *testing.T) {
	f := newFixture(t)
	a, _ := f.start("claude-code", "first prompt")
	f.write("a.txt", "1\n")
	f.trace("record", a, "a.txt", "Draft", "Get going")
	f.write("a.txt", "1\n2\n")
	f.write("b.txt", "b\n")
	f.trace("done", a, "a.txt", "Second line", "Was missing", "b.txt", "Helper", "Used by a")
	f.commit("one", "a.txt")
	out := f.trace("show")
	// The draft was never committed by itself, but it is part of this commit.
	f.has(out, "commit "+f.head()+" one", "task "+a+" [done] claude-code", "prompt: first prompt", "plan: the plan", "Draft. Why: Get going", "Second line. Why: Was missing")
	f.lacks(out, "b.txt", "no recorded reason")
	f.has(f.trace("blame", "b.txt"), "status: uncommitted")

	b, _ := f.start("codex", "second prompt")
	f.write("a.txt", "3\n")
	f.trace("done", b, "a.txt", "Replaced", "Simpler")
	if err := os.Remove("old.txt"); err != nil {
		t.Fatal(err)
	}
	f.write("hand.txt", "by hand\n")
	f.commit("two", ".")
	out = f.trace("show", "HEAD")
	f.has(out, "task "+b, "Replaced", "task "+a, "Helper", "no recorded reason matches: hand.txt, old.txt")
	f.lacks(out, "Draft")

	// New SHAs, same content: squash both commits into one.
	f.git("reset", "-q", "--soft", "HEAD~2")
	f.git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "squashed")
	f.has(f.trace("show"), "Draft", "Second line", "Replaced", "Helper")
	older := strings.Split(f.trace("blame", "a.txt"), "\n\n")
	for _, record := range older {
		f.has(record, "status: committed in "+f.head())
	}
}

// The agent's credits run out after it recorded one file and changed another.
func TestInterruptedWorkIsResumed(t *testing.T) {
	f := newFixture(t)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "first")
	id, _ := f.start("claude-code", "split the parser", "lexer.go", "parser.go", "parser_test.go", "-pending", "lexer, parser, tests")
	f.write("lexer.go", "lexer\n")
	f.trace("record", id, "lexer.go", "New lexer", "First half of the split", "-pending", "parser, tests")
	f.write("parser.go", "half\n")
	f.has(f.trace("status"), "task "+id+" [open] claude-code", "pending: parser, tests", "lexer.go (+1 -0) [done]",
		"parser.go [in progress, not recorded]", "parser_test.go [not started]")
	f.has(f.trace("log", "parser.go"), "half finished", "new file, read it directly: parser.go")

	t.Setenv("CODEX_THREAD_ID", "second")
	out := f.trace("resume", "codex", id)
	f.has(out, "claude-code was active on this", "pending: parser, tests", "New lexer. Why: First half",
		"parser.go (+1 -0) [in progress, not recorded]")
	f.write("parser.go", "half\nrest\n")
	f.has(f.trace("log", "parser.go"), "half finished", "+rest")
	f.trace("done", id, "parser.go", "Second half", "Claude was cut off")
	// Codex is credited with its own line only.
	newest, older, _ := strings.Cut(f.trace("blame", "parser.go"), "\n\n")
	f.has(newest, "agent: codex", "session: second", "lines: +1 -0")
	f.has(older, "not recorded, probably from task "+id)
	f.lacks(older, "why:")
	f.has(f.trace("blame", "lexer.go"), "agent: claude-code", "session: first")
	f.has(f.trace("status", id), "First half", "parser.go (+1 -0) [done] codex: Second half. Why: Claude was cut off", "[done]")
	f.lacks(f.trace("status", id), "not started")
}

func TestUnknownAuthors(t *testing.T) {
	f := newFixture(t)
	a, _ := f.start("claude-code", "first")
	f.write("old.txt", "two\n")
	b, out := f.start("codex", "second", "old.txt") // Claude may still be working here.
	f.has(out, "old.txt: not recorded, probably from task "+a)
	f.has(f.trace("record", a, "old.txt", "Two", "Asked"), "ok")
	f.has(f.trace("blame", "old.txt"), "why: Asked", "nothing new since the entry before it")
	f.write("who.txt", "x\n")
	f.start("gemini", "third")
	f.has(f.trace("blame", "who.txt"), "author unknown, while these tasks were open: ", a, b)
	f.fails("no task \"nope\"", "record", "nope", "old.txt", "x", "y")
	f.fails("what changed and why after each file", "record", a, "old.txt", "x")
	f.fails("outside", "blame", "/etc/hosts")
	f.fails("", "record", a, "typo.txt", "x", "y")
	f.lacks(f.trace("status"), "typo")
}

func TestStates(t *testing.T) {
	work := Task{ID: "a", open: true, active: time.Now(), planned: []string{"x", "y"},
		entries: []Entry{{Kind: "unrecorded", Files: []File{{Path: "x"}}}}}
	if got := work.children(); work.state() != "open" || got[0].state != "in progress, not recorded" || got[1].state != "not started" {
		t.Fatalf("%s %+v", work.state(), got)
	}
	work.active = time.Now().Add(-2 * idle)
	if got := work.children(); work.state() != "interrupted" || got[0].state != "interrupted, not recorded" {
		t.Fatalf("%s %+v", work.state(), got)
	}
}

// Parallel subagents share one session ID, so a new task must not close another.
func TestParallelTasksInOneSession(t *testing.T) {
	f := newFixture(t)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "one")
	a, _ := f.start("claude-code", "first", "a.txt")
	b, out := f.start("claude-code", "second", "b.txt")
	f.has(out, "unfinished: "+a)
	f.write("a.txt", "a\n")
	f.write("b.txt", "b\n")
	f.write("c.txt", "c\n")
	out = f.trace("status")
	f.has(out, a+" [open]", b+" [open]", "a.txt [in progress", "b.txt [in progress", "author unknown: c.txt")
	f.trace("done", a, "a.txt", "A", "Asked")
	c, _ := f.start("claude-code", "third, which turns out to be the second")
	f.trace("resume", "claude-code", b)
	out = f.trace("status")
	f.has(out, a+" [done]", b+" [open]")
	f.lacks(out, c)
	f.write("d.txt", "d\n")
	f.trace("record", c, "d.txt", "D", "Still at work after all")
	f.has(f.trace("status"), c+" [open]")
}

func TestInstall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	var out bytes.Buffer
	run([]string{"install"}, &out)
	run([]string{"install"}, &out)
	bin, skills := places()
	if info, err := os.Stat(bin); err != nil || info.Mode()&0111 == 0 {
		t.Fatal("program not installed")
	}
	for _, p := range skills {
		if b, err := os.ReadFile(p); err != nil || !bytes.Equal(b, skill) {
			t.Fatal("skill not installed")
		}
	}
	run([]string{"uninstall"}, &out)
	for _, p := range append(skills, bin) {
		if _, err := os.Stat(filepath.Dir(p)); !os.IsNotExist(err) {
			t.Fatal("left behind " + filepath.Dir(p))
		}
	}
	if err := os.MkdirAll(filepath.Dir(skills[1]), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skills[1], []byte("mine"), 0600); err != nil {
		t.Fatal(err)
	}
	defer func() {
		b, _ := os.ReadFile(skills[1])
		if _, err := os.Stat(bin); recover() == nil || string(b) != "mine" || err == nil {
			t.Fatal("replaced someone else's skill")
		}
	}()
	run([]string{"install"}, &out)
}
