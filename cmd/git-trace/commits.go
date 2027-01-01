package main

import (
	"fmt"
	"slices"
	"strings"
)

// A git commit is matched to records by file content, not by a stored link. So the match
// survives amend, rebase and squash as long as a file ends up with the content that was recorded.

// revision is one recorded change of a file, as the blob IDs before and after it.
// An empty ID means that the file did not exist.
type revision struct {
	entry    Entry
	old, new string
}

// raw parses git's raw diff lines into path, old blob and new blob.
func raw(text string) (out [][3]string) {
	for _, line := range strings.Split(text, "\n") {
		meta, path, ok := strings.Cut(line, "\t")
		if f := strings.Fields(meta); ok && len(f) == 5 && strings.HasPrefix(meta, ":") {
			out = append(out, [3]string{unquote(path), blobID(f[2]), blobID(f[3])})
		}
	}
	return out
}

// blobID turns the zeros git prints for a missing file into an empty ID.
func blobID(id string) string {
	if strings.Trim(id, "0") == "" {
		return ""
	}
	return id
}

func (r repo) blob(commit, path string) string {
	out, err := r.run(true, "", "rev-parse", "-q", "--verify", commit+":"+path)
	if err != nil {
		return ""
	}
	return out
}

// committed returns the latest commit on the current branch that gave a file this content.
func (r repo) committed(path, blob string) string {
	args := []string{"log", "--format=%x1e%h", "--raw", "--no-abbrev", "--no-renames", "HEAD", "--", ":(top,literal)" + path}
	if blob != "" {
		args = slices.Insert(args, 1, "--find-object="+blob)
	}
	// Git fails here when it has never seen the content, which means it is not committed.
	log, _ := r.run(false, "", args...)
	for _, item := range strings.Split(log, "\x1e") {
		commit, diff, _ := strings.Cut(item, "\n")
		for _, d := range raw(diff) {
			if d[2] == blob {
				return commit[:min(len(commit), 10)]
			}
		}
	}
	return ""
}

// versions lists the recorded changes of every file, oldest first.
func (r repo) versions() map[string][]revision {
	changes := map[string][][3]string{}
	for _, item := range strings.Split(r.own("log", "--min-parents=1", "--format=%x1e%H", "--raw", "--no-abbrev", "--no-renames"), "\x1e") {
		commit, diff, _ := strings.Cut(item, "\n")
		changes[commit] = raw(diff)
	}
	out := map[string][]revision{}
	for _, e := range r.history() {
		if e.Kind == "baseline" {
			continue
		}
		for _, f := range e.Files {
			v := revision{entry: e}
			change := changes[e.commit]
			if len(change) == 0 {
				change = changes[e.opened]
			}
			if i := slices.IndexFunc(change, func(c [3]string) bool { return c[0] == f.Path }); i >= 0 {
				v.old, v.new = change[i][1], change[i][2]
			} else {
				// The change was swept up before its agent explained it.
				v.old = r.blob(e.commit, f.Path)
				v.new = v.old
			}
			out[f.Path] = append(out[f.Path], v)
		}
	}
	return out
}

// show explains a task, a git commit or a record, whichever the name belongs to.
func (r repo) show(name string, out view) {
	history := r.history()
	all := tasks(history)
	for _, t := range all {
		if t.ID != "" && t.ID == name {
			r.attach(all)
			out.task(t, 1000, true)
			return
		}
	}
	if _, err := r.run(false, "", "rev-parse", "-q", "--verify", "--end-of-options", name+"^{commit}"); err == nil {
		r.reasons(name, out)
		return
	}
	for _, e := range history {
		if len(name) >= 4 && strings.HasPrefix(e.commit, name) {
			out.record(e, 1000)
			fmt.Fprintln(out)
			fmt.Fprintln(out, r.patch(e, out.colors()))
			return
		}
	}
	if name == "HEAD" {
		r.newest(all, out)
		return
	}
	fail("%s is not a git commit, a record or a task", name)
}

// newest explains the task that changed something last, for a repository without commits.
func (r repo) newest(all []*Task, out view) {
	var last *Task
	for _, t := range all {
		if t.ID != "" && len(t.entries) > 0 && (last == nil || !t.active.Before(last.active)) {
			last = t
		}
	}
	if last == nil {
		fmt.Fprintln(out, "No git commits and no recorded changes yet.")
		return
	}
	out.hint("No git commits yet. This is the latest recorded task.")
	if out.pretty {
		fmt.Fprintln(out)
	}
	r.attach(all)
	out.task(last, 1000, true)
}

// reasons prints what led to one git commit: each task, and under it each file change.
func (r repo) reasons(commit string, out view) {
	title, err := r.run(false, "", "log", "-1", "--format=%h %s", "--end-of-options", commit)
	check(err)
	sha, subject, _ := strings.Cut(title, " ")
	if out.pretty {
		out.row("Commit "+sha, yellow, 9+len(sha), subject, bold)
	} else {
		fmt.Fprintln(out, "commit "+sha+" "+clean(subject))
	}
	diff, err := r.run(false, "", "diff-tree", "-r", "--root", "--no-commit-id", "--raw", "--no-abbrev", "--no-renames", "--end-of-options", commit)
	check(err)
	versions := r.versions()
	found := map[string][]Entry{} // By task, with only the files that are in this commit.
	var missing []string
	for _, d := range raw(diff) {
		path, list := d[0], versions[d[0]]
		last := len(list) - 1
		for last >= 0 && list[last].new != d[2] {
			last--
		}
		if last < 0 {
			missing = append(missing, path)
			continue
		}
		// Steps that led here from the parent commit belong to this commit too.
		first := last
		for first > 0 && list[first].old != d[1] {
			first--
		}
		if list[first].old != d[1] {
			first = last
		}
		for _, v := range list[first : last+1] {
			e := v.entry
			e.Files = []File{e.Files[e.index(path)]}
			task := e.Task
			if len(e.Maybe) == 1 {
				task = e.Maybe[0]
			}
			found[task] = append(found[task], e)
		}
	}
	print := func(entries []Entry, agent string) {
		// Put the files of one record back together.
		slices.SortStableFunc(entries, func(a, b Entry) int { return a.time.Compare(b.time) })
		var children []Child
		for _, e := range entries {
			c := Child{e.Files[0], e.Agent, "recorded"}
			if e.Kind == "unrecorded" {
				c.state = who(e)
			}
			children = append(children, c)
		}
		out.changes(children, agent, 1000)
	}
	first := true
	for _, t := range tasks(r.history()) {
		if t.ID == "" || found[t.ID] == nil {
			continue
		}
		if !first {
			out.apart()
		} else if out.pretty {
			fmt.Fprintln(out)
		}
		first = false
		out.head(t, true, 4000)
		print(found[t.ID], t.agent)
	}
	if found[""] != nil {
		if out.pretty {
			fmt.Fprintln(out)
		}
		out.title("without a task")
		print(found[""], "")
	}
	if len(missing) > 0 {
		if out.pretty {
			fmt.Fprintln(out)
		}
		out.note("no recorded reason matches", list(missing, 30))
	}
}
