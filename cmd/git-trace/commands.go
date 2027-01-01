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

// identity finds out who is running the command, and in which session.
// shortcut: an agent started by another agent inherits its variables, and Codex wins. Use --agent there.
func (r repo) identity(agent string) (name, session string) {
	codex, claude := os.Getenv("CODEX_THREAD_ID"), os.Getenv("CLAUDE_CODE_SESSION_ID")
	switch {
	case strings.HasPrefix(strings.ToLower(agent), "codex"):
		return agent, codex
	case strings.HasPrefix(strings.ToLower(agent), "claude"):
		return agent, claude
	case agent != "":
		return agent, ""
	case codex != "" || os.Getenv("CODEX_SANDBOX") != "":
		return "codex", codex
	case claude != "" || os.Getenv("CLAUDECODE") != "":
		return "claude-code", claude
	}
	if name, err := r.run(false, "", "config", "--get", "user.name"); err == nil && name != "" {
		return name, ""
	}
	return "someone", ""
}

func (r repo) start(o options, out io.Writer) {
	for i, f := range o.args {
		o.args[i] = r.rel(f)
	}
	r.sweep(r.history())
	history := r.history()
	e := Entry{Kind: "start", Task: newID(), Prompt: o.messages[0], Pending: o.pending, Planned: o.args}
	if len(o.messages) == 2 {
		e.Plan = o.messages[1]
	}
	e.Agent, e.Session = r.identity(o.agent)
	r.commit(e)
	fmt.Fprintf(out, "task %s\n", e.Task)
	for _, t := range slices.Backward(tasks(history)) {
		if t.unfinished() {
			fmt.Fprintf(out, "unfinished: %s, %s, %s. To continue it instead: git trace resume %s\n", t.ID, t.agent, clip(t.prompt, 100), t.ID)
		}
	}
	for _, f := range o.args {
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

func (r repo) resume(o options, out io.Writer) {
	var t *Task
	if all := tasks(r.history()); o.task != "" {
		t = find(all, o.task)
	} else {
		for _, each := range all {
			if each.unfinished() {
				t = each
			}
		}
		if t == nil {
			fail("nothing is unfinished. git trace status --all lists finished tasks, which can be resumed by ID")
		}
	}
	e := Entry{Kind: "resume", Task: t.ID}
	e.Agent, e.Session = r.identity(o.agent)
	if t.open && time.Since(t.active) < idle && (e.Session == "" || e.Session != t.session) {
		fmt.Fprintf(out, "Note: %s was active on this %s.\n", t.agent, age(t.active))
	}
	if !t.open {
		fmt.Fprintf(out, "Note: %s finished this %s. Nothing in it is left to do, except what is listed as pending.\n", t.agent, age(t.active))
	}
	r.sweep(r.history())
	r.print(out, find(tasks(r.history()), t.ID), true)
	r.commit(e)
	fmt.Fprintln(out, "Check the files before you continue, the records can be behind them.")
}

func find(all []*Task, id string) *Task {
	i := slices.IndexFunc(all, func(t *Task) bool { return t.ID != "" && t.ID == id })
	if i < 0 {
		fail("no task %s. git trace status lists unfinished tasks", id)
	}
	return all[i]
}

// mine returns the open task of whoever runs the command, or nil.
func (r repo) mine(all []*Task, o options) *Task {
	if o.task != "" {
		return find(all, o.task)
	}
	agent, session := r.identity(o.agent)
	var found []*Task
	var ids []string
	for _, t := range all {
		if t.open && t.agent == agent && t.session == session {
			found = append(found, t)
			ids = append(ids, t.ID+" ("+clip(t.prompt, 50)+")")
		}
	}
	if len(found) > 1 {
		fail("you have several open tasks, add --task with one of: %s", strings.Join(ids, ", "))
	}
	if len(found) == 1 {
		return found[0]
	}
	for _, t := range all {
		if t.open && slices.Contains(t.replaced, session) {
			fail("%s has continued task %s since. Stop editing its files and tell the user. For other work, use git trace start first", t.agent, t.ID)
		}
	}
	return nil
}

// pick chooses what a commit without paths records: every change, except those that may be another agent's.
func (r repo) pick(all []*Task, t *Task) (paths, skipped []string) {
	var others []*Task
	for _, other := range all {
		if other.open && other != t && time.Since(other.active) < idle {
			others = append(others, other)
		}
	}
	for _, path := range r.changed() {
		if len(others) == 0 || t != nil && slices.Contains(t.planned, path) {
			paths = append(paths, path)
		} else {
			skipped = append(skipped, path)
		}
	}
	return paths, skipped
}

func (r repo) record(o options, out io.Writer) {
	all := tasks(r.history())
	t := r.mine(all, o)
	e := Entry{Kind: "record", Pending: o.pending}
	if t != nil {
		e.Task, e.Agent, e.Session = t.ID, t.agent, t.session
	} else {
		e.Agent, e.Session = r.identity(o.agent)
	}
	file := File{What: o.messages[0]}
	if len(o.messages) == 2 {
		file.Why = o.messages[1]
	}
	var paths, skipped []string
	for _, p := range o.args {
		paths = append(paths, r.rel(p))
	}
	if len(paths) == 0 {
		paths, skipped = r.pick(all, t)
	}
	if len(paths) == 0 && len(skipped) > 0 {
		fail("another task is open, so these may not be yours: %s\nName the files that you changed: git trace commit -m WHAT -m WHY FILE...", list(skipped, 10))
	}
	if len(paths) == 0 && !o.done {
		fail("nothing to record, all changes are recorded already")
	}
	if len(paths) > 0 {
		var specs strings.Builder
		for _, p := range paths {
			specs.WriteString(":(top,literal)" + p + "\x00")
		}
		_, err := r.run(true, specs.String(), "add", "-A", "--pathspec-from-file=-", "--pathspec-file-nul")
		check(err)
		for _, f := range r.staged() {
			f.What, f.Why = file.What, file.Why
			e.Files = append(e.Files, f)
		}
		for _, p := range paths {
			if !slices.ContainsFunc(e.Files, func(f File) bool { return p == "." || f.Path == p || strings.HasPrefix(f.Path, p+"/") }) {
				// A change that was already swept up is still worth explaining.
				e.Files = append(e.Files, File{Path: p, What: file.What, Why: file.Why})
			}
		}
	}
	if t == nil {
		// A commit without a task is a small task of its own.
		e.Task = newID()
		r.commit(Entry{Kind: "start", Task: e.Task, Agent: e.Agent, Session: e.Session, Prompt: file.What})
	}
	if o.done || t == nil {
		e.Kind = "done"
	}
	r.commit(e)
	fmt.Fprintf(out, "[task %s] %s\n %s\n", e.Task, clip(file.What, 72), names(e.Files))
	if len(skipped) > 0 {
		fmt.Fprintf(out, "left out, because another task is open: %s. Name them if they are yours.\n", list(skipped, 10))
	} else if rest := r.changed(); len(rest) > 0 {
		fmt.Fprintf(out, "changed but not recorded: %s\n", list(rest, 10))
	}
	if e.Kind == "done" && t != nil {
		r.unexplained(t.ID, out)
	}
}

func (r repo) done(o options, out io.Writer) {
	t := r.mine(tasks(r.history()), o)
	if t == nil {
		fail("you have no open task. Add --task ID to close someone else's")
	}
	r.commit(Entry{Kind: "done", Task: t.ID, Agent: t.agent, Session: t.session, Pending: o.pending})
	fmt.Fprintf(out, "[task %s] done\n", t.ID)
	if rest := r.changed(); len(rest) > 0 {
		fmt.Fprintf(out, "changed but not recorded: %s\n", list(rest, 10))
	}
	r.unexplained(t.ID, out)
}

// unexplained names files that were found changed after an interruption and that nobody has explained since.
func (r repo) unexplained(id string, out io.Writer) {
	var files []string
	for _, c := range find(tasks(r.history()), id).children() {
		if c.state != "done" {
			files = append(files, c.Path)
		}
	}
	if len(files) > 0 {
		fmt.Fprintf(out, "without a reason: %s. To add one: git trace commit --task %s -m WHAT -m WHY FILE...\n", list(files, 10), id)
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
	args := append([]string{"status", "--porcelain", "-z", "--no-renames", "-uall", "--"}, specs...)
	for _, line := range strings.Split(r.own(args...), "\x00") {
		if len(line) > 3 {
			files = append(files, line[3:])
		}
	}
	return files
}

// status prints unfinished tasks in full, then finished work in short.
func (r repo) status(everything bool, out io.Writer) {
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
		if shown == 5 && !everything {
			hidden++
			continue
		}
		shown++
		r.print(out, t, false)
	}
	if hidden > 0 {
		fmt.Fprintf(out, "%d older: git trace status --all\n", hidden)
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
	if t.plan != "" {
		fmt.Fprintf(out, "  plan: %s\n", clip(t.plan, 300))
	}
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
	history := r.history()
	rel, n, commit := r.rel(path), 0, ""
	all := tasks(history)
	field := func(name, value string) {
		if value != "" {
			fmt.Fprintf(out, "%s: %s\n", name, value)
		}
	}
	if len(r.changed(":(top,literal)"+rel)) > 0 {
		fmt.Fprintf(out, "%s has newer changes that are not recorded. git trace diff %s shows them.\n\n", rel, rel)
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

func (e Entry) touches(rels []string) bool {
	return len(rels) == 0 || slices.ContainsFunc(e.Files, func(f File) bool {
		return slices.ContainsFunc(rels, func(rel string) bool {
			return rel == "." || f.Path == rel || strings.HasPrefix(f.Path, rel+"/")
		})
	})
}

func (r repo) log(o options, out io.Writer) {
	var rels, specs []string
	for _, p := range o.args {
		rel := r.rel(p)
		rels, specs = append(rels, rel), append(specs, ":(top,literal)"+rel)
	}
	n := 0
	for _, e := range slices.Backward(r.history()) {
		if len(e.Files) == 0 || !e.touches(rels) {
			continue
		}
		if n++; n > o.count {
			break
		}
		r.line(out, e)
		if o.patch {
			fmt.Fprintln(out, r.own(append([]string{"show", "--format=", "--no-ext-diff", "--no-renames", e.commit, "--"}, specs...)...))
		}
	}
	if n == 0 {
		fmt.Fprintln(out, "No recorded changes.")
	}
}

// line prints one record: where it is, who made it, and the reason once per group of files.
func (r repo) line(out io.Writer, e Entry) {
	fmt.Fprintf(out, "%s %s, %s", e.commit[:8], age(e.time), who(e))
	if e.Task != "" {
		fmt.Fprintf(out, " [task %s]", e.Task)
	}
	fmt.Fprintln(out)
	var order []string
	groups := map[string][]File{}
	for _, f := range e.Files {
		if groups[f.reason()] == nil {
			order = append(order, f.reason())
		}
		groups[f.reason()] = append(groups[f.reason()], f)
	}
	for _, reason := range order {
		if reason != "" {
			fmt.Fprintln(out, "    "+reason)
		}
		fmt.Fprintln(out, "    "+names(groups[reason]))
	}
}

// diff shows changes that are not recorded yet.
func (r repo) diff(paths []string, out io.Writer) {
	specs := []string{}
	for _, p := range paths {
		specs = append(specs, ":(top,literal)"+r.rel(p))
	}
	if diff := r.own(append([]string{"diff", "--no-ext-diff", "--no-renames", "--"}, specs...)...); diff != "" {
		fmt.Fprintln(out, diff)
	}
	args := append([]string{"ls-files", "--others", "--exclude-standard", "--full-name", "--"}, specs...)
	for _, f := range strings.Split(r.own(args...), "\n") {
		if f != "" {
			fmt.Fprintln(out, "new file: "+f)
		}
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
		return clip(f.What, 200)
	}
	return strings.TrimSuffix(clip(f.What, 200), ".") + ". Why: " + clip(f.Why, 300)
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
