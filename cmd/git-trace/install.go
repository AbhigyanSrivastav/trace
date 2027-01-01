package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/keeptrace/trace"
)

// skillFiles lists where Claude Code, then Codex, Antigravity and others, read a user's skills.
func skillFiles() []string {
	home, err := os.UserHomeDir()
	check(err)
	files := []string{
		filepath.Join(home, ".claude", "skills", "trace", "SKILL.md"),
		filepath.Join(home, ".agents", "skills", "trace", "SKILL.md"),
	}
	// The Antigravity IDE only documents this folder.
	if config := filepath.Join(home, ".gemini", "config"); isDir(config) {
		files = append(files, filepath.Join(config, "skills", "trace", "SKILL.md"))
	}
	return files
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// short writes the home folder as ~.
func short(path string) string {
	if home, err := os.UserHomeDir(); err == nil {
		if rest, ok := strings.CutPrefix(path, home+string(filepath.Separator)); ok {
			return "~" + string(filepath.Separator) + rest
		}
	}
	return path
}

func ours(skill []byte) bool {
	return bytes.Contains(skill, []byte("name: trace")) && bytes.Contains(skill, []byte("git trace"))
}

func install(out view) {
	for _, path := range skillFiles() {
		if b, err := os.ReadFile(path); err == nil && !ours(b) {
			fail("%s is a different skill. Rename it and run this again", path)
		}
	}
	for _, path := range skillFiles() {
		check(os.MkdirAll(filepath.Dir(path), 0755))
		check(os.WriteFile(path, trace.Skill, 0644))
		fmt.Fprintf(out, "%s %s %s\n", out.paint(green, "✓"), "Skill installed in", short(path))
	}
	if _, err := exec.LookPath("git-trace"); err != nil {
		self, err := os.Executable()
		check(err)
		out.row("! ", yellow, 2, fmt.Sprintf("Git cannot find git-trace yet. Add %s to your PATH.", short(filepath.Dir(self))), "")
		return
	}
	out.row("", "", 0, "Ready. Work with your agent in any git repository as usual, then run git trace status there.", "")
}

func uninstall(out view) {
	for _, path := range skillFiles() {
		if b, err := os.ReadFile(path); err == nil && ours(b) {
			check(os.Remove(path))
			os.Remove(filepath.Dir(path)) // Fails harmlessly if the user added files.
			fmt.Fprintln(out, "Removed "+short(path))
		}
	}
	self, err := os.Executable()
	check(err)
	if strings.Contains(filepath.ToSlash(self), "/node_modules/") {
		fmt.Fprintln(out, "To remove the program, run npm uninstall -g keeptrace")
	} else if strings.HasPrefix(filepath.Base(self), "git-trace") {
		// Windows does not let a running program delete itself.
		if err := os.Remove(self); err != nil {
			fmt.Fprintln(out, "Delete this file to finish: "+self)
		} else {
			fmt.Fprintln(out, "Removed "+short(self))
		}
	}
	fmt.Fprintln(out, "Recorded history stays in the .trace folder of each repository.")
}
