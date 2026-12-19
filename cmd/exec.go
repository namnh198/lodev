package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"lodev/internal/config"
	"lodev/internal/docker"
	"lodev/internal/registry"
	"lodev/internal/ui"
)

var errServiceName = errors.New("-s/--service needs a service name")

var errProjectNotRunning = errors.New("project is not running. run 'lodev start'")

var execFlagNames = map[string]string{"-s": "service", "--service": "service", "-u": "user", "--user": "user", "-p": "project", "--project": "project"}

// splitExecFlags parses exec's own leading flags by hand: cobra's would also eat the command's.
func splitExecFlags(args []string) (flags map[string]string, rest []string, err error) {
	flags = map[string]string{"service": "web"}
	for len(args) > 0 && args[0] != "--" {
		key, val, eq := strings.Cut(args[0], "=")
		name, ok := execFlagNames[key]
		if !ok {
			return flags, args, nil
		}
		if !eq && len(args) > 1 {
			val, args = args[1], args[1:]
		}
		if val == "" || strings.HasPrefix(val, "-") {
			return nil, nil, fmt.Errorf("-%c/--%s needs a %s name", name[0], name, name)
		}
		flags[name], args = val, args[1:]
	}
	if len(args) > 0 {
		args = args[1:]
	}
	return flags, args, nil
}

// runInService runs cmd in a project service; its exit code becomes lodev's.
// Only web gets the project workdir, and the container user when user is empty.
func runInService(service, user string, cmd []string) error {
	p, err := currentProject()
	if err != nil {
		return err
	}
	return runInProject(p, service, user, cmd)
}

// runInProject runs cmd in service of p (web: as the project user, in its working_dir).
func runInProject(p *config.Project, service, user string, cmd []string) error {
	err := execIn(p, service, user, cmd, nil)
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		os.Exit(exitErr.ExitCode())
	}
	return err
}

// startIfStopped asks for a terminal, so a script never starts a project and its hooks as a side
// effect, and a registered project, so a cloned repo's hooks run only after lodev create.
func startIfStopped(p *config.Project) error {
	if containerRunning(p.WebContainer()) || !stdinTTY() {
		return nil
	}
	if reg, err := registry.Load(); err != nil || !registered(reg, p.Root) {
		return err
	}
	ui.Info("%s is not running; starting it", p.Name)
	return withLock(func() error { return startFn(p, startOpts{}) })
}

// execInWeb runs cmd in p's web container like `lodev exec`, returning its exit status as an error;
// its output goes into w, or the terminal when w is nil.
func execInWeb(p *config.Project, cmd []string, w io.Writer) error {
	return execIn(p, "web", "", cmd, w)
}

func execIn(p *config.Project, service, user string, cmd []string, w io.Writer) error {
	if !containerRunning(p.WebContainer()) {
		return errProjectNotRunning
	}
	workdir := ""
	if service == "web" {
		workdir = p.WorkDir()
		if user == "" {
			user, _ = p.ContainerUser()
			if err := checkWebUser(p, user); err != nil {
				return err
			}
		}
	}
	if w != nil {
		return dockerRunTo(w, docker.ExecArgs(p.ComposeProject(), composeFile(p), service, user, workdir, false, cmd)...)
	}
	return dockerRun(docker.ExecArgs(p.ComposeProject(), composeFile(p), service, user, workdir, stdinTTY(), cmd)...)
}

// showLogs follows a service's logs: shared services (and traefik) by container, others via the project's compose.
// showLogsJSON follows the web logs through jq in the web container: JSON lines come out
// pretty, other lines as they are.
func showLogsJSON(service string) error {
	if service != "web" {
		return errors.New("--json works only with the web service")
	}
	p, err := currentProject()
	if err != nil {
		return err
	}
	return dockerPipe(docker.ComposeArgs(p.ComposeProject(), composeFile(p), "logs", "-f", "--no-log-prefix", "web"),
		[]string{"exec", "-i", p.WebContainer(), "jq", "-R", "-r", "--unbuffered", "fromjson? // ."})
}

func showLogs(service string) error {
	if service == "" {
		return errServiceName
	}
	if service == "traefik" || slices.Contains(config.SharedServices, service) {
		return dockerRun("logs", "-f", config.ServiceContainer(service))
	}
	p, err := currentProject()
	if err != nil {
		return err
	}
	return dockerRun(docker.ComposeArgs(p.ComposeProject(), composeFile(p), "logs", "-f", service)...)
}

// checkWebUser fails early for containers started by an older lodev, which lack the host user.
func checkWebUser(p *config.Project, user string) error {
	if user == "" || user == "root" || userReady(p, user) {
		return nil
	}
	ui.Info("hint: this container predates the current lodev; run lodev restart")
	return fmt.Errorf("user %q does not exist in the web container", user)
}

const reloadFPM = ` && { [ "$LODEV_WEBSERVER" = none ] || supervisorctl -c /etc/supervisor/supervisord.conf restart php-fpm >/dev/null; } && echo "xdebug `

// xdebugScript returns the root shell script for a `lodev xdebug` action, or "" if unknown.
func xdebugScript(action string) string {
	on := `[ -e /etc/php/$LODEV_PHP/mods-available/xdebug.ini ] || { echo "no Xdebug for PHP $LODEV_PHP yet" >&2; exit 1; }; for s in cli fpm; do cp /etc/lodev/xdebug.ini /etc/php/$LODEV_PHP/$s/conf.d/99-lodev-xdebug.ini; done` + reloadFPM + `on"`
	off := `rm -f /etc/php/$LODEV_PHP/*/conf.d/99-lodev-xdebug.ini` + reloadFPM + `off"`
	return map[string]string{
		"on":     on,
		"off":    off,
		"toggle": "if php -m | grep -qi xdebug; then " + off + "; else " + on + "; fi",
		"status": "php -m | grep -qi xdebug && echo on || echo off",
		"info":   `if php -m | grep -qi xdebug; then php -d xdebug.start_with_request=no -r 'xdebug_info();'; else echo "xdebug is off (lodev xdebug on)"; fi`,
	}[action]
}

func init() {
	var sshService, sshUser, sshProject string
	sshCmd := &cobra.Command{
		Use:   "ssh [name]",
		Short: "Open a shell in a service container (default web) of the project here or [name]",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if sshService == "" {
				return errServiceName
			}
			if sshProject != "" {
				if len(args) > 0 {
					return errors.New("give the project as [name] or -p, not both")
				}
				args = []string{sshProject}
			}
			p, err := projectArg(args)
			if err != nil {
				return err
			}
			shell := []string{"bash"}
			if sshService != "web" {
				shell = []string{"sh", "-c", "command -v bash >/dev/null && exec bash || exec sh"}
			}
			if err := startIfStopped(p); err != nil {
				return err
			}
			return runInProject(p, sshService, sshUser, shell)
		},
	}
	sshCmd.Flags().StringVarP(&sshService, "service", "s", "web", "service to open a shell in")
	sshCmd.Flags().StringVarP(&sshUser, "user", "u", "", "user to run the shell as (default: the project user in web, the image's elsewhere)")
	sshCmd.Flags().StringVarP(&sshProject, "project", "p", "", "a registered project instead of the one here")

	var logsService string
	var logsJSON bool
	logsCmd := &cobra.Command{
		Use:   "logs",
		Short: "Follow the logs of a service (default web; shared services like mysql too)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if logsJSON {
				return showLogsJSON(logsService)
			}
			return showLogs(logsService)
		},
	}
	logsCmd.Flags().StringVarP(&logsService, "service", "s", "web", "service to show the logs of")
	logsCmd.Flags().BoolVarP(&logsJSON, "json", "j", false, "pretty-print JSON log lines with jq (web only)")

	execCmd := &cobra.Command{
		Use:                "exec [-s service] [-u user] [-p project] [--] <command...>",
		Short:              "Run a command in a service container (default web)",
		DisableFlagParsing: true,
		RunE: func(_ *cobra.Command, args []string) error {
			flags, rest, err := splitExecFlags(args)
			if err != nil {
				return err
			}
			if len(rest) == 0 {
				return errors.New("usage: lodev exec [-s service] [-u user] [-p project] [--] <command...>")
			}
			var p *config.Project
			if flags["project"] != "" {
				p, err = projectArg([]string{flags["project"]})
			} else {
				p, err = currentProject()
			}
			if err != nil {
				return err
			}
			if err := startIfStopped(p); err != nil {
				return err
			}
			return runInProject(p, flags["service"], flags["user"], rest)
		},
	}
	rootCmd.AddCommand(sshCmd, execCmd, logsCmd)

	xdebugCmd := &cobra.Command{
		Use:       "xdebug on|off|toggle|status|info",
		Short:     "Toggle Xdebug in the web container, or show its xdebug_info()",
		Args:      cobra.ExactArgs(1),
		ValidArgs: []string{"on", "off", "toggle", "status", "info"},
		RunE: func(_ *cobra.Command, args []string) error {
			if xdebugScript(args[0]) == "" {
				return errors.New("usage: lodev xdebug on|off|toggle|status|info")
			}
			if args[0] == "status" || args[0] == "info" {
				return runInService("web", "root", []string{"sh", "-c", xdebugScript(args[0])})
			}
			p, err := currentProject()
			if err != nil {
				return err
			}
			return setXdebug(p, xdebugTarget(args[0], p))
		},
	}
	rootCmd.AddCommand(xdebugCmd)
}

// xdebugTarget is whether action (on, off, toggle) leaves Xdebug on; toggle flips enable_xdebug.
func xdebugTarget(action string, p *config.Project) bool {
	if action == "toggle" {
		return !p.EnableXdebug
	}
	return action == "on"
}

// setXdebug switches Xdebug in the running web container, then records it as enable_xdebug in
// .lodev/config.local.yaml so the next start keeps it; a stopped project only gets the setting.
func setXdebug(p *config.Project, on bool) error {
	state := map[bool]string{true: "on", false: "off"}[on]
	if containerRunning(p.WebContainer()) {
		if err := execIn(p, "web", "root", []string{"sh", "-c", xdebugScript(state)}, nil); err != nil {
			return err
		}
	} else {
		ui.Info("xdebug %s: applies on the next lodev start", state)
	}
	_, err := setLocal(p.Root, "enable_xdebug", on)
	return err
}

// syncXdebug makes a started web container match enable_xdebug: on when enabled, off only when a
// kept (not recreated) container still has it, so a plain start does not restart php-fpm.
func syncXdebug(p *config.Project) {
	state, script := "on", xdebugScript("on")
	if !p.EnableXdebug {
		state, script = "off", "[ ! -e /etc/php/$LODEV_PHP/cli/conf.d/99-lodev-xdebug.ini ] || { "+xdebugScript("off")+"; }"
	}
	if err := execIn(p, "web", "root", []string{"sh", "-c", script}, nil); err != nil {
		ui.Warn("could not switch Xdebug %s: %v (run lodev xdebug %s)", state, err, state)
	}
}
