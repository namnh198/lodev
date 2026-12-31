package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"

	"lodev/internal/config"
	"lodev/internal/registry"
)

// copyOfShop cds into a folder with shop's config.yaml while shop is registered at original; no
// Docker call may follow. It returns the error lodev gives there.
func copyOfShop(t *testing.T) (original, want string) {
	t.Helper()
	newShop(t)
	original = t.TempDir()
	writeFile(t, config.ProjectPath(original), shopConf)
	register(t, "shop", original)
	return original, "this folder is a copy of project shop (" + original + "): run lodev create --from=shop to give it its own name"
}

// A copy that was never registered shares the original's container and database names.
func TestCopyRefusesCommands(t *testing.T) {
	_, want := copyOfShop(t)
	dump := filepath.Join(t.TempDir(), "d.sql")
	os.WriteFile(dump, []byte("SELECT 1;\n"), 0o644)
	calls := stubDocker(t, "running")
	streams, _ := stubDBStream(t, "")
	for _, args := range [][]string{
		{"exec", "true"}, {"ssh"}, {"logs"}, {"stop"}, {"remove", "--yes"}, {"describe"}, {"url"},
		{"db-import", "-f", dump}, {"db-export"}, {"snapshot", "create"}, {"xdebug", "on"},
		{"dotenv", "get", "--app-key"}, {"create"}, {"create", "--yes"},
	} {
		if err := runRoot(t, args...); err == nil || err.Error() != want {
			t.Errorf("%v: %v", args, err)
		}
	}
	if len(*calls)+len(*streams) != 0 {
		t.Errorf("reached Docker: %q %q", *calls, *streams)
	}
	if reg, _ := registry.Load(); len(reg) != 1 {
		t.Errorf("registry %v", reg)
	}
}

// Custom commands (lodev magento, lodev tableplus...) resolve the project on their own.
func TestCopyRefusesCustomCommands(t *testing.T) {
	_, want := copyOfShop(t)
	calls := stubDocker(t, "running")
	writeFile(t, filepath.Join(config.Home(), "commands", "web", "where"), "#!/bin/sh\npwd\n")
	writeFile(t, filepath.Join(config.Home(), "commands", "host", "here"), "#!/bin/sh\npwd\n")
	wd, _ := os.Getwd()
	ran := 0
	for _, c := range registerCustom(&cobra.Command{Use: "lodev"}, wd, true) {
		if c.Name() != "where" && c.Name() != "here" {
			continue
		}
		ran++
		if err := c.RunE(c, nil); err == nil || err.Error() != want {
			t.Errorf("%s: %v", c.Name(), err)
		}
	}
	if ran != 2 || len(*calls) != 0 {
		t.Errorf("%d commands, Docker calls %q", ran, *calls)
	}
}

// The copy's folder does not get in the way of a project named on the command line.
func TestCopyOtherProjectByName(t *testing.T) {
	copyOfShop(t)
	other := t.TempDir()
	writeFile(t, config.ProjectPath(other), "name: other\ntype: php\nphp: \"8.3\"\nservices: []\n")
	register(t, "other", other)
	calls := stubDocker(t, "")
	if err := runRoot(t, "url", "other"); err != nil {
		t.Error(err)
	}
	if err := runRoot(t, "stop", "other", "--no-hooks"); err != nil || len(*calls) != 1 {
		t.Errorf("%v, calls %q", err, *calls)
	}
}
