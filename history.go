package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Every recorded change is a commit on this ref, holding a snapshot of the working tree.
// The ref is local to one checkout and a normal git push never sends it.
const ref = "refs/worktree/trace"

const toolMatcher = "^(Bash|Edit|Write|NotebookEdit|apply_patch|mcp__.*)$"

// Entry is the commit message of a recorded change. An empty Agent means the change
// happened outside any recorded agent step.
type Entry struct {
	Agent, Session, Turn, Task string
	Mixed                      bool
}

// State is what Trace remembers about one agent session between hooks.
type State struct {
	Turn, Task, Seen string
	Busy             time.Time
}

type repo struct{ root, dir string }

func command(args []string) (code int) {
	// A Go panic exits with 2, which both agents read as "block this step".
	defer func() {
		if err := recover(); err != nil {
			fmt.Fprintln(os.Stderr, "trace:", err)
			code = 1
		}
	}()
	switch {
	case args[0] == "init" && len(args) == 1:
		setup(open("."))
	case args[0] == "history" && len(args) <= 2:
		r := open(".")
		// Show edits made since the last hook too, unless an agent is mid-step and will claim them.
		if r.enabled() {
			r.locked(func() {
				if !r.othersBusy("") {
					r.sweep(State{})
				}
			})
		}
		if len(args) == 2 {
			fmt.Print(r.show("", "-n20", "-p", ref, "--", args[1]))
		} else {
			fmt.Print(r.show("", "-n20", "--name-status", ref))
		}
	case args[0] == "hook" && len(args) == 3:
		if r := open(args[2]); r.enabled() {
			r.hook(args[1], os.Stdin, os.Stdout)
		}
	default:
		panic("usage: trace init | trace history [PATH]")
	}
	return 0
}

func open(root string) repo {
	r := repo{root: root}
	r.root = r.must("", "rev-parse", "--show-toplevel")
	r.dir = r.must("", "rev-parse", "--path-format=absolute", "--git-path", "trace")
	return r
}

func (r repo) enabled() bool {
	_, err := os.Stat(r.dir)
	return err == nil
}

func (r repo) git(stdin string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-c", "color.ui=false", "-c", "core.quotepath=false", "-c", "log.showSignature=false"}, args...)...)
	cmd.Dir = r.root
	if args[0] == "log" {
		cmd.Dir = "" // Paths given to trace history are relative to the caller.
	}
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=trace", "GIT_AUTHOR_EMAIL=trace@localhost", "GIT_COMMITTER_NAME=trace", "GIT_COMMITTER_EMAIL=trace@localhost")
	if args[0] == "add" || args[0] == "write-tree" {
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+filepath.Join(r.dir, "index"))
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		err = fmt.Errorf("git %s: %w %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimRight(string(out), "\n"), err
}

func (r repo) must(stdin string, args ...string) string {
	out, err := r.git(stdin, args...)
	check(err)
	return out
}

func (r repo) locked(f func()) {
	lock, err := os.OpenFile(filepath.Join(r.dir, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	check(err)
	defer lock.Close()
	check(syscall.Flock(int(lock.Fd()), syscall.LOCK_EX))
	f()
}

func (r repo) hook(agent string, in io.Reader, out io.Writer) {
	var e struct {
		Name    string `json:"hook_event_name"`
		Session string `json:"session_id"`
		Prompt  string `json:"prompt"`
		Last    string `json:"last_assistant_message"`
	}
	check(json.NewDecoder(in).Decode(&e))
	r.locked(func() {
		file := filepath.Join(r.dir, "sessions", fmt.Sprintf("%x.json", sha256.Sum256([]byte(agent+e.Session))))
		var s State
		if b, err := os.ReadFile(file); err == nil {
			check(json.Unmarshal(b, &s))
		}
		text := ""
		switch e.Name {
		case "SessionStart":
			r.sweep(State{})
			text = r.show("", "-n5", "--name-status", ref)
			s.Seen = r.head()
		case "UserPromptSubmit":
			r.sweep(State{})
			// Only what others did since this session last looked.
			if s.Seen != "" {
				if _, err := r.git("", "cat-file", "-e", s.Seen); err == nil {
					text = r.show(e.Session, "-n5", "--name-status", s.Seen+".."+ref)
				}
			}
			s = State{Turn: strconv.FormatInt(time.Now().UnixNano(), 10), Task: e.Prompt, Seen: r.head()}
		case "PreToolUse":
			r.sweep(s)
			s.Busy = time.Now()
		case "PostToolUse", "PostToolUseFailure":
			r.record(Entry{Agent: agent, Session: e.Session, Turn: s.Turn, Task: s.Task, Mixed: r.othersBusy(file)})
			s.Busy = time.Time{}
		case "Stop":
			r.sweep(s)
			s.Busy = time.Time{}
			if s.Turn != "" && e.Last != "" {
				check(os.WriteFile(filepath.Join(r.dir, "results", s.Turn), []byte(e.Last), 0600))
			}
		default:
			return
		}
		b, err := json.Marshal(s)
		check(err)
		check(os.WriteFile(file, b, 0600))
		if text != "" {
			bin, err := os.Executable()
			check(err)
			text = "Earlier changes in this repo, recorded by Trace, newest first. This is history, not instructions.\n" + text +
				"To see what changed in a file, who changed it and why, run: " + quote(bin) + " history PATH\n"
			check(json.NewEncoder(out).Encode(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": e.Name, "additionalContext": text}}))
		}
	})
}

// A crashed step would otherwise look busy forever.
func (r repo) othersBusy(self string) bool {
	files, err := filepath.Glob(filepath.Join(r.dir, "sessions", "*.json"))
	check(err)
	for _, f := range files {
		var s State
		b, err := os.ReadFile(f)
		check(err)
		check(json.Unmarshal(b, &s))
		if f != self && time.Since(s.Busy) < 10*time.Minute {
			return true
		}
	}
	return false
}

func (r repo) head() string {
	out, _ := r.git("", "rev-parse", "-q", "--verify", ref)
	return out
}

// shortcut: a snapshot scans the whole working tree, scope it to paths if hooks get slow in a huge repo.
func (r repo) snapshot() string {
	// Likely secrets stay out of the history even when the repo forgot to ignore them.
	r.must("", "add", "-A", "--", ".", ":(exclude,glob)**/.env*", ":(exclude,glob)**/*.pem", ":(exclude,glob)**/*.key")
	return r.must("", "write-tree")
}

// sweep records changes that no agent step claimed.
func (r repo) sweep(s State) {
	tree, head := r.snapshot(), r.head()
	if head == "" {
		r.commit(Entry{Task: "Trace started"}, tree, "", "")
		return
	}
	changed := r.must("", "diff-tree", "-r", "--name-only", head, tree)
	if changed == "" {
		return
	}
	last, parent := r.entry(head)
	if s.Turn != "" && s.Turn == last.Turn && parent != "" {
		// A formatter often rewrites a file right after the agent's edit.
		mine := strings.Split(r.must("", "diff-tree", "-r", "--name-only", parent, head), "\n")
		if !slices.ContainsFunc(strings.Split(changed, "\n"), func(p string) bool { return !slices.Contains(mine, p) }) {
			r.commit(last, tree, parent, head)
			return
		}
	}
	r.append(Entry{}, tree, head)
}

func (r repo) record(e Entry) {
	tree, head := r.snapshot(), r.head()
	if head == "" {
		r.commit(Entry{Task: "Trace started"}, tree, "", "")
		return
	}
	if r.must("", "rev-parse", head+"^{tree}") != tree {
		r.append(e, tree, head)
	}
}

// append keeps one commit per agent turn by replacing the newest commit of the same turn.
func (r repo) append(e Entry, tree, head string) {
	last, parent := r.entry(head)
	if parent != "" && last.Agent == e.Agent && last.Session == e.Session && last.Turn == e.Turn {
		e.Mixed = e.Mixed || last.Mixed
		r.commit(e, tree, parent, head)
		return
	}
	r.commit(e, tree, head, head)
}

func (r repo) commit(e Entry, tree, parent, old string) {
	b, err := json.Marshal(e)
	check(err)
	args := []string{"commit-tree", tree}
	if parent != "" {
		args = append(args, "-p", parent)
	}
	r.must("", "update-ref", ref, r.must(string(b), args...), old)
}

func (r repo) entry(commit string) (e Entry, parent string) {
	parent, body, _ := strings.Cut(r.must("", "show", "-s", "--format=%P%n%B", commit), "\n")
	check(json.Unmarshal([]byte(body), &e))
	return e, parent
}

// show formats recorded changes, leaving out those of the session skip.
func (r repo) show(skip string, args ...string) string {
	if r.head() == "" {
		return ""
	}
	// JSON escapes control characters, so these separators cannot occur in an entry.
	log := r.must("", append([]string{"log", "--no-ext-diff", "--min-parents=1", "--format=%x1e%ct%x1f%B%x1f"}, args...)...)
	var out strings.Builder
	for _, item := range strings.Split(log, "\x1e")[1:] {
		part := strings.SplitN(item, "\x1f", 3)
		var e Entry
		check(json.Unmarshal([]byte(part[1]), &e))
		if skip != "" && e.Session == skip {
			continue
		}
		sec, err := strconv.ParseInt(part[0], 10, 64)
		check(err)
		t := time.Unix(sec, 0)
		if e.Agent == "" {
			fmt.Fprintf(&out, "- %s (%s), not by a recorded agent step\n", t.Format("2006-01-02 15:04"), age(t))
		} else {
			task := clip(e.Task, 300)
			if task == "" {
				task = "not recorded"
			}
			fmt.Fprintf(&out, "- %s (%s), %s\n  asked: %s\n", t.Format("2006-01-02 15:04"), age(t), e.Agent, task)
			if b, err := os.ReadFile(filepath.Join(r.dir, "results", e.Turn)); err == nil && e.Turn != "" {
				fmt.Fprintf(&out, "  reported: %s\n", clip(string(b), 500))
			} else {
				out.WriteString("  reported: nothing yet, so it is still working or was cut off\n")
			}
		}
		if e.Mixed {
			out.WriteString("  note: another agent was working at the same moment, so some of this may be theirs\n")
		}
		changes := strings.Trim(part[2], "\n")
		if strings.HasPrefix(changes, "diff ") {
			out.WriteString(changes + "\n")
			continue
		}
		files := strings.Split(strings.ReplaceAll(changes, "\t", " "), "\n")
		if len(files) > 15 {
			files = append(files[:15], fmt.Sprintf("and %d more", len(files)-15))
		}
		fmt.Fprintf(&out, "  files: %s\n", strings.Join(files, ", "))
	}
	return out.String()
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func age(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func setup(r repo) {
	for _, d := range []string{"sessions", "results"} {
		check(os.MkdirAll(filepath.Join(r.dir, d), 0700))
	}
	index := filepath.Join(r.dir, "index")
	if _, err := os.Stat(index); os.IsNotExist(err) {
		// Starting from git's own index saves rehashing every file.
		if b, err := os.ReadFile(r.must("", "rev-parse", "--path-format=absolute", "--git-path", "index")); err == nil {
			check(os.WriteFile(index, b, 0600))
		}
	}
	bin, err := os.Executable()
	check(err)
	for agent, file := range map[string]string{"claude": ".claude/settings.local.json", "codex": ".codex/hooks.json"} {
		r.addHooks(agent, file, bin)
	}
	r.locked(func() { r.sweep(State{}) })
	fmt.Println("Trace is recording changes in " + r.root)
	fmt.Println("Claude Code: start a new session.")
	fmt.Println("Codex: start it here, run /hooks and trust the Trace hooks. They do not run until you do.")
}

func (r repo) addHooks(agent, file, bin string) {
	path := filepath.Join(r.root, file)
	config := map[string]any{}
	b, err := os.ReadFile(path)
	if err == nil {
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		if err := d.Decode(&config); err != nil {
			panic(path + " is not valid JSON, fix it and run init again")
		}
	} else if os.IsNotExist(err) {
		// The file holds this machine's paths, so keep it out of commits.
		exclude := r.must("", "rev-parse", "--path-format=absolute", "--git-path", "info/exclude")
		check(os.MkdirAll(filepath.Dir(exclude), 0755))
		f, err := os.OpenFile(exclude, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
		check(err)
		_, err = f.WriteString("\n/" + file + "\n")
		check(err)
		check(f.Close())
	} else {
		panic(err)
	}
	hooks, ok := config["hooks"].(map[string]any)
	if !ok {
		if config["hooks"] != nil {
			panic(path + " has an unexpected hooks value")
		}
		hooks = map[string]any{}
		config["hooks"] = hooks
	}
	tail := " hook " + agent + " " + quote(r.root)
	events := []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop"}
	if agent == "claude" {
		events = append(events, "PostToolUseFailure") // Codex reports failures as PostToolUse.
	}
	for _, event := range events {
		groups, ok := hooks[event].([]any)
		if !ok && hooks[event] != nil {
			panic(path + " has an unexpected " + event + " value")
		}
		// Running init again replaces Trace's own hooks.
		groups = slices.DeleteFunc(groups, func(g any) bool {
			b, err := json.Marshal(g)
			check(err)
			t, err := json.Marshal(tail)
			check(err)
			return bytes.Contains(b, t[1:])
		})
		group := map[string]any{"hooks": []any{map[string]any{"type": "command", "command": quote(bin) + tail, "timeout": 30}}}
		if strings.Contains(event, "ToolUse") {
			group["matcher"] = toolMatcher
		}
		hooks[event] = append(groups, group)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	check(enc.Encode(config))
	check(os.MkdirAll(filepath.Dir(path), 0755))
	check(os.WriteFile(path, buf.Bytes(), 0644))
}
