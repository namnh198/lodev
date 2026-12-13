package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"lodev/internal/config"
	"lodev/internal/hosts"
	"lodev/internal/ui"
	"lodev/internal/update"
)

var (
	executable = func() (string, error) {
		e, err := os.Executable()
		if err != nil {
			return "", err
		}
		return filepath.EvalSymlinks(e)
	}
	latestVersion   = update.Latest
	nightlyCommit   = update.NightlyCommit
	downloadRelease = update.Download
	geteuid         = os.Geteuid
	lookSudo        = func() error { _, err := exec.LookPath("sudo"); return err }
	runSudo         = hosts.Sudo
)

// nightlyTag is the rolling pre-release rebuilt on every push to main.
const nightlyTag = "nightly"

var tagRe = regexp.MustCompile(`^v\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)

// completionPaths maps a downloaded completion to where install.sh / make install put it.
var completionPaths = map[string]string{
	"lodev.bash": "share/bash-completion/completions/lodev",
	"_lodev":     "share/zsh/site-functions/_lodev",
	"lodev.fish": "share/fish/vendor_completions.d/lodev.fish",
}

type upgradeTarget struct {
	src, dst string // src is relative to the download dir
	mode     os.FileMode
	sudo     bool
}

func newSelfUpgradeCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "self-upgrade",
		Short: "Upgrade lodev to the latest release",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			if runtime.GOOS == "windows" {
				return errors.New("self-upgrade is not supported on Windows")
			}
			exe, err := executable()
			if err != nil {
				return err
			}
			if m := update.DetectManager(exe); m.Name != "" {
				return fmt.Errorf("lodev was installed by %s: %s", m.Name, m.Command)
			}
			tag, _ := c.Flags().GetString("version")
			if tag == "" && Version == nightlyTag {
				tag = nightlyTag
			}
			commitNote := "" // " (<commit>)" after the nightly tag in the upgrade message
			switch tag {
			case nightlyTag:
				// nightly is a moving tag: compare commits; when GitHub does not answer, fetch it anyway.
				ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
				sha, err := nightlyCommit(ctx)
				cancel()
				if err == nil {
					commitNote = " (" + shortSHA(sha) + ")"
				}
				if rev, dirty := buildRevision(); Version == nightlyTag && err == nil && !dirty && sha == rev {
					fmt.Fprintf(c.OutOrStdout(), "lodev %s is already the latest version\n", lodevVersion())
					return nil
				}
			case "":
				ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
				tag, err = latestVersion(ctx)
				cancel()
				if err != nil {
					return err
				}
				if update.Stable(Version) && !update.Newer(Version, tag) {
					fmt.Fprintf(c.OutOrStdout(), "lodev %s is already the latest version\n", Version)
					return nil
				}
			default:
				if !strings.HasPrefix(tag, "v") {
					tag = "v" + tag
				}
				if !tagRe.MatchString(tag) {
					return fmt.Errorf("--version %q is not a version like v1.2.0", tag)
				}
				if tag == Version {
					fmt.Fprintf(c.OutOrStdout(), "lodev %s is already installed\n", tag)
					return nil
				}
			}

			// Completions first, the binary last: a failure leaves the old lodev working.
			var targets []upgradeTarget
			prefix := filepath.Dir(filepath.Dir(exe))
			for _, name := range []string{"lodev.bash", "_lodev", "lodev.fish"} {
				// Resolved like exe, so a symlinked completion (e.g. GNU stow) stays a symlink.
				if dst, err := filepath.EvalSymlinks(filepath.Join(prefix, completionPaths[name])); err == nil {
					targets = append(targets, upgradeTarget{src: filepath.Join("completions", name), dst: dst, mode: 0o644})
				}
			}
			targets = append(targets, upgradeTarget{src: "lodev", dst: exe, mode: 0o755})
			for i := range targets {
				dir := filepath.Dir(targets[i].dst)
				if targets[i].sudo = !writable(dir) && geteuid() != 0; targets[i].sudo && lookSudo() != nil {
					return fmt.Errorf("%s is not writable and sudo is missing: run lodev self-upgrade as root", dir)
				}
			}

			line := fmt.Sprintf("Downloading lodev %s (%s/%s)", tag, runtime.GOOS, runtime.GOARCH)
			progress := func(total int64, r io.Reader) io.Reader {
				return ui.Progress(c.ErrOrStderr(), stderrIsTerminal(), line, total, r)
			}
			dl, err := downloadRelease(c.Context(), tag, runtime.GOOS, runtime.GOARCH, progress)
			if err != nil {
				return err
			}
			defer os.RemoveAll(dl)
			for _, t := range targets {
				if err := replaceFile(filepath.Join(dl, t.src), t.dst, t.mode, t.sudo); err != nil {
					return err
				}
			}
			// The cached "latest" predates this install; kept, a nightly would warn about the commit it just got.
			_ = os.Remove(filepath.Join(config.Home(), "update-check.json"))
			fmt.Fprintf(c.OutOrStdout(), "Upgraded lodev %s → %s\n", lodevVersion(), tag+commitNote)
			if u := changelogURL(Version, tag); u != "" {
				fmt.Fprintf(c.OutOrStdout(), "Changelog: %s\n", u)
			}
			return nil
		},
	}
	c.Flags().String("version", "", "install this version instead of the latest, e.g. v1.2.0, or nightly (built from main)")
	return c
}

// changelogURL is the GitHub compare page from the stable release cur to the newer release tag;
// "" for a nightly or dev build, the nightly tag, or a tag that is not newer.
func changelogURL(cur, tag string) string {
	base, _, _ := strings.Cut(tag, "-") // v0.2.0-rc.1 is compared as v0.2.0
	if n, err := update.Compare(base, cur); !update.Stable(cur) || err != nil || n <= 0 {
		return ""
	}
	return "https://github.com/namnh198/lodev/compare/" + cur + "..." + tag
}

// writable reports whether a file can be created in dir (mode bits alone miss ACLs and read-only mounts).
func writable(dir string) bool {
	f, err := os.CreateTemp(dir, ".lodev-upgrade-*")
	if err != nil {
		return false
	}
	f.Close()
	os.Remove(f.Name())
	return true
}

// replaceFile swaps dst for a copy of src by rename, never by writing into dst: rewriting a
// running, code-signed binary in place can get it killed on macOS.
func replaceFile(src, dst string, mode os.FileMode, sudo bool) error {
	dir := filepath.Dir(dst)
	if sudo {
		ui.Info("Installing %s (sudo)", dst)
		tmp := filepath.Join(dir, ".lodev-upgrade-new")
		for _, args := range [][]string{{"install", "-m", fmt.Sprintf("%04o", mode), src, tmp}, {"mv", "-f", tmp, dst}} {
			if err := runSudo(args...); err != nil {
				_ = runSudo("rm", "-f", tmp)
				return fmt.Errorf("sudo %s: %w", strings.Join(args, " "), err)
			}
		}
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(dir, ".lodev-upgrade-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dst)
}

func init() {
	rootCmd.AddCommand(newSelfUpgradeCmd())
}
