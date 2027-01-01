package main

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
)

// Agents pay for every word printed here, so output is short unless they ask for more.

// An open task without activity for this long is called interrupted.
const idle = 30 * time.Minute

func session(agent string) string {
	if strings.Contains(strings.ToLower(agent), "codex") {
		return os.Getenv("CODEX_THREAD_ID")
	}
	return os.Getenv("CLAUDE_CODE_SESSION_ID")
}

func (r repo) start(e Entry, files []string, out io.Writer) {
	for i, f := range files {
		files[i] = r.rel(f)
	}
	r.prepare()
	r.sweep(r.history())
	history := r.history()
	e.Kind, e.Task, e.Session = "start", newID(), session(e.Agent)
	e.Planned = files
	r.commit(e)
	fmt.Fprintf(out, "task %s\n", e.Task)
	for _, t := range slices.Backward(tasks(history)) {
		if t.unfinished() {
			fmt.Fprintf(out, "unfinished: %s, %s. If you are continuing it: trace resume %s %s\n", t.ID, clip(t.prompt, 100), e.Agent, t.ID)
		}
	}
	for _, f := range files {
		if last, i := latest(history, f); i >= 0 {
			fmt.Fprintf(out, "%s: %s, %s. %s\n", f, who(last), age(last.time), last.Files[i].reason())
		}
	}
}

func latest(history []Entry, path string) (Entry, int) {
	for _, e := range slices.Backward(history) {
		if i := e.index(path); i >= 0 {
			return e, i
		}
	}
	return Entry{}, -1
}

func (e Entry) index(path string) int {
	return slices.IndexFunc(e.Files, func(f File) bool { return f.Path == path })
}

func (r repo) resume(agent, id string, out io.Writer) {
	e := Entry{Kind: "resume", Task: id, Agent: agent, Session: session(agent)}
	t := r.task(id)
	if t.open && time.Since(t.active) < idle && (e.Session == "" || e.Session != t.session) {
		fmt.Fprintf(out, "Note: %s was active on this %s.\n", t.agent, age(t.active))
	}
	r.sweep(r.history())
	r.print(out, r.task(id), true)
	r.commit(e)
	fmt.Fprintln(out, "Check the files before you continue, the record can be behind them.")
}

func (r repo) task(id string) *Task {
	r.prepare()
	all := tasks(r.history())
	var open []string
	for _, t := range all {
		if t.ID != "" && t.ID == id {
			return t
		}
		if t.open {
			open = append(open, t.ID+" ("+clip(t.prompt, 60)+")")
		}
	}
	panic(fmt.Sprintf("no task %q, run trace start first. Open tasks: %s", id, list(open, 5)))
}

// record adds file changes and their reasons to a task. Done also closes it.
func (r repo) record(e Entry, changes []string, out io.Writer) {
	t := r.task(e.Task)
	e.Agent, e.Session = t.agent, t.session
	for i := 0; i < len(changes); i += 3 {
		paths, what, why := []string{changes[i]}, changes[i+1], changes[i+2]
		if _, err := os.Lstat(changes[i]); err != nil {
			paths = strings.Split(changes[i], ",")
		}
		for _, p := range paths {
			rel := r.rel(strings.TrimSpace(p))
			r.own("add", "-A", "--", ":(top,literal)"+rel)
			found := false
			for _, f := range r.staged() {
				if f.Path == rel || rel == "." || strings.HasPrefix(f.Path, rel+"/") {
					found = true
					if e.index(f.Path) < 0 {
						f.What, f.Why = what, why
						e.Files = append(e.Files, f)
					}
				}
			}
			if !found {
				// A change that was already swept up is still worth explaining.
				e.Files = append(e.Files, File{Path: rel, What: what, Why: why})
			}
		}
	}
	r.commit(e)
	fmt.Fprintln(out, "ok")
	if files := r.changed(); len(files) > 0 {
		fmt.Fprintf(out, "changed but not recorded: %s\n", list(files, 10))
	}
}

// attach credits changes nobody recorded to the one open task they can belong to, and returns the rest.
func (r repo) attach(all []*Task) (unknown []string) {
	var open []*Task
	for _, t := range all {
		if t.open {
			open = append(open, t)
		}
	}
	for _, path := range r.changed() {
		owners := open
		if len(open) > 1 {
			owners = slices.DeleteFunc(slices.Clone(open), func(t *Task) bool { return !slices.Contains(t.planned, path) })
		}
		if len(owners) == 1 {
			owners[0].entries = append(owners[0].entries, Entry{Kind: "unrecorded", Files: []File{{Path: path}}})
		} else {
			unknown = append(unknown, path)
		}
	}
	return unknown
}

func (r repo) changed(specs ...string) (files []string) {
	args := append([]string{"status", "--porcelain", "--no-renames", "-uall", "--"}, specs...)
	for _, line := range strings.Split(r.own(args...), "\n") {
		if len(line) > 3 {
			files = append(files, line[3:])
		}
	}
	return files
}

// status prints unfinished tasks in full, then finished work in short.
func (r repo) status(id string, out io.Writer) {
	if id != "" && id != "all" {
		r.print(out, r.task(id), true)
		return
	}
	r.prepare()
	all := tasks(r.history())
	unknown := r.attach(all)
	// A task that ended without changing anything is only noise.
	all = slices.DeleteFunc(all, func(t *Task) bool { return !t.open && t.pending == "" && len(t.entries) == 0 })
	slices.Reverse(all)
	if len(all) == 0 {
		fmt.Fprintln(out, "No recorded work yet.")
	}
	shown, hidden := 0, 0
	for _, t := range all {
		if t.unfinished() {
			r.print(out, t, true)
		}
	}
	for _, t := range all {
		if t.unfinished() {
			continue
		}
		if shown == 5 && id == "" {
			hidden++
			continue
		}
		shown++
		r.print(out, t, false)
	}
	if hidden > 0 {
		fmt.Fprintf(out, "%d older: trace status all\n", hidden)
	}
	if len(unknown) > 0 {
		fmt.Fprintf(out, "changed but not recorded, author unknown: %s\n", list(unknown, 10))
	}
}

func (t Task) unfinished() bool { return t.ID != "" && (t.open || t.pending != "") }

func (t Task) state() string {
	switch {
	case t.open && time.Since(t.active) < idle:
		return "open"
	case t.open:
		return "interrupted"
	case t.pending != "":
		return "done, follow-up pending"
	}
	return "done"
}

// Child is the latest state of one file in a task.
type Child struct {
	File
	agent, state string
}

func (t Task) children() (out []Child) {
	index := func(path string) int {
		return slices.IndexFunc(out, func(c Child) bool { return c.Path == path })
	}
	for _, e := range t.entries {
		for _, f := range e.Files {
			c := Child{f, e.Agent, "done"}
			i := index(f.Path)
			if e.Kind == "unrecorded" {
				c.state = "in progress, not recorded"
				if t.state() != "open" {
					c.state = "interrupted, not recorded"
				}
				if i >= 0 {
					// Keep what is known about the part that was recorded.
					c.File, c.agent = out[i].File, out[i].agent
				}
			}
			if i >= 0 {
				out[i] = c
			} else {
				out = append(out, c)
			}
		}
	}
	if t.open {
		for _, path := range t.planned {
			if index(path) < 0 {
				out = append(out, Child{File{Path: path}, "", "not started"})
			}
		}
	}
	return out
}

func (r repo) print(out io.Writer, t *Task, full bool) {
	if t.ID == "" {
		fmt.Fprintf(out, "- %s, %s: %s\n", who(t.entries[0]), age(t.active), names(t.entries[0].Files))
		return
	}
	fmt.Fprintf(out, "- task %s [%s] %s, last active %s\n  prompt: %s\n", t.ID, t.state(), t.agent, age(t.active), clip(t.prompt, 300))
	if !full {
		return
	}
	fmt.Fprintf(out, "  plan: %s\n", clip(t.plan, 300))
	if t.pending != "" {
		fmt.Fprintf(out, "  pending: %s\n", clip(t.pending, 300))
	}
	children := t.children()
	for _, c := range children[:min(len(children), 30)] {
		by := ""
		if c.agent != "" {
			by = " " + c.agent + ":"
		}
		fmt.Fprintf(out, "  * %s [%s]%s %s\n", c.name(), c.state, by, c.reason())
	}
	if n := len(children) - 30; n > 0 {
		fmt.Fprintf(out, "  and %d more files\n", n)
	}
}

func (r repo) blame(path string, out io.Writer) {
	r.prepare()
	history := r.history()
	rel, n, commit := r.rel(path), 0, ""
	all := tasks(history)
	field := func(name, value string) {
		if value != "" {
			fmt.Fprintf(out, "%s: %s\n", name, value)
		}
	}
	if len(r.changed(":(top,literal)"+rel)) > 0 {
		fmt.Fprintf(out, "%s has newer changes that are not recorded. trace log %s shows them.\n\n", rel, rel)
	}
	for _, e := range slices.Backward(history) {
		i := e.index(rel)
		if i < 0 || n == 3 {
			continue
		}
		if n > 0 {
			fmt.Fprintln(out)
		}
		field("file", rel)
		field("agent", who(e))
		field("session", e.Session[:min(len(e.Session), 8)])
		// A version that was never committed itself is part of the commit that came after it.
		if c := r.committed(rel, r.blob(e.commit, rel)); c != "" {
			commit = c
		}
		if commit == "" {
			field("status", "uncommitted")
		} else {
			field("status", "committed in "+commit)
		}
		n++
		field("changed", age(e.time))
		switch f := e.Files[i]; f.Added {
		case "":
			field("lines", "nothing new since the entry before it")
		case "-":
			field("lines", "binary")
		default:
			field("lines", "+"+f.Added+" -"+f.Removed)
		}
		field("what", e.Files[i].What)
		field("why", e.Files[i].Why)
		if j := slices.IndexFunc(all, func(t *Task) bool { return e.Task != "" && t.ID == e.Task }); j >= 0 {
			t, with := all[j], []string{}
			for _, other := range t.entries {
				for _, f := range other.Files {
					if f.Path != rel && !slices.Contains(with, f.Path) {
						with = append(with, f.Path)
					}
				}
			}
			field("related", list(with, 10))
			field("task", t.ID+" ["+t.state()+"] "+clip(t.prompt, 200))
			field("pending", clip(t.pending, 200))
		}
	}
	if n == 0 {
		fmt.Fprintln(out, "No recorded changes to "+rel+".")
	}
}

// log shows the diffs of the last recorded changes to a file or folder.
func (r repo) log(path string, out io.Writer) {
	r.prepare()
	rel, n := r.rel(path), 0
	spec := ":(top,literal)" + rel
	if files := r.changed(spec); len(files) > 0 {
		fmt.Fprintln(out, "not recorded yet, so it may be half finished:")
		if diff := r.own("diff", "--no-ext-diff", "--no-renames", "--", spec); diff != "" {
			fmt.Fprintln(out, diff)
		}
		for _, f := range files {
			if _, err := r.run(true, "", "ls-files", "--error-unmatch", "--", ":(top,literal)"+f); err != nil {
				fmt.Fprintln(out, "new file, read it directly: "+f)
			}
		}
	}
	for _, e := range slices.Backward(r.history()) {
		i := slices.IndexFunc(e.Files, func(f File) bool {
			return rel == "." || f.Path == rel || strings.HasPrefix(f.Path, rel+"/")
		})
		if i < 0 || n == 5 {
			continue
		}
		n++
		fmt.Fprintf(out, "%s, %s. %s\n", who(e), age(e.time), e.Files[i].reason())
		fmt.Fprintln(out, r.own("show", "--format=", "--no-ext-diff", "--no-renames", e.commit, "--", spec))
	}
	if n == 0 {
		fmt.Fprintln(out, "No recorded changes to "+rel+".")
	}
}

func who(e Entry) string {
	switch {
	case e.Kind != "unrecorded":
		return e.Agent
	case len(e.Maybe) == 1:
		return "not recorded, probably from task " + e.Maybe[0]
	case len(e.Maybe) > 1:
		return "not recorded, author unknown, while these tasks were open: " + strings.Join(e.Maybe, ", ")
	}
	return "not recorded, author unknown"
}

func (f File) reason() string {
	if f.Why == "" {
		return ""
	}
	return clip(f.What, 200) + ". Why: " + clip(f.Why, 300)
}

func (f File) name() string {
	if f.Added == "" || f.Added == "-" {
		return f.Path
	}
	return f.Path + " (+" + f.Added + " -" + f.Removed + ")"
}

func names(files []File) string {
	var out []string
	for _, f := range files {
		out = append(out, f.name())
	}
	return list(out, 10)
}

func list(items []string, n int) string {
	if len(items) > n {
		return strings.Join(items[:n], ", ") + fmt.Sprintf(" and %d more", len(items)-n)
	}
	return strings.Join(items, ", ")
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
