package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallAndUninstallKeepOtherSettings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	// Settings are often symlinks into a dotfiles folder.
	real := filepath.Join(home, "dotfiles.json")
	link := filepath.Join(home, ".claude/settings.json")
	codex := filepath.Join(home, ".codex/hooks.json")
	original := `{
  "zeta": 12345678901234567890,
  "hooks": {
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "mine && true"
          }
        ]
      }
    ]
  },
  "alpha": "<b>"
}
`
	for _, d := range []string{".claude", ".codex"} {
		if err := os.Mkdir(filepath.Join(home, d), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(real, []byte(original), 0640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	text := func(path string) string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	install()
	first := text(link)
	install()
	if text(link) != first {
		t.Fatal("installing twice changed the settings again")
	}
	if strings.Count(first, "hook claude") != 6 || strings.Count(text(codex), "hook codex") != 5 {
		t.Fatalf("wrong hooks:\n%s\n%s", first, text(codex))
	}
	if info, err := os.Stat(binary()); err != nil || info.Mode()&0111 == 0 {
		t.Fatal("binary not installed")
	}
	for _, p := range []string{".claude/skills/trace/SKILL.md", ".agents/skills/trace/SKILL.md"} {
		if !strings.Contains(text(filepath.Join(home, p)), "name: trace") {
			t.Fatal("skill not installed")
		}
	}
	uninstall()
	for _, p := range []string{".claude/skills/trace", ".agents/skills/trace"} {
		if _, err := os.Stat(filepath.Join(home, p)); !os.IsNotExist(err) {
			t.Fatal("skill left behind")
		}
	}
	if got := text(link); got != original {
		t.Fatalf("settings not restored:\n%s", got)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("symlink replaced")
	}
	if info, err := os.Stat(real); err != nil || info.Mode().Perm() != 0640 {
		t.Fatal("file mode changed")
	}
	if _, err := os.Stat(filepath.Dir(binary())); !os.IsNotExist(err) {
		t.Fatal("binary left behind")
	}

	if err := os.WriteFile(codex, []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if recover() == nil || text(codex) != "{broken" || text(link) != original {
			t.Fatal("touched settings although one file is unreadable")
		}
	}()
	install()
}
