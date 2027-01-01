package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type fixture struct {
	*testing.T
	r repo
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	if out, err := exec.Command("git", "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	r, ok := open(dir)
	if !ok {
		t.Fatal("fixture is not a repo")
	}
	f := fixture{t, r}
	f.write("old.txt", "one\n")
	return f
}
func (f fixture) write(name, text string) {
	f.Helper()
	path := filepath.Join(f.r.root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		f.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		f.Fatal(err)
	}
}
func (f fixture) hook(agent, session, event, text string) string {
	f.Helper()
	in, _ := json.Marshal(map[string]any{"hook_event_name": event, "session_id": session, "prompt": text, "cwd": f.r.root, "last_assistant_message": text,
		"tool_input": map[string]any{"command": []string{"any", "shape"}}})
	var out bytes.Buffer
	hook(agent, bytes.NewReader(in), &out)
	return out.String()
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

func TestNextAgentSeesEveryChange(t *testing.T) {
	f := newFixture(t)
	if got := f.hook("claude", "a", "SessionStart", ""); got != "" {
		t.Fatalf("history before any change: %s", got)
	}
	f.hook("claude", "a", "UserPromptSubmit", "split the parser")
	f.hook("claude", "a", "PreToolUse", "")
	f.write("dir/new file.txt", strings.Repeat("large\n", 10000))
	f.write(".env", "SECRET=1")
	if err := os.Remove("old.txt"); err != nil {
		t.Fatal(err)
	}
	f.hook("claude", "a", "PostToolUseFailure", "")
	f.has(f.hook("codex", "b", "SessionStart", ""), "still working or was cut off")
	f.hook("claude", "a", "PreToolUse", "")
	f.write("second.txt", "two\n")
	if command([]string{"history"}) != 0 { // An agent may look at the history in the middle of its own step.
		t.Fatal("history failed")
	}
	f.hook("claude", "a", "PostToolUse", "")
	f.write("second.txt", "formatted\n")
	f.hook("claude", "a", "Stop", "parser split, lexer still to do")

	got := f.hook("codex", "c", "SessionStart", "")
	f.has(got, "claude", "split the parser", "lexer still to do", "D old.txt", "A dir/new file.txt", "A second.txt")
	f.lacks(got, ".env", "not by a recorded", "another agent was working")
	if n := strings.Count(got, "asked:"); n != 1 {
		t.Fatalf("one turn shown %d times: %s", n, got)
	}
	f.has(f.r.show("", "-p", ref, "--", "second.txt"), "split the parser", "+formatted")

	status, err := exec.Command("git", "status", "--short").Output()
	if err != nil || strings.Contains(string(status), "A ") {
		t.Fatalf("user's git state was touched: %v\n%s", err, status)
	}
}

func TestOpenSessionLearnsAboutOthers(t *testing.T) {
	f := newFixture(t)
	edit := func(agent, text string) {
		f.hook(agent, agent, "PreToolUse", "")
		f.write("old.txt", text)
		f.hook(agent, agent, "PostToolUse", "")
	}
	f.hook("claude", "claude", "SessionStart", "")
	f.hook("claude", "claude", "UserPromptSubmit", "first")
	edit("claude", "two\n")
	f.hook("claude", "claude", "Stop", "done")
	f.write("old.txt", "by hand\n")
	f.hook("codex", "codex", "UserPromptSubmit", "second")
	edit("codex", "three\n")
	got := f.hook("claude", "claude", "UserPromptSubmit", "third")
	f.has(got, "codex", "second", "not by a recorded agent step")
	f.lacks(got, "asked: first")
	if got := f.hook("claude", "claude", "UserPromptSubmit", "fourth"); got != "" {
		t.Fatalf("repeated old news: %s", got)
	}
	// Overlapping steps must not be presented as certain.
	f.hook("codex", "codex", "PreToolUse", "")
	edit("claude", "four\n")
	f.has(f.r.show("", "-n1", "--name-status", ref), "another agent was working")
}

func TestNothingToRecord(t *testing.T) {
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	dir := t.TempDir()
	var out bytes.Buffer
	in := func() *strings.Reader {
		return strings.NewReader(`{"hook_event_name":"SessionStart","session_id":"a","cwd":"` + dir + `"}`)
	}
	hook("codex", in(), &out) // Not a git repo.
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", real)
	hook("codex", in(), &out) // The home folder itself.
	if _, err := os.Stat(filepath.Join(dir, ".git/trace")); err == nil || out.Len() > 0 {
		t.Fatal("recorded something")
	}
}
