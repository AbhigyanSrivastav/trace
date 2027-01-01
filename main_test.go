package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMatch(t *testing.T) {
	var e Event
	e.Input.Old = "3"
	e.Input.New = "7"
	if !matches(e, "3", "7") || matches(e, "3", "7 unrelated") || matches(e, "3", "3") {
		t.Fatal("attribution mismatch")
	}
}

func TestReceiver(t *testing.T) {
	if os.Getenv("TRACE_TEST_CHILD") == "1" {
		os.Args = append([]string{"trace"}, os.Args[len(os.Args)-3:]...)
		main()
		os.Exit(0)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "retry.conf")
	write := func(value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(agent, name string) string {
		t.Helper()
		e := Event{Name: name, Session: "one", Tool: "Edit", ID: "op", Prompt: "synthetic reason", Last: "finished"}
		e.Input.Path = path
		e.Input.Old = "3"
		e.Input.New = "7"
		data, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(os.Args[0], "-test.run=^TestReceiver$", "--", agent, dir, path)
		cmd.Env = append(os.Environ(), "TRACE_TEST_CHILD=1")
		cmd.Stdin = bytes.NewReader(data)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v %s", err, out)
		}
		return string(out)
	}
	write("3")
	run("claude", "UserPromptSubmit")
	run("claude", "PreToolUse")
	write("7")
	run("claude", "PostToolUse")
	run("claude", "Stop")
	got := run("codex", "SessionStart")
	if !strings.Contains(got, "synthetic reason") || !strings.Contains(got, "finished") {
		t.Fatal(got)
	}
	write("8")
	if got := run("codex", "SessionStart"); got != "" {
		t.Fatalf("stale context: %s", got)
	}
}

func TestPatchHandoff(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	write := func(path, s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(a, "one\n")
	write(b, "two\n")
	e := Event{Session: "writer", Tool: "apply_patch", ID: "op", Prompt: "reason", Last: "done"}
	e.Input.Command = "*** Begin Patch\n*** Update File: " + a + "\n@@\n-one\n+three\n*** Update File: " + b + "\n@@\n-two\n+four\n*** End Patch"
	for _, name := range []string{"UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop"} {
		if name == "PostToolUse" {
			write(a, "three\n")
			write(b, "four\n")
		}
		e.Name = name
		for _, p := range []string{a, b} {
			process("codex", dir, p, e)
		}
	}
	start := Event{Name: "SessionStart"}
	for _, p := range []string{a, b} {
		r := process("claude", dir, p, start)
		if r == nil || r.File != p || r.Task != "reason" || r.Outcome != "done" || r.Agent != "codex" {
			t.Fatalf("bad record: %+v", r)
		}
	}
	write(a, "stale")
	if process("claude", dir, a, start) != nil || process("claude", dir, b, start) == nil {
		t.Fatal("stale filtering failed")
	}
	if patchMatches(section(e.Input.Command, b), "two\n", "four\nextra\n") {
		t.Fatal("accepted unrelated edit")
	}
}

func TestConcurrentHistory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shared.conf")
	write := func(s string) {
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("base\n")
	run := func(i int, name string) {
		e := Event{Name: name, Session: fmt.Sprint(i), ID: "edit", Tool: "Edit", Prompt: fmt.Sprint("task", i)}
		e.Input.Path = path
		e.Input.Old = "base"
		e.Input.New = "blue"
		agent := "claude"
		if i == 1 {
			agent = "codex"
			e.Tool = "apply_patch"
			e.Input.Command = "*** Begin Patch\n*** Update File: " + path + "\n@@\n-base\n+green\n*** End Patch"
		}
		process(agent, dir, path, e)
	}
	both := func(name string) {
		var wg sync.WaitGroup
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func() { defer wg.Done(); run(i, name) }()
		}
		wg.Wait()
	}
	both("UserPromptSubmit")
	both("PreToolUse")
	rows := history(dir, path)
	if len(rows) != 2 || rows[0].Kind != "begin" || rows[1].Kind != "blocked" || rows[0].Agent == rows[1].Agent {
		t.Fatalf("expected one reservation: %+v", rows)
	}
	if rows[0].Agent == "claude" {
		write("blue\n")
	} else {
		write("green\n")
	}
	both("PostToolUse")
	both("PostToolUse")
	both("Stop")
	rows = history(dir, path)
	if len(rows) != 5 || rows[2].Kind != "edit" || !rows[2].Verified || rows[2].Agent != rows[0].Agent {
		t.Fatalf("bad completion: %+v", rows)
	}
	if r := process(rows[1].Agent, dir, path, Event{Name: "SessionStart"}); r == nil || r.Agent != rows[0].Agent {
		t.Fatal("winner hidden by denial")
	}
}
func TestStaleAndRefresh(t *testing.T) {
	for _, agent := range []string{"claude", "codex"} {
		t.Run(agent, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "a")
			write := func(s string) {
				if err := os.WriteFile(path, []byte(s), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write("old\n")
			e := Event{Session: "test", Tool: "Edit", ID: "stale"}
			e.Input.Path = path
			e.Input.Old = "old"
			e.Input.New = "updated"
			if agent == "codex" {
				e.Tool = "apply_patch"
				e.Input.Command = "*** Begin Patch\n*** Update File: " + path + "\n@@\n-old\n+updated\n*** End Patch"
			}
			run := func(name string) *Record { e.Name = name; return process(agent, dir, path, e) }
			run("UserPromptSubmit")
			write("other\nold\n")
			run("UserPromptSubmit")
			if r := run("PreToolUse"); r == nil || !strings.Contains(r.Reason, "stale") {
				t.Fatal("missed stale edit")
			}
			edit := e
			e.ID = "refresh"
			e.Tool = "Read"
			if agent == "codex" {
				e.Tool = "Bash"
				e.Input.Command = "cat " + path
			}
			run("PreToolUse")
			run("PostToolUse")
			e = edit
			e.ID = "retry"
			if r := run("PreToolUse"); r != nil {
				t.Fatalf("retry denied: %+v", r)
			}
			write("other\nupdated\n")
			run("PostToolUse")
			rows := history(dir, path)
			if len(rows) != 3 || !rows[2].Verified {
				t.Fatalf("retry not verified %+v", rows)
			}
		})
	}
}

func TestDisjointEdits(t *testing.T) {
	for _, first := range []string{"claude", "codex"} {
		t.Run(first, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "shared.conf")
			write := func(s string) {
				if err := os.WriteFile(path, []byte(s), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write("tries=2\nmode=base\ndelay=4\n")
			second := "codex"
			if first == "codex" {
				second = "claude"
			}
			run := func(agent, name string) *Record {
				e := Event{Name: name, Session: agent, ID: "one", Tool: "Edit"}
				e.Input.Path = path
				e.Input.Old = "tries=2"
				e.Input.New = "tries=6"
				if agent == "codex" {
					e.Tool = "apply_patch"
					e.Input.Command = "*** Begin Patch\n*** Update File: " + path + "\n@@ mode=base\n-delay=4\n+delay=9\n*** End Patch"
				}
				return process(agent, dir, path, e)
			}
			apply := func(agent string) {
				text := read(path)
				if agent == "claude" {
					write(strings.Replace(text, "tries=2", "tries=6", 1))
				} else {
					write(strings.Replace(text, "delay=4", "delay=9", 1))
				}
				run(agent, "PostToolUse")
			}
			run(first, "UserPromptSubmit")
			run(second, "UserPromptSubmit")
			run(first, "PreToolUse")
			done := make(chan *Record, 1)
			go func() { done <- run(second, "PreToolUse") }()
			time.Sleep(60 * time.Millisecond)
			apply(first)
			if r := <-done; r != nil {
				t.Fatalf("unexpected denial %+v", r)
			}
			apply(second)
			rows := history(dir, path)
			if len(rows) != 4 || !rows[1].Verified || !rows[3].Verified || !rows[3].Rebased || rows[3].Before != rows[1].After || rows[3].After != "tries=6\nmode=base\ndelay=9\n" {
				t.Fatalf("bad merge %+v", rows)
			}
		})
	}
}

func TestThreeWayFunctions(t *testing.T) {
	base := "func A() {\n\told()\n}\n\nfunc B() {\n\tkeep()\n\tremove()\n}\n"
	expanded := strings.Replace(base, "\told()", "\tfirst()\n\tsecond()", 1)
	shorter := strings.Replace(base, "\tremove()\n", "", 1)
	want := strings.Replace(expanded, "\tremove()\n", "", 1)
	for _, pair := range [][2]string{{expanded, shorter}, {shorter, expanded}} {
		got, ok := mergeThree(base, pair[0], pair[1])
		if !ok || got != want {
			t.Fatalf("merge failed: %q", got)
		}
	}
	chain := []Record{{Kind: "edit", Verified: true, Before: base, After: expanded}}
	e := Event{Tool: "apply_patch"}
	for _, hunk := range [][]string{{"@@", " func B() {", " \tkeep()", "-\tremove()", " }"}, {"@@", " func B() {", "+\tadded()", " \tkeep()"}} {
		if !compatible(chain, base, expanded, e, hunk) {
			t.Fatalf("rejected context hunk %q", hunk)
		}
	}
	if _, ok := mergeThree(base, expanded, strings.Replace(base, "old()", "conflict()", 1)); ok {
		t.Fatal("accepted overlapping changes")
	}
	if compatible(chain, base, expanded, e, []string{"@@", " func A() {", " \told()", "+\tadded()"}) {
		t.Fatal("accepted stale context")
	}
}
