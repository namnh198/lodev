package cmd

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"lodev/internal/config"
	"lodev/internal/registry"
)

func TestCleanKeep(t *testing.T) {
	g, _ := config.ParseGlobal(nil)
	keep := cleanKeep(g, registry.Registry{"shop": {}})
	for _, v := range config.SupportedPHP {
		if !keep[config.PHPImage(v)] {
			t.Errorf("%s not kept", config.PHPImage(v))
		}
	}
	for _, ref := range []string{"lodev/opensearch:2", "lodev/mkcert:latest", "lodev/shop-web:latest"} {
		if !keep[ref] {
			t.Errorf("%s not kept", ref)
		}
	}
}

// TestCleanKeepRegistryImage: a stable release runs on the registry image it pulled, so only older
// ones go; nightly and dev builds build the image here, so every registry image goes.
func TestCleanKeepRegistryImage(t *testing.T) {
	old := config.ImageTag
	t.Cleanup(func() { config.ImageTag = old })
	g, _ := config.ParseGlobal(nil)
	for tag, kept := range map[string]bool{"v0.1.8": true, "v0.1.8-3-gabc1234": false, "dev": false} {
		config.ImageTag = tag
		if got := cleanKeep(g, nil)[config.RegistryRepo+":"+tag]; got != kept {
			t.Errorf("%s: registry image kept %v, want %v", tag, got, kept)
		}
	}
}

func TestCleanCandidates(t *testing.T) {
	cur := config.PHPImage("8.4")
	imgs := []imageInfo{
		{"lodev/webserver:v0.1.0", "aaa111", "1.1GB"}, {"lodev/webserver:v0.1.0-legacy-7.4", "bbb222", "300MB"},
		{"lodev/php:latest", "ccc333", "1GB"}, {"lodev/gone-web:latest", "ddd444", "1.2GB"},
		{"nginx:latest", "eee555", "190MB"}, {cur, "fff666", "1.1GB"}, {"lodev/shop-web:latest", "ggg777", "1.3GB"},
		{config.RegistryRepo + ":v0.0.9", "hhh888", "1.1GB"}, {"ghcr.io/someone/else:v1", "iii999", "50MB"},
	}
	keep := map[string]bool{cur: true, "lodev/shop-web:latest": true}
	var got []string
	for _, c := range cleanCandidates(imgs, nil, keep) {
		got = append(got, c.Ref)
	}
	want := []string{"lodev/webserver:v0.1.0", "lodev/webserver:v0.1.0-legacy-7.4", "lodev/php:latest", "lodev/gone-web:latest",
		config.RegistryRepo + ":v0.0.9"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

func TestCleanKeepsUsedImages(t *testing.T) {
	imgs := []imageInfo{{"lodev/old-web:latest", "aaa111", "1GB"}, {"lodev/webserver:v0.0.9", "bbb222bbb222", "1GB"}, {"lodev/php:latest", "ccc333", "1GB"}}
	// ps -a lists a stopped container's image by ref, and by short ID once its tag moved.
	used := map[string]bool{"lodev/old-web": true, "bbb222bbb222": true}
	got := cleanCandidates(imgs, used, nil)
	if len(got) != 1 || got[0].Ref != "lodev/php:latest" {
		t.Errorf("got %+v", got)
	}
}

func stubClean(t *testing.T, rmiFail string) *[]string {
	t.Helper()
	t.Setenv("LODEV_HOME", t.TempDir())
	oldOut, oldRun, oldTo, oldImgs, oldLodev, oldDown, oldVols := dockerOutput, dockerRun, dockerRunTo, containerImages, lodevContainers, composeDownByName, labeledVolumes
	t.Cleanup(func() {
		dockerOutput, dockerRun, dockerRunTo, containerImages, lodevContainers, composeDownByName, labeledVolumes = oldOut, oldRun, oldTo, oldImgs, oldLodev, oldDown, oldVols
	})
	labeledVolumes = func(bool) (map[string]string, error) { return map[string]string{}, nil }
	var calls []string
	containerImages = func() ([]string, error) { return nil, nil }
	composeDownByName = func(project string) error { calls = append(calls, "down "+project); return nil }
	lodevContainers = func() ([]string, error) { return nil, nil }
	dockerOutput = func(a ...string) (string, error) {
		switch a[0] {
		case "images":
			if !slices.Contains(a, "reference="+config.RegistryRepo) {
				t.Errorf("images does not list the registry images: %q", a)
			}
			return "lodev/php:latest\tccc333\t1GB\nlodev/webserver:v0.0.1\tddd444\t1.1GB\n" + config.RegistryRepo + ":v0.0.1\tjjj000\t1.1GB", nil
		case "system":
			return "Images\t3GB\nBuild Cache\t2.5GB", nil
		case "rmi":
			calls = append(calls, strings.Join(a, " "))
			if a[1] == rmiFail {
				return "", errors.New("image is being used")
			}
		}
		return "", nil
	}
	dockerRun = func(a ...string) error { calls = append(calls, strings.Join(a, " ")); return nil }
	dockerRunTo = func(w io.Writer, a ...string) error {
		calls = append(calls, strings.Join(a, " "))
		io.WriteString(w, "Deleted build cache objects:\nabc123\n\nTotal reclaimed space: 1.2GB\n")
		return nil
	}
	return &calls
}

// The build cache prune runs in a block that keeps the space it reclaimed.
func TestCleanPrunesBuildCacheInBlock(t *testing.T) {
	stubClean(t, "")
	_, stderr, err := runConfig(t, newCleanCmd, "--yes")
	if want := "docker builder prune\nDeleted build cache objects:\nabc123\n\nTotal reclaimed space: 1.2GB\n◇ docker builder prune [0s]\n"; err != nil || !strings.HasSuffix(stderr, want) {
		t.Errorf("stderr %q %v, want suffix %q", stderr, err, want)
	}
}

func TestCleanCommand(t *testing.T) {
	calls := stubClean(t, "")
	out, _, err := runConfig(t, newCleanCmd, "--dry-run")
	if err != nil || len(*calls) != 0 || !strings.Contains(out, "lodev/php:latest") || !strings.Contains(out, "2.5GB") ||
		!strings.Contains(out, "shared by every project on this machine") {
		t.Errorf("--dry-run: %q %q %v", out, *calls, err)
	}
	calls = stubClean(t, "")
	if _, _, err := runConfig(t, newCleanCmd, "--yes"); err != nil ||
		!slices.Equal(*calls, []string{"rmi lodev/php:latest", "rmi lodev/webserver:v0.0.1", "rmi " + config.RegistryRepo + ":v0.0.1",
			"builder prune -f --filter until=168h"}) {
		t.Errorf("--yes: %q %v", *calls, err)
	}
	calls = stubClean(t, "")
	if _, _, err := runConfig(t, newCleanCmd, "--yes", "--keep-cache"); err != nil || slices.Contains(*calls, "builder prune -f --filter until=168h") {
		t.Errorf("--keep-cache: %q %v", *calls, err)
	}
	calls = stubClean(t, "lodev/php:latest")
	out, _, err = runConfig(t, newCleanCmd, "--yes")
	if err != nil || !slices.Contains(*calls, "rmi lodev/webserver:v0.0.1") {
		t.Errorf("failing rmi stopped the rest: %q %v", *calls, err)
	}
}

// cleanFixture registers shop (its folder exists) and gone (its folder does not), with data folders
// for both, and stubs Docker: calls records what clean runs, hostsCalls the projects /etc/hosts drops.
func cleanFixture(t *testing.T) (calls, hostsCalls *[]string, g *config.Global) {
	t.Helper()
	calls = stubClean(t, "")
	reply := dockerOutput
	dockerOutput = func(a ...string) (string, error) {
		s := strings.Join(a, " ")
		if strings.HasPrefix(s, "volume ") {
			*calls = append(*calls, s)
			return "", nil
		}
		return reply(a...)
	}
	labeledVolumes = func(dangling bool) (map[string]string, error) {
		if dangling {
			return map[string]string{}, nil
		}
		return map[string]string{"lodev-old-var": "old", "lodev-shop-var": "shop", "lodev-gone-var": "gone"}, nil
	}
	hostsCalls = &[]string{}
	old := applyHosts
	t.Cleanup(func() { applyHosts = old })
	applyHosts = func(name string, d []string) error { *hostsCalls = append(*hostsCalls, name); return nil }
	parent := t.TempDir()
	writeFile(t, filepath.Join(parent, "other", "index.php"), "") // a deleted folder's parent still holds its siblings
	if err := (registry.Registry{"shop": {Path: t.TempDir()}, "gone": {Path: filepath.Join(parent, "gone")}}).Save(); err != nil {
		t.Fatal(err)
	}
	g, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"shop", "gone"} {
		writeFile(t, filepath.Join(g.DataPath(), "web", name+"-web", ".bash_history"), "ls\n")
		writeFile(t, filepath.Join(config.Home(), "snapshots", name, "s1", "meta.json"), `{"created":"2026-12-01T00:00:00Z"}`)
	}
	return calls, hostsCalls, g
}

// A registered project whose folder is gone is removed with everything lodev keeps for it, except
// its database, which clean only names.
func TestCleanGoneProject(t *testing.T) {
	calls, hostsCalls, g := cleanFixture(t)
	goneData := []string{filepath.Join(g.DataPath(), "web", "gone-web"), filepath.Join(config.Home(), "snapshots", "gone")}

	out, _, err := runConfig(t, newCleanCmd, "--dry-run")
	dropCmd := "docker exec lodev-mysql mysql -uroot -proot -e 'DROP DATABASE IF EXISTS `gone`'"
	if err != nil || !strings.Contains(out, dropCmd) || len(*hostsCalls) != 0 || slices.ContainsFunc(*calls, func(s string) bool { return strings.Contains(s, "gone") }) {
		t.Fatalf("--dry-run: %q %q %v", out, *calls, err)
	}

	out, _, err = runConfig(t, newCleanCmd, "--yes")
	if err != nil {
		t.Fatal(err)
	}
	reg, _ := registry.Load()
	if _, ok := reg["gone"]; ok || reg["shop"].Path == "" {
		t.Errorf("registry %v", reg)
	}
	for _, d := range goneData {
		if _, err := os.Stat(d); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s kept: %v", d, err)
		}
	}
	if _, err := os.Stat(filepath.Join(g.DataPath(), "web", "shop-web")); err != nil {
		t.Errorf("shop's home deleted: %v", err)
	}
	got := strings.Join(*calls, "\n")
	for _, want := range []string{"down lodev-gone", "rmi lodev/gone-web", "volume rm lodev-gone-var"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	if !slices.Equal(*hostsCalls, []string{"gone"}) {
		t.Errorf("hosts %v", *hostsCalls)
	}
	if !strings.Contains(out, "Removed gone") {
		t.Errorf("no removal line: %q", out)
	}
}

// A folder whose parent is missing too (a disk that is not mounted, anywhere) is unreachable, not
// gone; an entry with no usable path is never taken for a deleted project.
func TestCleanSkipsUnreachableProjects(t *testing.T) {
	calls, hostsCalls, g := cleanFixture(t)
	reg, _ := registry.Load()
	reg["gone"] = registry.Entry{Path: filepath.Join(t.TempDir(), "no-such-disk", "gone")}
	reg["blank"] = registry.Entry{}
	reg["rel"] = registry.Entry{Path: "sites/rel"}
	if err := reg.Save(); err != nil {
		t.Fatal(err)
	}
	out, _, err := runConfig(t, newCleanCmd, "--yes")
	if err != nil || strings.Contains(out, "Removed") || len(*hostsCalls) != 0 || slices.Contains(*calls, "volume rm lodev-gone-var") {
		t.Fatalf("out %q calls %q hosts %q %v", out, *calls, *hostsCalls, err)
	}
	if _, err := os.Stat(filepath.Join(g.DataPath(), "web", "gone-web")); err != nil {
		t.Errorf("gone's home deleted: %v", err)
	}
	if reg, _ := registry.Load(); len(reg) != 4 {
		t.Errorf("registry %v", reg)
	}
}

// An unmounted Linux mount point stays as an empty folder: a project under it is skipped, with its
// name, path and reason printed, and keeps its data.
func TestCleanSkipsProjectUnderEmptyParent(t *testing.T) {
	calls, hostsCalls, g := cleanFixture(t)
	mount := t.TempDir()
	reg, _ := registry.Load()
	reg["gone"] = registry.Entry{Path: filepath.Join(mount, "gone")}
	if err := reg.Save(); err != nil {
		t.Fatal(err)
	}
	out, stderr, err := runConfig(t, newCleanCmd, "--yes")
	if err != nil || strings.Contains(out, "Removed") || len(*hostsCalls) != 0 || slices.Contains(*calls, "volume rm lodev-gone-var") {
		t.Fatalf("out %q calls %q hosts %q %v", out, *calls, *hostsCalls, err)
	}
	for _, want := range []string{"gone", filepath.Join(mount, "gone"), mount + " is empty", "not mounted", "if you deleted it, add any file to " + mount + " and run lodev clean again"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("skip message lacks %q: %q", want, stderr)
		}
	}
	if _, err := os.Stat(filepath.Join(g.DataPath(), "web", "gone-web")); err != nil {
		t.Errorf("gone's home deleted: %v", err)
	}
	if reg, _ := registry.Load(); reg["gone"].Path == "" {
		t.Errorf("registry %v", reg)
	}
}

// Data of a name lodev no longer knows (kept by remove --keep-data, or an older lodev) is deleted:
// its home and snapshot folders, and the volumes labelled with it.
func TestCleanOrphans(t *testing.T) {
	calls, _, g := cleanFixture(t)
	orphans := []string{filepath.Join(g.DataPath(), "web", "old-web"), filepath.Join(config.Home(), "snapshots", "old")}
	for _, d := range orphans {
		writeFile(t, filepath.Join(d, "x"), "x")
	}
	out, _, err := runConfig(t, newCleanCmd, "--dry-run")
	if err != nil || !strings.Contains(out, orphans[0]) || !strings.Contains(out, "lodev-old-var") {
		t.Fatalf("--dry-run: %q %v", out, err)
	}
	if _, _, err := runConfig(t, newCleanCmd, "--yes"); err != nil {
		t.Fatal(err)
	}
	for _, d := range orphans {
		if _, err := os.Stat(d); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s kept: %v", d, err)
		}
	}
	got := strings.Join(*calls, "\n")
	if !strings.Contains(got, "volume rm lodev-old-var") || strings.Contains(got, "volume rm lodev-shop-var") {
		t.Errorf("calls %s", got)
	}
	if _, err := os.Stat(filepath.Join(g.DataPath(), "web", "shop-web")); err != nil {
		t.Errorf("shop's home deleted: %v", err)
	}
}

// A registered project's per-folder volumes from an older lodev go once start has copied them into
// its cached volume and no container mounts them; the cached volume itself always stays.
func TestCleanOldVolumes(t *testing.T) {
	calls, _, _ := cleanFixture(t)
	labeledVolumes = func(dangling bool) (map[string]string, error) {
		if dangling { // generated is still mounted; blog never started on this lodev, so it has no cached volume.
			return map[string]string{"lodev-shop-cached": "shop", "lodev-shop-var": "shop", "lodev-blog-node_modules": "blog"}, nil
		}
		return map[string]string{"lodev-old-var": "old", "lodev-gone-var": "gone", "lodev-shop-cached": "shop", "lodev-shop-var": "shop",
			"lodev-shop-generated": "shop", "lodev-blog-node_modules": "blog"}, nil
	}
	reg, _ := registry.Load()
	reg["blog"] = registry.Entry{Path: t.TempDir()}
	if err := reg.Save(); err != nil {
		t.Fatal(err)
	}
	out, _, err := runConfig(t, newCleanCmd, "--dry-run")
	if err != nil || !strings.Contains(out, "Volumes an older lodev used (start copied them into lodev-<name>-cached):") ||
		!strings.Contains(out, "lodev-shop-var") {
		t.Fatalf("--dry-run: %q %v", out, err)
	}
	if _, _, err := runConfig(t, newCleanCmd, "--yes"); err != nil {
		t.Fatal(err)
	}
	var rm []string
	for _, c := range *calls {
		if v, ok := strings.CutPrefix(c, "volume rm "); ok && (strings.Contains(v, "shop") || strings.Contains(v, "blog")) {
			rm = append(rm, v)
		}
	}
	if !slices.Equal(rm, []string{"lodev-shop-var"}) {
		t.Errorf("removed %q, want only lodev-shop-var", rm)
	}
}

// With no project registered (projects.json missing, or another LODEV_HOME), nothing can be told
// apart from a live project's data, so clean deletes none of it; images still go.
func TestCleanEmptyRegistryKeepsData(t *testing.T) {
	calls, _, g := cleanFixture(t)
	if err := os.Remove(filepath.Join(config.Home(), "projects.json")); err != nil {
		t.Fatal(err)
	}
	data := []string{filepath.Join(g.DataPath(), "web", "shop-web"), filepath.Join(config.Home(), "snapshots", "shop")}
	out, stderr, err := runConfig(t, newCleanCmd, "--yes")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range data {
		if _, err := os.Stat(d); err != nil {
			t.Errorf("%s deleted: %v", d, err)
		}
	}
	if slices.ContainsFunc(*calls, func(s string) bool { return strings.HasPrefix(s, "volume rm") }) || !slices.Contains(*calls, "rmi lodev/php:latest") {
		t.Errorf("calls %q", *calls)
	}
	if strings.Contains(out, "no longer knows") || !strings.Contains(stderr, "no project is registered") {
		t.Errorf("out %q stderr %q", out, stderr)
	}
}

// Volumes are global but the registry is per LODEV_HOME: a volume whose project still has a
// container belongs to a live project somewhere, so it is not orphaned.
func TestCleanKeepsVolumesOfExistingContainers(t *testing.T) {
	calls, _, _ := cleanFixture(t)
	lodevContainers = func() ([]string, error) { return []string{"lodev-old-web", "lodev-mysql"}, nil }
	out, _, err := runConfig(t, newCleanCmd, "--yes")
	if err != nil || strings.Contains(out, "lodev-old-var") || slices.Contains(*calls, "volume rm lodev-old-var") {
		t.Errorf("out %q calls %q %v", out, *calls, err)
	}
}

// When lodev cannot list the containers, it cannot tell an orphan from a live project: nothing goes.
func TestCleanFailsWhenContainersUnknown(t *testing.T) {
	calls, _, _ := cleanFixture(t)
	lodevContainers = func() ([]string, error) { return nil, errors.New("docker is not running") }
	if _, _, err := runConfig(t, newCleanCmd, "--yes"); err == nil || len(*calls) != 0 {
		t.Errorf("calls %q %v", *calls, err)
	}
}

// Each project lodev knows (folder present) keeps only its newest snapshot, and its seed: start
// needs that one however old it is.
func TestCleanOldSnapshots(t *testing.T) {
	_, _, _ = cleanFixture(t)
	snaps := filepath.Join(config.Home(), "snapshots", "shop")
	writeFile(t, filepath.Join(snaps, "s2", "meta.json"), `{"created":"2026-12-05T00:00:00Z"}`)
	writeFile(t, filepath.Join(snaps, "s0", "meta.json"), `{"created":"2026-11-01T00:00:00Z"}`)
	writeFile(t, filepath.Join(snaps, "seed", "meta.json"), `{"created":"2026-10-01T00:00:00Z"}`)
	out, _, err := runConfig(t, newCleanCmd, "--dry-run")
	if err != nil || !strings.Contains(out, filepath.Join(snaps, "s1")) || !strings.Contains(out, filepath.Join(snaps, "s0")) || strings.Contains(out, filepath.Join(snaps, "s2")) ||
		strings.Contains(out, filepath.Join(snaps, "seed")) {
		t.Fatalf("--dry-run: %q %v", out, err)
	}
	if _, _, err := runConfig(t, newCleanCmd, "--yes"); err != nil {
		t.Fatal(err)
	}
	left, _ := os.ReadDir(snaps)
	if len(left) != 2 || left[0].Name() != "s2" || left[1].Name() != "seed" {
		t.Errorf("left %v", left)
	}
}

// One item that cannot be removed is reported; clean goes on with the rest and fails at the end.
func TestCleanGoesOnAfterAFailure(t *testing.T) {
	calls, _, g := cleanFixture(t)
	orphan := filepath.Join(g.DataPath(), "web", "old-web")
	writeFile(t, filepath.Join(orphan, "x"), "x")
	reply := dockerOutput
	dockerOutput = func(a ...string) (string, error) {
		if strings.Join(a, " ") == "volume rm lodev-gone-var" {
			return "", errors.New("volume is in use")
		}
		return reply(a...)
	}
	_, stderr, err := runConfig(t, newCleanCmd, "--yes")
	if err == nil || err.Error() != "clean: 1 item(s) could not be removed (see the warnings above)" {
		t.Fatalf("err %v", err)
	}
	if !strings.Contains(stderr, "gone: volume is in use") {
		t.Errorf("stderr %q", stderr)
	}
	if _, err := os.Stat(orphan); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("orphan kept after the failure: %v", err)
	}
	// The registry is saved before the data goes: data a failure leaves is orphan data, which the next clean deletes.
	if reg, _ := registry.Load(); slices.Contains(reg.Names(), "gone") {
		t.Errorf("gone still registered after its data failed: %v", reg.Names())
	}
	if !slices.Contains(*calls, "rmi lodev/php:latest") {
		t.Errorf("images skipped after the failure: %v", *calls)
	}
}
