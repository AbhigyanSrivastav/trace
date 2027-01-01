// git-trace records which agent or person changed what in a repo, and why. Git runs it as "git trace".
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"slices"
	"strings"
)

const help = `Git remembers what changed. Trace remembers who asked for it, why, and what is
left to do. Agents and people use the same commands.

Look
  git trace status             What is unfinished, and what nobody recorded
  git trace log [PATH...]      Recorded changes, newest first. -p adds the diffs
  git trace show [COMMIT]      Why a git commit was made. Also takes a task ID
  git trace diff [PATH...]     Changes that are not recorded yet
  git trace blame FILE[:LINE]  Who changed each line, or one line, and why

Record
  git trace commit -m WHAT -m WHY [PATH...]
                               Record your changes, or only those in PATH
  git trace start -m REQUEST [-m PLAN] [PATH...]
                               Open a task, and name files you expect to change
  git trace resume [TASK]      Continue the latest unfinished task, or this one
  git trace done               Close your task

Set up
  git trace install            Teach Claude Code and Codex to use Trace
  git trace uninstall          Remove that again, and this program
  git trace version

Options
  --done                       With commit: also close the task
  --pending TEXT               With start, commit or done: what is left for later
  --task ID                    Use this task, when you have several open
  --agent NAME                 Who you are, if not Claude Code, Codex or a person
  --all                        With status: every finished task
  -n N                         With log: how many records, 20 by default
`

// version is set by release builds.
var version = ""

// failure is an error the user can act on, without a stack trace or a hint at a bug.
type failure string

func fail(format string, args ...any) { panic(failure(fmt.Sprintf(format, args...))) }

func check(err error) {
	if err != nil {
		panic(failure(err.Error()))
	}
}

func main() {
	defer func() {
		switch err := recover().(type) {
		case nil:
		case failure:
			fmt.Fprintln(os.Stderr, "trace: "+string(err))
			os.Exit(1)
		default:
			panic(err)
		}
	}()
	out := terminal()
	if out.pretty {
		var text bytes.Buffer
		out.Writer = &text
		defer func() { out.page(text.Bytes()) }()
	}
	run(os.Args[1:], out)
}

type options struct {
	messages             []string
	pending, task, agent string
	done, patch, all     bool
	count                int
	args                 []string
}

func parse(args []string) (o options, err error) {
	f := flag.NewFlagSet("git trace", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.Func("m", "", func(s string) error { o.messages = append(o.messages, strings.TrimSpace(s)); return nil })
	f.StringVar(&o.pending, "pending", "", "")
	f.StringVar(&o.task, "task", "", "")
	f.StringVar(&o.agent, "agent", "", "")
	f.BoolVar(&o.done, "done", false, "")
	f.BoolVar(&o.patch, "p", false, "")
	f.BoolVar(&o.all, "all", false, "")
	f.IntVar(&o.count, "n", 20, "")
	var paths []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, paths = args[:i], args[i+1:]
	}
	// Like git, accept options after paths.
	for {
		if err := f.Parse(args); err != nil {
			return o, err
		}
		if f.NArg() == 0 {
			o.args = append(o.args, paths...)
			return o, nil
		}
		o.args = append(o.args, f.Arg(0))
		args = f.Args()[1:]
	}
}

func run(args []string, out view) {
	if len(args) == 0 {
		args = []string{"help"}
	}
	name := args[0]
	o, err := parse(args[1:])
	if errors.Is(err, flag.ErrHelp) {
		name = "help"
	} else if err != nil {
		message := strings.Replace(err.Error(), "flag provided but not defined: -", "unknown option --", 1)
		fail("%s. See git trace help", strings.Replace(message, "flag needs an argument:", "missing value after", 1))
	}
	most := func(n int) {
		if len(o.args) > n {
			fail("unexpected %q. See git trace help", o.args[n])
		}
	}
	// Reading never creates a history.
	read := func(f func(r repo)) {
		r := open()
		if !r.exists() {
			fmt.Fprintln(out, "No Trace records in this repository yet.")
			if out.pretty {
				out.row("", "", 0, "They appear once an agent works here, or when you run git trace commit -m WHAT -m WHY.", dim)
			}
			return
		}
		r.locked(func() { r.prepare(); f(r) })
	}
	write := func(f func(r repo)) {
		r := open()
		r.locked(func() { r.prepare(); f(r) })
	}
	switch name {
	case "help", "-h", "--help", "-help":
		for _, line := range strings.SplitAfter(help, "\n") {
			if line == strings.TrimLeft(line, " ") && !strings.Contains(line, ".") {
				line = out.paint(bold, strings.TrimSuffix(line, "\n")) + "\n"
			}
			fmt.Fprint(out, line)
		}
	case "version", "--version", "-v":
		fmt.Fprintln(out, "git-trace "+buildVersion())
	case "install":
		most(0)
		install(out)
	case "uninstall":
		most(0)
		uninstall(out)
	case "status":
		most(0)
		read(func(r repo) { r.status(o.all, out) })
	case "log":
		read(func(r repo) { r.log(o, out) })
	case "show":
		most(1)
		read(func(r repo) { r.show(append(o.args, "HEAD")[0], out) })
	case "diff":
		read(func(r repo) { r.diff(o.args, out) })
	case "blame":
		if len(o.args) != 1 {
			fail("blame needs one file: git trace blame FILE or FILE:LINE")
		}
		read(func(r repo) { r.blame(o.args[0], out) })
	case "start":
		if len(o.messages) == 0 || len(o.messages) > 2 || o.messages[0] == "" {
			fail("start needs the request: git trace start -m REQUEST [-m PLAN]")
		}
		write(func(r repo) { r.start(o, out) })
	case "commit":
		if len(o.messages) == 0 || len(o.messages) > 2 || o.messages[0] == "" {
			fail("commit needs a message: git trace commit -m WHAT -m WHY")
		}
		write(func(r repo) { r.record(o, out) })
	case "resume":
		most(1)
		if len(o.args) == 1 {
			o.task = o.args[0]
		}
		read(func(r repo) { r.resume(o, out) })
	case "done":
		most(0)
		read(func(r repo) { r.done(o, out) })
	default:
		if like := closest(name); like != "" {
			fail("%q is not a trace command. Did you mean git trace %s?", name, like)
		}
		fail("%q is not a trace command. See git trace help", name)
	}
}

// closest returns the command that name is most likely a typo of, or "".
func closest(name string) (command string) {
	best := max(1, len(name)/3) + 1
	for _, c := range []string{"status", "log", "show", "diff", "blame", "commit", "start", "resume", "done", "install", "uninstall", "version", "help"} {
		if d := distance(name, c); d < best {
			best, command = d, c
		}
	}
	return command
}

// distance counts the letters to add, remove or replace to turn a into b.
func distance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range len(a) {
		diagonal := row[0]
		row[0] = i + 1
		for j := range len(b) {
			replace := diagonal
			if a[i] != b[j] {
				replace++
			}
			diagonal = row[j+1]
			row[j+1] = min(replace, row[j]+1, row[j+1]+1)
		}
	}
	return row[len(b)]
}

func buildVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}
