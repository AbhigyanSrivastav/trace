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
	opened string // The start entry just before it, if that opened its task.
	time   time.Time
}

type File struct {
	Path, Added, Removed string
	What, Why            string `json:",omitempty"`

	later string // The task that recorded this file after nobody had recorded this change.
}

func open() repo {
	if _, err := exec.LookPath("git"); err != nil {
		fail("git is not installed or not on PATH")
	}
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		fail("not inside a git repository")
	}
	root := filepath.FromSlash(strings.TrimRight(string(out), "\r\n"))
	if home, err := os.UserHomeDir(); err == nil && home == root {
		fail("this repository is your whole home folder, and Trace does not record that")
	}
	return repo{root, filepath.Join(root, ".trace")}
}

func (r repo) exists() bool {
	_, err := r.run(true, "", "rev-parse", "-q", "--verify", "HEAD")
	return err == nil
}

func (r repo) locked(f func()) {
	check(os.MkdirAll(r.dir, 0700))
	check(os.WriteFile(filepath.Join(r.dir, ".gitignore"), []byte("*\n"), 0600))
	file, err := os.OpenFile(filepath.Join(r.dir, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	check(err)
	defer file.Close()
	check(lock(file))
	f()
}

// run calls git on the user's repo when own is false, and on Trace's when it is true.
func (r repo) run(own bool, stdin string, args ...string) (string, error) {
	base := []string{"-c", "color.ui=false", "-c", "core.quotepath=false"}
	if own {
		base = append(base, "--git-dir="+filepath.Join(r.dir, "git"), "--work-tree="+r.root,
			"-c", "commit.gpgsign=false", "-c", "core.hooksPath="+filepath.Join(r.dir, "git", "no-hooks"), "-c", "core.fsmonitor=false", "-c", "advice.addEmbeddedRepo=false",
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

// prepare creates the history on first use.
func (r repo) prepare() {
	first := !r.exists()
	if first {
		format, err := r.run(false, "", "rev-parse", "--show-object-format")
		check(err)
		r.own("init", "-q", "--object-format="+format)
		// File contents must get the same IDs here as in the user's repo.
		for _, key := range []string{"core.autocrlf", "core.eol", "core.filemode", "core.excludesFile"} {
			if value, err := r.run(false, "", "config", "--get", key); err == nil {
				r.own("config", key, value)
			}
		}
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
	if !first {
		return
	}
	// Begin at the user's last commit, so that changes made since then show up as not recorded.
	_, err := r.run(true, "", "-c", "protocol.file.allow=always", "fetch", "-q", "--no-tags", "--depth=1", "file://"+filepath.ToSlash(r.root), "HEAD")
	if err == nil {
		_, err = r.run(true, "", "read-tree", "FETCH_HEAD")
	}
	if err != nil {
		// There is no commit yet, so every file counts as a change. Storing their contents here is only
		// for speed: this setting makes git write one pack instead of many files.
		r.own("-c", "core.bigFileThreshold=1", "add", "-A")
		r.own("read-tree", "--empty")
	}
	r.commit(Entry{Kind: "baseline"})
}

func (r repo) commit(e Entry) {
	b, err := json.Marshal(e)
	check(err)
	_, err = r.run(true, string(b), "commit", "-q", "--allow-empty", "--no-verify", "--cleanup=verbatim", "-F", "-")
	check(err)
}

// begin opens a task and leaves staged changes for the record that explains them.
func (r repo) begin(e Entry) {
	b, err := json.Marshal(e)
	check(err)
	id, err := r.run(true, string(b), "commit-tree", r.own("rev-parse", "HEAD^{tree}"), "-p", "HEAD")
	check(err)
	r.own("update-ref", "HEAD", id)
}

// patch is the diff of a record. Until v0.1.6, a record that opened its own task had it in the start entry.
func (r repo) patch(e Entry, color string, specs ...string) string {
	args := []string{"show", "--format=", color, "--no-ext-diff", "--no-renames"}
	diff := r.own(append(append(slices.Clone(args), e.commit, "--"), specs...)...)
	if diff == "" && e.opened != "" {
		diff = r.own(append(append(slices.Clone(args), e.opened, "--"), specs...)...)
	}
	return diff
}

// unquote undoes the quotes that git puts around a file name with special characters.
func unquote(path string) string {
	if name, err := strconv.Unquote(path); err == nil && strings.HasPrefix(path, `"`) {
		return name
	}
	return path
}

// staged lists what the next commit in Trace's repo will contain.
func (r repo) staged() (files []File) {
	for _, line := range strings.Split(r.own("diff", "--cached", "--no-renames", "--no-ext-diff", "--numstat"), "\n") {
		if f := strings.SplitN(line, "\t", 3); len(f) == 3 {
			files = append(files, File{Path: unquote(f[2]), Added: f[0], Removed: f[1]})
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
		for i := range e.Files {
			e.Files[i].Path = unquote(e.Files[i].Path) // Until v0.1.6, some were stored with git's quotes.
		}
		if n := len(out); n > 0 && out[n-1].Kind == "start" && out[n-1].Task == e.Task && len(e.Files) > 0 {
			e.opened = out[n-1].commit
		}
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
	agent, session string   // Whoever started or last resumed it.
	replaced       []string // Sessions that had it before.
	entries        []Entry
	open           bool
	active         time.Time
}

// tasks groups the history, most recently active last.
func tasks(history []Entry) (out []*Task) {
	recorded := map[string]string{} // The next task to record each file.
	for _, e := range slices.Backward(history) {
		for i, f := range e.Files {
			if e.Kind == "unrecorded" {
				e.Files[i].later = recorded[f.Path]
			} else {
				recorded[f.Path] = e.Task
			}
		}
	}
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
			if t.session != "" && t.session != e.Session {
				t.replaced = append(t.replaced, t.session)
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
			abs = real + strings.TrimPrefix(abs, strings.TrimSuffix(dir, string(filepath.Separator)))
			break
		}
	}
	rel, err := filepath.Rel(r.root, abs)
	rel = filepath.ToSlash(rel)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		fail("%s is outside this repository", path)
	}
	return rel
}
