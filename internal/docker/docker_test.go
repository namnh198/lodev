package docker

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"lodev/internal/config"
	"lodev/internal/templates"
	"lodev/internal/ui"
)

func TestDebugLine(t *testing.T) {
	_, errb, restore := ui.Capture(true)
	defer restore()
	Output("version") // may fail without Docker; only the debug line matters
	if !strings.Contains(errb.String(), "$ docker version") {
		t.Fatalf("stderr %q", errb.String())
	}
	if got := joinArgs([]string{"run", "a b", "c"}); got != `run "a b" c` {
		t.Fatalf("joinArgs %q", got)
	}
}

func check(t *testing.T, got []string, want string) {
	t.Helper()
	if !slices.Equal(got, strings.Fields(want)) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
}

func TestComposeArgs(t *testing.T) {
	check(t, ComposeArgs("lodev-shop", "/p/.lodev/compose.yaml", "up", "-d"),
		"compose --env-file /dev/null -p lodev-shop -f /p/.lodev/compose.yaml up -d")
}

func TestExecArgs(t *testing.T) {
	check(t, ExecArgs("P", "F", "web", "kuroko", "/var/www/html", true, []string{"php", "-v"}),
		"compose --env-file /dev/null -p P -f F exec -u kuroko -w /var/www/html web php -v")
	check(t, ExecArgs("P", "F", "adminer", "", "", false, []string{"ls"}),
		"compose --env-file /dev/null -p P -f F exec -T adminer ls")
}

func TestPHPBuildArgs(t *testing.T) {
	got := PHPBuildArgs([]string{"8.2", "8.3"}, "22", "H", false, "/tmp/x")
	want := []string{"build", "-t", "lodev/webserver:dev", "--label", "lodev.hash=H", "--build-arg", "PHP_VERSIONS=8.2 8.3", "--build-arg", "NODE_VERSION=22", "/tmp/x"}
	if !slices.Equal(got, want) {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	if got := PHPBuildArgs([]string{"8.2"}, "24", "H", true, "/tmp/x"); got[1] != "--no-cache" {
		t.Fatalf("rebuild must not use the cache: %q", got)
	}
}

func TestLegacyBuildArgs(t *testing.T) {
	check(t, LegacyBuildArgs("7.4", "sha256:B", false, "/tmp/x"),
		"build -t lodev/webserver:dev-legacy-7.4 --label lodev.base=sha256:B --build-arg PHP_VERSION=7.4 --build-arg BASE=lodev/webserver:dev -f /tmp/x/Dockerfile.legacy /tmp/x")
	if got := LegacyBuildArgs("7.4", "B", true, "/tmp/x"); got[1] != "--no-cache" {
		t.Fatalf("rebuild must not use the cache: %q", got)
	}
}

// fakeImages replaces docker inspect/build with an in-memory image store.
func fakeImages(t *testing.T, labels map[string]string) *[]string {
	t.Helper()
	var built []string
	oi, ob, oh, or := inspect, build, phpHash, runTo
	t.Cleanup(func() { inspect, build, phpHash, runTo = oi, ob, oh, or })
	phpHash = func() (string, error) { return "H", nil }
	inspect = func(format, tag string) string {
		if format == "{{.Id}}" {
			return labels[tag+"#id"]
		}
		return labels[tag]
	}
	build = func(sub string, args func(string) []string) error {
		a := args("/ctx")
		built = append(built, a[slices.Index(a, "-t")+1])
		return nil
	}
	return &built
}

func TestEnsurePHPImage(t *testing.T) {
	cases := []struct {
		name    string
		ver     string
		rebuild bool
		labels  map[string]string // tag → its lodev label; tag#id → image id
		want    []string
	}{
		{"base current", "8.3", false, map[string]string{"lodev/webserver:dev": "H+node24"}, nil},
		{"base missing", "8.3", false, map[string]string{}, []string{"lodev/webserver:dev"}},
		{"base stale", "8.3", false, map[string]string{"lodev/webserver:dev": "OLD"}, []string{"lodev/webserver:dev"}},
		{"node_version changed", "8.3", false, map[string]string{"lodev/webserver:dev": "H+node22"}, []string{"lodev/webserver:dev"}},
		{"legacy current", "7.4", false, map[string]string{"lodev/webserver:dev": "H+node24", "lodev/webserver:dev#id": "B", "lodev/webserver:dev-legacy-7.4": "B"}, nil},
		{"legacy missing", "7.4", false, map[string]string{"lodev/webserver:dev": "H+node24", "lodev/webserver:dev#id": "B"}, []string{"lodev/webserver:dev-legacy-7.4"}},
		{"legacy on old base", "7.4", false, map[string]string{"lodev/webserver:dev": "H+node24", "lodev/webserver:dev#id": "B", "lodev/webserver:dev-legacy-7.4": "A"}, []string{"lodev/webserver:dev-legacy-7.4"}},
		{"rebuild", "7.4", true, map[string]string{"lodev/webserver:dev": "H+node24", "lodev/webserver:dev#id": "B", "lodev/webserver:dev-legacy-7.4": "B"}, []string{"lodev/webserver:dev", "lodev/webserver:dev-legacy-7.4"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			built := fakeImages(t, c.labels)
			if err := EnsurePHPImage(c.ver, "24", c.rebuild); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(*built, c.want) {
				t.Fatalf("built %v, want %v", *built, c.want)
			}
		})
	}
}

func TestProjectBuildArgs(t *testing.T) {
	check(t, ProjectBuildArgs("lodev/shop-web", "H", "/p/Dockerfile", "/p/ctx", false),
		"build -t lodev/shop-web --label lodev.hash=H -f /p/Dockerfile /p/ctx")
	if got := ProjectBuildArgs("t", "H", "f", "c", true); got[1] != "--no-cache" {
		t.Fatalf("rebuild must not use the cache: %q", got)
	}
}

func writeFiles(t *testing.T, root string, files ...string) {
	t.Helper()
	for _, f := range files {
		p := filepath.Join(root, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x "+f), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWebImageParts(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, ".lodev/web-images/Dockerfile", ".lodev/web-images/Dockerfile.b",
		".lodev/web-images/Dockerfile.example", ".lodev/web-images/notes.txt", ".lodev/web-images/sub/Dockerfile")
	parts, err := WebImageParts(root)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range parts {
		names = append(names, p.Name)
	}
	want := []string{".lodev/web-images/Dockerfile", ".lodev/web-images/Dockerfile.b"}
	if !slices.Equal(names, want) {
		t.Fatalf("got %v, want %v", names, want)
	}
	if string(parts[0].Content) != "x .lodev/web-images/Dockerfile" {
		t.Fatalf("content %q", parts[0].Content)
	}
}

func TestGlobalWebImageParts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LODEV_HOME", home)
	if parts, err := GlobalWebImageParts(); err != nil || len(parts) != 0 {
		t.Fatalf("no folder: %v, %v", parts, err)
	}
	writeFiles(t, home, "web-images/Dockerfile.tools", "web-images/Dockerfile.a", "web-images/Dockerfile.x.example", "web-images/notes.txt")
	parts, err := GlobalWebImageParts()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range parts {
		names = append(names, p.Name)
	}
	if want := []string{filepath.Join(home, "web-images", "Dockerfile.a"), filepath.Join(home, "web-images", "Dockerfile.tools")}; !slices.Equal(names, want) {
		t.Fatalf("got %v, want %v", names, want)
	}
}

// A global part alone needs a project image, goes before the project's parts, and its edits rebuild it.
func TestEnsureProjectImageGlobalPart(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LODEV_HOME", home)
	root := t.TempDir()
	p := &config.Project{Name: "shop", PHP: "8.3", Root: root}
	writeFiles(t, home, "web-images/Dockerfile")
	fakeImages(t, map[string]string{"lodev/webserver:dev#id": "BASE"})
	var cmds []string
	runTo = func(_ io.Writer, args ...string) error { cmds = append(cmds, strings.Join(args, " ")); return nil }
	if tag, err := EnsureProjectImage(p, false); err != nil || tag != "lodev/shop-web" || len(cmds) != 1 {
		t.Fatalf("tag %q err %v cmds %q", tag, err, cmds)
	}
	writeFiles(t, root, ".lodev/web-images/Dockerfile")
	EnsureProjectImage(p, false)
	df, _ := os.ReadFile(filepath.Join(root, ".lodev/web-build/Dockerfile"))
	g, l := strings.Index(string(df), "# --- "+filepath.Join(home, "web-images", "Dockerfile")+" ---"), strings.Index(string(df), "# --- .lodev/web-images/Dockerfile ---")
	if g < 0 || l < 0 || g > l {
		t.Fatalf("global part must come first:\n%s", df)
	}
	os.WriteFile(filepath.Join(home, "web-images", "Dockerfile"), []byte("RUN echo changed\n"), 0o644)
	EnsureProjectImage(p, false)
	if len(cmds) != 3 || cmds[1] == cmds[2] {
		t.Fatalf("an edited global part must change the hash: %q", cmds)
	}
}

func TestWebImagePartsBracketedRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "[x]")
	writeFiles(t, root, ".lodev/web-images/Dockerfile")
	parts, err := WebImageParts(root)
	if err != nil || len(parts) != 1 {
		t.Fatalf("got %v, %v", parts, err)
	}
	if parts, err = WebImageParts(t.TempDir()); err != nil || len(parts) != 0 {
		t.Fatalf("missing dir: %v, %v", parts, err)
	}
}

func TestProjectHashNestedFile(t *testing.T) {
	ctx := t.TempDir()
	writeFiles(t, ctx, "conf/my.cnf")
	h := func(base string) string {
		s, err := projectHash([]byte("D"), base, ctx)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	h1 := h("B")
	if h1 != h("B") {
		t.Fatal("hash is not stable")
	}
	if h("B2") == h1 {
		t.Fatal("base ID must change the hash")
	}
	if err := os.WriteFile(filepath.Join(ctx, "conf/my.cnf"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if h("B") == h1 {
		t.Fatal("nested file must change the hash")
	}
}

func TestEnsureProjectImage(t *testing.T) {
	cases := []struct {
		name     string
		nodejs   string
		webImgs  bool
		rebuild  bool
		existing bool // lodev/shop-web exists
		match    bool // its label matches the current hash
		wantTag  string
		wantCmds []string
		wantCtx  string // build context dir under root
	}{
		{"not needed, no image", "", false, false, false, false, "lodev/webserver:dev", nil, ""},
		{"not needed, stale image", "", false, false, true, false, "lodev/webserver:dev", nil, ""},
		{"needed, label matches", "20", false, false, true, true, "lodev/shop-web", nil, ""},
		{"needed, label differs", "20", true, false, true, false, "lodev/shop-web", []string{"build"}, ".lodev/web-images"},
		{"needed, no web-images", "20", false, false, false, false, "lodev/shop-web", []string{"build"}, ".lodev/web-build"},
		{"rebuild", "20", false, true, true, true, "lodev/shop-web", []string{"build --no-cache"}, ".lodev/web-build"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("LODEV_HOME", t.TempDir()) // never the real ~/.lodev/web-images
			root := t.TempDir()
			p := &config.Project{Name: "shop", PHP: "8.3", NodeJS: c.nodejs, Root: root}
			if c.webImgs {
				writeFiles(t, root, ".lodev/web-images/conf/a")
			}
			labels := map[string]string{"lodev/webserver:dev#id": "BASE"}
			fakeImages(t, labels)
			var cmds []string
			runTo = func(_ io.Writer, args ...string) error { cmds = append(cmds, strings.Join(args, " ")); return nil }
			if c.existing {
				labels["lodev/shop-web#id"] = "IMG"
				labels["lodev/shop-web"] = "stale"
			}
			if c.match {
				parts, _ := WebImageParts(root)
				df, _ := templates.WebBuildDockerfile(p, parts)
				h, _ := projectHash(df, "BASE", filepath.Join(root, ".lodev/web-images"))
				labels["lodev/shop-web"] = h
			}
			tag, err := EnsureProjectImage(p, c.rebuild)
			if err != nil {
				t.Fatal(err)
			}
			if tag != c.wantTag {
				t.Fatalf("tag %q, want %q", tag, c.wantTag)
			}
			if len(cmds) != len(c.wantCmds) {
				t.Fatalf("cmds %q, want %q", cmds, c.wantCmds)
			}
			for i, w := range c.wantCmds {
				if !strings.HasPrefix(cmds[i], w) {
					t.Fatalf("cmd %q, want prefix %q", cmds[i], w)
				}
			}
			if c.wantCtx != "" {
				df := filepath.Join(root, ".lodev/web-build/Dockerfile")
				if !strings.HasSuffix(cmds[0], "-f "+df+" "+filepath.Join(root, c.wantCtx)) {
					t.Fatalf("cmd %q: wrong -f/ctx", cmds[0])
				}
			}
			_, err = os.Stat(filepath.Join(root, ".lodev/web-build/Dockerfile"))
			if (err == nil) != (c.wantTag != "lodev/webserver:dev") {
				t.Fatalf("web-build/Dockerfile presence wrong (err=%v)", err)
			}
		})
	}
}

func TestComposeConfigArgs(t *testing.T) {
	check(t, ComposeConfigArgs("P", []string{"a.yml", "b.yaml"}), "compose --env-file /dev/null -p P -f a.yml -f b.yaml config")
}

func TestPHPBuildFlags(t *testing.T) {
	got := PHPBuildFlags([]string{"8.2", "8.3"}, "26", "H+node26")
	want := []string{"--label", "lodev.hash=H+node26", "--build-arg", "PHP_VERSIONS=8.2 8.3", "--build-arg", "NODE_VERSION=26"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q", got)
	}
}

// fakeRegistry stubs pull and tag: pulled images get remoteHash as their lodev.hash label.
func fakeRegistry(t *testing.T, labels map[string]string, pullErr error, remoteHash string) *[]string {
	t.Helper()
	op, ot := pull, tag
	t.Cleanup(func() { pull, tag = op, ot })
	var calls []string
	pull = func(ref string) error {
		calls = append(calls, "pull "+ref)
		if pullErr == nil {
			labels[ref] = remoteHash
		}
		return pullErr
	}
	tag = func(src, dst string) error {
		calls = append(calls, "tag "+src+" "+dst)
		labels[dst] = labels[src]
		return nil
	}
	return &calls
}

func TestEnsurePHPImagePull(t *testing.T) {
	oldTag := config.ImageTag
	t.Cleanup(func() { config.ImageTag = oldTag })
	remote := "ghcr.io/namnh198/lodev-webserver:v1.2.0"
	for _, c := range []struct {
		name, version, node  string
		rebuild              bool
		pullErr              error
		remoteHash           string
		wantCalls, wantBuilt []string
	}{
		{"stable pulls", "v1.2.0", "26", false, nil, "H+node26", []string{"pull " + remote, "tag " + remote + " lodev/webserver:v1.2.0"}, nil},
		{"pull fails → build", "v1.2.0", "26", false, errors.New("offline"), "", []string{"pull " + remote}, []string{"lodev/webserver:v1.2.0"}},
		{"pulled hash differs → build", "v1.2.0", "26", false, nil, "OTHER", []string{"pull " + remote}, []string{"lodev/webserver:v1.2.0"}},
		{"nightly builds", "v1.2.0-3-gabc", "26", false, nil, "H+node26", nil, []string{"lodev/webserver:v1.2.0-3-gabc"}},
		{"dev builds", "dev", "26", false, nil, "H+node26", nil, []string{"lodev/webserver:dev"}},
		{"other node builds", "v1.2.0", "22", false, nil, "H+node22", nil, []string{"lodev/webserver:v1.2.0"}},
		{"rebuild-base builds", "v1.2.0", "26", true, nil, "H+node26", nil, []string{"lodev/webserver:v1.2.0"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			config.ImageTag = c.version
			labels := map[string]string{}
			built := fakeImages(t, labels)
			calls := fakeRegistry(t, labels, c.pullErr, c.remoteHash)
			if err := EnsurePHPImage("8.3", c.node, c.rebuild); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(*calls, c.wantCalls) || !slices.Equal(*built, c.wantBuilt) {
				t.Errorf("calls %q built %q, want %q %q", *calls, *built, c.wantCalls, c.wantBuilt)
			}
		})
	}
}

// docker pull and image builds run in stream blocks (on stderr), like compose.
func TestPullAndBuildStream(t *testing.T) {
	old := runTo
	t.Cleanup(func() { runTo = old })
	var ran []string
	runTo = func(w io.Writer, args ...string) error {
		ran = append(ran, strings.Join(args, " "))
		fmt.Fprintln(w, "step")
		return nil
	}
	_, e, restore := ui.Capture(false)
	defer restore()
	if err := pull("ghcr.io/x:v1"); err != nil {
		t.Fatal(err)
	}
	if err := BuildImage("mkcert", func(d string) []string { return []string{"build", "-t", "lodev/mkcert", d} }); err != nil {
		t.Fatal(err)
	}
	if len(ran) != 2 || ran[0] != "pull ghcr.io/x:v1" || !strings.HasPrefix(ran[1], "build -t lodev/mkcert ") {
		t.Errorf("ran %q", ran)
	}
	for _, want := range []string{"docker pull ghcr.io/x:v1\nstep\n◇ docker pull ghcr.io/x:v1 [", "docker build lodev/mkcert\nstep\n◇ docker build lodev/mkcert ["} {
		if !strings.Contains(e.String(), want) {
			t.Errorf("no %q in %q", want, e.String())
		}
	}
}
