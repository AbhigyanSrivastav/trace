// git-trace records which agent or person changed what in a repo, and why. Git runs it as "git trace".
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"slices"
	"strings"
)

const help = `git trace records who changed what, for which request, and why, including work that is
not committed. Coding agents and people use the same commands.

Look:
  git trace status [--all]        unfinished tasks and changes nobody recorded
  git trace log [-n N] [-p] [PATH...]
                                  recorded changes, newest first (-p adds diffs)
  git trace show [COMMIT | RECORD | TASK]
                                  the reasons behind a git commit, one record, or one task
  git trace diff [PATH...]        changes that are not recorded yet
  git trace blame FILE            who last changed a file, what, why, and in which commit

Record:
  git trace commit -m WHAT [-m WHY] [--done] [--pending TEXT] [PATH...]
                                  record all changes, or only those in PATH
  git trace start -m REQUEST [-m PLAN] [--pending TEXT] [PATH...]
                                  start a task, optionally naming files you expect to change
  git trace resume [TASK]         continue a task, by default the latest unfinished one
  git trace done [--pending TEXT] close the task

Set up:
  git trace install               teach Claude Code and Codex to use Trace
  git trace uninstall             remove that again, and this program
  git trace version

commit, resume and done use your open task. With several open, add --task ID.
Trace detects Claude Code and Codex. Any other agent adds --agent NAME.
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
	run(os.Args[1:], os.Stdout)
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

func run(args []string, out io.Writer) {
	if len(args) == 0 {
		args = []string{"help"}
	}
	name := args[0]
	o, err := parse(args[1:])
	if errors.Is(err, flag.ErrHelp) {
		name = "help"
	} else if err != nil {
		fail("%v. See git trace help", err)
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
		fmt.Fprint(out, help)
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
			fail("blame needs one file")
		}
		read(func(r repo) { r.blame(o.args[0], out) })
	case "start":
		if len(o.messages) == 0 || len(o.messages) > 2 || o.messages[0] == "" {
			fail("start needs -m with the request, and optionally a second -m with the plan")
		}
		write(func(r repo) { r.start(o, out) })
	case "commit":
		if len(o.messages) == 0 || len(o.messages) > 2 || o.messages[0] == "" {
			fail("commit needs -m with what changed, and ideally a second -m with why")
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
		fail("%q is not a trace command. See git trace help", name)
	}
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
