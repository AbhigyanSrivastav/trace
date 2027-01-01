// trace lets coding agents record what they change in a repo and why, for the next agent to read.
package main

import (
	"fmt"
	"io"
	"os"
	"slices"
)

const usage = `usage:
  trace status [ID | all]
  trace start AGENT "WHAT THE USER ASKED" "YOUR PLAN" [FILE...]
  trace resume AGENT ID
  trace record ID FILE "WHAT CHANGED" "WHY" [FILE "WHAT" "WHY"]... [-pending "WHAT REMAINS"]
  trace done ID [FILE "WHAT" "WHY"]... [-pending "WHAT REMAINS"]
  trace blame FILE
  trace log PATH
  trace show [COMMIT]
  trace install | trace uninstall
FILE can be several files that share one reason: a.go,b.go`

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func need(ok bool, problem string) {
	if !ok {
		panic(problem + "\n" + usage)
	}
}

func main() {
	defer func() {
		if err := recover(); err != nil {
			fmt.Fprintln(os.Stderr, "trace:", err)
			os.Exit(1)
		}
	}()
	run(os.Args[1:], os.Stdout)
}

func run(args []string, out io.Writer) {
	need(len(args) > 0, "no command")
	name, args := args[0], slices.Clone(args[1:])
	switch name {
	case "install":
		install(out)
		return
	case "uninstall":
		uninstall(out)
		return
	}
	pending := ""
	if i := slices.IndexFunc(args, func(a string) bool { return a == "-pending" || a == "--pending" }); i >= 0 {
		need(i+1 < len(args), "-pending needs a text")
		pending = args[i+1]
		args = slices.Delete(args, i, i+2)
	}
	r := open()
	r.locked(func() {
		switch name {
		case "status":
			need(len(args) <= 1, "status takes one task ID")
			r.status(append(args, "")[0], out)
		case "start":
			need(len(args) >= 3, "start needs the agent, what the user asked and your plan")
			r.start(Entry{Agent: args[0], Prompt: args[1], Plan: args[2], Pending: pending}, args[3:], out)
		case "resume":
			need(len(args) == 2, "resume needs the agent and a task ID")
			r.resume(args[0], args[1], out)
		case "record", "done":
			need(len(args)%3 == 1 && (name == "done" || len(args) > 1), name+" needs a task ID, then what changed and why after each file")
			r.record(Entry{Kind: name, Task: args[0], Pending: pending}, args[1:], out)
		case "blame":
			need(len(args) == 1, "blame takes one file")
			r.blame(args[0], out)
		case "log":
			need(len(args) == 1, "log takes one path")
			r.log(args[0], out)
		case "show":
			need(len(args) <= 1, "show takes one git commit")
			r.show(append(args, "HEAD")[0], out)
		default:
			need(false, "unknown command "+name)
		}
	})
}
