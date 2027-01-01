package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

// Agents pay for every word printed here, so output is short unless they ask for more.

// An open task without activity for this long is called interrupted.
const idle = 30 * time.Minute

// agents are recognised by variables that they set for the commands they run.
var agents = []struct {
	name    string
	session string   // The variable with the session's ID, if there is one.
	marks   []string // Other variables that only this agent sets.
}{
	{"codex", "CODEX_THREAD_ID", []string{"CODEX_SANDBOX"}},
	{"claude-code", "CLAUDE_CODE_SESSION_ID", []string{"CLAUDECODE"}},
	{"antigravity", "ANTIGRAVITY_CONVERSATION_ID", []string{"ANTIGRAVITY_AGENT", "ANTIGRAVITY_TRAJECTORY_ID"}},
	{"opencode", "OPENCODE_SESSION_ID", []string{"OPENCODE"}},
	{"cursor", "CURSOR_CONVERSATION_ID", []string{"CURSOR_AGENT"}},
	{"copilot", "COPILOT_AGENT_SESSION_ID", []string{"COPILOT_CLI"}},
	{"gemini-cli", "", []string{"GEMINI_CLI"}},
	{"grok", "GROK_SESSION_ID", []string{"GROK_AGENT"}},
	{"kiro", "KIRO_SESSION_ID", nil},
	{"kilocode", "KILO_RUN_ID", []string{"KILO"}},
	{"pi", "", []string{"PI_CODING_AGENT"}},
}

// detect names the agent that runs this command, or returns "".
// shortcut: an agent started by another agent inherits its variables, and the first one listed wins. Use --agent there.
func detect() (name, session string) {
	for _, a := range agents {
		if slices.ContainsFunc(append(a.marks, a.session), func(v string) bool { return v != "" && os.Getenv(v) != "" }) {
			return a.name, os.Getenv(a.session)
		}
	}
	return canonical(os.Getenv("AI_AGENT")), "" // Other agents give their name here.
}

// canonical gives an agent one name, however it is written: "Claude Code" and claude are claude-code.
func canonical(name string) string {
	name = strings.ReplaceAll(strings.ToLower(clip(name, 40)), " ", "-")
	for _, a := range agents {
		if brand, _, _ := strings.Cut(a.name, "-"); name == brand {
			return a.name
		}
	}
	return name
}

// identity finds out who is running the command, and in which session.
func (r repo) identity(agent string) (name, session string) {
	if agent != "" {
		agent = canonical(agent)
		for _, a := range agents {
			if brand, _, _ := strings.Cut(a.name, "-"); strings.HasPrefix(agent, brand) {
				return agent, os.Getenv(a.session)
			}
		}
		return agent, ""
	}
	if name, session := detect(); name != "" {
		return name, session
	}
	if !person() {
		// Probably an agent that Trace does not know. It must not be recorded as the person.
		fail("Trace cannot tell who you are. Add --agent NAME, with the same name every time")
	}
	if name, err := r.run(false, "", "config", "--get", "user.name"); err == nil && name != "" {
		return name, ""
	}
	return "someone", ""
}

// person reports whether someone typed the command in a terminal. Agents mostly run commands without one.
var person = func() bool {
	return slices.ContainsFunc([]*os.File{os.Stdin, os.Stdout, os.Stderr}, func(f *os.File) bool {
		_, _, ok := terminalSize(f)
		return ok
	})
}

func (r repo) start(o options, out view) {
	for i, f := range o.args {
		o.args[i] = r.rel(f)
	}
	agent, session := r.identity(o.agent) // First, because it can refuse.
	r.sweep(r.history())
	history := r.history()
	e := Entry{Kind: "start", Task: newID(), Agent: agent, Session: session, Prompt: o.messages[0], Pending: o.pending, Planned: o.args}
	if len(o.messages) == 2 {
		e.Plan = o.messages[1]
	}
	r.commit(e)
	if out.pretty {
		out.row("● Task "+e.Task, yellow, 15, "started", dim)
		out.field(4, "Request", e.Prompt, bold)
		out.field(4, "Plan", e.Plan, "")
	} else {
		fmt.Fprintf(out, "task %s\n", e.Task)
	}
	first := true
	for _, t := range slices.Backward(tasks(history)) {
		if !t.unfinished() {
			continue
		}
		if out.pretty {
			if first {
				fmt.Fprintln(out)
				out.hint("Other unfinished tasks. To continue one of them instead:")
			}
			first = false
			out.row("  git trace resume "+t.ID, "", 27, clip(t.prompt, 100), dim)
		} else {
			out.note("unfinished", fmt.Sprintf("%s, %s, %s. To continue it instead: git trace resume %s", t.ID, t.agent, clip(t.prompt, 100), t.ID))
		}
	}
	// Files that were last changed together, for the same reason, share a line.
	var lines []string
	files := map[string][]string{}
	for _, f := range o.args {
		if last, i := latest(history, f); i >= 0 {
			line := fmt.Sprintf("%s, %s. %s", who(last), age(last.time), last.Files[i].reason())
			if files[line] == nil {
				lines = append(lines, line)
			}
			files[line] = append(files[line], f)
		}
	}
	for _, line := range lines {
		out.note(list(files[line], 10), line)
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

func (r repo) resume(o options, out view) {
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
		out.note("note", fmt.Sprintf("%s was active on this %s.", t.agent, age(t.active)))
	}
	if !t.open {
		left := "finished this %s. Nothing is left to do."
		if t.pending != "" {
			left = "stopped here %s. What is left to do is listed as pending."
		}
		out.note("note", t.agent+" "+fmt.Sprintf(left, age(t.active)))
	}
	r.sweep(r.history())
	out.task(find(tasks(r.history()), t.ID), 30, false)
	r.commit(e)
	if out.pretty {
		fmt.Fprintln(out)
	}
	out.hint("Check the files before you continue, the records can be behind them.")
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
		if t.open && canonical(t.agent) == canonical(agent) && t.session == session {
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

func (r repo) record(o options, out view) {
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
		if len(r.staged()) > 0 {
			r.own("reset", "-q") // A command that was interrupted left these. They are not part of this record.
		}
		var specs strings.Builder
		for _, p := range paths {
			specs.WriteString(":(top,literal)" + p + "\x00")
		}
		_, err := r.run(true, specs.String(), "add", "-A", "--pathspec-from-file=-", "--pathspec-file-nul")
		if err != nil && strings.Contains(err.Error(), "did not match any files") {
			for _, p := range paths {
				if _, err := r.run(true, "", "add", "-An", "--", ":(top,literal)"+p); err != nil {
					fail("no file %s. Nothing was recorded", p)
				}
			}
		}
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
		r.begin(Entry{Kind: "start", Task: e.Task, Agent: e.Agent, Session: e.Session, Prompt: file.What})
	}
	if o.done || t == nil {
		e.Kind = "done"
	}
	r.commit(e)
	if out.pretty {
		now := find(tasks(r.history()), e.Task)
		symbol, code := mark(now.state())
		out.row(symbol+" Task "+e.Task, code, 15, now.state()+" · change recorded", dim)
		out.field(4, "What", file.What, bold)
		out.field(4, "Why", file.Why, "")
		out.field(4, "Pending", now.pending, "")
		if len(e.Files) > 0 {
			out.files(4, e.Files, 10)
		}
	} else {
		fmt.Fprintf(out, "[task %s] %s\n %s\n", e.Task, clip(file.What, 72), names(e.Files, 10))
	}
	if len(skipped) > 0 {
		out.note("left out, because another task is open", list(skipped, 10)+". Name them if they are yours.")
	} else if rest := r.changed(); len(rest) > 0 {
		out.note("changed but not recorded", list(rest, 10))
	}
	if e.Kind == "done" && t != nil {
		r.unexplained(t.ID, out)
	}
}

func (r repo) done(o options, out view) {
	t := r.mine(tasks(r.history()), o)
	if t == nil {
		fail("you have no open task. Add --task ID to close someone else's")
	}
	r.commit(Entry{Kind: "done", Task: t.ID, Agent: t.agent, Session: t.session, Pending: o.pending})
	t = find(tasks(r.history()), t.ID)
	if out.pretty {
		symbol, code := mark(t.state())
		out.row(symbol+" Task "+t.ID, code, 15, t.state(), dim)
		out.field(4, "Request", t.prompt, "")
		out.field(4, "Pending", t.pending, "")
	} else {
		fmt.Fprintf(out, "[task %s] %s\n", t.ID, t.state())
	}
	if rest := r.changed(); len(rest) > 0 {
		out.note("changed but not recorded", list(rest, 10))
	}
	r.unexplained(t.ID, out)
}

// unexplained names files that were found changed after an interruption and that nobody has explained since.
func (r repo) unexplained(id string, out view) {
	var files []string
	for _, c := range find(tasks(r.history()), id).children(false) {
		if strings.HasSuffix(c.state, "not recorded") {
			files = append(files, c.Path)
		}
	}
	if len(files) > 0 {
		out.note("without a reason", fmt.Sprintf("%s. To add one: git trace commit --task %s -m WHAT -m WHY FILE...", list(files, 10), id))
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

// status prints what needs attention first: changes nobody recorded, then unfinished tasks. Finished work is short.
func (r repo) status(everything bool, out view) {
	all := tasks(r.history())
	unknown := r.attach(all)
	slices.Reverse(all)
	var open, later, finished, unowned []*Task
	for _, t := range all {
		switch {
		case t.open && t.ID != "":
			open = append(open, t)
		case t.pending != "":
			later = append(later, t)
		case t.ID == "" && !slices.ContainsFunc(t.entries[0].Files, func(f File) bool { return f.later == "" }):
			// Whoever recorded these files afterwards has explained them.
		case t.ID == "":
			unowned = append(unowned, t)
		case len(t.entries) > 0: // A task that ended without changing anything is only noise.
			finished = append(finished, t)
		}
	}
	sections := 0
	if out.pretty && len(open)+len(later)+len(finished) > 0 {
		out.summary(slices.Concat(open, later, finished))
		sections++
	}
	section := func(title string) {
		if out.pretty {
			if sections++; sections > 1 {
				out.apart()
			}
			out.title(title)
			fmt.Fprintln(out)
		}
	}
	if len(unknown) > 0 {
		if section("Changed, but nobody recorded why"); out.pretty {
			var files []File
			for _, path := range unknown {
				files = append(files, File{Path: path})
			}
			out.files(2, files, 10)
		} else {
			fmt.Fprintf(out, "changed but not recorded, author unknown: %s\n", list(unknown, 10))
		}
	}
	if len(open)+len(later) > 0 {
		section("Unfinished tasks")
	}
	for i, t := range slices.Concat(open, later) {
		if i > 0 {
			out.apart()
		}
		if t.open {
			out.task(t, 8, false)
		} else {
			out.left(t)
		}
	}
	if len(finished) > 0 {
		section("Done")
	}
	for i, t := range finished {
		if i == 5 && !everything {
			out.hint(fmt.Sprintf("%d older: git trace status --all", len(finished)-i))
			break
		}
		out.short(t)
	}
	if len(unowned) > 0 && out.pretty && !everything {
		files := 0
		for _, t := range unowned {
			files += len(t.entries[0].Files)
		}
		if sections > 0 {
			out.apart()
		}
		out.row("? ", yellow, 2, fmt.Sprintf("Older changes without a reason: %d (git trace status --all)", files), dim)
	} else if len(unowned) > 0 {
		section("Older changes without a reason")
	}
	for i, t := range unowned {
		if out.pretty && !everything {
			break // Counted above.
		}
		if i == 5 && !everything {
			out.hint(fmt.Sprintf("%d older: git trace status --all", len(unowned)-i))
			break
		}
		out.short(t)
	}
	listed := slices.Concat(open, later, finished)
	if len(listed)+len(unknown)+len(unowned) == 0 {
		fmt.Fprintln(out, "No recorded work yet.")
	} else if out.pretty && len(listed) > 0 {
		section("What you can do")
		if len(open)+len(later) > 0 {
			out.row("  Tell your agent", "", 27, `"check my trace and start what's left"`, "")
			out.row("  git trace resume "+listed[0].ID, "", 27, "Continue the first task", dim)
		}
		out.row("  git trace show "+listed[0].ID, "", 27, "See what was changed for it, and why", dim)
	}
}

func (t Task) unfinished() bool { return t.ID != "" && (t.open || t.pending != "") }

// state says done only when nothing is left. People and agents read the same words.
func (t Task) state() string {
	switch {
	case t.open && time.Since(t.active) < idle:
		return "in progress"
	case t.open:
		return "interrupted"
	case t.pending != "":
		return "work left"
	}
	return "done"
}

// Child is the latest state of one file in a task.
type Child struct {
	File
	agent, state string
}

// children lists the files of a task with their latest state, or with every record of them.
func (t Task) children(every bool) (out []Child) {
	index := func(path string) int {
		for i, c := range slices.Backward(out) {
			if c.Path == path {
				return i
			}
		}
		return -1
	}
	for _, e := range t.entries {
		for _, f := range e.Files {
			c := Child{f, e.Agent, "recorded"}
			i := index(f.Path)
			if every && i >= 0 && out[i].state == "recorded" {
				i = -1
			}
			if e.Kind == "unrecorded" {
				c.state = t.state() + ", not recorded"
				if !t.open {
					c.state = "reason not recorded" // Whoever closed the task has seen the file.
				}
				// While the task is open, its file may still be half written.
				if !t.open && f.later != "" {
					c.state = "recorded later by task " + f.later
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

func (r repo) blame(path string, out view) {
	path, number := target(path)
	rel, n, commit := r.rel(path), 0, ""
	// People see every line. Agents get a short history of the file, unless they ask for a line.
	if out.pretty || number > 0 {
		if all, ok := r.lines(rel); ok && number > 0 {
			r.explain(rel, all, number, out)
			return
		} else if ok {
			out.annotate(rel, all)
			return
		} else if number > 0 {
			fail("no recorded lines in %s", rel)
		}
	}
	history := r.history()
	all := tasks(history)
	field := func(name, value string) {
		switch {
		case out.pretty:
			show := out.field
			if name == "lines" || name == "session" {
				show = out.detail // Short facts, kept together below the status.
			}
			show(2, strings.ToUpper(name[:1])+name[1:], value, map[string]string{"what": bold}[name])
		case value != "":
			fmt.Fprintf(out, "%s: %s\n", name, value)
		}
	}
	if out.pretty {
		out.title(clean(rel))
	}
	if len(r.changed(":(top,literal)"+rel)) > 0 {
		fmt.Fprintln(out, out.paint(yellow, fmt.Sprintf("%s has newer changes that are not recorded. git trace diff %s shows them.", rel, rel)))
		if !out.pretty {
			fmt.Fprintln(out)
		}
	}
	for _, e := range slices.Backward(history) {
		i := e.index(rel)
		if i < 0 || n == 3 {
			continue
		}
		if n > 0 || out.pretty {
			fmt.Fprintln(out)
		}
		if out.pretty && n > 0 {
			fmt.Fprintln(out)
		}
		if out.pretty {
			out.row("Change "+e.commit[:8], yellow, 17, who(e)+" · "+age(e.time), dim)
		} else {
			field("file", rel)
			field("agent", who(e))
			field("changed", age(e.time))
		}
		field("what", e.Files[i].What)
		field("why", e.Files[i].Why)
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
		switch f := e.Files[i]; f.Added {
		case "":
			field("lines", "nothing new since the entry before it")
		case "-":
			field("lines", "binary")
		default:
			field("lines", "+"+f.Added+" -"+f.Removed)
		}
		field("session", e.Session[:min(len(e.Session), 8)])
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
			if out.pretty {
				field("task", t.ID+" · "+t.state()+" · "+clip(t.prompt, 200))
			} else {
				field("task", t.ID+" ["+t.state()+"] "+clip(t.prompt, 200))
			}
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

func (r repo) log(o options, out view) {
	var rels, specs []string
	for _, p := range o.args {
		rel := r.rel(p)
		rels, specs = append(rels, rel), append(specs, ":(top,literal)"+rel)
	}
	history := r.history()
	var entries []Entry
	for _, e := range slices.Backward(history) {
		if len(e.Files) > 0 && e.touches(rels) && len(entries) < o.count {
			entries = append(entries, e)
		}
	}
	if len(entries) == 0 {
		fmt.Fprintln(out, "No recorded changes.")
	}
	patch := func(e Entry) string { return r.patch(e, out.colors(), specs...) }
	if !out.pretty {
		for _, e := range entries {
			out.record(e, 10)
			if o.patch {
				fmt.Fprintln(out)
				fmt.Fprintln(out, patch(e))
			}
		}
		return
	}
	// People see each request once, with its changes below it.
	all := tasks(history)
	shown := map[string]bool{}
	var later time.Time
	for i, e := range entries {
		id := e.owner()
		if id != "" && shown[id] {
			continue
		}
		shown[id] = true
		if i > 0 {
			out.line("", func(v view) {
				fmt.Fprintln(v)
				v.hint("  " + gap(later.Sub(e.time)) + " earlier")
				fmt.Fprintln(v)
			})
		}
		later = e.time
		diff := func(v view, e Entry) {
			if o.patch {
				fmt.Fprintln(v, "\n  "+strings.ReplaceAll(patch(e), "\n", "\n  "))
			}
		}
		if id == "" {
			out.line("", func(v view) { v.record(e, 10); diff(v, e) })
			continue
		}
		t := find(all, id)
		out.line("", func(v view) { v.head(t, false, 300); fmt.Fprintln(v) })
		last := true
		for _, e := range entries[i:] {
			if e.owner() == id {
				if !last {
					out.line("", func(v view) { fmt.Fprintln(v) })
				}
				last = false
				out.line("├", func(v view) { v.change(t, e, 10); diff(v, e) })
			}
		}
	}
}

// owner is the task an entry belongs to, if that is known.
func (e Entry) owner() string {
	if e.Task == "" && len(e.Maybe) == 1 {
		return e.Maybe[0]
	}
	return e.Task
}

// change prints one record below its task.
func (v view) change(t *Task, e Entry, n int) {
	number, total := 0, 0
	for _, each := range t.entries {
		if each.Kind != "unrecorded" {
			if total++; each.commit == e.commit {
				number = total
			}
		}
	}
	about := e.commit[:8] + " · " + age(e.time)
	if number == 0 {
		symbol, code := mark("not recorded")
		v.row("  "+symbol+" Not recorded", code, 18, about, dim)
	} else {
		title := ordinal(number, total)
		v.row(title, bold, len(title)+2, about, dim)
	}
	v.groups(4, e, n)
	if number > 0 && e.Agent != t.agent {
		v.field(4, "By", e.Agent, "")
	}
}

func ordinal(number, total int) string {
	if total == 1 {
		return "  Change"
	}
	return fmt.Sprintf("  Change %d of %d", number, total)
}

// groups prints each reason of a record once, above its files.
func (v view) groups(indent int, e Entry, n int) {
	var children []Child
	for _, f := range e.Files {
		children = append(children, Child{File: f})
	}
	for _, g := range grouped(children) {
		v.field(indent, "What", g.files[0].What, "")
		v.field(indent, "Why", g.files[0].Why, "")
		v.files(indent, g.files, n)
	}
}

// record prints one entry, with each reason once above its files.
func (v view) record(e Entry, n int) {
	var children []Child
	for _, f := range e.Files {
		children = append(children, Child{File: f})
	}
	if v.pretty {
		lead := who(e) + " · " + age(e.time)
		if e.Task != "" {
			lead += " · task " + e.Task
		}
		title := "Change " + e.commit[:8]
		if e.Kind == "unrecorded" {
			title = "? " + title
		}
		v.row(title, yellow, len(title)+2, lead, dim)
		v.groups(2, e, n)
		return
	}
	fmt.Fprintf(v, "%s %s, %s", e.commit[:8], age(e.time), who(e))
	if e.Task != "" {
		fmt.Fprintf(v, " [task %s]", e.Task)
	}
	fmt.Fprintln(v)
	for _, g := range grouped(children) {
		if reason := g.files[0].reason(); reason != "" {
			fmt.Fprintln(v, "    "+reason)
		}
		fmt.Fprintln(v, "    "+names(g.files, n))
	}
}

func (v view) colors() string {
	if v.color {
		return "--color=always"
	}
	return "--color=never"
}

// diff shows changes that are not recorded yet.
func (r repo) diff(paths []string, out view) {
	specs := []string{}
	for _, p := range paths {
		specs = append(specs, ":(top,literal)"+r.rel(p))
	}
	if diff := r.own(append([]string{"diff", out.colors(), "--no-ext-diff", "--no-renames", "--"}, specs...)...); diff != "" {
		fmt.Fprintln(out, diff)
	}
	args := append([]string{"ls-files", "--others", "--exclude-standard", "--full-name", "--"}, specs...)
	for _, f := range strings.Split(r.own(args...), "\n") {
		if f != "" {
			fmt.Fprintln(out, out.paint(green, "new file: "+f))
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

func names(files []File, n int) string {
	var out []string
	for _, f := range files {
		out = append(out, f.name())
	}
	return list(out, n)
}

func list(items []string, n int) string {
	if len(items) > n {
		return strings.Join(items[:n], ", ") + fmt.Sprintf(" and %d more", len(items)-n)
	}
	return strings.Join(items, ", ")
}

func clip(s string, n int) string {
	s = clean(strings.Join(strings.Fields(s), " "))
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// gap says how much time lies between two records.
func gap(d time.Duration) string {
	n, unit := int(d.Hours()/24), "day"
	switch {
	case d < time.Minute:
		return "Moments"
	case d < time.Hour:
		n, unit = int(d.Minutes()), "minute"
	case d < 48*time.Hour:
		n, unit = int(d.Hours()), "hour"
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}

func age(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}
