package cmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/pflag"

	"lodev/internal/config"
	"lodev/internal/ui"
)

// exitStatus stands in for *exec.ExitError: a step that exited with a code.
type exitStatus int

func (e exitStatus) Error() string { return fmt.Sprintf("exit status %d", int(e)) }
func (e exitStatus) ExitCode() int { return int(e) }

// stubHookExec records each command the hooks exec in the web container; fail maps the
// command's last word to an error.
func stubHookExec(t *testing.T, running bool, fail map[string]error) *[][]string {
	t.Helper()
	oldRun, oldTo, oldUp, oldReady := dockerRun, dockerRunTo, containerRunning, userReady
	t.Cleanup(func() { dockerRun, dockerRunTo, containerRunning, userReady = oldRun, oldTo, oldUp, oldReady })
	userReady = func(*config.Project, string) bool { return true }
	containerRunning = func(string) bool { return running }
	var got [][]string
	dockerRun = func(a ...string) error {
		i := slices.Index(a, "env")
		if i < 0 {
			return nil // not a hook step (compose stop etc.)
		}
		got = append(got, a[i:])
		return fail[a[len(a)-1]]
	}
	dockerRunTo = func(w io.Writer, a ...string) error {
		fmt.Fprintf(w, "ran %s\n", a[len(a)-1])
		return dockerRun(a...)
	}
	return &got
}

func hookProject(t *testing.T, hooks map[string][]config.HookStep) *config.Project {
	t.Helper()
	t.Setenv("LODEV_HOME", t.TempDir()) // never the real ~/.lodev/hooks
	return &config.Project{Name: "shop", Type: "php", PHP: "8.4", Webserver: "nginx", Root: t.TempDir(), Hooks: hooks}
}

func writeHookFile(t *testing.T, p *config.Project, rel string, mode os.FileMode) {
	t.Helper()
	f := filepath.Join(p.Root, rel)
	os.MkdirAll(filepath.Dir(f), 0o755)
	if err := os.WriteFile(f, []byte("#!/bin/sh\n"), mode); err != nil {
		t.Fatal(err)
	}
}

func env(event string, cmd ...string) []string {
	return append([]string{"env", "LODEV_HOOK=" + event, "LODEV_PROJECT=shop"}, cmd...)
}

func TestHookFolderSteps(t *testing.T) {
	p := hookProject(t, map[string][]config.HookStep{"post-start": {{Run: "composer install"}}})
	d := ".lodev/hooks/post-start.d/"
	writeHookFile(t, p, d+"20-b.sh", 0o755)
	writeHookFile(t, p, d+"10-a.sh", 0o755)
	writeHookFile(t, p, d+".hidden", 0o755)
	writeHookFile(t, p, d+"x.sh.example", 0o755)
	os.MkdirAll(filepath.Join(p.Root, d, "sub"), 0o755)
	writeHookFile(t, p, ".lodev/real.sh", 0o755)
	os.Symlink(filepath.Join(p.Root, ".lodev/real.sh"), filepath.Join(p.Root, d, "30-link.sh"))
	got := stubHookExec(t, true, nil)
	if err := runHooks(p, "post-start"); err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		env("post-start", "sh", "-c", "composer install"),
		env("post-start", "/app/"+d+"10-a.sh"),
		env("post-start", "/app/"+d+"20-b.sh"),
		env("post-start", "/app/"+d+"30-link.sh"),
	}
	if !slices.EqualFunc(*got, want, slices.Equal) {
		t.Errorf("steps:\n%q\nwant\n%q", *got, want)
	}
}

// Global scripts run first, under the project rules: name order, dot and .example files skipped.
func TestHookGlobalSteps(t *testing.T) {
	p := hookProject(t, map[string][]config.HookStep{"post-start": {{Run: "composer install"}}})
	writeHookFile(t, p, ".lodev/hooks/post-start.d/10-p.sh", 0o755)
	g := filepath.Join(config.Home(), "hooks", "post-start.d")
	for _, n := range []string{"20-g.sh", "10-g.sh", ".hidden", "x.sh.example"} {
		writeFile(t, filepath.Join(g, n), "#!/bin/sh\n")
		os.Chmod(filepath.Join(g, n), 0o755)
	}
	got := stubHookExec(t, true, nil)
	if err := runHooks(p, "post-start"); err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		env("post-start", "/etc/lodev/hooks/global/post-start.d/10-g.sh"),
		env("post-start", "/etc/lodev/hooks/global/post-start.d/20-g.sh"),
		env("post-start", "sh", "-c", "composer install"),
		env("post-start", "/app/.lodev/hooks/post-start.d/10-p.sh"),
	}
	if !slices.EqualFunc(*got, want, slices.Equal) {
		t.Errorf("steps:\n%q\nwant\n%q", *got, want)
	}

	// Not executable: its shebang's interpreter runs it.
	os.Chmod(filepath.Join(g, "10-g.sh"), 0o644)
	got = stubHookExec(t, true, nil)
	if err := runHooks(p, "post-start"); err != nil || !slices.Equal((*got)[0], env("post-start", "/bin/sh", "/etc/lodev/hooks/global/post-start.d/10-g.sh")) {
		t.Errorf("not executable: %q, %v", *got, err)
	}
}

// db-import and snapshot restore run on a stopped project: a global script alone must not fail them.
func TestHookGlobalOnlyWebStopped(t *testing.T) {
	p := hookProject(t, nil)
	writeFile(t, filepath.Join(config.Home(), "hooks", "post-db-import.d", "g.sh"), "#!/bin/sh\n")
	got := stubHookExec(t, false, nil)
	out, _, restore := ui.Capture(false)
	err := runHooks(p, "post-db-import")
	restore()
	if err != nil || len(*got) != 0 || !strings.Contains(out.String(), "hook post-db-import: lodev-shop-web is not running; skipped the ~/.lodev/hooks scripts") {
		t.Errorf("err %v ran %q out %q", err, *got, out.String())
	}
	p.Hooks = map[string][]config.HookStep{"post-db-import": {{Run: "x"}}}
	if err := runHooks(p, "post-db-import"); err == nil || err.Error() != "hook post-db-import: lodev-shop-web is not running" {
		t.Errorf("own steps: %v", err)
	}
}

func TestHookCommandPassedVerbatim(t *testing.T) {
	cmd := `echo "a b" $X; true`
	p := hookProject(t, map[string][]config.HookStep{"post-start": {{Run: cmd}}})
	got := stubHookExec(t, true, nil)
	if err := runHooks(p, "post-start"); err != nil {
		t.Fatal(err)
	}
	if want := env("post-start", "sh", "-c", cmd); len(*got) != 1 || !slices.Equal((*got)[0], want) {
		t.Errorf("got %q", *got)
	}
}

func TestHookScriptChecks(t *testing.T) {
	p := hookProject(t, map[string][]config.HookStep{"post-start": {{Script: ".lodev/hooks/x.sh"}}})
	stubHookExec(t, true, nil)
	if err := runHooks(p, "post-start"); err == nil || err.Error() != "hook post-start: .lodev/hooks/x.sh does not exist" {
		t.Errorf("missing: %v", err)
	}
	// A file that is not executable runs through its shebang's interpreter, or sh without one.
	x := filepath.Join(p.Root, ".lodev/hooks/x.sh")
	for _, tc := range []struct {
		body string
		want []string
	}{
		{"#!/usr/bin/env bash\necho\n", []string{"/usr/bin/env", "bash", "/app/.lodev/hooks/x.sh"}},
		{"#! /bin/bash -e\n", []string{"/bin/bash", "-e", "/app/.lodev/hooks/x.sh"}},
		{"echo no shebang\n", []string{"sh", "/app/.lodev/hooks/x.sh"}},
		{"", []string{"sh", "/app/.lodev/hooks/x.sh"}},
	} {
		writeHookFile(t, p, ".lodev/hooks/x.sh", 0o644)
		os.WriteFile(x, []byte(tc.body), 0o644)
		got := stubHookExec(t, true, nil)
		if err := runHooks(p, "post-start"); err != nil || len(*got) != 1 || !slices.Equal((*got)[0], env("post-start", tc.want...)) {
			t.Errorf("%q: ran %q, %v", tc.body, *got, err)
		}
	}
	os.Chmod(x, 0o755)
	got := stubHookExec(t, true, nil)
	if err := runHooks(p, "post-start"); err != nil || !slices.Equal((*got)[0], env("post-start", "/app/.lodev/hooks/x.sh")) {
		t.Errorf("script run %q, %v", *got, err)
	}
}

func TestHookFailureStops(t *testing.T) {
	p := hookProject(t, map[string][]config.HookStep{"post-start": {{Run: "one"}, {Run: "two"}, {Run: "three"}}})
	got := stubHookExec(t, true, map[string]error{"two": exitStatus(3)})
	err := runHooks(p, "post-start")
	if err == nil || err.Error() != "hook post-start failed: two: exit status 3" {
		t.Errorf("err = %v", err)
	}
	if len(*got) != 2 {
		t.Errorf("ran %q after the failure", *got)
	}
}

// Each step runs in its own stream block, its output inside; a failing block still fails the hook.
func TestHookStepsStream(t *testing.T) {
	p := hookProject(t, map[string][]config.HookStep{"post-start": {{Run: "one"}, {Run: "two"}}})
	stubHookExec(t, true, map[string]error{"two": exitStatus(3)})
	stubbed := dockerRunTo
	dockerRunTo = func(w io.Writer, a ...string) error {
		if !slices.Contains(a, "-T") { // a TTY exec cannot write into a pipe
			t.Errorf("hook exec without -T: %q", a)
		}
		return stubbed(w, a...)
	}
	_, o, restore := ui.Capture(false)
	defer restore()
	if err := runHooks(p, "post-start"); err == nil || err.Error() != "hook post-start failed: two: exit status 3" {
		t.Errorf("err = %v", err)
	}
	if got, want := o.String(), "post-start: one\nran one\n◇ post-start: one [0s]\npost-start: two\nran two\n■ post-start: two [0s]\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestHookWebNotRunning(t *testing.T) {
	p := hookProject(t, map[string][]config.HookStep{"post-start": {{Run: "x"}}})
	stubHookExec(t, false, nil)
	if err := runHooks(p, "post-start"); err == nil || err.Error() != "hook post-start: lodev-shop-web is not running" {
		t.Errorf("err = %v", err)
	}
	if err := runHooks(hookProject(t, nil), "post-start"); err != nil {
		t.Errorf("no hooks must not need the container: %v", err)
	}
}

func TestIsProjectDB(t *testing.T) {
	p := &config.Project{Name: "shop", Services: []string{"mysql", "mongodb"}}
	for _, c := range []struct {
		t    dbTarget
		want bool
	}{{dbTarget{"mysql", "shop"}, true}, {dbTarget{"mongodb", "shop"}, true}, {dbTarget{"mysql", "other"}, false}, {dbTarget{"mariadb", "shop"}, false}} {
		if got := isProjectDB(p, c.t); got != c.want {
			t.Errorf("%+v: %v", c.t, got)
		}
	}
	if !strings.Contains(fmt.Sprint(p.Services), "mongodb") {
		t.Fatal("fixture")
	}
}

// runCmdWithHooks runs a root command in the shop project with hooks in its config and records
// docker calls: hook steps by their last word, compose calls as "compose <sub>".
func runCmdWithHooks(t *testing.T, hooksYAML string, fail map[string]error, args ...string) ([]string, error) {
	t.Helper()
	root := newShop(t)
	writeShop(t, root, shopConf+hooksYAML)
	oldRun, oldUp, oldReady := dockerRun, containerRunning, userReady
	t.Cleanup(func() { dockerRun, containerRunning, userReady = oldRun, oldUp, oldReady })
	userReady = func(*config.Project, string) bool { return true }
	containerRunning = func(string) bool { return true }
	var calls []string
	dockerRun = func(a ...string) error {
		last := a[len(a)-1]
		if slices.Contains(a, "env") {
			calls = append(calls, "hook "+last)
			return fail[last]
		}
		calls = append(calls, "docker "+strings.Join(a[len(a)-1:], " "))
		return nil
	}
	c, _, _ := rootCmd.Find(args[:1])
	t.Cleanup(func() {
		c.Flags().VisitAll(func(f *pflag.Flag) { f.Value.Set(f.DefValue); f.Changed = false })
		rootCmd.SetArgs(nil)
	})
	rootCmd.SetArgs(args)
	err := rootCmd.Execute()
	return calls, err
}

func TestStopRunsPreStop(t *testing.T) {
	hooks := "hooks:\n  pre-stop: [\"php bin/console down\"]\n"
	calls, err := runCmdWithHooks(t, hooks, nil, "stop")
	if err != nil || !slices.Equal(calls, []string{"hook php bin/console down", "docker --remove-orphans"}) {
		t.Errorf("stop: %q %v", calls, err)
	}
	calls, err = runCmdWithHooks(t, hooks, map[string]error{"php bin/console down": exitStatus(1)}, "stop")
	if err == nil || !strings.HasSuffix(err.Error(), "(lodev stop shop --no-hooks stops anyway)") || slices.Contains(calls, "docker --remove-orphans") {
		t.Errorf("failing pre-stop: %q %v", calls, err)
	}
	calls, err = runCmdWithHooks(t, hooks, nil, "stop", "--no-hooks")
	if err != nil || !slices.Equal(calls, []string{"docker --remove-orphans"}) {
		t.Errorf("--no-hooks: %q %v", calls, err)
	}
}

func TestDBImportPostHook(t *testing.T) {
	root := newShop(t)
	writeShop(t, root, shopConf+"hooks:\n  post-db-import: [\"echo imported\"]\n")
	stubDBStream(t, "")
	ran := stubHookExec(t, true, nil)
	f := filepath.Join(t.TempDir(), "d.sql")
	os.WriteFile(f, []byte("SELECT 1;\n"), 0o644)
	if _, _, err := runConfig(t, newDBImportCmd, "-f", f); err != nil || len(*ran) != 1 {
		t.Errorf("own db: %q %v", *ran, err)
	}
	if _, _, err := runConfig(t, newDBImportCmd, "other", "-f", f); err != nil || len(*ran) != 1 {
		t.Errorf("other db must not run the hook: %q %v", *ran, err)
	}
	if _, _, err := runConfig(t, newDBImportCmd, "-f", f, "--no-hooks"); err != nil || len(*ran) != 1 {
		t.Errorf("--no-hooks: %q %v", *ran, err)
	}
}

// A stopped project has nothing to prepare: stop and restart skip pre-stop instead of failing.
func TestPreStopSkippedWhenStopped(t *testing.T) {
	hooks := "hooks:\n  pre-stop: [\"php bin/console down\"]\n"
	root := newShop(t)
	writeShop(t, root, shopConf+hooks)
	p, _ := currentProject()
	oldRun, oldUp, oldStart := dockerRun, containerRunning, startFn
	t.Cleanup(func() { dockerRun, containerRunning, startFn = oldRun, oldUp, oldStart })
	containerRunning = func(string) bool { return false }
	var calls []string
	dockerRun = func(a ...string) error { calls = append(calls, a[len(a)-1]); return nil }
	startFn = func(*config.Project, startOpts) error { calls = append(calls, "start"); return nil }
	if err := restartProject(p, startOpts{}); err != nil || !slices.Equal(calls, []string{"--remove-orphans", "start"}) {
		t.Errorf("restart a stopped project: %q %v", calls, err)
	}
	calls = nil
	rootCmd.SetArgs([]string{"stop"})
	t.Cleanup(func() { rootCmd.SetArgs(nil) })
	if err := rootCmd.Execute(); err != nil || !slices.Equal(calls, []string{"--remove-orphans"}) {
		t.Errorf("stop a stopped project: %q %v", calls, err)
	}
}

// removeWithHooks runs lodev remove on the shop project with hooksYAML, the web container up or
// not, and returns the hook steps and teardown calls in the order they ran.
func removeWithHooks(t *testing.T, hooksYAML string, running bool, fail map[string]error, setup func(), args ...string) ([]string, error) {
	t.Helper()
	root := newShop(t)
	calls := deleteFixture(t, nil)
	writeShop(t, root, shopConf+hooksYAML)
	if setup != nil {
		setup()
	}
	oldUp, oldReady := containerRunning, userReady
	t.Cleanup(func() { containerRunning, userReady = oldUp, oldReady })
	containerRunning = func(string) bool { return running }
	userReady = func(*config.Project, string) bool { return true }
	dockerRun = func(a ...string) error {
		if slices.Contains(a, "env") {
			*calls = append(*calls, "hook "+a[len(a)-1])
			return fail[a[len(a)-1]]
		}
		return nil
	}
	err := runRoot(t, append([]string{"remove", "--yes"}, args...)...)
	var got []string
	for _, c := range *calls {
		if strings.HasPrefix(c, "hook ") || strings.HasPrefix(c, "down ") {
			got = append(got, c)
		}
	}
	return got, err
}

func TestRemoveRunsPreRemove(t *testing.T) {
	hooks := "hooks:\n  pre-remove: [\"php bin/console down\"]\n"
	calls, err := removeWithHooks(t, hooks, true, nil, nil)
	if err != nil || !slices.Equal(calls, []string{"hook php bin/console down", "down lodev-shop"}) {
		t.Errorf("remove: %q %v", calls, err)
	}
	calls, err = removeWithHooks(t, hooks, true, map[string]error{"php bin/console down": exitStatus(1)}, nil)
	if err == nil || err.Error() != "hook pre-remove failed: php bin/console down: exit status 1 (lodev remove --no-hooks removes anyway)" || slices.Contains(calls, "down lodev-shop") {
		t.Errorf("failing pre-remove must keep the project: %q %v", calls, err)
	}
	calls, err = removeWithHooks(t, hooks, true, nil, nil, "--no-hooks")
	if err != nil || !slices.Equal(calls, []string{"down lodev-shop"}) {
		t.Errorf("--no-hooks: %q %v", calls, err)
	}
	// A stopped project has nothing to prepare, as for pre-stop.
	calls, err = removeWithHooks(t, hooks, false, nil, nil)
	if err != nil || !slices.Equal(calls, []string{"down lodev-shop"}) {
		t.Errorf("stopped: %q %v", calls, err)
	}
}

// remove <name> of a project whose folder is gone has no config to read: no pre-remove, not even ~/.lodev/hooks'.
func TestRemoveFolderGoneSkipsPreRemove(t *testing.T) {
	calls := deleteFixture(t, nil)
	globalHookScript(t, "pre-remove", "10-notify.sh", "")
	ran := stubHookExec(t, true, nil)
	register(t, "gone", filepath.Join(t.TempDir(), "deleted"))
	if err := runRoot(t, "remove", "gone", "--yes"); err != nil || len(*ran) != 0 {
		t.Errorf("ran %q %v", *ran, err)
	}
	if !slices.Contains(*calls, "down lodev-gone") {
		t.Errorf("not removed: %v", *calls)
	}
}

// globalHookScript writes an executable ~/.lodev/hooks/<event>.d/<name> script running body.
func globalHookScript(t *testing.T, event, name, body string) string {
	t.Helper()
	f := filepath.Join(globalHooksDir(), event+".d", name)
	writeFile(t, f, "#!/bin/sh\n"+body)
	if err := os.Chmod(f, 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

// recordPostRemove appends to $OUT what the script sees: its event, project, project root, folder,
// and whether the project was still registered.
const recordPostRemove = `reg=no; grep -q "\"$LODEV_PROJECT\"" "$LODEV_HOME/projects.json" 2>/dev/null && reg=yes
echo "$LODEV_HOOK $LODEV_PROJECT $LODEV_PROJECT_ROOT $(pwd -P) registered=$reg" >> "$OUT"
`

func readOut(t *testing.T, f string) string {
	t.Helper()
	b, _ := os.ReadFile(f)
	return string(b)
}

// post-remove runs the user's ~/.lodev/hooks scripts on the host once the project is gone.
func TestRemoveRunsPostRemoveOnHost(t *testing.T) {
	root := newShop(t)
	calls := deleteFixture(t, nil)
	register(t, "shop", root)
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("OUT", out)
	globalHookScript(t, "post-remove", "10-record.sh", recordPostRemove)
	hooksDir, _ := filepath.EvalSymlinks(globalHooksDir())
	rootReal, _ := filepath.EvalSymlinks(root)
	if err := runRoot(t, "remove", "--yes"); err != nil {
		t.Fatal(err)
	}
	// registered=no: the registry entry is teardown's last step, so the project was gone by then.
	want := "post-remove shop " + root + " " + hooksDir + " registered=no\n"
	if got := readOut(t, out); got != want && got != strings.Replace(want, root, rootReal, 1) {
		t.Errorf("script saw %q, want %q", got, want)
	}
	if !slices.Contains(*calls, "down lodev-shop") {
		t.Errorf("not removed: %v", *calls)
	}
	// --no-hooks skips it.
	os.Remove(out)
	register(t, "shop", root)
	if err := runRoot(t, "remove", "--yes", "--no-hooks"); err != nil || readOut(t, out) != "" {
		t.Errorf("--no-hooks ran %q %v", readOut(t, out), err)
	}
}

// The remove is done by then: a failing script only warns, and stops the rest.
func TestPostRemoveFailureWarns(t *testing.T) {
	root := newShop(t)
	deleteFixture(t, nil)
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("OUT", out)
	failing := globalHookScript(t, "post-remove", "10-fail.sh", "exit 3\n")
	globalHookScript(t, "post-remove", "20-record.sh", recordPostRemove)
	_, e, restore := ui.Capture(false)
	defer restore()
	if err := runRoot(t, "remove", "--yes"); err != nil {
		t.Fatalf("remove must succeed: %v", err)
	}
	if want := "hook post-remove failed: " + failing + ": exit status 3"; !strings.Contains(e.String(), want) {
		t.Errorf("stderr %q, want %q", e.String(), want)
	}
	if readOut(t, out) != "" {
		t.Errorf("a failing step must stop the rest: %q", readOut(t, out))
	}
	if err := os.Chmod(failing, 0o644); err != nil {
		t.Fatal(err)
	}
	e.Reset()
	register(t, "shop", root)
	if err := runRoot(t, "remove", "--yes"); err != nil {
		t.Fatal(err)
	}
	// Not executable: sh runs it through its shebang, and it fails the same way.
	if want := "hook post-remove failed: " + failing + ": exit status 3"; !strings.Contains(e.String(), want) {
		t.Errorf("stderr %q, want %q", e.String(), want)
	}
}

// remove <name> of a project whose folder is gone still runs post-remove: it needs no project config.
func TestRemoveFolderGoneRunsPostRemove(t *testing.T) {
	deleteFixture(t, nil)
	gone := filepath.Join(t.TempDir(), "deleted")
	register(t, "gone", gone)
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("OUT", out)
	globalHookScript(t, "post-remove", "10-record.sh", recordPostRemove)
	if err := runRoot(t, "remove", "gone", "--yes"); err != nil {
		t.Fatal(err)
	}
	if got := readOut(t, out); !strings.HasPrefix(got, "post-remove gone "+gone+" ") {
		t.Errorf("script saw %q", got)
	}
}

// A copy of a project (clone, worktree) shares its name, so its web container is the original's:
// remove must refuse before pre-remove runs anything in there.
func TestRemoveCopyRunsNoPreRemove(t *testing.T) {
	original := t.TempDir()
	writeFile(t, config.ProjectPath(original), shopConf)
	calls, err := removeWithHooks(t, "hooks:\n  pre-remove: [\"php bin/console down\"]\n", true, nil, func() { register(t, "shop", original) })
	if err == nil || !strings.HasPrefix(err.Error(), "this folder is a copy of project shop ("+original+")") || len(calls) != 0 {
		t.Errorf("copy: %q %v", calls, err)
	}
}
