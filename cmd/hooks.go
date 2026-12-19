package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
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
		argv, err := hookCommand(event, s)
		if err != nil {
			return err
		}
		full := append([]string{"env", "LODEV_HOOK=" + event, "LODEV_PROJECT=" + p.Name}, argv...)
		block := ui.Stream(event + ": " + s.label)
		err = execInWeb(p, full, block)
		block.End(err)
		if err != nil {
			return hookFailed(event, s.label, err)
		}
	}
	return nil
}

// runHostHooks runs ~/.lodev/hooks' scripts for event on the host, for an event that has no web
// container left; never the project's own steps. The first failing script stops the rest.
func runHostHooks(name, root, event string) error {
	dir := filepath.Join(globalHooksDir(), event+".d")
	steps, err := folderSteps(dir, dir, dir)
	if err != nil {
		return err
	}
	for _, s := range steps {
		argv, err := hookCommand(event, s)
		if err != nil {
			return err
		}
		c := exec.Command(argv[0], argv[1:]...)
		c.Dir = globalHooksDir() // the project folder may be gone
		c.Env = append(os.Environ(), "LODEV_HOOK="+event, "LODEV_PROJECT="+name, "LODEV_PROJECT_ROOT="+root)
		block := ui.Stream(event + ": " + s.label)
		c.Stdout, c.Stderr = block, block
		err = hostRun(c)
		block.End(err)
		if err != nil {
			return hookFailed(event, s.label, err)
		}
	}
	return nil
}

// hookCommand is the argv that runs step s: a script that is not executable runs through its
// shebang's interpreter, or sh without one, so a hook needs no chmod +x.
func hookCommand(event string, s hookStep) ([]string, error) {
	if s.host == "" {
		return s.cmd, nil
	}
	fi, err := os.Stat(s.host)
	if err != nil {
		return nil, fmt.Errorf("hook %s: %s does not exist", event, s.label)
	}
	if fi.Mode()&0o111 != 0 {
		return s.cmd, nil
	}
	f, err := os.Open(s.host)
	if err != nil {
		return nil, fmt.Errorf("hook %s: %s cannot be read: %w", event, s.label, err)
	}
	defer f.Close()
	first, _ := bufio.NewReader(f).ReadString('\n')
	if rest, ok := strings.CutPrefix(first, "#!"); ok {
		if interp := strings.Fields(rest); len(interp) > 0 {
			return append(interp, s.cmd...), nil
		}
	}
	return append([]string{"sh"}, s.cmd...), nil
}

func hookFailed(event, label string, err error) error {
	var code interface{ ExitCode() int }
	if errors.As(err, &code) {
		return fmt.Errorf("hook %s failed: %s: exit status %d", event, label, code.ExitCode())
	}
	return fmt.Errorf("hook %s failed: %s: %w", event, label, err)
}

// isProjectDB reports whether t is the project's own database: its DBName on its SQL service or MongoDB.
func isProjectDB(p *config.Project, t dbTarget) bool {
	return t.db == p.DBName() && (t.service == p.DB() || t.service == "mongodb" && p.Uses("mongodb"))
}
