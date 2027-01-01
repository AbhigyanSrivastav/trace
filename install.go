package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

//go:embed SKILL.md
var skill []byte

// member is one key of a JSON object. Settings are edited as ordered raw members
// so everything that is not Trace's stays as the user wrote it.
type member struct {
	key   string
	value json.RawMessage
}

type settings struct {
	agent, path, skill string
	data               []byte
}

func binary() string {
	home, err := os.UserHomeDir()
	check(err)
	return filepath.Join(home, ".trace", "trace")
}

func install() {
	files := edited(true)
	if len(files) == 0 {
		panic("found neither Claude Code nor Codex, install one and run this again")
	}
	self, err := os.Executable()
	check(err)
	b, err := os.ReadFile(self)
	check(err)
	check(os.MkdirAll(filepath.Dir(binary()), 0755))
	replace(binary(), b, 0755)
	for _, f := range files {
		check(os.MkdirAll(filepath.Dir(f.skill), 0755))
		replace(f.skill, skill, 0644)
		replace(f.path, f.data, 0600)
		if f.agent == "claude" {
			fmt.Println("Claude Code is ready.")
		} else {
			fmt.Println("Codex needs one approval: run /hooks in Codex and trust the Trace hooks.")
		}
	}
	fmt.Println("Trace now records changes in every git repo you open with them.")
}

func uninstall() {
	for _, f := range edited(false) {
		if f.data != nil {
			replace(f.path, f.data, 0600)
		}
		if b, err := os.ReadFile(f.skill); err == nil && ours(b) {
			check(os.Remove(f.skill))
			os.Remove(filepath.Dir(f.skill)) // Fails harmlessly if the user added files.
		}
	}
	if err := os.Remove(binary()); err != nil && !os.IsNotExist(err) {
		panic(err)
	}
	os.Remove(filepath.Dir(binary())) // Fails harmlessly if something else is in there.
	fmt.Println("Trace is uninstalled. Recorded history stays in each repo's .git folder.")
}

func ours(skill []byte) bool { return bytes.Contains(skill, []byte("~/.trace/trace")) }

// edited returns what to write for each agent found, with Trace's hooks added or removed.
// Nil data means the settings need no change.
func edited(add bool) (out []settings) {
	home, err := os.UserHomeDir()
	check(err)
	for _, a := range []struct{ agent, env, dir, file string }{
		{"claude", "CLAUDE_CONFIG_DIR", ".claude", "settings.json"},
		{"codex", "CODEX_HOME", ".codex", "hooks.json"},
	} {
		dir := os.Getenv(a.env)
		if dir == "" {
			dir = filepath.Join(home, a.dir)
		}
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			continue
		}
		path := filepath.Join(dir, a.file)
		skills := filepath.Join(dir, "skills")
		if a.agent == "codex" {
			skills = filepath.Join(home, ".agents", "skills")
		}
		f := settings{agent: a.agent, path: path, skill: filepath.Join(skills, "trace", "SKILL.md")}
		if b, err := os.ReadFile(f.skill); add && err == nil && !ours(b) {
			panic(f.skill + " is a different skill, rename it and run this again")
		}
		old, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			old = []byte("{}")
		} else {
			check(err)
		}
		data, err := withHooks(old, a.agent, add)
		if err != nil {
			panic(fmt.Sprintf("%s was left alone because Trace cannot read it: %v", path, err))
		}
		if add || !bytes.Equal(data, old) {
			f.data = data
		}
		out = append(out, f)
	}
	return out
}

func withHooks(old []byte, agent string, add bool) ([]byte, error) {
	root, err := members(old)
	if err != nil {
		return nil, err
	}
	hooks, err := members(get(root, "hooks"))
	if err != nil {
		return nil, err
	}
	command := quote(binary()) + " hook " + agent
	events := []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop"}
	if agent == "claude" {
		events = append(events, "PostToolUseFailure") // Codex reports failures as PostToolUse.
	}
	found := false
	for _, event := range events {
		var groups []json.RawMessage
		if raw := get(hooks, event); raw != nil {
			if err := json.Unmarshal(raw, &groups); err != nil {
				return nil, err
			}
		}
		i := slices.IndexFunc(groups, func(raw json.RawMessage) bool {
			var g struct{ Hooks []struct{ Command string } }
			return json.Unmarshal(raw, &g) == nil && len(g.Hooks) == 1 && g.Hooks[0].Command == command
		})
		found = found || i >= 0
		if add {
			group := map[string]any{"hooks": []any{map[string]any{"type": "command", "command": command, "timeout": 30}}}
			if strings.Contains(event, "ToolUse") {
				group["matcher"] = toolMatcher
			}
			// Other hooks keep their position, which Codex may tie their trust to.
			if i >= 0 {
				groups[i] = encode(group)
			} else {
				groups = append(groups, encode(group))
			}
		} else if i >= 0 {
			groups = slices.Delete(groups, i, i+1)
		} else {
			continue
		}
		if len(groups) > 0 {
			hooks = set(hooks, event, encode(groups))
		} else {
			hooks = set(hooks, event, nil)
		}
	}
	if !add && !found {
		return old, nil
	}
	if len(hooks) > 0 {
		root = set(root, "hooks", object(hooks))
	} else {
		root = set(root, "hooks", nil)
	}
	var buf bytes.Buffer
	check(json.Indent(&buf, object(root), "", "  "))
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

func members(raw []byte) (out []member, err error) {
	if raw == nil {
		return nil, nil
	}
	if !json.Valid(raw) {
		return nil, fmt.Errorf("invalid JSON")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, fmt.Errorf("expected a JSON object")
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return nil, err
		}
		m := member{key: key.(string)}
		if err := d.Decode(&m.value); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

func get(list []member, key string) json.RawMessage {
	for _, m := range list {
		if m.key == key {
			return m.value
		}
	}
	return nil
}

// set replaces a key in place, appends it, or drops it when value is nil.
func set(list []member, key string, value json.RawMessage) []member {
	i := slices.IndexFunc(list, func(m member) bool { return m.key == key })
	switch {
	case value == nil && i >= 0:
		return slices.Delete(list, i, i+1)
	case value == nil:
		return list
	case i >= 0:
		list[i].value = value
		return list
	}
	return append(list, member{key, value})
}

func object(list []member) []byte {
	var parts [][]byte
	for _, m := range list {
		parts = append(parts, append(append(encode(m.key), ':'), m.value...))
	}
	return append(append([]byte("{"), bytes.Join(parts, []byte(","))...), '}')
}

func encode(v any) []byte {
	var buf bytes.Buffer
	e := json.NewEncoder(&buf)
	e.SetEscapeHTML(false)
	check(e.Encode(v))
	return bytes.TrimSpace(buf.Bytes())
}

// replace swaps a file in one step, following symlinks and keeping an existing file's mode.
func replace(path string, data []byte, mode os.FileMode) {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
		info, err := os.Stat(path)
		check(err)
		mode = info.Mode().Perm()
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".trace-")
	check(err)
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	check(err)
	check(f.Chmod(mode))
	check(f.Close())
	check(os.Rename(f.Name(), path))
}
