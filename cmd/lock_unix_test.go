//go:build !windows

package cmd

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"lodev/internal/config"
)

// lockHeld reports whether another holder has the lodev lock: a second flock on it would block.
func lockHeld(t *testing.T) bool {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(config.Home(), "lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil
}

func TestWithLockExcludesOthers(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	err := withLock(func() error {
		if !lockHeld(t) {
			t.Error("a second lodev got the lock")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// clean holds the lock from reading the registry to saving it, so a create or start run meanwhile
// is not undone by clean's stale copy.
func TestCleanHoldsTheLock(t *testing.T) {
	cleanFixture(t)
	reply := dockerOutput
	checked := false
	dockerOutput = func(a ...string) (string, error) {
		if !checked {
			checked = true
			if !lockHeld(t) {
				t.Error("clean runs without the lock")
			}
		}
		return reply(a...)
	}
	if _, _, err := runConfig(t, newCleanCmd, "--dry-run"); err != nil {
		t.Fatal(err)
	}
}
