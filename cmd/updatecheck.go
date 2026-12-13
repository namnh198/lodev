package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"lodev/internal/config"
	"lodev/internal/ui"
	"lodev/internal/update"
)

var (
	stderrIsTerminal = func() bool { return term.IsTerminal(int(os.Stderr.Fd())) }
	now              = time.Now
	updateTimeout    = 3 * time.Second
	// updateResult gets what the check this run started found ("" if unknown): the latest tag,
	// or on nightly the commit the nightly tag is at.
	updateResult chan string
)

// startUpdateCheck looks up the latest release (nightly: commit) in the background, from the cache when it is fresh.
func startUpdateCheck(c *cobra.Command) {
	updateResult = nil
	if !updateCheckApplies(c) {
		return
	}
	ch := make(chan string, 1)
	updateResult = ch
	go func() { ch <- latestCached() }()
}

func updateCheckApplies(c *cobra.Command) bool {
	if !update.Stable(Version) && Version != nightlyTag || runtime.GOOS == "windows" || !stderrIsTerminal() {
		return false
	}
	if slices.Contains([]string{"self-upgrade", "completion", "help", "__complete", "__completeNoDesc"}, c.Name()) ||
		c.HasParent() && c.Parent().Name() == "completion" {
		return false
	}
	g, err := config.LoadGlobal()
	return err == nil && g.UpdateCheck
}

func latestCached() string {
	p := filepath.Join(config.Home(), "update-check.json")
	cache := update.LoadCache(p)
	nightly := Version == nightlyTag
	known := func() string {
		if nightly {
			return cache.Commit
		}
		return cache.Latest
	}
	rev := ""
	if nightly {
		rev, _ = buildRevision()
	}
	// A cache another lodev wrote (stable ↔ nightly, or an older nightly build) did not ask for what this one needs.
	if cache.Version == Version && cache.Rev == rev && cache.Fresh(now()) {
		return known()
	}
	// Saved before asking: a request that hangs past the process exit (or fails) must not
	// make every following command ask again.
	cache.CheckedAt, cache.Version, cache.Rev = now(), Version, rev
	if err := update.SaveCache(p, cache); err != nil {
		ui.Debug("update check: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), updateTimeout)
	defer cancel()
	lookup := latestVersion
	if nightly {
		lookup = nightlyCommit
	}
	found, err := lookup(ctx)
	if err != nil {
		ui.Debug("update check: %v", err)
		return known()
	}
	if nightly {
		cache.Commit = found
	} else {
		cache.Latest = found
	}
	if err := update.SaveCache(p, cache); err != nil {
		ui.Debug("update check: %v", err)
	}
	return found
}

// finishUpdateCheck waits up to wait for the check and tells the user about a newer release.
func finishUpdateCheck(wait time.Duration) {
	ch := updateResult
	if ch == nil {
		return
	}
	updateResult = nil
	select {
	case latest := <-ch:
		var msg string
		if Version == nightlyTag {
			rev, dirty := buildRevision()
			if latest == "" || rev == "" || dirty || latest == rev {
				return
			}
			msg = fmt.Sprintf("a newer lodev nightly is available (%s → %s)", shortSHA(rev), shortSHA(latest))
		} else {
			if !update.Newer(Version, latest) {
				return
			}
			msg = fmt.Sprintf("lodev %s is available (you have %s)", latest, Version)
		}
		how := "lodev self-upgrade"
		if exe, err := executable(); err == nil {
			how = update.DetectManager(exe).Command
		}
		ui.Warn("%s. Run: %s", msg, how)
	case <-time.After(wait):
	}
}
