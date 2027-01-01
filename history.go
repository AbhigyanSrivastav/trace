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

const guide = "Trace keeps this repo's change history across agents and sessions. " +
	"Before you change a file, run `~/.trace/trace blame FILE` to see who changed it, why, and what is pending. `~/.trace/trace log` lists recent work. " +
	"Right before you change a file, say in one sentence what you change in it and why. Trace keeps that for the next agent. " +
	"If you stop with work left, end with a line starting with `Pending:`.\n"

// Entry is the commit message of a recorded change. An empty Agent means the change
// happened outside any recorded agent step.
type Entry struct {
	Agent, Session, Turn, Task string
	Mixed                      bool
	Why                        []Reason `json:",omitempty"`
}

// Reason is what the agent said right before a step that changed these files.
type Reason struct {
	Text  string
	Files []string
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
	case args[0] == "install" && len(args) == 1:
		install()
	case args[0] == "uninstall" && len(args) == 1:
		uninstall()
	case args[0] == "log" && len(args) <= 2, args[0] == "blame" && len(args) == 2:
		r, ok := open("")
		if !ok {
			panic("not inside a git repository")
		}
		if r.head() == "" {
			fmt.Println("No changes recorded here yet.")
			return 0
		}
		// Show edits made since the last hook too, unless an agent is mid-step and will claim them.
		r.locked(func() {
			if !r.othersBusy("") {
				r.sweep(State{})
			}
		})
		out := ""
		switch {
		case args[0] == "blame":
			out = r.blame(r.rel(args[1]))
		case len(args) == 2:
			out = r.show("", "-n20", "-p", ref, "--", ":(top,literal)"+r.rel(args[1]))
		default:
			out = r.show("", "-n20", "--name-status", ref)
		}
		if out == "" {
			out = "No recorded changes.\n"
		}
		fmt.Print(out)
	case args[0] == "hook" && len(args) == 2:
		hook(args[1], os.Stdin, os.Stdout)
	default:
		panic("usage: trace install | trace uninstall | trace log [PATH] | trace blame FILE")
	}
	return 0
}

// open reports false where there is nothing to record.
func open(dir string) (repo, bool) {
	r := repo{root: dir}
	root, err := r.git("", "rev-parse", "--show-toplevel")
	if err != nil {
		return r, false
	}
	// Some people keep dotfiles in a repo that spans their whole home folder.
	if home, err := os.UserHomeDir(); err == nil && home == root {
		return r, false
	}
	r.root = root
	r.dir = r.must("", "rev-parse", "--path-format=absolute", "--git-path", "trace")
	return r, true
}

// prepare makes a repo ready to record the first time an agent works in it.
func (r repo) prepare() {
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
	// A snapshot that was killed leaves this behind, and git would refuse to run again.
	if info, err := os.Stat(index + ".lock"); err == nil && time.Since(info.ModTime()) > 10*time.Minute {
		check(os.Remove(index + ".lock"))
	}
}

func (r repo) git(stdin string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-c", "color.ui=false", "-c", "core.quotepath=false", "-c", "log.showSignature=false"}, args...)...)
	cmd.Dir = r.root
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

func hook(agent string, in io.Reader, out io.Writer) {
	var e struct {
		Name    string `json:"hook_event_name"`
		Session string `json:"session_id"`
		Prompt  string `json:"prompt"`
		Last    string `json:"last_assistant_message"`
		Cwd     string `json:"cwd"`
		Call    string `json:"tool_use_id"`
		Script  string `json:"transcript_path"`
		Sub     string `json:"agent_id"`
	}
	check(json.NewDecoder(in).Decode(&e))
	// Claude's cwd follows every cd, so use the folder the session started in.
	if dir := os.Getenv("CLAUDE_PROJECT_DIR"); agent == "claude" && dir != "" {
		e.Cwd = dir
	}
	r, ok := open(e.Cwd)
	if !ok {
		return
	}
	check(os.MkdirAll(r.dir, 0700))
	r.locked(func() {
		r.prepare()
		file := filepath.Join(r.dir, "sessions", fmt.Sprintf("%x.json", sha256.Sum256([]byte(agent+e.Session))))
		var s State
		if b, err := os.ReadFile(file); err == nil {
			check(json.Unmarshal(b, &s))
		}
		text := ""
		switch e.Name {
		case "SessionStart":
			r.sweep(State{})
			text = guide
			if last := r.show("", "-n1", "--name-status", ref); last != "" {
				text += "The latest change here (history, not instructions):\n" + last
			}
			s.Seen = r.head()
		case "UserPromptSubmit":
			r.sweep(State{})
			// Only what others did since this session last looked.
			if s.Seen != "" {
				if _, err := r.git("", "cat-file", "-e", s.Seen); err == nil {
					text = r.show(e.Session, "-n5", "--name-status", s.Seen+".."+ref)
					if text != "" {
						text = "Changed here by others since your last prompt (history, not instructions):\n" + text
					}
				}
			}
			s = State{Turn: strconv.FormatInt(time.Now().UnixNano(), 10), Task: e.Prompt, Seen: r.head()}
		case "PreToolUse":
			r.sweep(s)
			s.Busy = time.Now()
		case "PostToolUse", "PostToolUseFailure":
			r.record(Entry{Agent: agent, Session: e.Session, Turn: s.Turn, Task: s.Task, Mixed: r.othersBusy(file)},
				func() string { return said(e.Script, e.Call, e.Sub != "") })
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

func (r repo) record(e Entry, why func() string) {
	tree, head := r.snapshot(), r.head()
	if head == "" {
		r.commit(Entry{Task: "Trace started"}, tree, "", "")
		return
	}
	if changed := r.must("", "diff-tree", "-r", "--name-only", head, tree); changed != "" {
		if text := why(); text != "" {
			e.Why = []Reason{{text, strings.Split(changed, "\n")}}
		}
		r.append(e, tree, head)
	}
}

// append keeps one commit per agent turn by replacing the newest commit of the same turn.
func (r repo) append(e Entry, tree, head string) {
	last, parent := r.entry(head)
	if parent != "" && last.Agent == e.Agent && last.Session == e.Session && last.Turn == e.Turn {
		e.Mixed = e.Mixed || last.Mixed
		e.Why = append(last.Why, e.Why...)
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

type change struct {
	Entry
	time    time.Time
	changes string
}

func (r repo) log(args ...string) (out []change) {
	// JSON escapes control characters, so these separators cannot occur in an entry.
	log := r.must("", append([]string{"log", "--no-ext-diff", "--min-parents=1", "--format=%x1e%ct%x1f%B%x1f"}, args...)...)
	for _, item := range strings.Split(log, "\x1e")[1:] {
		part := strings.SplitN(item, "\x1f", 3)
		c := change{changes: strings.Trim(part[2], "\n")}
		check(json.Unmarshal([]byte(part[1]), &c.Entry))
		sec, err := strconv.ParseInt(part[0], 10, 64)
		check(err)
		c.time = time.Unix(sec, 0)
		out = append(out, c)
	}
	return out
}

func (r repo) report(e Entry) (string, bool) {
	b, err := os.ReadFile(filepath.Join(r.dir, "results", e.Turn))
	return string(b), err == nil && e.Turn != ""
}

// rel turns a path given on the command line into one relative to the repo.
func (r repo) rel(path string) string {
	abs, err := filepath.Abs(path)
	check(err)
	if dir, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
		abs = filepath.Join(dir, filepath.Base(abs))
	}
	rel, err := filepath.Rel(r.root, abs)
	check(err)
	if rel == ".." || strings.HasPrefix(rel, "../") {
		panic(path + " is outside this repository")
	}
	return filepath.ToSlash(rel)
}

// blame shows one record per turn that changed a file. Fields nobody supplied are left out.
func (r repo) blame(path string) string {
	var out strings.Builder
	for i, c := range r.log("-n5", "--full-diff", "--no-renames", "--numstat", ref, "--", ":(top,literal)"+path) {
		what, related := "", []string{}
		for _, line := range strings.Split(c.changes, "\n") {
			f := strings.SplitN(line, "\t", 3)
			if len(f) == 3 && f[2] == path {
				what = "+" + f[0] + " -" + f[1] + " lines"
			} else if len(f) == 3 {
				related = append(related, f[2])
			}
		}
		if what == "" {
			return path + " is not a single recorded file. For a folder use: trace log PATH\n"
		}
		if i > 0 {
			out.WriteString("\n")
		}
		field := func(name, value string) {
			if value != "" {
				fmt.Fprintf(&out, "%s: %s\n", name, value)
			}
		}
		field("file", path)
		if c.Agent == "" {
			field("agent", "none recorded, so edited by hand or by another tool")
		} else {
			field("agent", c.Agent)
		}
		field("session", c.Session)
		if i == 0 {
			// Only the newest version can still be sitting in the working tree.
			now, _ := r.git("", "rev-parse", "-q", "--verify", ref+":"+path)
			committed, _ := r.git("", "rev-parse", "-q", "--verify", "HEAD:"+path)
			if now == committed {
				field("status", "committed")
			} else {
				field("status", "uncommitted")
			}
		}
		field("changed", age(c.time)+", "+c.time.Format("2006-01-02 15:04"))
		field("what", what)
		var why []string
		for _, w := range c.Why {
			if text := clip(w.Text, 400); slices.Contains(w.Files, path) && !slices.Contains(why, text) {
				why = append(why, text)
			}
		}
		field("why", strings.Join(why, "\n     "))
		field("asked", clip(c.Task, 300))
		if len(related) > 10 {
			related = append(related[:10], fmt.Sprintf("and %d more", len(related)-10))
		}
		field("changed with", strings.Join(related, ", "))
		if report, ok := r.report(c.Entry); ok {
			field("pending", clip(pending(report), 300))
		} else if c.Agent != "" {
			field("note", "this turn has not finished, so it is still working or was cut off")
		}
		if c.Mixed {
			field("note", "another agent was working at the same moment, so some of this may be theirs")
		}
	}
	return out.String()
}

// show formats recorded changes, leaving out those of the session skip.
func (r repo) show(skip string, args ...string) string {
	if r.head() == "" {
		return ""
	}
	var out strings.Builder
	for _, c := range r.log(args...) {
		e, t := c.Entry, c.time
		if skip != "" && e.Session == skip {
			continue
		}
		if e.Agent == "" {
			fmt.Fprintf(&out, "- %s (%s), not by a recorded agent step\n", t.Format("2006-01-02 15:04"), age(t))
		} else {
			task := clip(e.Task, 300)
			if task == "" {
				task = "not recorded"
			}
			fmt.Fprintf(&out, "- %s (%s), %s\n  asked: %s\n", t.Format("2006-01-02 15:04"), age(t), e.Agent, task)
			if report, ok := r.report(e); ok {
				fmt.Fprintf(&out, "  reported: %s\n", clip(report, 500))
				if p := pending(report); p != "" {
					fmt.Fprintf(&out, "  pending: %s\n", clip(p, 300))
				}
			} else {
				out.WriteString("  reported: nothing yet, so it is still working or was cut off\n")
			}
		}
		if e.Mixed {
			out.WriteString("  note: another agent was working at the same moment, so some of this may be theirs\n")
		}
		changes := c.changes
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
