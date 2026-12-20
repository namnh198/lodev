package cmd

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/term"

	"lodev/internal/config"
	"lodev/internal/docker"
	"lodev/internal/ui"
)

func servicesFile() string {
	return filepath.Join(config.Home(), "services", "services.compose-base.yaml")
}
func servicesFullFile() string {
	return filepath.Join(config.Home(), "services", "services.compose-full.yaml")
}

// dockerRun is docker.Run, swappable in tests.
var dockerRun = docker.Run

// dockerRunTo runs docker with its output into a writer (a ui.Stream block); swapped in tests.
var dockerRunTo = docker.RunTo

// composeStreamed runs a non-interactive compose call in its own stream block; --progress plain
// makes compose print lines instead of its own redrawing display.
func composeStreamed(project, file string, sub ...string) error {
	s := ui.Stream("compose " + sub[0] + " " + project)
	args := docker.ComposeArgs(project, file, sub...)
	var out bytes.Buffer
	err := dockerRunTo(io.MultiWriter(s, &out), append([]string{"compose", "--progress", "plain"}, args[1:]...)...)
	var kept []string
	if sub[0] == "down" || sub[0] == "rm" {
		kept = removedContainers(out.String())
	}
	s.End(err, kept...)
	return err
}

// removedContainers is "<name> removed" for each "Container <name> Removed" line of compose's plain progress.
func removedContainers(out string) []string {
	var names []string
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) == 3 && f[0] == "Container" && f[2] == "Removed" {
			names = append(names, f[1]+" removed")
		}
	}
	return names
}

// dockerPipe runs docker from | docker to; swapped in tests.
var dockerPipe = docker.Pipe

// dockerStream runs docker with the given stdin/stdout; swapped in tests.
var dockerStream = docker.Stream

// servicesCompose runs on the merged file; stacks generated before custom files existed have only the base.
// servicesComposeFile is the compose file the shared services run from: the merged one, else the
// generated one; the pre-rename names count until the next `service start` writes the new ones.
// "" when there is none.
func servicesComposeFile() string {
	dir := filepath.Dir(servicesFile())
	for _, f := range []string{servicesFullFile(), servicesFile(),
		filepath.Join(dir, "compose-full.yaml"), filepath.Join(dir, "compose.yaml")} {
		if _, err := os.Stat(f); err == nil {
			return f
		}
	}
	return ""
}

// servicesCompose runs a non-interactive compose call on the shared services in a stream block.
func servicesCompose(sub ...string) error {
	return composeStreamed("lodev-services", servicesComposeTarget(), sub...)
}

// servicesComposeTarget is servicesComposeFile, else the generated file's path: compose reports it missing.
func servicesComposeTarget() string {
	if file := servicesComposeFile(); file != "" {
		return file
	}
	return servicesFile()
}

// writePrivate writes data readable by the user only; os.WriteFile alone keeps an existing file's mode.
func writePrivate(path string, data []byte) error {
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// stdinTTY is whether a person is at the terminal; swapped in tests.
var stdinTTY = func() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

// withLock runs fn while holding ~/.lodev/lock, so two lodev commands do not
// overwrite each other's registry and /etc/hosts changes.
func withLock(fn func() error) error {
	if err := os.MkdirAll(config.Home(), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(config.Home(), "lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := lockFile(f); err != nil {
		return err
	}
	return fn()
}
