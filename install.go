package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

//go:embed SKILL.md
var skill []byte

const program = "~/.trace/trace"

// places returns the program and the skill folders of Claude Code and of Codex.
func places() (bin string, skills []string) {
	home, err := os.UserHomeDir()
	check(err)
	return filepath.Join(home, ".trace", "trace"), []string{
		filepath.Join(home, ".claude", "skills", "trace", "SKILL.md"),
		filepath.Join(home, ".agents", "skills", "trace", "SKILL.md"),
	}
}

func install(out io.Writer) {
	bin, skills := places()
	for _, path := range skills {
		if b, err := os.ReadFile(path); err == nil && !bytes.Contains(b, []byte(program)) {
			panic(path + " is a different skill, rename it and run this again")
		}
	}
	self, err := os.Executable()
	check(err)
	b, err := os.ReadFile(self)
	check(err)
	check(os.MkdirAll(filepath.Dir(bin), 0755))
	// Writing over a running program fails or kills it, so swap the file.
	check(os.WriteFile(bin+".new", b, 0755))
	check(os.Rename(bin+".new", bin))
	for _, path := range skills {
		check(os.MkdirAll(filepath.Dir(path), 0755))
		check(os.WriteFile(path, skill, 0644))
	}
	fmt.Fprintln(out, "Trace is installed. Open any git repo with Claude Code or Codex and work as usual.")
}

func uninstall(out io.Writer) {
	bin, skills := places()
	for _, path := range skills {
		if b, err := os.ReadFile(path); err == nil && bytes.Contains(b, []byte(program)) {
			check(os.Remove(path))
			os.Remove(filepath.Dir(path)) // Fails harmlessly if the user added files.
		}
	}
	if err := os.Remove(bin); err != nil && !os.IsNotExist(err) {
		panic(err)
	}
	os.Remove(filepath.Dir(bin))
	fmt.Fprintln(out, "Trace is uninstalled. Recorded history stays in the .trace folder of each repo.")
}
