package cmd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"lodev/internal/config"
	"lodev/internal/ui"
)

// hookStep is one resolved step: the label lodev prints, the command it runs in web, and for a
// script its file on the host, checked before it runs.
type hookStep struct {
	label, host string
	cmd         []string
}

// globalHooksDir is ~/.lodev/hooks, mounted read-only at globalHooksMount in every web container.
func globalHooksDir() string { return filepath.Join(config.Home(), "hooks") }

const globalHooksMount = "/etc/lodev/hooks/global"

// hookSteps lists the project's own steps for event (what lodev create asks to trust): the
// config's first, then the event's script folder in name order.
func hookSteps(p *config.Project, event string) ([]hookStep, error) {
	dir := event + ".d"
	var steps []hookStep
	for _, s := range p.Hooks[event] {
		if s.Script != "" {
			steps = append(steps, hookStep{label: s.Script, host: filepath.Join(p.Root, s.Script), cmd: []string{p.WorkDir() + "/" + s.Script}})
		} else {
			steps = append(steps, hookStep{label: s.Run, cmd: []string{"sh", "-c", s.Run}})
		}
	}
	rel := filepath.ToSlash(filepath.Join(".lodev", "hooks", dir))
	project, err := folderSteps(filepath.Join(p.Root, rel), p.WorkDir()+"/"+rel, rel)
	return append(steps, project...), err
}

// folderSteps lists the scripts in host in name order, run as inContainer/<name> and labelled label/<name>.
func folderSteps(host, inContainer, label string) ([]hookStep, error) {
	entries, err := os.ReadDir(host)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var steps []hookStep
	for _, e := range entries { // ReadDir sorts by name
		n := e.Name()
		if strings.HasPrefix(n, ".") || strings.HasSuffix(n, ".example") {
			continue
		}
		// Stat, not the entry's type: a symlink to a script counts.
		if fi, err := os.Stat(filepath.Join(host, n)); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		steps = append(steps, hookStep{label: label + "/" + n, host: filepath.Join(host, n), cmd: []string{inContainer + "/" + n}})
	}
	return steps, nil
}

// runHooks runs ~/.lodev/hooks' scripts for event, then the project's steps, in the web container;
// the first failing step stops the rest.
func runHooks(p *config.Project, event string) error {
	dir := filepath.Join(globalHooksDir(), event+".d")
	steps, err := folderSteps(dir, globalHooksMount+"/"+event+".d", dir)
	if err != nil {
		return err
	}
	project, err := hookSteps(p, event)
	if err != nil || len(steps)+len(project) == 0 {
		return err
	}
	if web := p.WebContainer(); !containerRunning(web) {
		if len(project) > 0 {
			return fmt.Errorf("hook %s: %s is not running", event, web)
		}
		// db-import and snapshot restore work on a stopped project: the user's scripts must not fail them all.
		ui.Info("hook %s: %s is not running; skipped the ~/.lodev/hooks scripts", event, web)
		return nil
	}
	steps = append(steps, project...)
	for _, s := range steps {
		if s.host != "" {
			fi, err := os.Stat(s.host)
			if err != nil {
				return fmt.Errorf("hook %s: %s does not exist", event, s.label)
			}
			// Its shebang picks the interpreter; lodev does not guess one for a plain file.
			if fi.Mode()&0o111 == 0 {
				return fmt.Errorf("hook %s: %s is not executable (chmod +x %s)", event, s.label, s.label)
			}
		}
		ui.Info("▶ %s: %s", event, s.label)
		full := append([]string{"env", "LODEV_HOOK=" + event, "LODEV_PROJECT=" + p.Name}, s.cmd...)
		if err := execInWeb(p, full); err != nil {
			var code interface{ ExitCode() int }
			if errors.As(err, &code) {
				return fmt.Errorf("hook %s failed: %s: exit status %d", event, s.label, code.ExitCode())
			}
			return fmt.Errorf("hook %s failed: %s: %w", event, s.label, err)
		}
	}
	return nil
}

// isProjectDB reports whether t is the project's own database: its DBName on its SQL service or MongoDB.
func isProjectDB(p *config.Project, t dbTarget) bool {
	return t.db == p.DBName() && (t.service == p.DB() || t.service == "mongodb" && p.Uses("mongodb"))
}
