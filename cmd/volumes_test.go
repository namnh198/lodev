package cmd

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"lodev/internal/config"
	"lodev/internal/hosts"
	"lodev/internal/registry"
	"lodev/internal/templates"
	"lodev/internal/ui"
)

// volumeFixture is a magento project "shop" in bind mode with volume_dirs pub/media; docker calls are
// recorded and answered by reply (nil: success, empty output).
func volumeFixture(t *testing.T, reply func(args string) (string, error)) (p *config.Project, g *config.Global, calls *[]string) {
	t.Helper()
	t.Setenv("LODEV_HOME", t.TempDir())
	g, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	p = &config.Project{Name: "shop", Type: "magento", Root: t.TempDir(), PerformanceMode: "bind", VolumeDirs: []string{"pub/media"}}
	calls = &[]string{}
	old, oldDown, oldVer := dockerOutput, composeDownByName, dockerServerVersion
	t.Cleanup(func() { dockerOutput, composeDownByName, dockerServerVersion = old, oldDown, oldVer })
	dockerServerVersion = func() (string, error) { *calls = append(*calls, "server version"); return "26.0.0", nil }
	composeDownByName = func(project string) error { *calls = append(*calls, "down "+project); return nil }
	dockerOutput = func(a ...string) (string, error) {
		s := strings.Join(a, " ")
		*calls = append(*calls, s)
		if reply != nil {
			return reply(s)
		}
		return "", nil
	}
	return p, g, calls
}

var checkedSubfolder = regexp.MustCompile(`\[ ! -e /c/(\S+) \]`)

// missing answers as for a new cached volume: `volume inspect` fails, and the preparing run fills
// every subfolder it checks.
func missing(s string) (string, error) {
	if strings.HasPrefix(s, "volume inspect") {
		return "", errors.New("No such volume")
	}
	if strings.HasPrefix(s, "run ") {
		var out []string
		for _, m := range checkedSubfolder.FindAllStringSubmatch(s, -1) {
			out = append(out, "filled "+m[1])
		}
		for _, m := range checkedSubfolder.FindAllStringSubmatch(s, -1) {
			out = append(out, m[1])
		}
		return strings.Join(out, "\n"), nil
	}
	return "", nil
}

// preparing is the one `docker run` that fills the cached volume.
func preparing(t *testing.T, calls []string) string {
	t.Helper()
	var runs []string
	for _, c := range calls {
		if strings.HasPrefix(c, "run ") {
			runs = append(runs, c)
		}
	}
	if len(runs) != 1 {
		t.Fatalf("%d docker runs, want 1: %v", len(runs), calls)
	}
	return runs[0]
}

func TestEnsureVolumesCreatesCachedVolume(t *testing.T) {
	p, g, calls := volumeFixture(t, missing)
	vols, err := ensureVolumes(p, g, "lodev/shop-web")
	if err != nil {
		t.Fatal(err)
	}
	want := []templates.Volume{
		{Name: "lodev-shop-cached", Dir: "var", Subpath: "var"},
		{Name: "lodev-shop-cached", Dir: "generated", Subpath: "generated"},
		{Name: "lodev-shop-cached", Dir: "pub/media", Subpath: "pub-media"},
	}
	if !slices.Equal(vols, want) {
		t.Errorf("volumes = %v, want %v", vols, want)
	}
	got := strings.Join(*calls, "\n")
	mustContain(t, got, `volume inspect -f {{index .Labels "lodev.project"}} lodev-shop-cached`,
		"volume create --label lodev.project=shop lodev-shop-cached")
	if n := strings.Count(got, "volume create"); n != 1 {
		t.Errorf("%d volumes created, want 1:\n%s", n, got)
	}
	run := preparing(t, *calls)
	if !strings.HasPrefix(run, "run --rm --user 0 --entrypoint sh -v lodev-shop-cached:/c lodev/shop-web -c ") {
		t.Errorf("run = %s", run)
	}
}

// Each missing subfolder is filled from its old volume, else the host (volume_dirs only), else nothing.
func TestEnsureVolumesFillSources(t *testing.T) {
	p, g, calls := volumeFixture(t, func(s string) (string, error) {
		if strings.HasPrefix(s, "volume ls") {
			return "lodev-shop-var\nlodev-shop-pub-media", nil
		}
		return missing(s)
	})
	p.VolumeDirs = []string{"pub/media", "app/etc"}
	os.MkdirAll(filepath.Join(p.Root, "pub", "media"), 0o755)
	os.MkdirAll(filepath.Join(p.Root, "app", "etc"), 0o755)
	os.MkdirAll(filepath.Join(p.Root, "generated"), 0o755) // a type folder is never seeded from the host
	out, _, restore := ui.Capture(false)
	defer restore()
	if _, err := ensureVolumes(p, g, "img"); err != nil {
		t.Fatal(err)
	}
	run := preparing(t, *calls)
	mustContain(t, run,
		"-v lodev-shop-cached:/c -v lodev-shop-var:/from/0:ro -v lodev-shop-pub-media:/from/2:ro -v "+filepath.Join(p.Root, "app/etc")+":/from/3:ro img -c ",
		"if [ ! -e /c/var ]; then cp -a /from/0 /c/var || { rm -rf /c/var; exit 1; }; echo filled var; fi",
		"if [ ! -e /c/generated ]; then mkdir /c/generated || { rm -rf /c/generated; exit 1; }; echo filled generated; fi",
		"if [ ! -e /c/pub-media ]; then cp -a /from/2 /c/pub-media ||",
		"if [ ! -e /c/app-etc ]; then cp -a /from/3 /c/app-etc ||",
		"ls -A1 /c")
	mustContain(t, out.String(), "var: copied from volume lodev-shop-var",
		"generated: starts empty (host files are untouched, the container no longer sees them)",
		"pub/media: copied from volume lodev-shop-pub-media", "app/etc: copied from the host",
		"hint: lodev magento setup:di:compile if you need generated code up front; lodev config --performance-mode=none turns it off")
}

// Each hint names a folder that starts empty; copied folders need no rebuild.
func TestEnsureVolumesHintFollowsEmptyFolders(t *testing.T) {
	p, g, _ := volumeFixture(t, func(s string) (string, error) {
		if strings.HasPrefix(s, "volume ls") {
			return "lodev-shop-generated", nil
		}
		return missing(s)
	})
	writeFile(t, filepath.Join(p.Root, "package.json"), "{}")
	out, _, restore := ui.Capture(false)
	defer restore()
	if _, err := ensureVolumes(p, g, "img"); err != nil {
		t.Fatal(err)
	}
	// A package.json without a lockfile (laravel ships one) does not mean the project uses its packages.
	mustContain(t, out.String(), "node_modules: starts empty", "hint: lodev config --performance-mode=none turns it off")
	out.Reset()
	writeFile(t, filepath.Join(p.Root, "yarn.lock"), "")
	if _, err := ensureVolumes(p, g, "img"); err != nil {
		t.Fatal(err)
	}
	mustContain(t, out.String(), "hint: run lodev npm install; lodev config --performance-mode=none turns it off")
	if strings.Contains(out.String(), "setup:di:compile") {
		t.Errorf("di:compile hint for a copied generated: %s", out)
	}
}

func TestEnsureVolumesHintDaemons(t *testing.T) {
	p, g, _ := volumeFixture(t, missing)
	out, _, restore := ui.Capture(false)
	defer restore()
	if _, err := ensureVolumes(p, g, "img"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "daemons retry") {
		t.Errorf("daemon hint without daemons: %s", out)
	}
	p.WebExtraDaemons = []config.Daemon{{Name: "vite", Command: "npm run dev"}}
	if _, err := ensureVolumes(p, g, "img"); err != nil {
		t.Fatal(err)
	}
	mustContain(t, out.String(), "lodev config --performance-mode=none turns it off; daemons retry on their own, lodev restart forces it")
}

func TestEnsureVolumesSeedFolderMissingOnHost(t *testing.T) {
	p, g, calls := volumeFixture(t, missing)
	out, _, restore := ui.Capture(false)
	defer restore()
	if _, err := ensureVolumes(p, g, "img"); err != nil {
		t.Fatal(err)
	}
	mustContain(t, preparing(t, *calls), "mkdir /c/pub-media")
	mustContain(t, out.String(), "pub/media: starts empty")
}

// ownedBy answers `volume inspect` with the lodev.project label owner.
func ownedBy(owner string) func(string) (string, error) {
	return func(s string) (string, error) {
		if strings.HasPrefix(s, "volume inspect") {
			return owner + "\n", nil
		}
		return "", nil
	}
}

func TestEnsureVolumesRefusesOtherOwner(t *testing.T) {
	for _, owner := range []string{"blog", ""} {
		p, g, calls := volumeFixture(t, ownedBy(owner))
		_, err := ensureVolumes(p, g, "img")
		want := `volume lodev-shop-cached belongs to project "` + owner + `" (or was not made by lodev); remove the volume`
		if err == nil || err.Error() != want {
			t.Errorf("owner %q: err = %v", owner, err)
		}
		if got := strings.Join(*calls, "\n"); strings.Contains(got, "volume create") || strings.Contains(got, "run ") {
			t.Errorf("calls %q", got)
		}
	}
}

// Subfolders already in the volume are left alone and reported by nobody.
func TestEnsureVolumesExistingSubfoldersQuiet(t *testing.T) {
	p, g, calls := volumeFixture(t, func(s string) (string, error) {
		if strings.HasPrefix(s, "run ") {
			return "var\ngenerated\npub-media", nil
		}
		return ownedBy("shop")(s)
	})
	out, _, restore := ui.Capture(false)
	defer restore()
	vols, err := ensureVolumes(p, g, "img")
	if err != nil || len(vols) != 3 {
		t.Fatalf("%v %v", vols, err)
	}
	if strings.Contains(strings.Join(*calls, "\n"), "volume create") {
		t.Errorf("created again: %v", *calls)
	}
	if out.Len() != 0 {
		t.Errorf("nothing was filled, yet: %s", out)
	}
}

func TestEnsureVolumesFillFailureFailsStart(t *testing.T) {
	p, g, _ := volumeFixture(t, func(s string) (string, error) {
		if strings.HasPrefix(s, "run ") {
			return "", errors.New("cp failed")
		}
		return missing(s)
	})
	if _, err := ensureVolumes(p, g, "img"); err == nil || err.Error() != "prepare volume lodev-shop-cached: cp failed" {
		t.Fatalf("err = %v", err)
	}
}

func TestEnsureVolumesSkipsSymlink(t *testing.T) {
	p, g, calls := volumeFixture(t, missing)
	os.Symlink(t.TempDir(), filepath.Join(p.Root, "var"))
	_, errOut, restore := ui.Capture(false)
	defer restore()
	vols, err := ensureVolumes(p, g, "img")
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vols {
		if v.Dir == "var" {
			t.Error("symlinked var got a volume")
		}
	}
	if strings.Contains(preparing(t, *calls), "/c/var") {
		t.Errorf("run touched var: %v", *calls)
	}
	mustContain(t, errOut.String(), "var is a symlink on the host; not putting it in a volume")
}

// Old per-folder volumes stay, listed as unused; so do subfolders no folder uses any more.
func TestEnsureVolumesListsUnused(t *testing.T) {
	p, g, _ := volumeFixture(t, func(s string) (string, error) {
		switch {
		case strings.HasPrefix(s, "volume ls"):
			return "lodev-shop-var\nlodev-shop-cached\nlodev-shop-old", nil
		case strings.HasPrefix(s, "run "):
			return "var\ngenerated\npub-media\napp-etc\n.cache", nil
		}
		return ownedBy("shop")(s)
	})
	out, _, restore := ui.Capture(false)
	defer restore()
	if _, err := ensureVolumes(p, g, "img"); err != nil {
		t.Fatal(err)
	}
	mustContain(t, out.String(), "unused volumes: lodev-shop-var, lodev-shop-old (docker volume rm …)",
		"unused folders in lodev-shop-cached: app-etc, .cache")
}

func TestEnsureVolumesNoneListsUnused(t *testing.T) {
	p, g, calls := volumeFixture(t, func(s string) (string, error) {
		if strings.HasPrefix(s, "volume ls") {
			return "lodev-shop-cached", nil
		}
		return "", nil
	})
	p.PerformanceMode = "none"
	out, _, restore := ui.Capture(false)
	defer restore()
	vols, err := ensureVolumes(p, g, "img")
	if err != nil || len(vols) != 0 {
		t.Fatalf("%v %v", vols, err)
	}
	if got := *calls; !slices.Equal(got, []string{"volume ls -q -f label=lodev.project=shop"}) {
		t.Errorf("calls = %v", got)
	}
	mustContain(t, out.String(), "unused volumes: lodev-shop-cached")
}

// Subpath mounts need Docker Engine 26: an older engine stops start before anything is created.
func TestEnsureVolumesOldEngine(t *testing.T) {
	p, g, calls := volumeFixture(t, missing)
	dockerServerVersion = func() (string, error) { return "25.0.5", nil }
	_, err := ensureVolumes(p, g, "img")
	want := "performance_mode bind needs Docker Engine 26 or later (found 25.0.5); upgrade Docker or run lodev config --performance-mode=none"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %s", err, want)
	}
	if got := strings.Join(*calls, "\n"); strings.Contains(got, "volume create") || strings.Contains(got, "run ") {
		t.Errorf("docker calls after the check:\n%s", got)
	}
}

func deleteFixture(t *testing.T, reply func(string) (string, error)) *[]string {
	t.Helper()
	hf := filepath.Join(t.TempDir(), "hosts")
	os.WriteFile(hf, []byte("127.0.0.1 localhost\n"), 0o644)
	t.Cleanup(func(o string) func() { return func() { hosts.File = o } }(hosts.File))
	hosts.File = hf
	_, _, calls := volumeFixture(t, reply)
	old := dockerRun
	t.Cleanup(func() { dockerRun = old })
	dockerRun = func(a ...string) error { *calls = append(*calls, strings.Join(a, " ")); return nil }
	return calls
}

// remove stops the project by its compose name, so a project with no compose file left goes too.
func TestDeleteStopsProjectWithoutComposeFile(t *testing.T) {
	calls := deleteFixture(t, nil)
	p, _ := newProjectConfig(t.TempDir(), "shop", "php", "8.3", "", "")
	if err := deleteProject(p, false, false, true, false); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(*calls, func(c string) bool { return c == "down lodev-shop" }) {
		t.Errorf("not stopped: %v", *calls)
	}
}

// remove <name> goes by the registered name when the project folder, and its config, is gone.
func TestRemoveByNameWithFolderGone(t *testing.T) {
	calls := deleteFixture(t, nil)
	reg, _ := registry.Load()
	reg["gone"] = registry.Entry{Path: filepath.Join(t.TempDir(), "deleted"), Domains: []string{"gone.test"}}
	if err := reg.Save(); err != nil {
		t.Fatal(err)
	}
	if err := runRoot(t, "remove", "gone", "--yes"); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(*calls, func(c string) bool { return c == "down lodev-gone" }) {
		t.Errorf("not stopped: %v", *calls)
	}
	if reg, _ := registry.Load(); slices.Contains(reg.Names(), "gone") {
		t.Errorf("still registered: %v", reg.Names())
	}
}

func labelled(s string) (string, error) {
	if strings.HasPrefix(s, "volume ls") {
		return "lodev-shop-var\nlodev-shop-pub-media", nil
	}
	return "", nil
}

// shopData makes the project data remove deals with: its home folder and a snapshot.
func shopData(t *testing.T) (home, snaps string) {
	t.Helper()
	g, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	home = filepath.Join(g.DataPath(), "web", "shop-web")
	snaps = filepath.Join(config.Home(), "snapshots", "shop")
	writeFile(t, filepath.Join(home, ".bash_history"), "ls\n")
	writeFile(t, filepath.Join(snaps, "s1", "meta.json"), "{}")
	return home, snaps
}

// remove deletes the project's data (home folder, snapshots, volumes) once confirmed.
func TestDeleteRemovesData(t *testing.T) {
	calls := deleteFixture(t, labelled)
	home, snaps := shopData(t)
	p, _ := newProjectConfig(t.TempDir(), "shop", "php", "8.3", "", "")
	if err := deleteProject(p, false, false, true, false); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{home, snaps} {
		if _, err := os.Stat(d); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s kept: %v", d, err)
		}
	}
	mustContain(t, strings.Join(*calls, "\n"), "volume ls -q -f label=lodev.project=shop", "volume rm lodev-shop-var", "volume rm lodev-shop-pub-media")
}

// --keep-data keeps all of it without asking.
func TestDeleteKeepData(t *testing.T) {
	calls := deleteFixture(t, labelled)
	home, snaps := shopData(t)
	p, _ := newProjectConfig(t.TempDir(), "shop", "php", "8.3", "", "")
	out, _, restore := ui.Capture(false)
	defer restore()
	if err := deleteProject(p, false, true, false, false); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{home, snaps} {
		if _, err := os.Stat(d); err != nil {
			t.Errorf("%s deleted: %v", d, err)
		}
	}
	if strings.Contains(strings.Join(*calls, "\n"), "volume rm") {
		t.Errorf("volumes removed: %v", *calls)
	}
	mustContain(t, out.String(), "Kept "+home+", "+snaps+", volumes lodev-shop-var, lodev-shop-pub-media (lodev clean deletes them)")
}

// Without an answer (no terminal, no --yes) nothing is deleted.
func TestDeleteUnconfirmedKeepsData(t *testing.T) {
	calls := deleteFixture(t, labelled)
	home, _ := shopData(t)
	p, _ := newProjectConfig(t.TempDir(), "shop", "php", "8.3", "", "")
	out, _, restore := ui.Capture(false)
	defer restore()
	if err := deleteProject(p, false, false, false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(home); err != nil || strings.Contains(strings.Join(*calls, "\n"), "volume rm") {
		t.Errorf("deleted without an answer: %v %v", err, *calls)
	}
	mustContain(t, out.String(), "(lodev clean deletes them)")
}
