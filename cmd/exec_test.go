package cmd

import (
	"slices"
	"strings"
	"testing"

	"lodev/internal/config"
	"lodev/internal/registry"
	"lodev/internal/ui"
)

func TestCheckWebUser(t *testing.T) {
	old := userReady
	t.Cleanup(func() { userReady = old })
	p := &config.Project{Name: "x"}

	userReady = func(*config.Project, string) bool { return false }
	out, _, restore := ui.Capture(false)
	err := checkWebUser(p, "alice")
	restore()
	if err == nil || !strings.Contains(out.String(), "hint: this container predates the current lodev; run lodev restart") {
		t.Errorf("missing user: err=%v out=%q", err, out.String())
	}

	userReady = func(*config.Project, string) bool { t.Error("probed root"); return false }
	if err := checkWebUser(p, "root"); err != nil {
		t.Errorf("root: %v", err)
	}

	userReady = func(*config.Project, string) bool { return true }
	if err := checkWebUser(p, "alice"); err != nil {
		t.Errorf("ready user: %v", err)
	}
}

func TestXdebugScript(t *testing.T) {
	on, off := xdebugScript("on"), xdebugScript("off")
	if on == "" || off == "" || xdebugScript("bogus") != "" {
		t.Fatal("on/off must exist, unknown must be empty")
	}
	want := "if php -m | grep -qi xdebug; then " + off + "; else " + on + "; fi"
	if got := xdebugScript("toggle"); got != want {
		t.Errorf("toggle = %q", got)
	}
	// The script runs in the project folder; a project's own supervisord.conf there must not be read.
	if !strings.Contains(on, "supervisorctl -c /etc/supervisor/supervisord.conf ") {
		t.Errorf("on = %q", on)
	}
	// A PHP without an Xdebug build: on stops before copying xdebug.ini, which would break php.
	if !strings.HasPrefix(on, `[ -e /etc/php/$LODEV_PHP/mods-available/xdebug.ini ] || { echo "no Xdebug for PHP $LODEV_PHP yet" >&2; exit 1; }; `) {
		t.Errorf("on = %q", on)
	}
}

// stubExec runs exec/ssh against a running shop and returns the docker exec argv tail from "exec" on.
func stubExec(t *testing.T) *[]string {
	t.Helper()
	oldRun, oldUp, oldReady := dockerRun, containerRunning, userReady
	t.Cleanup(func() { dockerRun, containerRunning, userReady = oldRun, oldUp, oldReady })
	containerRunning = func(string) bool { return true }
	userReady = func(*config.Project, string) bool { return true }
	got := new([]string)
	dockerRun = func(a ...string) error { *got = a[slices.Index(a, "exec"):]; return nil }
	return got
}

func TestExecFlags(t *testing.T) {
	newShop(t)
	got := stubExec(t)
	me, _ := (&config.Project{}).ContainerUser()
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"exec", "ls", "-la"}, "exec -T -u " + me + " -w /app web ls -la"},
		{[]string{"exec", "-u", "root", "id"}, "exec -T -u root -w /app web id"},
		{[]string{"exec", "--user=root", "ls", "-la"}, "exec -T -u root -w /app web ls -la"},
		{[]string{"exec", "-u=root", "-s=redis", "id"}, "exec -T -u root redis id"},
		{[]string{"exec", "-u", "root", "-s", "web", "--", "ls", "-la"}, "exec -T -u root -w /app web ls -la"},
		{[]string{"exec", "-s", "redis", "-u", "redis", "id"}, "exec -T -u redis redis id"},
		{[]string{"exec", "--service=redis", "id"}, "exec -T redis id"},
		{[]string{"exec", "--service", "db", "x"}, "exec -T db x"},
		{[]string{"exec", "ls", "-s"}, "exec -T -u " + me + " -w /app web ls -s"},
		{[]string{"exec", "--", "-u"}, "exec -T -u " + me + " -w /app web -u"},
	} {
		t.Run(strings.Join(c.args, " "), func(t *testing.T) {
			*got = nil
			if err := runRoot(t, c.args...); err != nil || strings.Join(*got, " ") != c.want {
				t.Errorf("%q %v", *got, err)
			}
		})
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"exec", "-s"}, "-s/--service needs a service name"},
		{[]string{"exec", "-s", "", "ls"}, "-s/--service needs a service name"},
		{[]string{"exec", "--service=", "ls"}, "-s/--service needs a service name"},
		{[]string{"exec", "-u"}, "-u/--user needs a user name"},
		{[]string{"exec", "--user=", "ls"}, "-u/--user needs a user name"},
		{[]string{"exec", "-u", "--", "ls"}, "-u/--user needs a user name"},
		{[]string{"exec", "-u", "-s", "web", "ls"}, "-u/--user needs a user name"},
		{[]string{"exec", "-p"}, "-p/--project needs a project name"},
		{[]string{"exec", "-s", "db"}, "usage: lodev exec [-s service] [-u user] [-p project] [--] <command...>"},
		{[]string{"exec", "-p", "nope", "ls"}, `unknown project "nope" (see: lodev list)`},
	} {
		if err := runRoot(t, c.args...); err == nil || err.Error() != c.want {
			t.Errorf("%q: %v", c.args, err)
		}
	}
}

func TestExecSSHOtherProject(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	p, _ := newProjectConfig(t.TempDir(), "shop", "php", "", "", "")
	config.SaveProject(p)
	registry.Registry{"shop": {Path: p.Root}}.Save()
	t.Chdir(t.TempDir()) // not inside any project
	got := stubExec(t)
	me, _ := p.ContainerUser()
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"exec", "-p", "shop", "ls"}, "exec -T -u " + me + " -w /app web ls"},
		{[]string{"exec", "--project=shop", "-u", "root", "ls"}, "exec -T -u root -w /app web ls"},
		{[]string{"ssh", "-p", "shop"}, "exec -T -u " + me + " -w /app web bash"},
		{[]string{"ssh", "-u", "root", "shop"}, "exec -T -u root -w /app web bash"},
	} {
		t.Run(strings.Join(c.args, " "), func(t *testing.T) {
			*got = nil
			if err := runRoot(t, c.args...); err != nil || strings.Join(*got, " ") != c.want {
				t.Errorf("%q %v", *got, err)
			}
		})
	}
	t.Run("unknown", func(t *testing.T) {
		if err := runRoot(t, "ssh", "-p", "nope"); err == nil || err.Error() != `unknown project "nope" (see: lodev list)` {
			t.Error(err)
		}
	})
	t.Run("both", func(t *testing.T) {
		if err := runRoot(t, "ssh", "-p", "shop", "shop"); err == nil || err.Error() != "give the project as [name] or -p, not both" {
			t.Error(err)
		}
	})
}

func TestShowLogs(t *testing.T) {
	old := dockerRun
	t.Cleanup(func() { dockerRun = old })
	var got []string
	dockerRun = func(a ...string) error { got = a; return nil }

	// shared services (and traefik) are not in the project's compose: read their container
	for _, svc := range []string{"mysql", "traefik"} {
		if err := showLogs(svc); err != nil || !slices.Equal(got, []string{"logs", "-f", "lodev-" + svc}) {
			t.Fatalf("%s: %v %v", svc, got, err)
		}
	}

	p, _ := newProjectConfig(t.TempDir(), "shop", "php", "", "", "")
	config.SaveProject(p)
	t.Chdir(p.Root)
	if err := showLogs("web"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"compose", "--env-file", "/dev/null", "-p", "lodev-shop", "-f", composeFile(p), "logs", "-f", "web"}; !slices.Equal(got, want) {
		t.Fatalf("got %v", got)
	}
	if err := showLogs(""); err != errServiceName {
		t.Fatal(err)
	}
}

func TestShowLogsJSON(t *testing.T) {
	old := dockerPipe
	t.Cleanup(func() { dockerPipe = old })
	var from, to []string
	dockerPipe = func(a, b []string) error { from, to = a, b; return nil }
	p, _ := newProjectConfig(t.TempDir(), "shop", "php", "", "", "")
	config.SaveProject(p)
	t.Chdir(p.Root)
	if err := showLogsJSON("web"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"compose", "--env-file", "/dev/null", "-p", "lodev-shop", "-f", composeFile(p), "logs", "-f", "--no-log-prefix", "web"}; !slices.Equal(from, want) {
		t.Errorf("from %v", from)
	}
	if want := []string{"exec", "-i", "lodev-shop-web", "jq", "-R", "-r", "--unbuffered", "fromjson? // ."}; !slices.Equal(to, want) {
		t.Errorf("to %v", to)
	}
	if err := showLogsJSON("mysql"); err == nil || err.Error() != "--json works only with the web service" {
		t.Errorf("mysql: %v", err)
	}
}

func TestSSHByName(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	p, _ := newProjectConfig(t.TempDir(), "shop", "php", "", "", "")
	config.SaveProject(p)
	registry.Registry{"shop": {Path: p.Root}}.Save()
	t.Chdir(t.TempDir()) // not inside any project
	oldRun, oldReady, oldUp := dockerRun, userReady, containerRunning
	t.Cleanup(func() { dockerRun, userReady, containerRunning = oldRun, oldReady, oldUp })
	userReady = func(*config.Project, string) bool { return true }
	containerRunning = func(string) bool { return true }
	var got []string
	dockerRun = func(a ...string) error { got = a; return nil }
	ssh, _, _ := rootCmd.Find([]string{"ssh"})
	t.Cleanup(func() { ssh.Flags().Set("service", "web"); rootCmd.SetArgs(nil) })
	rootCmd.SetArgs([]string{"ssh", "shop"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got, "lodev-shop") || got[len(got)-1] != "bash" || !slices.Contains(got, "web") {
		t.Fatalf("docker %q", got)
	}
	rootCmd.SetArgs([]string{"ssh", "nope"})
	if err := rootCmd.Execute(); err == nil || err.Error() != `unknown project "nope" (see: lodev list)` {
		t.Errorf("unknown: %v", err)
	}
}

func TestExecNeedsRunningProject(t *testing.T) {
	root := newShop(t)
	registry.Registry{"shop": {Path: root}}.Save()
	registerFor(t, root)
	oldRun, oldUp, oldReady := dockerRun, containerRunning, userReady
	t.Cleanup(func() { dockerRun, containerRunning, userReady = oldRun, oldUp, oldReady })
	containerRunning = func(string) bool { return false }
	userReady = func(*config.Project, string) bool { t.Error("probed user"); return false }
	dockerRun = func(a ...string) error { t.Errorf("docker ran: %q", a); return nil }
	oldTTY := stdinTTY
	t.Cleanup(func() { stdinTTY = oldTTY })
	stdinTTY = func() bool { return false }
	for _, args := range [][]string{
		{"exec", "ls"},
		{"php", "-v"},
		{"composer", "install"},
		{"ssh"},
		{"ssh", "shop"},
		{"xdebug", "status"},
		{"xdebug", "info"},
		{"ssh", "-s", "redis-commander"}, // last: runRoot resets -s only at cleanup
	} {
		if err := runRoot(t, args...); err == nil || err.Error() != "project is not running. run 'lodev start'" {
			t.Errorf("%q: %v", args, err)
		}
	}
}

func TestExecSSHAutoStart(t *testing.T) {
	root := newShop(t)
	registry.Registry{"shop": {Path: root}}.Save()
	registerFor(t, root)
	got := stubExec(t)
	oldStart, oldTTY := startFn, stdinTTY
	t.Cleanup(func() { startFn, stdinTTY = oldStart, oldTTY })
	var running bool
	var starts []string
	containerRunning = func(string) bool { return running }
	startFn = func(p *config.Project, _ startOpts) error {
		starts = append(starts, p.Name)
		running = true
		return nil
	}

	for _, args := range [][]string{{"exec", "ls"}, {"ssh"}} {
		t.Run("terminal "+args[0], func(t *testing.T) {
			running, starts, *got, stdinTTY = false, nil, nil, func() bool { return true }
			out, _, restore := ui.Capture(false)
			err := runRoot(t, args...)
			restore()
			if err != nil || !slices.Equal(starts, []string{"shop"}) || len(*got) == 0 {
				t.Errorf("err %v starts %v docker %q", err, starts, *got)
			}
			if !strings.Contains(out.String(), "shop is not running; starting it") {
				t.Errorf("out %q", out.String())
			}
		})
		t.Run("no terminal "+args[0], func(t *testing.T) {
			running, starts, *got, stdinTTY = false, nil, nil, func() bool { return false }
			if err := runRoot(t, args...); err == nil || err.Error() != "project is not running. run 'lodev start'" || starts != nil || *got != nil {
				t.Errorf("err %v starts %v docker %q", err, starts, *got)
			}
		})
	}
	t.Run("custom command", func(t *testing.T) {
		running, starts, *got, stdinTTY = false, nil, nil, func() bool { return true }
		if err := runRoot(t, "php", "-v"); err == nil || err.Error() != "project is not running. run 'lodev start'" || starts != nil {
			t.Errorf("err %v starts %v", err, starts)
		}
	})
	// A cloned repo nobody ran lodev create in: its hooks are not trusted yet.
	t.Run("unregistered", func(t *testing.T) {
		running, starts, *got, stdinTTY = false, nil, nil, func() bool { return true }
		registry.Registry{}.Save()
		if err := runRoot(t, "exec", "ls"); err == nil || err.Error() != "project is not running. run 'lodev start'" || starts != nil {
			t.Errorf("err %v starts %v", err, starts)
		}
	})
}
