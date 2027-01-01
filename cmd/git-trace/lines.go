package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// origin says where a line comes from. Without an entry, nobody recorded it, or it is older than Trace.
type origin struct {
	entry       *Entry
	what, why   string
	description string // For people: the agent and the time, or what is known instead.
}

type line struct {
	from *origin
	text string
}

var fileLine = regexp.MustCompile(`^(.+):([0-9]+)$`)

// target splits FILE:LINE, unless that is the name of a file, which may be deleted by now.
func target(arg string) (path string, number int) {
	if _, err := os.Lstat(arg); err != nil {
		if m := fileLine.FindStringSubmatch(arg); m != nil {
			if _, err := os.Lstat(m[1]); err == nil {
				number, _ = strconv.Atoi(m[2])
				return m[1], number
			}
		}
	}
	return arg, 0
}

// lines finds the record behind every line of a file as it is now. It reports false if the file has no lines to
// show, because it is binary, deleted or not in the history.
func (r repo) lines(rel string) (out []line, ok bool) {
	name := filepath.Join(r.root, filepath.FromSlash(rel))
	if info, err := os.Lstat(name); err != nil || !info.Mode().IsRegular() {
		return nil, false // Reading a link or a pipe could lead elsewhere, or never end.
	}
	b, err := os.ReadFile(name)
	if err != nil || len(b) == 0 || strings.Contains(string(b), "\x00") {
		return nil, false
	}
	text, err := r.run(true, "", "-c", "blame.ignoreRevsFile=", "blame", "--no-textconv", "--line-porcelain", "--", rel)
	if err != nil {
		return nil, false
	}
	history := r.history()
	found := map[string]*origin{}
	commit, path := "", ""
	for _, s := range strings.Split(text, "\n") {
		code, isCode := strings.CutPrefix(s, "\t")
		switch {
		case isCode:
			key := commit + path
			if found[key] == nil {
				found[key] = originOf(history, commit, path)
			}
			out = append(out, line{found[key], strings.TrimSuffix(code, "\r")})
			commit = ""
		case commit == "":
			commit, _, _ = strings.Cut(s, " ")
		case strings.HasPrefix(s, "filename "):
			path = unquote(strings.TrimPrefix(s, "filename ")) // The file's name at the time, if it was renamed since.
		}
	}
	return out, true
}

// originOf finds the record that explains what a commit in the history did to a file.
func originOf(history []Entry, commit, path string) *origin {
	if blobID(commit) == "" {
		return &origin{description: "changed now, not recorded yet"}
	}
	for i, e := range history {
		if e.commit != commit {
			continue
		}
		if e.Kind == "baseline" {
			return &origin{description: "from before Trace"}
		}
		for j := range history[i:] {
			next := &history[i+j]
			at := next.index(path)
			if at < 0 || next.Kind == "unrecorded" && j == 0 {
				continue
			}
			f := next.Files[at]
			// A later record explains this commit only if it brought no change of its own.
			if j == 0 || next.opened == commit || f.Added == "" && next.Kind != "unrecorded" {
				return &origin{next, f.What, f.Why, who(*next) + " · " + age(next.time)}
			}
			break
		}
		return &origin{description: who(e) + " · " + age(e.time)}
	}
	return &origin{description: "not recorded, author unknown"}
}

// annotate prints a file for people, with the reason above each group of lines.
func (v view) annotate(rel string, all []line) {
	v.title(clean(rel))
	seen := map[*origin]int{}
	digits := len(strconv.Itoa(len(all)))
	for i := 0; i < len(all); {
		from, end := all[i].from, i+1
		for end < len(all) && all[end].from == from {
			end++
		}
		name := fmt.Sprintf("Line %d", i+1)
		if end > i+1 {
			name = fmt.Sprintf("Lines %d-%d", i+1, end)
		}
		about, first := from.description, seen[from]
		if from.entry != nil {
			about += " · task " + from.entry.Task
			if first > 0 {
				about += fmt.Sprintf(" · same change as line %d", first)
			}
		}
		v.apart()
		v.row(name, yellow, len(name)+2, about, dim)
		if first == 0 {
			v.field(2, "What", from.what, bold)
			v.field(2, "Why", from.why, "")
			seen[from] = i + 1
		}
		fmt.Fprintln(v)
		for ; i < end; i++ {
			v.code(digits, i+1, all[i].text)
		}
	}
	v.apart()
	v.row("", "", 0, "Add :12 to the file name to see the request behind line 12.", dim)
}

// code prints a numbered line of a file, cut to the width of the terminal.
func (v view) code(digits, number int, text string) {
	text = clean(strings.ReplaceAll(text, "\t", "    "))
	if r, room := []rune(text), max(v.width-digits-5, 10); len(r) > room {
		text = string(r[:room]) + "…"
	}
	fmt.Fprintln(v, strings.TrimRight(v.paint(dim, fmt.Sprintf("  %*d", digits, number))+"  "+text, " "))
}

// explain prints everything known about one line.
func (r repo) explain(rel string, all []line, number int, out view) {
	if number < 1 || number > len(all) {
		fail("%s has %d lines", rel, len(all))
	}
	l := all[number-1]
	field := func(name, value, code string) {
		if out.pretty {
			out.field(2, strings.ToUpper(name[:1])+name[1:], value, code)
		} else if value != "" {
			fmt.Fprintf(out, "%s: %s\n", name, clean(value))
		}
	}
	if out.pretty {
		out.title(fmt.Sprintf("%s, line %d", clean(rel), number))
		fmt.Fprintln(out)
		out.code(len(strconv.Itoa(number)), number, l.text)
	} else {
		fmt.Fprintf(out, "line %d: %s\n", number, clean(strings.TrimSpace(l.text)))
	}
	field("by", l.from.description, "")
	e := l.from.entry
	if e == nil {
		if l.from.description == "from before Trace" {
			field("more", fmt.Sprintf("git blame -L %d,%d %s", number, number, rel), "")
		}
		return
	}
	field("what", l.from.what, bold)
	field("why", l.from.why, "")
	if t := e.Task; t != "" {
		task := find(tasks(r.history()), t)
		field("request", clip(task.prompt, 300), "")
		field("task", t+" · "+task.state(), "")
		field("pending", clip(task.pending, 300), "")
	}
}
