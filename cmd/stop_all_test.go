package cmd

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"lodev/internal/config"
	"lodev/internal/ui"
)

// stopAllProject writes a project named name with a pre-stop hook that runs "<name>-down".
func stopAllProject(t *testing.T, name string) string {
	t.Helper()
	p, err := newProjectConfig(t.TempDir(), name, "php", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	p.Hooks = map[string][]config.HookStep{"pre-stop": {{Run: name + "-down"}}}
	if err := config.SaveProject(p); err != nil {
		t.Fatal(err)
	}
	return p.Root
}

// runStopAll runs lodev stop --all with args outside any project; running is as in stubPoweroff.
// It returns the hooks, compose downs and removals in order; a call listed in fail returns an error.
func runStopAll(t *testing.T, running map[string]string, fail []string, args ...string) (calls []string, stdout, stderr string, err error) {
	t.Helper()
	t.Setenv("LODEV_HOME", t.TempDir())
	t.Chdir(t.TempDir())
	stubPoweroff(t, running)
	oldUp, oldReady := containerRunning, userReady
	t.Cleanup(func() { containerRunning, userReady = oldUp, oldReady })
	containerRunning = func(c string) bool { _, ok := running[c]; return ok }
	userReady = func(*config.Project, string) bool { return true }
	dockerRun = func(a ...string) error {
		call := strings.Join(a, " ")
		if slices.Contains(a, "env") {
			call = "hook " + a[len(a)-1]
		} else if i := slices.Index(a, "-p"); i >= 0 {
			call = a[i+1] + " " + strings.Join(a[slices.Index(a, "-f")+2:], " ")
		}
		calls = append(calls, call)
		if slices.Contains(fail, call) {
			return errors.New("boom")
		}
		return nil
	}
	for c := range running {
		writeFile(t, projectRouteFile(config.ProjectOfWebContainer(c)), "x")
	}
	out, errOut, restore := ui.Capture(false)
	defer restore()
	err = runRoot(t, append([]string{"stop", "--all"}, args...)...)
	return calls, out.String(), errOut.String(), err
}

func routeKept(name string) bool {
	_, err := os.Stat(projectRouteFile(name))
	return err == nil
}

func TestStopAll(t *testing.T) {
	running := map[string]string{"lodev-a-web": stopAllProject(t, "a"), "lodev-b-web": stopAllProject(t, "b")}
	calls, out, _, err := runStopAll(t, running, nil)
	// The shared services (lodev-services) are not touched.
	want := []string{"hook a-down", "lodev-a down --remove-orphans", "hook b-down", "lodev-b down --remove-orphans"}
	if err != nil || !slices.Equal(calls, want) {
		t.Errorf("calls %q, err %v", calls, err)
	}
	mustContain(t, out, "Stopping project a\n", "Stopping project b\n")
	if routeKept("a") || routeKept("b") {
		t.Error("route files kept")
	}
}

func TestStopAllNoHooks(t *testing.T) {
	calls, _, _, err := runStopAll(t, map[string]string{"lodev-a-web": stopAllProject(t, "a")}, nil, "--no-hooks")
	if err != nil || !slices.Equal(calls, []string{"lodev-a down --remove-orphans"}) {
		t.Errorf("calls %q, err %v", calls, err)
	}
}

// A project that cannot be stopped keeps running with its routes; the others still stop.
func TestStopAllKeepsGoing(t *testing.T) {
	broken := stopAllProject(t, "b")
	writeShop(t, broken, "php: [")
	running := map[string]string{"lodev-a-web": stopAllProject(t, "a"), "lodev-b-web": broken, "lodev-c-web": stopAllProject(t, "c"), "lodev-d-web": stopAllProject(t, "d")}
	calls, _, stderr, err := runStopAll(t, running, []string{"hook a-down", "lodev-d down --remove-orphans"})
	if err == nil || err.Error() != "failed: a, b, d" {
		t.Errorf("err = %v", err)
	}
	if want := []string{"hook a-down", "hook c-down", "lodev-c down --remove-orphans", "hook d-down", "lodev-d down --remove-orphans"}; !slices.Equal(calls, want) {
		t.Errorf("calls %q", calls)
	}
	mustContain(t, stderr, "a: ", "(lodev stop a --no-hooks stops anyway)", "b: ", "d: boom")
	if !routeKept("a") || !routeKept("b") || routeKept("c") || !routeKept("d") {
		t.Error("want the routes of a, b and d kept, c's removed")
	}
}

// Without its folder, or once renamed in config.yaml, compose down cannot reach the running
// containers: they go by compose's project label, without hooks.
func TestStopAllByLabel(t *testing.T) {
	running := map[string]string{"lodev-gone-web": "", "lodev-old-web": stopAllProject(t, "new")}
	calls, _, stderr, err := runStopAll(t, running, nil)
	if err != nil || !slices.Equal(calls, []string{"rm -f id1 id2", "rm -f id1 id2"}) {
		t.Errorf("calls %q, err %v", calls, err)
	}
	mustContain(t, stderr, "gone: ", "old: ", "without pre-stop hooks")
	if routeKept("gone") || routeKept("old") {
		t.Error("route files kept")
	}
}

func TestStopAllNothingRunning(t *testing.T) {
	calls, out, _, err := runStopAll(t, nil, nil)
	if err != nil || len(calls) > 0 || out != "No projects are running\n" {
		t.Errorf("calls %q, out %q, err %v", calls, out, err)
	}
}

func TestStopAllRefusesName(t *testing.T) {
	calls, _, _, err := runStopAll(t, map[string]string{"lodev-a-web": stopAllProject(t, "a")}, nil, "a")
	if err == nil || err.Error() != "cannot use a project name with --all" || len(calls) > 0 {
		t.Errorf("calls %q, err %v", calls, err)
	}
}
