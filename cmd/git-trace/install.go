package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

//go:embed SKILL.md
var skill []byte

// skillFiles lists where Claude Code, and Codex and others, read a user's skills.
func skillFiles() []string {
	home, err := os.UserHomeDir()
	check(err)
	return []string{
		filepath.Join(home, ".claude", "skills", "trace", "SKILL.md"),
		filepath.Join(home, ".agents", "skills", "trace", "SKILL.md"),
	}
}

func ours(skill []byte) bool {
	return bytes.Contains(skill, []byte("name: trace\n")) && bytes.Contains(skill, []byte("git trace"))
}

func install(out io.Writer) {
	for _, path := range skillFiles() {
		if b, err := os.ReadFile(path); err == nil && !ours(b) {
			fail("%s is a different skill. Rename it and run this again", path)
		}
	}
	for _, path := range skillFiles() {
		check(os.MkdirAll(filepath.Dir(path), 0755))
		check(os.WriteFile(path, skill, 0644))
		fmt.Fprintln(out, "installed "+path)
	}
	if _, err := exec.LookPath("git-trace"); err != nil {
		self, err := os.Executable()
		check(err)
		fmt.Fprintf(out, "Git cannot find git-trace yet. Add %s to your PATH.\n", filepath.Dir(self))
		return
	}
	fmt.Fprintln(out, "Ready. Open any git repository with Claude Code or Codex and work as usual.")
}

func uninstall(out io.Writer) {
	for _, path := range skillFiles() {
		if b, err := os.ReadFile(path); err == nil && ours(b) {
			check(os.Remove(path))
			os.Remove(filepath.Dir(path)) // Fails harmlessly if the user added files.
			fmt.Fprintln(out, "removed "+path)
		}
	}
	self, err := os.Executable()
	check(err)
	if strings.HasPrefix(filepath.Base(self), "git-trace") {
		// Windows does not let a running program delete itself.
		if err := os.Remove(self); err != nil {
			fmt.Fprintln(out, "delete this file to finish: "+self)
		} else {
			fmt.Fprintln(out, "removed "+self)
		}
	}
	fmt.Fprintln(out, "Recorded history stays in the .trace folder of each repository.")
}
