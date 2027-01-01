package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The history is a second git repo in .trace, which ignores itself. It has its own objects and
// index, so the user's repo is never touched. Codex's sandbox cannot write inside .git.
type repo struct{ root, dir string }

// Entry is the commit message of one step in the history.
type Entry struct {
	Kind    string   // baseline, start, resume, record, done or unrecorded
	Task    string   `json:",omitempty"`
	Agent   string   `json:",omitempty"`
	Session string   `json:",omitempty"`
	Prompt  string   `json:",omitempty"`
	Plan    string   `json:",omitempty"`
	Planned []string `json:",omitempty"` // Files the agent expects to change.
	Pending string   `json:",omitempty"`
	Files   []File   `json:",omitempty"`
	Maybe   []string `json:",omitempty"` // Tasks open when an unrecorded change was found.

	commit string
	time   time.Time
}

type File struct {
	Path, Added, Removed string
	What, Why            string `json:",omitempty"`
}

func open() repo {
	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	out, err := cmd.Output()
	if err != nil {
		panic("not inside a git repository")
	}
	root := strings.TrimRight(string(out), "\n")
	if home, err := os.UserHomeDir(); err == nil && home == root {
		panic("the home folder is a git repository, and Trace does not record all of it")
	}
	r := repo{root, filepath.Join(root, ".trace")}
	check(os.MkdirAll(r.dir, 0700))
	check(os.WriteFile(filepath.Join(r.dir, ".gitignore"), []byte("*\n"), 0600))
	return r
}

func (r repo) locked(f func()) {
	lock, err := os.OpenFile(filepath.Join(r.dir, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	check(err)
	defer lock.Close()
	check(syscall.Flock(int(lock.Fd()), syscall.LOCK_EX))
	f()
}

// run calls git on the user's repo when own is false, and on Trace's when it is true.
func (r repo) run(own bool, stdin string, args ...string) (string, error) {
	base := []string{"-c", "color.ui=false", "-c", "core.quotepath=false"}
	if own {
		base = append(base, "--git-dir="+filepath.Join(r.dir, "git"), "--work-tree="+r.root,
			"-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "advice.addEmbeddedRepo=false",
			"-c", "log.showSignature=false", "-c", "user.name=trace", "-c", "user.email=trace@localhost")
	}
	cmd := exec.Command("git", append(base, args...)...)
	cmd.Dir = r.root
	cmd.Stdin = strings.NewReader(stdin)
	// Git sets variables such as GIT_INDEX_FILE for its hooks, and they would redirect these calls.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "GIT_") })
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		err = fmt.Errorf("git %s: %s", strings.Join(args[:min(len(args), 3)], " "), strings.TrimSpace(stderr.String()))
	}
	return strings.TrimRight(string(out), "\n"), err
}

func (r repo) own(args ...string) string {
	out, err := r.run(true, "", args...)
	check(err)
	return out
}

// prepare creates the history on first use. It reports whether it did.
func (r repo) prepare() bool {
	first := false
	if _, err := r.run(true, "", "rev-parse", "-q", "--verify", "HEAD"); err != nil {
		r.own("init", "-q")
		first = true
	}
	// Likely secrets stay out even when the repo forgot to ignore them.
	ignore := "/.trace/\n.env\n.env.*\n*.pem\n*.key\n"
	if path, err := r.run(false, "", "rev-parse", "--path-format=absolute", "--git-path", "info/exclude"); err == nil {
		if b, err := os.ReadFile(path); err == nil {
			ignore = string(b) + "\n" + ignore
		}
	}
	check(os.MkdirAll(filepath.Join(r.dir, "git", "info"), 0700))
	check(os.WriteFile(filepath.Join(r.dir, "git", "info", "exclude"), []byte(ignore), 0600))
	if first {
		// This setting makes git write one pack instead of a file per file, which is far faster.
		r.own("-c", "core.bigFileThreshold=1", "add", "-A")
		r.commit(Entry{Kind: "baseline"})
	}
	return first
}

func (r repo) commit(e Entry) {
	b, err := json.Marshal(e)
	check(err)
	_, err = r.run(true, string(b), "commit", "-q", "--allow-empty", "--no-verify", "--cleanup=verbatim", "-F", "-")
	check(err)
}

// staged lists what the next commit in Trace's repo will contain.
func (r repo) staged() (files []File) {
	for _, line := range strings.Split(r.own("diff", "--cached", "--no-renames", "--no-ext-diff", "--numstat"), "\n") {
		if f := strings.SplitN(line, "\t", 3); len(f) == 3 {
			files = append(files, File{Path: f[2], Added: f[0], Removed: f[1]})
		}
	}
	return files
}

// sweep keeps changes that nobody recorded apart from the work that comes next.
func (r repo) sweep(history []Entry) {
	r.own("add", "-A")
	if files := r.staged(); len(files) > 0 {
		e := Entry{Kind: "unrecorded", Files: files}
		for _, t := range tasks(history) {
			if t.open {
				e.Maybe = append(e.Maybe, t.ID)
			}
		}
		r.commit(e)
	}
}

// history returns all entries, oldest first.
// shortcut: every command reads the whole history, add a cache if thousands of entries make it slow.
func (r repo) history() (out []Entry) {
	// JSON escapes control characters, so these separators cannot occur in an entry.
	for _, item := range strings.Split(r.own("log", "--reverse", "--format=%x1e%H%x1f%ct%x1f%B"), "\x1e")[1:] {
		part := strings.SplitN(item, "\x1f", 3)
		var e Entry
		check(json.Unmarshal([]byte(part[2]), &e))
		sec, err := strconv.ParseInt(part[1], 10, 64)
		check(err)
		e.commit, e.time = part[0], time.Unix(sec, 0)
		out = append(out, e)
	}
	return out
}

// Task is what the user asked for. Its entries are the file changes made for it, by any agent.
// An empty ID holds changes of unknown origin.
type Task struct {
	ID             string
	commit         string // Of the entry that started it.
	prompt, plan   string
	planned        []string
	pending        string
	agent, session string // Whoever started or last resumed it.
	entries        []Entry
	open           bool
	active         time.Time
}

// tasks groups the history, most recently active last.
func tasks(history []Entry) (out []*Task) {
	byID := map[string]*Task{}
	for _, e := range history {
		t := byID[e.Task]
		switch e.Kind {
		case "start", "resume":
			if e.Kind == "start" {
				t = &Task{ID: e.Task, commit: e.commit, prompt: e.Prompt, plan: e.Plan, planned: e.Planned, pending: e.Pending}
				byID[t.ID] = t
				out = append(out, t)
			}
			if e.Kind == "resume" {
				for _, old := range out {
					// The agent first started a new task, then saw that it was continuing this one.
					if old != t && e.Session != "" && old.session == e.Session && len(old.entries) == 0 && old.pending == "" {
						old.open = false
					}
				}
			}
			t.agent, t.session, t.open = e.Agent, e.Session, true
		case "record", "done":
			t.open = e.Kind == "record"
			if e.Kind == "done" || e.Pending != "" {
				t.pending = e.Pending
			}
			if len(e.Files) > 0 {
				t.entries = append(t.entries, e)
			}
		case "unrecorded":
			if len(e.Maybe) == 1 {
				// Finding a leftover change later does not make its task active again.
				t = byID[e.Maybe[0]]
				t.entries = append(t.entries, e)
				continue
			}
			t = &Task{entries: []Entry{e}}
			out = append(out, t)
		default:
			continue
		}
		t.active = e.time
	}
	slices.SortStableFunc(out, func(a, b *Task) int { return a.active.Compare(b.active) })
	return out
}

func newID() string {
	b := make([]byte, 3)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// rel turns a path given on the command line into one relative to the repo.
func (r repo) rel(path string) string {
	abs, err := filepath.Abs(path)
	check(err)
	// Git reports the real path of the repo. The file and its folders may not exist yet.
	for dir := filepath.Dir(abs); ; dir = filepath.Dir(dir) {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			abs = real + strings.TrimPrefix(abs, strings.TrimSuffix(dir, "/"))
			break
		}
	}
	rel, err := filepath.Rel(r.root, abs)
	check(err)
	if rel == ".." || strings.HasPrefix(rel, "../") {
		panic(path + " is outside this repository")
	}
	return filepath.ToSlash(rel)
}
