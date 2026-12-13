package cmd

import (
	"runtime"
	"runtime/debug"
	"strings"

	"github.com/spf13/cobra"

	"lodev/internal/config"
	"lodev/internal/dockertools"
)

// Version is set at build time: go build -ldflags "-X lodev/cmd.Version=v1.2.0"; the pre-release
// built from main is "nightly".
var Version = "dev"

// buildRevision is the commit Go embedded at build time ("" outside a git checkout) and whether
// the tree was modified.
var buildRevision = func() (rev string, dirty bool) {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "", false
	}
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	return rev, dirty
}

// shortSHA is a commit's first 7 characters, as git shows it.
func shortSHA(sha string) string { return sha[:min(7, len(sha))] }

// lodevVersion is Version, or "dev|nightly (<commit>[-dirty])" for builds that are not a release.
func lodevVersion() string {
	if Version != "dev" && Version != nightlyTag {
		return Version
	}
	rev, dirty := buildRevision()
	if rev == "" {
		return Version
	}
	rev = shortSHA(rev)
	if dirty {
		rev += "-dirty"
	}
	return Version + " (" + rev + ")"
}

// dockerValue runs a docker query; a failure (e.g. Docker not running) reads "unavailable".
func dockerValue(args ...string) string {
	out, err := dockerOutput(args...)
	if err != nil || out == "" {
		return "unavailable"
	}
	return out
}

// toolVersion is the compose or buildx version lodev runs, without downloading anything.
func toolVersion(t dockertools.Tool, system bool, query ...string) string {
	if !system {
		return t.Version() + " (lodev)"
	}
	v := dockerValue(query...)
	if f := strings.Fields(v); t == dockertools.Buildx && len(f) > 1 {
		v = f[1] // "github.com/docker/buildx v0.37.2 <commit>"
	}
	if v == "unavailable" {
		return v
	}
	return "v" + strings.TrimPrefix(v, "v") + " (system)"
}

func versionRows() [][]string {
	g, err := config.LoadGlobal()
	if err != nil {
		g = &config.Global{} // the managed default, as docker.command does
	}
	return [][]string{
		{"lodev", lodevVersion()},
		{"Docker", dockerValue("version", "--format", "{{.Server.Version}}")},
		{"Docker Compose", toolVersion(dockertools.Compose, g.UseDockerComposeSystem, "compose", "version", "--short")},
		{"Docker Buildx", toolVersion(dockertools.Buildx, g.UseDockerBuildxSystem, "buildx", "version")},
		{"OS", runtime.GOOS},
		{"Architecture", runtime.GOARCH},
	}
}

func init() {
	// Web images are tagged with the lodev version, e.g. lodev/webserver:v0.1.0.
	config.ImageTag = Version
	rootCmd.Version = lodevVersion() // cobra adds -v/--version: "lodev version <v>"
	rootCmd.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "Show lodev, Docker and platform versions",
		Args:  cobra.NoArgs,
		Run: func(c *cobra.Command, _ []string) {
			printTable(c.OutOrStdout(), []string{"COMPONENT", "VERSION"}, versionRows())
		},
	})
}
