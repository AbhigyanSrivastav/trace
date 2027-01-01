package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"unicode"
	"unicode/utf8"
)

// view is where output goes. In a terminal it is laid out for people. Anywhere else it is plain
// and compact, because agents pay for every word they read.
type view struct {
	io.Writer
	pretty, color bool
	width, height int
}

const (
	bold   = "1"
	dim    = "2"
	red    = "31"
	green  = "32"
	yellow = "33"
	cyan   = "36"
)

// agentVariables are set in the commands that agents run.
var agentVariables = []string{"CLAUDECODE", "CLAUDE_CODE_SESSION_ID", "CODEX_THREAD_ID", "CODEX_SANDBOX", "OPENCODE", "GEMINI_CLI", "CURSOR_AGENT", "AI_AGENT"}

// terminal describes standard output.
func terminal() view {
	out := view{Writer: os.Stdout}
	for _, name := range agentVariables {
		if os.Getenv(name) != "" {
			return out // Some agents run commands in a terminal of their own.
		}
	}
	var ok bool
	if out.width, out.height, ok = terminalSize(os.Stdout); !ok || os.Getenv("TERM") == "dumb" {
		return out
	}
	out.pretty = true
	// Long lines are hard to read, and some terminals report no size.
	if out.width = min(out.width, 100); out.width < 30 {
		out.width = 80
	}
	if os.Getenv("NO_COLOR") == "" {
		// This follows the user's color.ui setting.
		b, err := exec.Command("git", "config", "--get-colorbool", "color.trace", "true").Output()
		out.color = err != nil || strings.TrimSpace(string(b)) == "true"
	}
	return out
}

// page prints text, through the user's git pager if it does not fit on the screen.
func (v view) page(text []byte) {
	if v.height > 0 && bytes.Count(text, []byte("\n")) >= v.height {
		pager, err := exec.Command("git", "var", "GIT_PAGER").Output()
		if name := strings.TrimSpace(string(pager)); err == nil && name != "" && name != "cat" {
			cmd := exec.Command("sh", "-c", name)
			cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(text), os.Stdout, os.Stderr
			if os.Getenv("LESS") == "" {
				cmd.Env = append(os.Environ(), "LESS=FRX") // As git does.
			}
			if cmd.Start() == nil {
				cmd.Wait()
				return
			}
		}
	}
	os.Stdout.Write(text)
}

func (v view) paint(code, s string) string {
	if !v.color || code == "" || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

// row prints a label and, next to it, text that is wrapped within its own column.
func (v view) row(label, labelCode string, indent int, text, code string) {
	if !v.pretty {
		fmt.Fprintln(v, label+clean(text))
		return
	}
	v.cell(v.paint(labelCode, label)+strings.Repeat(" ", max(indent-utf8.RuneCountInString(label), 0)), indent, text, code)
}

// cell prints wrapped text beside a label that takes up indent columns.
func (v view) cell(label string, indent int, text, code string) {
	for _, line := range wrap(clean(text), v.width-indent) {
		fmt.Fprintln(v, strings.TrimRight(label+v.paint(code, line), " "))
		label = strings.Repeat(" ", indent)
	}
}

// column is the width of the names of fields, so that their values line up. Narrow terminals need the room.
func (v view) column() int {
	if v.width < 60 {
		return 9
	}
	return 11
}

// field prints a named value, such as the reason for a change, with space above it. Empty values are left out.
func (v view) field(indent int, name, value, code string) {
	if value != "" {
		fmt.Fprintln(v)
		v.detail(indent, name, value, code)
	}
}

// line draws the line of a timeline down the left side of what print writes. Its first line can be a point on it.
func (v view) line(point string, print func(view)) {
	var text bytes.Buffer
	inner := v
	inner.Writer = &text
	print(inner)
	for _, s := range strings.SplitAfter(text.String(), "\n") {
		mark := "│"
		if point != "" {
			mark, point = point, ""
		}
		code := ""
		if strings.HasPrefix(s, "\x1b[") { // The space that the mark replaces comes after the colour.
			end := strings.Index(s, "m") + 1
			code, s = s[:end], s[end:]
		}
		switch {
		case s == "\n":
			s = v.paint(dim, mark) + s
		case strings.HasPrefix(s, " "):
			s = v.paint(dim, mark) + code + s[1:]
		default:
			s = code + s // The sign of a task, or nothing.
		}
		fmt.Fprint(v, s)
	}
}

// apart separates two tasks or records by more space than two fields have between them.
func (v view) apart() {
	if v.pretty {
		fmt.Fprint(v, "\n\n")
	}
}

// detail is a field without space above it, for short facts that belong together.
func (v view) detail(indent int, name, value, code string) {
	if value != "" {
		v.row(strings.Repeat(" ", indent)+name, dim, indent+v.column(), value, code)
	}
}

// shortcut: counts characters, not columns, so Chinese or Japanese text can run past the edge.
func wrap(text string, width int) (lines []string) {
	line := ""
	for _, word := range strings.Fields(text) {
		if line != "" && utf8.RuneCountInString(line)+1+utf8.RuneCountInString(word) > width {
			lines, line = append(lines, line), ""
		}
		if line != "" {
			line += " "
		}
		line += word
	}
	return append(lines, line)
}

// files prints up to n files with their line counts in columns, as a field.
func (v view) files(indent int, files []File, n int) {
	name := "Files"
	if len(files) == 1 {
		name = "File"
	}
	fmt.Fprintln(v)
	margin := strings.Repeat(" ", indent) + v.paint(dim, name) + strings.Repeat(" ", v.column()-len(name))
	indent += v.column()
	shown := files[:min(n, len(files))]
	longest := 0
	for _, f := range shown {
		longest = max(longest, utf8.RuneCountInString(f.Path))
	}
	room := 7 // For each line count.
	if v.width-indent-2*room < 8 {
		room = 5
	}
	longest = max(min(longest, v.width-indent-2*room), 7)
	for _, f := range shown {
		path := []rune(clean(f.Path))
		if len(path) > longest {
			path = append([]rune("…"), path[len(path)-longest+1:]...)
		}
		line := margin + string(path) + strings.Repeat(" ", longest-len(path))
		count := func(sign, n, code string) {
			if n == "" || n == "0" || n == "-" {
				line += strings.Repeat(" ", room)
				return
			}
			line += strings.Repeat(" ", max(room-len(sign+n), 1)) + v.paint(code, sign+n)
		}
		count("+", f.Added, green)
		count("-", f.Removed, red)
		if f.Added == "-" {
			line = strings.TrimRight(line, " ") + "  binary"
		}
		fmt.Fprintln(v, strings.TrimRight(line, " "))
		margin = strings.Repeat(" ", indent)
	}
	if more := len(files) - len(shown); more > 0 {
		fmt.Fprintln(v, margin+v.paint(dim, fmt.Sprintf("and %d more", more)))
	}
}

// clean drops control characters, so that recorded text cannot send commands to a terminal.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// group is a set of files that share a state, an author and a reason.
type group struct {
	state, agent string
	files        []File
}

func grouped(children []Child) (out []group) {
	index := map[[4]string]int{}
	for _, c := range children {
		key := [4]string{c.state, c.agent, c.What, c.Why}
		i, ok := index[key]
		if !ok {
			i = len(out)
			index[key] = i
			out = append(out, group{state: c.state, agent: c.agent})
		}
		out[i].files = append(out[i].files, c.File)
	}
	return out
}

// mark gives every state one sign. Only a task with nothing left gets the tick.
func mark(state string) (symbol, code string) {
	switch {
	case state == "done":
		return "✓", green
	case strings.HasPrefix(state, "recorded"):
		return " ", dim
	case state == "work left", state == "not started":
		return "○", cyan
	case strings.HasPrefix(state, "interrupted"):
		return "!", red
	case strings.HasPrefix(state, "in progress"):
		return "●", yellow
	}
	return "?", yellow
}

// group prints the reason once, with its files below it.
func (v view) group(g group, agent string, n int) {
	first := g.files[0]
	if !v.pretty {
		by := ""
		if g.agent != "" {
			by = " " + g.agent + ":"
		}
		if reason := first.reason(); reason != "" {
			fmt.Fprintf(v, "  * [%s]%s %s\n    %s\n", g.state, by, reason, names(g.files, n))
		} else {
			fmt.Fprintf(v, "  * [%s]%s %s\n", g.state, by, names(g.files, n))
		}
		return
	}
	symbol, code := mark(g.state)
	if g.state == "recorded" {
		v.detail(4, "What", first.What, "")
	} else {
		v.row("  "+symbol, code, 4, strings.ToUpper(g.state[:1])+g.state[1:], code)
		if first.What != "" {
			v.field(4, "What", "Last recorded: "+first.What, "")
		}
	}
	v.field(4, "Why", first.Why, "")
	if g.agent != agent {
		v.field(4, "By", g.agent, "")
	}
	v.files(4, g.files, n)
}

// changes prints every reason with its files, numbered if there are several. agent is who the reader expects.
func (v view) changes(children []Child, agent string, n int) {
	groups := grouped(children)
	number, total := 0, 0
	for _, g := range groups {
		if g.state == "recorded" {
			total++
		}
	}
	for i, g := range groups {
		if v.pretty {
			recorded := g.state == "recorded"
			if recorded {
				number++
			}
			fmt.Fprintln(v)
			if total > 1 && recorded {
				v.title(ordinal(number, total))
				fmt.Fprintln(v)
			} else if total < 2 && i == 0 {
				v.title("  Changes")
				fmt.Fprintln(v)
			}
		}
		v.group(g, agent, n)
	}
}

// summary counts the tasks in each state, so that one line says where things stand.
func (v view) summary(all []*Task) {
	var parts []string
	width := 0
	for _, state := range []string{"in progress", "interrupted", "work left", "done"} {
		n := 0
		for _, t := range all {
			if t.state() == state {
				n++
			}
		}
		if n > 0 {
			symbol, code := mark(state)
			if state == "work left" {
				state = "with work left"
			}
			part := fmt.Sprintf("%s %d %s", symbol, n, state)
			if width += utf8.RuneCountInString(part) + 3; width > v.width && len(parts) > 0 {
				part, width = "\n"+part, len(part)
			}
			parts = append(parts, strings.Replace(part, symbol, v.paint(code, symbol), 1))
		}
	}
	if len(parts) > 0 {
		fmt.Fprintln(v, strings.ReplaceAll(strings.Join(parts, "   "), "   \n", "\n"))
	}
}

// left prints a task that ended with work left, starting with that work.
func (v view) left(t *Task) {
	if !v.pretty {
		v.head(t, false, 300)
		return
	}
	v.lead(t)
	v.field(4, "Pending", clip(t.pending, 300), bold)
	v.field(4, "Request", clip(t.prompt, 150), "")
}

// task prints a task with up to n files for each reason, and with its latest or every record of a file.
func (v view) task(t *Task, n int, every bool) {
	long := 4000
	if n < 30 {
		long = 300 // An overview, and not someone about to continue the work.
	}
	v.head(t, true, long)
	v.changes(t.children(every), t.agent, n)
}

// head prints what a task is, cutting its texts to long characters.
func (v view) head(t *Task, plan bool, long int) {
	prompt, intent, pending := clip(t.prompt, long), clip(t.plan, long), clip(t.pending, long)
	if !v.pretty {
		fmt.Fprintf(v, "- task %s [%s] %s, %s\n  request: %s\n", t.ID, t.state(), t.agent, age(t.active), prompt)
		if plan && t.plan != "" {
			fmt.Fprintf(v, "  plan: %s\n", intent)
		}
		if t.pending != "" {
			fmt.Fprintf(v, "  pending: %s\n", pending)
		}
		return
	}
	v.lead(t)
	v.field(4, "Request", prompt, bold)
	if plan {
		v.field(4, "Plan", intent, "")
	}
	v.field(4, "Pending", pending, "")
}

// lead prints the sign, the ID and the state of a task.
func (v view) lead(t *Task) {
	symbol, code := mark(t.state())
	v.row(symbol+" Task "+t.ID, code, 15, t.state()+" · "+t.agent+" · "+age(t.active), dim)
}

// short prints a finished task on one line.
func (v view) short(t *Task) {
	if !v.pretty {
		if t.ID == "" {
			fmt.Fprintf(v, "- %s, %s: %s\n", who(t.entries[0]), age(t.active), names(t.entries[0].Files, 10))
		} else {
			fmt.Fprintf(v, "- task %s [%s] %s, %s: %s\n", t.ID, t.state(), t.agent, age(t.active), clip(t.prompt, 100))
		}
		return
	}
	state, lead, text := "done", " Task "+t.ID+" ", t.prompt
	if t.ID == "" {
		state, lead, text = "not recorded", "", names(t.entries[0].Files, 3)
	}
	symbol, code := mark(state)
	room := v.width - len(lead) - 15
	fmt.Fprintf(v, "%s %s%s\n", v.paint(code, symbol+lead), v.paint(dim, fmt.Sprintf("%-13s", age(t.active))), clip(text, max(room-1, 5)))
}

// note prints a remark about something the reader may want to act on.
func (v view) note(subject, text string) {
	if v.pretty {
		v.row("! ", yellow, 2, strings.ToUpper(subject[:1])+subject[1:]+": "+text, "")
	} else {
		fmt.Fprintf(v, "%s: %s\n", subject, text)
	}
}

func (v view) title(s string) { fmt.Fprintln(v, v.paint(bold, s)) }
func (v view) hint(s string)  { fmt.Fprintln(v, v.paint(dim, s)) }
