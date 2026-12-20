package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"lodev/internal/config"
	"lodev/internal/templates"
	"lodev/internal/ui"
)

func TestCheckPortReportsPortInUse(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := checkPort(l.Addr().(*net.TCPAddr).Port); err == nil {
		t.Fatal("busy port not reported")
	}
}

func TestCheckPortReportsWildcardListener(t *testing.T) {
	// A listener on all interfaces (e.g. another dev proxy on :443) must count as a conflict.
	l, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := checkPort(l.Addr().(*net.TCPAddr).Port); err == nil {
		t.Fatal("wildcard listener not reported")
	}
}

func TestCheckPortFree(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	if err := checkPort(port); err != nil {
		t.Fatal(err)
	}
}

func TestPortsToCheck(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	g, _ := config.LoadGlobal()
	if got := PortsToCheck(g, true, false, false, false); len(got) != 0 {
		t.Fatalf("running stack must not be checked: %v", got)
	}
	if got := PortsToCheck(g, false, false, false, false); !slices.Equal(got, []int{80, 443, 10999}) {
		t.Fatal(got)
	}
	g.Ports.MySQL = "3306"
	if got := PortsToCheck(g, false, false, false, false); !slices.Equal(got, []int{80, 443, 10999, 3306}) {
		t.Fatal(got)
	}
	// Traefik down but our own MySQL up: its port is ours, not a conflict.
	if got := PortsToCheck(g, false, true, false, false); !slices.Equal(got, []int{80, 443, 10999}) {
		t.Fatal(got)
	}
	g.Ports.MySQL, g.Ports.MariaDB = "", "3307"
	if got := PortsToCheck(g, false, false, false, false); !slices.Equal(got, []int{80, 443, 10999, 3307}) {
		t.Fatal(got)
	}
	if got := PortsToCheck(g, false, false, true, false); !slices.Equal(got, []int{80, 443, 10999}) {
		t.Fatal(got)
	}
	g.Ports.MariaDB, g.Ports.MongoDB = "", "27017"
	if got := PortsToCheck(g, false, false, false, false); !slices.Equal(got, []int{80, 443, 10999, 27017}) {
		t.Fatal(got)
	}
	// Our own MongoDB already holds its port.
	if got := PortsToCheck(g, false, false, false, true); !slices.Equal(got, []int{80, 443, 10999}) {
		t.Fatal(got)
	}
}

// stubDocker records dockerRun calls and compose downs ("down <compose project>"), and answers every
// container state and the running projects with running.
func stubDocker(t *testing.T, running string) *[]string {
	t.Helper()
	oldRun, oldOut, oldState, oldDown, oldRunning, oldVols := dockerRun, dockerOutput, containerState, composeDownByName, runningWebContainers, labeledVolumes
	t.Cleanup(func() {
		dockerRun, dockerOutput, containerState, composeDownByName, runningWebContainers, labeledVolumes = oldRun, oldOut, oldState, oldDown, oldRunning, oldVols
	})
	labeledVolumes = func(bool) (map[string]string, error) { return map[string]string{}, nil }
	containerState = func(string) string { return running }
	runningWebContainers = func() ([]string, error) { return strings.Fields(running), nil }
	var calls []string
	composeDownByName = func(project string) error { calls = append(calls, "down "+project); return nil }
	dockerRun = func(a ...string) error { calls = append(calls, strings.Join(a, " ")); return nil }
	dockerOutput = func(a ...string) (string, error) {
		switch {
		case a[0] == "stop" || a[0] == "rm" || slices.Equal(a[:2], []string{"network", "rm"}):
			// Quiet calls: docker prints each removed ID, which must not reach the terminal.
			calls = append(calls, "quiet: "+strings.Join(a, " "))
		}
		return "", nil
	}
	return &calls
}

// stubPoweroff answers poweroff's docker queries: running maps each running web container to its
// project root ("" = no folder any more); runs records the docker commands that do the work.
func stubPoweroff(t *testing.T, running map[string]string) *[]string {
	t.Helper()
	oldRun, oldOut, oldProj, oldRunning := dockerRun, dockerOutput, projectContainers, runningWebContainers
	t.Cleanup(func() {
		dockerRun, dockerOutput, projectContainers, runningWebContainers = oldRun, oldOut, oldProj, oldRunning
	})
	var runs []string
	dockerRun = func(a ...string) error { runs = append(runs, strings.Join(a, " ")); return nil }
	runningWebContainers = func() ([]string, error) { return slices.Sorted(maps.Keys(running)), nil }
	projectContainers = func(string) ([]string, error) { return []string{"id1", "id2"}, nil }
	dockerOutput = func(a ...string) (string, error) {
		switch {
		case a[0] == "inspect":
			root := running[a[len(a)-1]]
			if root == "" {
				return "/gone/.lodev", nil
			}
			return filepath.Join(root, ".lodev"), nil
		}
		t.Fatalf("unexpected docker %q", a)
		return "", nil
	}
	return &runs
}

func TestPoweroff(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	os.MkdirAll(filepath.Dir(servicesFile()), 0o755)
	os.WriteFile(servicesFile(), nil, 0o644)
	a, _ := newProjectConfig(t.TempDir(), "a", "php", "", "", "")
	config.SaveProject(a)
	runs := stubPoweroff(t, map[string]string{"lodev-a-web": a.Root, "lodev-gone-web": ""})
	writeFile(t, projectRouteFile("a"), "x")
	writeFile(t, projectRouteFile("gone"), "x")
	out, _, restore := ui.Capture(false)
	defer restore()
	if err := poweroff(); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(config.TraefikDir(), "p-*.yaml")); len(left) > 0 {
		t.Errorf("route files kept: %v", left)
	}
	mustContain(t, out.String(), "Powering off lodev", "Stopping project a", "Stopping project gone", "lodev is powered off")
	if strings.Contains(out.String(), "✔ Container") {
		t.Errorf("lodev printed its own container lines:\n%s", out.String())
	}
	want := []string{
		// compose itself stops and removes the project and reports each container.
		"compose --progress plain --env-file /dev/null -p lodev-a -f " + composeFile(a) + " down",
		// No folder, no compose file: remove its containers by compose's project label.
		"rm -f id1 id2",
		"compose --progress plain --env-file /dev/null -p lodev-services -f " + servicesFile() + " down",
	}
	if !slices.Equal(*runs, want) {
		t.Errorf("runs:\n%s", strings.Join(*runs, "\n"))
	}
}

func TestPoweroffNoServicesFile(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	runs := stubPoweroff(t, nil)
	if err := poweroff(); err != nil {
		t.Fatal(err)
	}
	if len(*runs) != 0 {
		t.Errorf("runs: %v", *runs)
	}
}

func TestMergeServicesCompose(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	dir := filepath.Dir(servicesFile())
	os.MkdirAll(dir, 0o755)
	os.WriteFile(servicesFile(), []byte("name: lodev-services\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "a.compose.yml"), nil, 0o644)
	defer func(o func(...string) (string, error)) { composeConfig = o }(composeConfig)
	var args []string
	composeConfig = func(a ...string) (string, error) { args = a; return "name: lodev-services", nil }

	if err := mergeServicesCompose(); err != nil {
		t.Fatal(err)
	}
	var files []string
	for i, a := range args {
		if a == "-f" {
			files = append(files, args[i+1])
		}
	}
	if want := []string{servicesFile(), filepath.Join(dir, "a.compose.yml")}; !slices.Equal(files, want) {
		t.Errorf("files %v, want %v", files, want)
	}
	if b, _ := os.ReadFile(servicesFullFile()); string(b) != "# generated by lodev. Do NOT change anything\n# Merged from services.compose-base.yaml and the *.compose.yml files here: edit those instead.\nname: lodev-services\n" {
		t.Errorf("full = %q", b)
	}
	example := filepath.Join(dir, "example.compose.yml.example")
	if _, err := os.Stat(example); err != nil {
		t.Fatal("example not written:", err)
	}

	os.WriteFile(example, []byte("mine"), 0o644)
	if err := mergeServicesCompose(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(example); string(b) != "mine" {
		t.Errorf("example overwritten: %q", b)
	}

	composeConfig = func(...string) (string, error) { return "", errors.New("bad file") }
	if err := mergeServicesCompose(); err == nil {
		t.Fatal("broken custom file must fail")
	}
	if b, _ := os.ReadFile(servicesFullFile()); string(b) != "# generated by lodev. Do NOT change anything\n# Merged from services.compose-base.yaml and the *.compose.yml files here: edit those instead.\nname: lodev-services\n" {
		t.Errorf("full replaced after failed merge: %q", b)
	}
}

func TestServicesComposeFile(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	calls := stubDocker(t, "")
	servicesCompose("ps")
	os.MkdirAll(filepath.Dir(servicesFullFile()), 0o755)
	os.WriteFile(servicesFullFile(), nil, 0o644)
	servicesCompose("ps")
	want := []string{
		"compose --progress plain --env-file /dev/null -p lodev-services -f " + servicesFile() + " ps",
		"compose --progress plain --env-file /dev/null -p lodev-services -f " + servicesFullFile() + " ps",
	}
	if !slices.Equal(*calls, want) {
		t.Errorf("calls %v", *calls)
	}
}

func TestWarnImageChange(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	defer func(o func(...string) (string, error)) { dockerOutput = o }(dockerOutput)
	dockerOutput = func(a ...string) (string, error) {
		if a[len(a)-1] == "lodev-mysql" {
			return "mysql:8.0", nil
		}
		return "", errors.New("No such object")
	}
	g, _ := config.LoadGlobal()
	for ver, want := range map[string]string{"8.4": "lodev-mysql: mysql:8.0 → mysql:8.4", "8.0": ""} {
		g.Versions["mysql"] = ver
		_, stderr, restore := ui.Capture(false)
		warnImageChange(g)
		restore()
		if want == "" && stderr.Len() != 0 || want != "" && !strings.Contains(stderr.String(), want) {
			t.Errorf("mysql %s: stderr %q", ver, stderr.String())
		}
	}
}

func TestVolumesWarningNamesAllData(t *testing.T) {
	for _, svc := range []string{"MySQL", "MariaDB", "Redis", "OpenSearch", "RabbitMQ"} {
		if !strings.Contains(volumesWarning, svc) {
			t.Errorf("--volumes warning does not mention %s: %q", svc, volumesWarning)
		}
	}
}

func TestSetServiceKeepsComments(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LODEV_HOME", home)
	path := filepath.Join(home, "config.yaml")
	os.WriteFile(path, []byte("# mine\nservices:\n  redis: true\n"), 0o644)
	if err := setServices([]string{"rabbitmq"}, true); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if s := string(b); !strings.Contains(s, "# mine") || !strings.Contains(s, "rabbitmq: true") || strings.Contains(s, "ports:") {
		t.Fatalf("%s", s)
	}
}

// Compose starts mongodb again for an enabled mongo-express (depends_on), so the disable would not stick.
func TestCheckDisable(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	g, _ := config.LoadGlobal()
	g.Services["mongo-express"] = true
	err := checkDisable([]string{"mongodb"}, g)
	if err == nil || err.Error() != "mongo-express needs mongodb: run `lodev service disable mongo-express` first" {
		t.Errorf("err = %v", err)
	}
	for _, svc := range []string{"mongo-express", "redis"} {
		if err := checkDisable([]string{svc}, g); err != nil {
			t.Errorf("%s: %v", svc, err)
		}
	}
	if err := checkDisable([]string{"mongodb", "mongo-express"}, g); err != nil {
		t.Errorf("both at once: %v", err)
	}
	g.Services["mongo-express"] = false
	if err := checkDisable([]string{"mongodb"}, g); err != nil {
		t.Errorf("mongodb with mongo-express off: %v", err)
	}
}

type dataFix struct {
	calls     []string
	volumes   map[string]bool // named volumes that exist
	runErr    error
	container bool   // lodev-<svc> containers exist
	mounts    string // what `docker inspect` says is on the container's data folder: "<type> <source>"
}

// stubServiceData swaps the docker seams prepareServiceData uses.
func stubServiceData(t *testing.T) *dataFix {
	t.Helper()
	f := &dataFix{volumes: map[string]bool{}, container: true}
	oldRun, oldOut, oldCase := dockerRun, dockerOutput, caseInsensitive
	t.Cleanup(func() { dockerRun, dockerOutput, caseInsensitive = oldRun, oldOut, oldCase })
	caseInsensitive = func(string) (bool, error) { return false, nil }
	dockerRun = func(a ...string) error { f.calls = append(f.calls, strings.Join(a, " ")); return f.runErr }
	dockerOutput = func(a ...string) (string, error) {
		f.calls = append(f.calls, strings.Join(a, " "))
		switch {
		case a[0] == "volume" && a[1] == "inspect":
			if !f.volumes[a[2]] {
				return "", errors.New("no such volume")
			}
		case a[0] == "ps" && f.container:
			return "abc123", nil
		case a[0] == "inspect":
			if !f.container {
				return "", errors.New("no such object")
			}
			return f.mounts, nil
		}
		return "", nil
	}
	return f
}

func mountGlobal(t *testing.T) *config.Global {
	t.Helper()
	t.Setenv("LODEV_HOME", t.TempDir())
	g, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	g.MountPaths = map[string]string{}
	for _, s := range dataServices {
		g.MountPaths[s] = s
	}
	return g
}

func runs(calls []string) []string {
	var out []string
	for _, c := range calls {
		if strings.HasPrefix(c, "run ") || strings.HasPrefix(c, "stop ") {
			out = append(out, c)
		}
	}
	return out
}

func TestPrepareServiceDataCopies(t *testing.T) {
	f := stubServiceData(t)
	f.volumes["lodev-mysql"] = true
	g := mountGlobal(t)
	out, _, restore := ui.Capture(false)
	defer restore()
	if err := prepareServiceData(g, []string{"mysql", "mailpit"}); err != nil {
		t.Fatal(err)
	}
	path := g.MountPath("mysql")
	want := []string{"stop lodev-mysql", "run --rm --user 0 --entrypoint cp -v lodev-mysql:/from -v " + path + ":/to mysql:8.0 -a /from/. /to/"}
	if got := runs(f.calls); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	mustContain(t, out.String(), "Copied volume lodev-mysql to "+path+" (the volume is kept)")
}

func TestPrepareServiceDataKeepsData(t *testing.T) {
	f := stubServiceData(t)
	f.volumes["lodev-mysql"] = true
	g := mountGlobal(t)
	writeFile(t, filepath.Join(g.MountPath("mysql"), "ibdata1"), "x")
	if err := prepareServiceData(g, []string{"mysql"}); err != nil {
		t.Fatal(err)
	}
	if got := runs(f.calls); len(got) > 0 {
		t.Errorf("touched a folder with data: %v", got)
	}
}

// A case-insensitive folder (macOS's default): MySQL 8 refuses a Linux volume's data there (lower_case_table_names).
func TestPrepareServiceDataCaseInsensitiveMySQL(t *testing.T) {
	f := stubServiceData(t)
	f.volumes["lodev-mysql"], f.volumes["lodev-redis"] = true, true
	caseInsensitive = func(string) (bool, error) { return true, nil }
	g := mountGlobal(t)
	err := prepareServiceData(g, []string{"redis", "mysql"})
	want := "mysql: not copying volume lodev-mysql to " + g.MountPath("mysql") + ": the folder is case-insensitive and MySQL 8 refuses its data there (lower_case_table_names); keep the volume with lodev config-global --mysql-mount-path=, or use a case-sensitive folder"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v", err)
	}
	if got := strings.Join(runs(f.calls), "\n"); !strings.Contains(got, "lodev-redis:/from") || strings.Contains(got, "mysql") {
		t.Errorf("calls:\n%s", got)
	}
}

func TestCaseInsensitive(t *testing.T) {
	ref := t.TempDir()
	writeFile(t, filepath.Join(ref, "probe"), "x")
	_, err := os.Stat(filepath.Join(ref, "PROBE"))
	dir := t.TempDir()
	got, gerr := caseInsensitive(dir)
	if gerr != nil || got != (err == nil) {
		t.Fatalf("caseInsensitive = %v, %v; want %v", got, gerr, err == nil)
	}
	if entries, _ := os.ReadDir(dir); len(entries) > 0 {
		t.Errorf("probe left behind: %v", entries)
	}
}

func TestPrepareServiceDataNoVolume(t *testing.T) {
	f := stubServiceData(t)
	g := mountGlobal(t)
	if err := prepareServiceData(g, []string{"redis"}); err != nil {
		t.Fatal(err)
	}
	if got := runs(f.calls); len(got) > 0 {
		t.Errorf("copied without a volume: %v", got)
	}
	if fi, err := os.Stat(g.MountPath("redis")); err != nil || !fi.IsDir() {
		t.Errorf("folder not created: %v", err)
	}
}

func TestPrepareServiceDataNoContainer(t *testing.T) {
	f := stubServiceData(t)
	f.volumes["lodev-redis"], f.container = true, false
	g := mountGlobal(t)
	if err := prepareServiceData(g, []string{"redis"}); err != nil {
		t.Fatal(err)
	}
	if got := runs(f.calls); len(got) != 1 || !strings.HasPrefix(got[0], "run ") {
		t.Errorf("calls %v", got)
	}
}

func TestPrepareServiceDataOpenSearchMode(t *testing.T) {
	stubServiceData(t)
	g := mountGlobal(t)
	if err := prepareServiceData(g, []string{"opensearch"}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(g.MountPath("opensearch")); err != nil || fi.Mode().Perm() != 0o777 {
		t.Errorf("opensearch folder %v %v", fi.Mode(), err)
	}
}

func TestPrepareServiceDataOff(t *testing.T) {
	f := stubServiceData(t)
	f.mounts = "volume /var/lib/docker/volumes/lodev-mysql/_data"
	g := mountGlobal(t)
	g.MountPaths = nil
	if err := prepareServiceData(g, []string{"mysql"}); err != nil {
		t.Fatal(err)
	}
	if got := runs(f.calls); len(got) > 0 {
		t.Errorf("docker runs without a mount path: %v", got)
	}
	if _, err := os.Stat(filepath.Join(g.DataPath(), "mysql")); err == nil {
		t.Error("folder created without a mount path")
	}
}

func TestPrepareServiceDataCopyFails(t *testing.T) {
	f := stubServiceData(t)
	f.volumes["lodev-mysql"], f.runErr = true, errors.New("boom")
	g := mountGlobal(t)
	err := prepareServiceData(g, []string{"mysql"})
	if err == nil || !strings.Contains(err.Error(), g.MountPath("mysql")) || !strings.Contains(err.Error(), "empty") {
		t.Errorf("err = %v", err)
	}
}

// offGlobal is mountGlobal after mysql's mount path was removed, its container still on the folder.
func offGlobal(t *testing.T, f *dataFix) (*config.Global, string) {
	t.Helper()
	g := mountGlobal(t)
	path := filepath.Join(t.TempDir(), "my data")
	writeFile(t, filepath.Join(path, "ibdata1"), "x")
	delete(g.MountPaths, "mysql")
	f.mounts = "bind " + path
	return g, path
}

func TestPrepareServiceDataCopiesBack(t *testing.T) {
	f := stubServiceData(t)
	g, path := offGlobal(t, f)
	out, _, restore := ui.Capture(false)
	defer restore()
	if err := prepareServiceData(g, []string{"mysql"}); err != nil {
		t.Fatal(err)
	}
	kept, _ := filepath.Glob(path + ".copied-*")
	if len(kept) != 1 {
		t.Fatalf("folder not renamed: %v", kept)
	}
	// The volume's old data goes to a second volume first: it is never only in the folder.
	backup := "lodev-mysql-before-" + strings.TrimPrefix(kept[0], path+".copied-")
	want := []string{"stop lodev-mysql", "run --rm --user 0 --entrypoint sh -v " + path + ":/from -v lodev-mysql:/to -v " + backup + ":/keep mysql:8.0 -c cp -a /to/. /keep/ && find /to -mindepth 1 -delete && cp -a /from/. /to/"}
	if got := runs(f.calls); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !slices.Contains(f.calls, `inspect -f {{range .Mounts}}{{if eq .Destination "/var/lib/mysql"}}{{.Type}} {{.Source}}{{end}}{{end}} lodev-mysql`) {
		t.Errorf("data folder not inspected: %v", f.calls)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("folder not renamed")
	}
	if _, err := os.Stat(filepath.Join(kept[0], "ibdata1")); err != nil {
		t.Errorf("data not kept: %v", err)
	}
	mustContain(t, out.String(), "Copied "+path+" back to volume lodev-mysql (the folder is kept as "+kept[0]+", the volume's old data as volume "+backup+")")
}

// Without its container lodev cannot tell which folder the data was in: nothing to copy.
func TestPrepareServiceDataCopyBackNoContainer(t *testing.T) {
	f := stubServiceData(t)
	g, path := offGlobal(t, f)
	f.container = false
	if err := prepareServiceData(g, []string{"mysql"}); err != nil {
		t.Fatal(err)
	}
	if got := runs(f.calls); len(got) > 0 {
		t.Errorf("calls %v", got)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("folder moved: %v", err)
	}
}

func TestPrepareServiceDataCopyBackEmptyFolder(t *testing.T) {
	f := stubServiceData(t)
	g, path := offGlobal(t, f)
	os.Remove(filepath.Join(path, "ibdata1"))
	if err := prepareServiceData(g, []string{"mysql"}); err != nil {
		t.Fatal(err)
	}
	if got := runs(f.calls); len(got) > 0 {
		t.Errorf("copied an empty folder: %v", got)
	}
}

func TestPrepareServiceDataCopyBackFails(t *testing.T) {
	f := stubServiceData(t)
	g, path := offGlobal(t, f)
	f.runErr = errors.New("boom")
	err := prepareServiceData(g, []string{"mysql"})
	if err == nil || !strings.Contains(err.Error(), "copy "+path+" back to volume lodev-mysql") {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(path, "ibdata1")); err != nil {
		t.Errorf("folder touched after a failed copy: %v", err)
	}
}

// On Linux a database chowns its folder to its own UID (often 0700/0750): lodev cannot read it then.
func TestPrepareServiceDataUnreadableFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads anything")
	}
	f := stubServiceData(t)
	f.volumes["lodev-mysql"], f.volumes["lodev-opensearch"] = true, true
	g := mountGlobal(t)
	for _, svc := range []string{"mysql", "opensearch"} {
		writeFile(t, filepath.Join(g.MountPath(svc), "data"), "x")
		os.Chmod(g.MountPath(svc), 0o300) // not listable, like a folder owned by another UID
		defer os.Chmod(g.MountPath(svc), 0o755)
	}
	if err := prepareServiceData(g, []string{"mysql"}); err != nil {
		t.Fatalf("unreadable folder: %v", err)
	}
	if got := runs(f.calls); len(got) > 0 {
		t.Errorf("copied into an unreadable folder: %v", got)
	}
	// An existing opensearch folder is opensearch's own: no chmod (it fails on another UID's folder).
	os.Chmod(g.MountPath("opensearch"), 0o700)
	if err := prepareServiceData(g, []string{"opensearch"}); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(g.MountPath("opensearch")); fi.Mode().Perm() != 0o700 {
		t.Errorf("existing opensearch folder re-chmodded: %v", fi.Mode())
	}
}

func TestSharedServiceArgs(t *testing.T) {
	got, err := sharedServiceArgs([]string{"redis", "rabbitmq", "redis"})
	if err != nil || !slices.Equal(got, []string{"redis", "rabbitmq"}) {
		t.Errorf("got %q, %v", got, err)
	}
	if _, err := sharedServiceArgs([]string{"redis", "postgres"}); err == nil || !strings.HasPrefix(err.Error(), `unknown service "postgres"`) {
		t.Errorf("unknown: %v", err)
	}
}

func TestSetServices(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	if err := setServices([]string{"rabbitmq", "mongodb"}, true); err != nil {
		t.Fatal(err)
	}
	g, _ := config.LoadGlobal()
	if !g.Services["rabbitmq"] || !g.Services["mongodb"] {
		t.Errorf("services %v", g.Services)
	}
}

// lodev.cnf starts generated: only comments and an empty [mysqld], so the server's defaults apply.
// lodev rewrites it while the marker line is there; without it, it is the user's.
func TestEnsureDBConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LODEV_HOME", home)
	if err := ensureDBConfig(); err != nil {
		t.Fatal(err)
	}
	want, _ := templates.FS.ReadFile("db.cnf")
	for _, db := range []string{"mysql", "mariadb"} {
		b, err := os.ReadFile(filepath.Join(home, "services", db, "lodev.cnf"))
		if err != nil || !bytes.Equal(b, want) || !strings.HasPrefix(string(b), templates.GeneratedMarker+"\n") {
			t.Fatalf("%s: %q %v", db, b, err)
		}
		for _, line := range strings.Split(string(b), "\n") {
			if line != "" && line != "[mysqld]" && !strings.HasPrefix(line, "#") {
				t.Errorf("%s: active setting %q", db, line)
			}
		}
		if !strings.Contains(string(b), "# max_allowed_packet=500M") || strings.Contains(string(b), "only when it is missing") {
			t.Errorf("%s: %q", db, b)
		}
	}
	// Still generated: rewritten.
	gen := filepath.Join(home, "services", "mysql", "lodev.cnf")
	os.WriteFile(gen, []byte(templates.GeneratedMarker+"\n[mysqld]\nmax_connections=500\n"), 0o644)
	// The marker deleted: the user's.
	mine := filepath.Join(home, "services", "mariadb", "lodev.cnf")
	os.WriteFile(mine, []byte("[mysqld]\nmax_connections=500\n"), 0o644)
	if err := ensureDBConfig(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(gen); !bytes.Equal(b, want) {
		t.Errorf("generated config not rewritten: %q", b)
	}
	if b, _ := os.ReadFile(mine); string(b) != "[mysqld]\nmax_connections=500\n" {
		t.Errorf("user's config overwritten: %q", b)
	}
}

// shippedOldDBConfig is lodev.cnf as lodev wrote it from ebf948b until a0fb584.
const shippedOldDBConfig = `# lodev's MySQL/MariaDB settings, mounted as /etc/mysql/conf.d/zz-lodev.cnf. Edit freely: lodev
# writes this file only when it is missing. Apply with ` + "`docker restart lodev-mysql`" + ` (or lodev-mariadb).
[mysqld]
sql_mode="STRICT_TRANS_TABLES,ERROR_FOR_DIVISION_BY_ZERO,NO_ENGINE_SUBSTITUTION"
# loose-: only MySQL 8.0 has this option; MySQL 8.4+ and MariaDB would refuse to start on it.
loose-default_authentication_plugin=mysql_native_password
max_allowed_packet=500M
wait_timeout=28800
interactive_timeout=28800
# Binary logs: rotate at 100M, keep 10 days. binlog_expire_logs_seconds, not expire_logs_days:
# MySQL 8.4 removed that one and refuses to start on it; MySQL 8.0+ and MariaDB read this one.
binlog_expire_logs_seconds=864000
max_binlog_size=100M
`

// firstShippedDBConfig is lodev.cnf as lodev wrote it from 3719700 until ebf948b: no binlog lines.
const firstShippedDBConfig = `# lodev's MySQL/MariaDB settings, mounted as /etc/mysql/conf.d/zz-lodev.cnf. Edit freely: lodev
# writes this file only when it is missing. Apply with ` + "`docker restart lodev-mysql`" + ` (or lodev-mariadb).
[mysqld]
sql_mode="STRICT_TRANS_TABLES,ERROR_FOR_DIVISION_BY_ZERO,NO_ENGINE_SUBSTITUTION"
# loose-: only MySQL 8.0 has this option; MySQL 8.4+ and MariaDB would refuse to start on it.
loose-default_authentication_plugin=mysql_native_password
max_allowed_packet=500M
wait_timeout=28800
interactive_timeout=28800
`

// An untouched lodev.cnf an older lodev shipped is backed up and replaced in place: the file is
// bind-mounted on its own, so a new inode would leave the running server on the old one.
func TestEnsureDBConfigBacksUpOldDefaults(t *testing.T) {
	for name, old := range map[string]string{"3719700": firstShippedDBConfig, "ebf948b": shippedOldDBConfig} {
		t.Run(name, func(t *testing.T) { backsUpOldDefaults(t, old) })
	}
}

func backsUpOldDefaults(t *testing.T, old string) {
	home := t.TempDir()
	t.Setenv("LODEV_HOME", home)
	f := filepath.Join(home, "services", "mysql", "lodev.cnf")
	os.MkdirAll(filepath.Dir(f), 0o755)
	os.WriteFile(f, []byte(old), 0o644)
	before, _ := os.Stat(f)
	_, e, restore := ui.Capture(false)
	err := ensureDBConfig()
	restore()
	if err != nil {
		t.Fatal(err)
	}
	want, _ := templates.FS.ReadFile("db.cnf")
	if b, _ := os.ReadFile(f); !bytes.Equal(b, want) {
		t.Errorf("not replaced: %q", b)
	}
	if after, _ := os.Stat(f); !os.SameFile(before, after) {
		t.Error("replaced with a new file, not in place")
	}
	baks, _ := filepath.Glob(f + ".bak-*")
	if len(baks) != 1 {
		t.Fatalf("backups %v", baks)
	}
	if b, _ := os.ReadFile(baks[0]); string(b) != old {
		t.Errorf("backup %q", b)
	}
	if !strings.Contains(e.String(), f+" held lodev's old MySQL settings: kept as "+baks[0]) {
		t.Errorf("stderr %q", e.String())
	}
}

// A generated lodev.cnf is rewritten in place too: the mounted file and the one on disk stay the same.
func TestEnsureDBConfigRewritesGeneratedInPlace(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LODEV_HOME", home)
	f := filepath.Join(home, "services", "mysql", "lodev.cnf")
	os.MkdirAll(filepath.Dir(f), 0o755)
	os.WriteFile(f, []byte(templates.GeneratedMarker+"\n[mysqld]\nmax_connections=500\n"), 0o644)
	before, _ := os.Stat(f)
	if err := ensureDBConfig(); err != nil {
		t.Fatal(err)
	}
	want, _ := templates.FS.ReadFile("db.cnf")
	if b, _ := os.ReadFile(f); !bytes.Equal(b, want) {
		t.Errorf("not rewritten: %q", b)
	}
	if after, _ := os.Stat(f); !os.SameFile(before, after) {
		t.Error("rewritten as a new file, not in place")
	}
	if baks, _ := filepath.Glob(f + ".bak-*"); len(baks) != 0 {
		t.Errorf("backups %v", baks)
	}
}

// Without the lodev-generated line the file is the user's: not written at all, not even touched,
// and nothing is said about it.
func TestEnsureDBConfigNeverWritesTakenOverFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LODEV_HOME", home)
	f := filepath.Join(home, "services", "mysql", "lodev.cnf")
	os.MkdirAll(filepath.Dir(f), 0o755)
	os.WriteFile(f, []byte("[mysqld]\nmax_connections=500\n"), 0o644)
	old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	os.Chtimes(f, old, old)
	_, e, restore := ui.Capture(false)
	err := ensureDBConfig()
	restore()
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(f); string(b) != "[mysqld]\nmax_connections=500\n" {
		t.Errorf("changed: %q", b)
	}
	if st, _ := os.Stat(f); !st.ModTime().Equal(old) {
		t.Errorf("written: mtime %v", st.ModTime())
	}
	if baks, _ := filepath.Glob(f + ".bak-*"); len(baks) != 0 || e.String() != "" {
		t.Errorf("backups %v, stderr %q", baks, e.String())
	}
}

// An old lodev.cnf the user edited (its header said "Edit freely") is theirs: left as it is, with a
// warning on how to take the new one.
func TestEnsureDBConfigKeepsEditedOldFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LODEV_HOME", home)
	f := filepath.Join(home, "services", "mysql", "lodev.cnf")
	edited := strings.Replace(shippedOldDBConfig, "max_allowed_packet=500M", "max_allowed_packet=1G", 1)
	os.MkdirAll(filepath.Dir(f), 0o755)
	os.WriteFile(f, []byte(edited), 0o644)
	_, e, restore := ui.Capture(false)
	err := ensureDBConfig()
	restore()
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(f); string(b) != edited {
		t.Errorf("edited config changed: %q", b)
	}
	if baks, _ := filepath.Glob(f + ".bak-*"); len(baks) != 0 {
		t.Errorf("backups %v", baks)
	}
	if !strings.Contains(e.String(), f+" is an older lodev's file you edited: left as it is") {
		t.Errorf("stderr %q", e.String())
	}
}

func TestEnsureDBConfigMovesOldFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LODEV_HOME", home)
	old := filepath.Join(home, "mariadb", "lodev.cnf")
	os.MkdirAll(filepath.Dir(old), 0o755)
	os.WriteFile(old, []byte("[mysqld]\nmine=1\n"), 0o644)
	if err := ensureDBConfig(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "services", "mariadb", "lodev.cnf")); string(b) != "[mysqld]\nmine=1\n" {
		t.Errorf("old config not moved: %q", b)
	}
	if _, err := os.Stat(filepath.Join(home, "mariadb")); err == nil {
		t.Error("old folder left behind")
	}
}

func TestServicesComposeFileNames(t *testing.T) {
	t.Setenv("LODEV_HOME", "/h")
	if servicesFile() != "/h/services/services.compose-base.yaml" || servicesFullFile() != "/h/services/services.compose-full.yaml" {
		t.Errorf("%s %s", servicesFile(), servicesFullFile())
	}
}

// Before the first `service start` of a lodev that renamed the compose files, only the old names
// exist: poweroff and service stop must still reach the running services.
func TestPoweroffOldServicesFiles(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	dir := filepath.Dir(servicesFile())
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "compose.yaml"), nil, 0o644)
	os.WriteFile(filepath.Join(dir, "compose-full.yaml"), nil, 0o644)
	runs := stubPoweroff(t, nil)
	if err := poweroff(); err != nil {
		t.Fatal(err)
	}
	want := []string{"compose --progress plain --env-file /dev/null -p lodev-services -f " + filepath.Join(dir, "compose-full.yaml") + " down"}
	if !slices.Equal(*runs, want) {
		t.Errorf("runs %q, want %q", *runs, want)
	}
}

func TestServicesComposeFileOrder(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	dir := filepath.Dir(servicesFile())
	os.MkdirAll(dir, 0o755)
	if got := servicesComposeFile(); got != "" {
		t.Errorf("none: %q", got)
	}
	for _, n := range []string{"compose.yaml", "compose-full.yaml", "services.compose-base.yaml", "services.compose-full.yaml"} {
		os.WriteFile(filepath.Join(dir, n), nil, 0o644)
		if got := servicesComposeFile(); got != filepath.Join(dir, n) {
			t.Errorf("after %s: %q", n, got)
		}
	}
}

func TestCustomServices(t *testing.T) {
	f := filepath.Join(t.TempDir(), "full.yaml")
	os.WriteFile(f, []byte("services:\n  traefik: {}\n  mysql: {}\n  syspro-forward-80: {}\n  adminer: {}\n"), 0o644)
	got, err := customServices(f)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"adminer", "syspro-forward-80"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if _, err := customServices(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Error("missing file must fail")
	}
}

// mergedServices is a merged services file on tld test: the four UIs as the template routes them, and a custom adminer.
const mergedServices = `services:
  mailpit: {environment: {VIRTUAL_HOST: mailpit.test, VIRTUAL_PORT: "8025"}, networks: {lodev: null}}
  phpmyadmin: {environment: {VIRTUAL_HOST: phpmyadmin.test}, networks: {lodev: null}}
  rabbitmq: {environment: {VIRTUAL_HOST: rabbitmq.test, VIRTUAL_PORT: "15672"}, networks: {lodev: null}}
  mongo-express: {environment: {VIRTUAL_HOST: mongo.test, VIRTUAL_PORT: "8081"}, networks: {lodev: null}}
  adminer: {environment: {VIRTUAL_HOST: adminer.test, VIRTUAL_PORT: "8080"}, networks: {lodev: null}}
`

func TestServicesDomainsNoRepeats(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	got, err := servicesDomains([]byte(mergedServices))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"adminer.test", "mailpit.test", "mongo.test", "phpmyadmin.test", "rabbitmq.test"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestServicesComposeUpKeepsOldCertsUntilUp(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	old := filepath.Join(config.Home(), "certs", "dynamic.yaml")
	writeFile(t, old, "old")
	defer func(o func(...string) error) { dockerRun = o }(dockerRun)
	dockerRun = func(...string) error { return errors.New("up failed") }
	if err := servicesComposeUp([]string{"up", "-d", "traefik"}); err == nil {
		t.Fatal("want the up error")
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatalf("dynamic.yaml removed although up failed: %v", err)
	}
	dockerRun = func(...string) error { return nil }
	if err := servicesComposeUp([]string{"up", "-d", "traefik"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("dynamic.yaml kept after up: %v", err)
	}
}

// Enabling one database turns the other off only when either publishes a host port (both want it).
func TestEnableServicesDBPorts(t *testing.T) {
	for _, c := range []struct {
		global  string
		mysqlOn bool
	}{
		{"services:\n  mysql: true\n", true},
		{"ports:\n  mysql: \"3306\"\nservices:\n  mysql: true\n", false},
		{"ports:\n  mariadb: \"3307\"\nservices:\n  mysql: true\n", false},
	} {
		t.Setenv("LODEV_HOME", t.TempDir())
		writeGlobalFile(t, c.global)
		calls := stubDocker(t, "")
		defer func(o func(...string) error) { servicesUpFn = o }(servicesUpFn)
		servicesUpFn = func(...string) error { return nil }
		_, e, restore := ui.Capture(false)
		if err := enableServices([]string{"mariadb"}); err != nil {
			t.Fatal(err)
		}
		restore()
		g, err := config.LoadGlobal()
		if err != nil {
			t.Fatal(err)
		}
		removed := slices.ContainsFunc(*calls, func(s string) bool { return strings.HasSuffix(s, "rm -sf mysql") })
		warned := strings.Contains(e.String(), "mysql is turned off: it and mariadb cannot both publish a host port")
		if !g.Services["mariadb"] || g.Services["mysql"] != c.mysqlOn || removed == c.mysqlOn || warned == c.mysqlOn {
			t.Errorf("%q: services %v, removed %v, stderr %q", c.global, g.Services, removed, e.String())
		}
	}
}

// Enabling a search service whose version rejects typed mappings warns: apps like Magento 2.4.4 need
// Elasticsearch 7.
func TestEnableServicesTypedMappingWarning(t *testing.T) {
	const esWarn = "elasticsearch 8.15.0 rejects typed mappings (include_type_name): apps that send them, like Magento 2.4.4, need versions.elasticsearch 7.x"
	const osWarn = "opensearch 2 rejects typed mappings (include_type_name): apps that send them, like Magento 2.4.4, need the elasticsearch service at 7.x"
	for _, c := range []struct{ global, svc, want string }{
		{"versions:\n  elasticsearch: \"8.15.0\"\n", "elasticsearch", esWarn},
		{"", "elasticsearch", ""},
		{"", "opensearch", osWarn},
		{"versions:\n  opensearch: \"1.3\"\n", "opensearch", ""},
		{"", "redis", ""},
	} {
		t.Setenv("LODEV_HOME", t.TempDir())
		writeGlobalFile(t, c.global)
		stubDocker(t, "")
		defer func(o func(...string) error) { servicesUpFn = o }(servicesUpFn)
		servicesUpFn = func(...string) error { return nil }
		_, e, restore := ui.Capture(false)
		if err := enableServices([]string{c.svc}); err != nil {
			t.Fatal(err)
		}
		restore()
		if got := strings.Contains(e.String(), "rejects typed mappings"); got != (c.want != "") || (c.want != "" && !strings.Contains(e.String(), c.want)) {
			t.Errorf("%s %q: stderr %q", c.svc, c.global, e.String())
		}
	}
}

// Compose calls run in a stream block with plain progress lines; logs -f stays on the terminal.
func TestServicesComposeStreamsLogsAttached(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	oldRun, oldTo := dockerRun, dockerRunTo
	t.Cleanup(func() { dockerRun, dockerRunTo = oldRun, oldTo })
	var attached, streamed []string
	dockerRun = func(a ...string) error { attached = append(attached, strings.Join(a, " ")); return nil }
	dockerRunTo = func(w io.Writer, a ...string) error {
		streamed = append(streamed, strings.Join(a, " "))
		fmt.Fprintln(w, "Container lodev-redis Error")
		return errors.New("exit status 1")
	}
	_, o, restore := ui.Capture(false)
	defer restore()
	if err := servicesCompose("up", "-d", "redis"); err == nil || err.Error() != "exit status 1" {
		t.Errorf("err = %v", err)
	}
	if want := []string{"compose --progress plain --env-file /dev/null -p lodev-services -f " + servicesFile() + " up -d redis"}; !slices.Equal(streamed, want) {
		t.Errorf("streamed %q, want %q", streamed, want)
	}
	if got, want := o.String(), "compose up lodev-services\nContainer lodev-redis Error\n■ compose up lodev-services [0s]\n"; got != want {
		t.Errorf("output %q, want %q", got, want)
	}
	if err := runRoot(t, "service", "logs", "redis"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"compose --env-file /dev/null -p lodev-services -f " + servicesFile() + " logs -f redis"}; !slices.Equal(attached, want) {
		t.Errorf("attached %q, want %q", attached, want)
	}
}

// compose down cannot remove the lodev network while a forwarder is on it.
func TestServicesDownRemovesForwardersFirst(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	runs := stubPoweroff(t, nil)
	oldRemove := removeForwarders
	t.Cleanup(func() { removeForwarders = oldRemove })
	removeForwarders = func() { *runs = append(*runs, "rm forwarders") }
	if err := servicesCompose("down"); err != nil {
		t.Fatal(err)
	}
	if len(*runs) != 2 || (*runs)[0] != "rm forwarders" || !strings.HasSuffix((*runs)[1], " down") {
		t.Errorf("runs %q", *runs)
	}
	*runs = nil
	servicesCompose("up", "-d")
	if slices.Contains(*runs, "rm forwarders") {
		t.Errorf("up removed the forwarders: %q", *runs)
	}
}
