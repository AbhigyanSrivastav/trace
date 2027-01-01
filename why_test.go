package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const claudeScript = `{"type":"user","message":{"role":"user","content":"older prompt"}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Older reason."}]}}
{"type":"user","message":{"role":"user","content":"add rotation"}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"t0","name":"Read"}]}}
{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t0","content":"x"}]}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"thinking","thinking":"private"}]}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Rotating the token in auth.ts to stop reuse."}]}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Edit"}]}}
not json
`
const codexScript = `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"go"}]}}
{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"First reason."}]}}
{"type":"response_item","payload":{"type":"custom_tool_call","call_id":"c1","name":"exec"}}
{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c1"}}
{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Second reason."}]}}
`
const codexOpen = `{"type":"response_item","payload":{"type":"custom_tool_call","call_id":"c2","name":"exec"}}
`

func TestSaid(t *testing.T) {
	path := filepath.Join(t.TempDir(), "script.jsonl")
	for _, c := range []struct {
		script, call string
		sub          bool
		want         string
	}{
		{claudeScript, "t1", false, "Rotating the token in auth.ts to stop reuse."},
		{claudeScript, "t0", false, ""},        // Nothing said in this turn yet.
		{claudeScript, "elsewhere", false, ""}, // Lagging transcript or a subagent's call.
		{codexScript + codexOpen, "c2", false, "Second reason."},
		{codexScript + codexOpen, "inner", false, "Second reason."},
		{codexScript + codexOpen, "inner", true, ""},
		{codexScript, "inner", false, ""}, // The call is not in the transcript yet.
	} {
		if err := os.WriteFile(path, []byte(c.script), 0600); err != nil {
			t.Fatal(err)
		}
		if got := said(path, c.call, c.sub); got != c.want {
			t.Errorf("%s sub=%v: got %q, want %q", c.call, c.sub, got, c.want)
		}
	}
	if said(filepath.Join(t.TempDir(), "none"), "t1", false) != "" {
		t.Error("invented a reason without a transcript")
	}
}

func TestPending(t *testing.T) {
	for in, want := range map[string]string{
		"Done.\n\n**Pending:** integration tests": "integration tests",
		"- Pending: a\nPending: b":                "b",
		"No pending: work is mentioned inline":    "",
		"All done.":                               "",
	} {
		if got := pending(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestBlame(t *testing.T) {
	f := newFixture(t)
	script := filepath.Join(t.TempDir(), "script.jsonl")
	step := func(call, text string, edit func()) {
		t.Helper()
		b, _ := json.Marshal(text)
		line := `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":` + string(b) + `},{"type":"tool_use","id":"` + call + `"}]}}` + "\n"
		old, _ := os.ReadFile(script)
		if err := os.WriteFile(script, append(old, line...), 0600); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"PreToolUse", "PostToolUse"} {
			if name == "PostToolUse" {
				edit()
			}
			in, _ := json.Marshal(map[string]string{"hook_event_name": name, "session_id": "a82f31", "cwd": f.r.root, "tool_use_id": call, "transcript_path": script})
			hook("claude", bytes.NewReader(in), &bytes.Buffer{})
		}
	}
	f.hook("claude", "a82f31", "UserPromptSubmit", "secure the login")
	step("1", "Rotate refresh tokens in auth.ts to stop reuse.", func() { f.write("src/auth.ts", "a\nb\n") })
	step("2", "session.ts must accept the rotated token.", func() { f.write("src/session.ts", "c\n") })
	f.hook("claude", "a82f31", "Stop", "Rotation added.\n\nPending: integration tests")

	t.Chdir(filepath.Join(f.r.root, "src")) // Paths are relative to the caller.
	got := f.r.blame(f.r.rel("auth.ts"))
	f.has(got, "file: src/auth.ts", "agent: claude", "session: a82f31", "status: uncommitted", "what: +2 -0 lines",
		"why: Rotate refresh tokens", "asked: secure the login", "changed with: src/session.ts", "pending: integration tests")
	f.lacks(got, "must accept", "note:")

	f.hook("codex", "b", "UserPromptSubmit", "remove it")
	f.hook("codex", "b", "PreToolUse", "")
	if err := os.Remove("auth.ts"); err != nil {
		t.Fatal(err)
	}
	f.hook("codex", "b", "PostToolUse", "")
	got = f.r.blame(f.r.rel("auth.ts"))
	newest, older, _ := strings.Cut(got, "\n\n")
	f.has(newest, "agent: codex", "what: +0 -2 lines", "note: this turn has not finished")
	f.lacks(newest, "why:", "pending:")
	f.has(older, "why: Rotate refresh tokens")
	f.has(f.r.blame("src"), "trace log PATH")
}
