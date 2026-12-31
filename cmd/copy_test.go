package cmd

import (
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"lodev/internal/config"
	"lodev/internal/registry"
	"lodev/internal/ui"
)

// copyMessage is what lodev says about root, a copy of shop.
func copyMessage(root, original string) string {
	return root + " is a copy of project shop (" + original + "): run lodev create --from=shop in it to give it its own name"
}

// copyOfShop cds into a folder with shop's config.yaml while shop is registered at original; no
// Docker call may follow. It returns the error lodev gives there.
func copyOfShop(t *testing.T) (original, want string) {
	t.Helper()
	root := newShop(t)
	original = t.TempDir()
	writeFile(t, config.ProjectPath(original), shopConf)
	register(t, "shop", original)
	return original, copyMessage(root, original)
}

// A copy that was never registered shares the original's container and database names.
func TestCopyRefusesCommands(t *testing.T) {
	_, want := copyOfShop(t)
	dump := filepath.Join(t.TempDir(), "d.sql")
	os.WriteFile(dump, []byte("SELECT 1;\n"), 0o644)
	calls := stubDocker(t, "running")
	streams, _ := stubDBStream(t, "")
	for _, args := range [][]string{
		{"exec", "true"}, {"ssh"}, {"logs"}, {"stop"}, {"remove", "--yes"}, {"describe"}, {"url"},
		{"db-import", "-f", dump}, {"db-export"}, {"snapshot", "create"}, {"xdebug", "on"},
		{"dotenv", "get", "--app-key"}, {"create"}, {"create", "--yes"},
	} {
		if err := runRoot(t, args...); err == nil || err.Error() != want {
			t.Errorf("%v: %v", args, err)
		}
	}
	if len(*calls)+len(*streams) != 0 {
		t.Errorf("reached Docker: %q %q", *calls, *streams)
	}
	if reg, _ := registry.Load(); len(reg) != 1 {
		t.Errorf("registry %v", reg)
	}
}

// Custom commands (lodev magento, lodev tableplus...) resolve the project on their own.
func TestCopyRefusesCustomCommands(t *testing.T) {
	_, want := copyOfShop(t)
	calls := stubDocker(t, "running")
	writeFile(t, filepath.Join(config.Home(), "commands", "web", "where"), "#!/bin/sh\npwd\n")
	writeFile(t, filepath.Join(config.Home(), "commands", "host", "here"), "#!/bin/sh\npwd\n")
	wd, _ := os.Getwd()
	ran := 0
	for _, c := range registerCustom(&cobra.Command{Use: "lodev"}, wd, true) {
		if c.Name() != "where" && c.Name() != "here" {
			continue
		}
		ran++
		if err := c.RunE(c, nil); err == nil || err.Error() != want {
			t.Errorf("%s: %v", c.Name(), err)
		}
	}
	if ran != 2 || len(*calls) != 0 {
		t.Errorf("%d commands, Docker calls %q", ran, *calls)
	}
}

// The copy's folder does not get in the way of a project named on the command line.
func TestCopyOtherProjectByName(t *testing.T) {
	copyOfShop(t)
	other := t.TempDir()
	writeFile(t, config.ProjectPath(other), "name: other\ntype: php\nphp: \"8.3\"\nservices: []\n")
	register(t, "other", other)
	calls := stubDocker(t, "")
	if err := runRoot(t, "url", "other"); err != nil {
		t.Error(err)
	}
	if err := runRoot(t, "stop", "other", "--no-hooks"); err != nil || len(*calls) != 1 {
		t.Errorf("%v, calls %q", err, *calls)
	}
}

func TestCopyDomains(t *testing.T) {
	kept, dropped := copyDomains([]string{"shop.test", "en.shop.test", "b2b.test", "myshop.test"}, "shop-feature", "test")
	if !slices.Equal(kept, []string{"shop-feature.test", "en.shop-feature.test"}) || !slices.Equal(dropped, []string{"b2b.test", "myshop.test"}) {
		t.Errorf("kept %q dropped %q", kept, dropped)
	}
}

func TestOwnAppConfig(t *testing.T) {
	for typ, c := range map[string]struct{ in, want string }{
		"magento": {
			"'id_prefix' => 'f53_',\n'id_prefix' => 'f53_',\n'dbname' => 'shop',\n'host' => 'mysql',\n'dbname' => 'shop',\n'dbname' => 'erp',\n",
			"'id_prefix' => 'shop_feature_',\n'id_prefix' => 'shop_feature_',\n'dbname' => 'shop_feature',\n'host' => 'mysql',\n'dbname' => 'shop_feature',\n'dbname' => 'erp',\n"},
		"wordpress": {
			"define( 'DB_NAME', 'shop' );\ndefine(\"DB_NAME\",\"shop\");\ndefine( 'DB_USER', 'root' );\n",
			"define( 'DB_NAME', 'shop_feature' );\ndefine( 'DB_NAME', 'shop_feature' );\ndefine( 'DB_USER', 'root' );\n"},
		"laravel": {
			"APP_URL=http://localhost\nDB_DATABASE=shop\nDB_URL=mysql://root:root@mysql:3306/shop?x=1\nDATABASE_URL=\"mysql://u:${P}@lodev-mysql/shop\"\nSESSION_DOMAIN=.shop.test\nSANCTUM_STATEFUL_DOMAINS=shop.test,en.shop.test,myshop.test\n",
			"APP_URL=https://shop-feature.test\nDB_DATABASE=shop\nDB_URL=mysql://root:root@mysql:3306/shop_feature?x=1\nDATABASE_URL=\"mysql://u:${P}@lodev-mysql/shop_feature\"\nSESSION_DOMAIN=.shop-feature.test\nSANCTUM_STATEFUL_DOMAINS=shop-feature.test,en.shop-feature.test,myshop.test\nREDIS_PREFIX=shop-feature-\n"},
	} {
		p := &config.Project{Name: "shop-feature", Type: typ, Domains: []string{"shop-feature.test"}}
		e := copyEdit{from: "shop", name: "shop-feature", domain: "shop.test", own: "shop-feature.test"}
		if got := string(ownAppConfig(p, e, []byte(c.in))); got != c.want {
			t.Errorf("%s:\n%s", typ, got)
		}
	}
}

const magentoShop = "name: shop\ntype: magento\nphp: \"8.3\"\ndocroot: pub\ndomains: [shop.test, b2b.test]\nservices: [mysql]\n"

// copyFixture registers shop in src with files, and cds into dst, an empty folder named shop-feature.
func copyFixture(t *testing.T, files map[string]string) (src, dst string) {
	t.Helper()
	newShop(t)
	src, dst = t.TempDir(), filepath.Join(t.TempDir(), "shop-feature")
	writeFile(t, config.ProjectPath(src), magentoShop)
	for rel, body := range files {
		writeFile(t, filepath.Join(src, rel), body)
	}
	register(t, "shop", src)
	if err := os.Mkdir(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dst)
	return src, dst
}

// createFromShop runs lodev create --from=shop and returns its warnings.
func createFromShop(t *testing.T, args ...string) (stderr string, err error) {
	t.Helper()
	_, e, restore := ui.Capture(false)
	defer restore()
	err = runRoot(t, append([]string{"create", "--from=shop"}, args...)...)
	return e.String(), err
}

func readAt(t *testing.T, parts ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(parts...))
	if err != nil {
		t.Error(err)
	}
	return string(b)
}

// .lodev/ is git-ignored in some repos: a new worktree has none of it.
func TestCreateFromWithoutLodevFolder(t *testing.T) {
	src, dst := copyFixture(t, map[string]string{
		".lodev/hooks/post-start.d/10-x.sh": "#!/bin/sh\n", ".lodev/.env": "A=1\n", ".lodev/nginx/a.conf": "# a\n",
		".lodev/lodev.compose-full.yml": "services: {}\n", ".lodev/lodev.compose-base.yml": "services: {}\n",
	})
	os.Chmod(filepath.Join(src, ".lodev/hooks/post-start.d/10-x.sh"), 0o755)
	os.Chmod(filepath.Join(src, ".lodev/.env"), 0o600)
	stderr, err := createFromShop(t, "--yes")
	if err != nil {
		t.Fatal(err)
	}
	if readAt(t, dst, ".lodev/config.yaml") != strings.Replace(magentoShop, "[shop.test,", "[shop-feature.test,", 1) || readAt(t, dst, ".lodev/nginx/a.conf") != "# a\n" {
		t.Error("the source's files were not copied as they are")
	}
	for rel, mode := range map[string]os.FileMode{".lodev/hooks/post-start.d/10-x.sh": 0o755, ".lodev/.env": 0o600} {
		if fi, err := os.Stat(filepath.Join(dst, rel)); err != nil || fi.Mode().Perm() != mode {
			t.Errorf("%s: %v %v", rel, fi, err)
		}
	}
	for _, f := range []string{"lodev.compose-full.yml", "lodev.compose-base.yml"} {
		if _, err := os.Stat(filepath.Join(dst, ".lodev", f)); err == nil {
			t.Errorf("%s names the original's containers and was copied", f)
		}
	}
	p, err := config.LoadProject(dst)
	if err != nil || p.Name != "shop-feature" || p.PHP != "8.3" || !slices.Equal(p.Domains, []string{"shop-feature.test"}) {
		t.Errorf("%+v %v", p, err)
	}
	if reg, _ := registry.Load(); reg["shop"].Path != src || !registry.SamePath(reg["shop-feature"].Path, dst) {
		t.Errorf("registry %v", reg)
	}
	mustContain(t, stderr, "b2b.test belongs to shop")
	mustContain(t, readAt(t, dst, ".lodev/.gitignore"), "/config.*.yaml")
}

// A branch with its own committed .lodev/ files keeps them.
func TestCreateFromKeepsBranchFiles(t *testing.T) {
	_, dst := copyFixture(t, map[string]string{".lodev/nginx/a.conf": "# shop\n"})
	branch := strings.Replace(magentoShop, "8.3", "8.4", 1)
	writeFile(t, config.ProjectPath(dst), branch)
	writeFile(t, filepath.Join(dst, ".lodev/nginx/a.conf"), "# branch\n")
	if _, err := createFromShop(t, "--name=wt"); err != nil {
		t.Fatal(err)
	}
	if readAt(t, dst, ".lodev/config.yaml") != branch || readAt(t, dst, ".lodev/nginx/a.conf") != "# branch\n" {
		t.Error("a file of the branch was changed")
	}
	if p, err := config.LoadProject(dst); err != nil || p.Name != "wt" || p.PHP != "8.4" || !slices.Equal(p.Domains, []string{"wt.test"}) {
		t.Errorf("%+v %v", p, err)
	}
}

// A symlinked folder in the branch (a teammate's dotfiles) is not written through.
func TestCreateFromSkipsSymlinkedFolder(t *testing.T) {
	_, dst := copyFixture(t, map[string]string{".lodev/homeadditional/.vimrc": "x\n"})
	target := t.TempDir()
	os.MkdirAll(filepath.Join(dst, ".lodev"), 0o755)
	if err := os.Symlink(target, filepath.Join(dst, ".lodev", "homeadditional")); err != nil {
		t.Fatal(err)
	}
	if _, err := createFromShop(t, "--yes"); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(target); len(left) != 0 {
		t.Errorf("written through the symlink: %v", left)
	}
}

// The source can be a copy itself: its own name and domains do not come along.
func TestCreateFromCopy(t *testing.T) {
	src, dst := copyFixture(t, map[string]string{".lodev/config.local.yaml": "name: shop-a\ndomains: [shop-a.test, en.shop-a.test]\nenable_xdebug: true\n"})
	register(t, "shop-a", src)
	if err := runRoot(t, "create", "--from=shop-a"); err != nil {
		t.Fatal(err)
	}
	p, err := config.LoadProject(dst)
	if err != nil || p.Name != "shop-feature" || !p.EnableXdebug || !slices.Equal(p.Domains, []string{"shop-feature.test", "en.shop-feature.test"}) {
		t.Errorf("%+v %v", p, err)
	}
}

// A plain copy of env.php would connect to the original's database and cache.
func TestCreateFromAppConfig(t *testing.T) {
	env := "<?php return ['id_prefix' => 'f53_', 'dbname' => 'shop'];\n"
	src, dst := copyFixture(t, map[string]string{"app/etc/env.php": env})
	os.Chmod(filepath.Join(src, "app/etc/env.php"), 0o600)
	if _, err := createFromShop(t); err != nil {
		t.Fatal(err)
	}
	if got := readAt(t, dst, "app/etc/env.php"); got != "<?php return ['id_prefix' => 'shop_feature_', 'dbname' => 'shop_feature'];\n" {
		t.Errorf("env.php %q", got)
	}
	if fi, _ := os.Stat(filepath.Join(dst, "app/etc/env.php")); fi == nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("env.php holds secrets: %v", fi)
	}
	if readAt(t, src, "app/etc/env.php") != env {
		t.Error("the original's env.php was changed")
	}

	_, dst = copyFixture(t, map[string]string{"app/etc/env.php": env})
	writeFile(t, filepath.Join(dst, "app/etc/env.php"), "mine")
	if _, err := createFromShop(t); err != nil || readAt(t, dst, "app/etc/env.php") != "mine" {
		t.Errorf("an existing env.php was changed: %v", err)
	}
}

func TestCreateFromAsksAgain(t *testing.T) {
	_, dst := copyFixture(t, map[string]string{".lodev/hooks/post-start.d/10-x.sh": "#!/bin/sh\n"})
	asTTY(t, false, "")
	if _, err := createFromShop(t); err == nil || !strings.Contains(err.Error(), "or pass --yes") {
		t.Fatalf("err = %v", err)
	}
	if reg, _ := registry.Load(); len(reg) != 1 {
		t.Fatalf("registered anyway: %v", reg)
	}
	if _, err := createFromShop(t, "--yes"); err != nil {
		t.Fatal(err)
	}
	if reg, _ := registry.Load(); !registry.SamePath(reg["shop-feature"].Path, dst) {
		t.Errorf("registry %v", reg)
	}
}

func TestCreateFromWarnsDBDatabase(t *testing.T) {
	copyFixture(t, map[string]string{".lodev/.env": "DB_DATABASE=shop\n"})
	stderr, err := createFromShop(t, "--yes")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, stderr, otherEnvMsg)
}

func TestCreateFromErrors(t *testing.T) {
	src, dst := copyFixture(t, nil)
	other := t.TempDir()
	writeFile(t, config.ProjectPath(other), "name: other\ntype: php\nphp: \"8.3\"\nservices: []\n")
	register(t, "other", other)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--from=nope"}, `unknown project "nope" (see: lodev list)`},
		{[]string{"--from=shop", "--name=other"}, `project name "other" is already used by ` + other + "; pick another with --name"},
		{[]string{"--from=shop", "--name=A_b"}, `name "A_b" is invalid (allowed: a-z, 0-9, -)`},
	} {
		if err := runRoot(t, append([]string{"create"}, c.args...)...); err == nil || err.Error() != c.want {
			t.Errorf("%v: %v", c.args, err)
		}
		if left, _ := os.ReadDir(dst); len(left) != 0 {
			t.Errorf("%v wrote %v", c.args, left)
		}
	}
	t.Chdir(src)
	if err := runRoot(t, "create", "--from=shop"); err == nil || err.Error() != "this folder is project shop itself: run lodev create --from=shop in the copy" {
		t.Errorf("in the source: %v", err)
	}
	t.Chdir(other)
	if err := runRoot(t, "create", "--from=shop"); err == nil || err.Error() != "already initialized (.lodev/config.yaml exists)" {
		t.Errorf("in a registered folder: %v", err)
	}
}

// ownDBProject is a project named shop-feature, by config.local.yaml when renamed, with the app config body.
func ownDBProject(t *testing.T, typ string, renamed bool, body string) *config.Project {
	t.Helper()
	root := newShop(t)
	conf := "name: shop-feature\ntype: " + typ + "\nphp: \"8.3\"\nservices: [mysql]\n"
	if renamed {
		conf = strings.Replace(conf, "shop-feature", "shop", 1)
		writeOverride(t, root, "config.local.yaml", "name: shop-feature\n")
	}
	writeShop(t, root, conf)
	p, err := config.LoadProject(root)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		writeFile(t, filepath.Join(root, map[string]string{"magento": "app/etc/env.php", "wordpress": "wp-config.php"}[typ]), body)
	}
	return p
}

const (
	otherDBMsg  = "wp-config.php uses database shop, not this copy's own shop_feature: set DB_NAME to shop_feature, or to getenv('DB_DATABASE') if the file is committed"
	otherEnvMsg = "DB_DATABASE is shop in environment: or a lodev .env file, not this copy's own shop_feature: run lodev dotenv set --db-database=shop_feature"
)

func TestCheckOwnDB(t *testing.T) {
	for _, c := range []struct {
		name, typ string
		renamed   bool
		body      string
		want      string
	}{
		{"the original's", "wordpress", true, "define( 'DB_NAME', 'shop' );", otherDBMsg},
		{"not a copy", "wordpress", false, "define( 'DB_NAME', 'shop' );", ""},
		{"from the environment", "wordpress", true, "define( 'DB_NAME', getenv('DB_DATABASE') );", ""},
		{"a production branch", "wordpress", true, "if (getenv('LODEV_PHP')) { define('DB_NAME', getenv('DB_DATABASE')); } else { define('DB_NAME', 'prod'); }", ""},
		{"its own in a branch", "wordpress", true, "if ($x) { define('DB_NAME', 'prod'); } else { define('DB_NAME', 'shop_feature'); }", ""},
		{"its own under a comment", "wordpress", true, "// define('DB_NAME', 'old');\n/* define('DB_NAME', 'older'); */\ndefine('DB_NAME', 'shop_feature');", ""},
		{"the original's under a comment", "wordpress", true, "# define('DB_NAME', getenv('X'));\ndefine('DB_NAME', 'shop');", otherDBMsg},
		{"its own", "magento", true, "'dbname' => 'shop_feature',", ""},
		{"the original's in env.php", "magento", true, "'dbname' => 'shop', 'dbname' => 'erp',", "app/etc/env.php uses database shop, not this copy's own shop_feature: set dbname to shop_feature and id_prefix to shop_feature_"},
		{"a second database", "magento", true, "'dbname' => 'shop_feature', 'dbname' => 'erp',", ""},
		{"no file", "magento", true, "", ""},
		{"another type", "php", true, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := ownDBProject(t, c.typ, c.renamed, c.body)
			if err := checkOwnDB(p); (err == nil) != (c.want == "") || err != nil && err.Error() != c.want {
				t.Errorf("%v", err)
			}
		})
	}
}

// Before anything runs: a post-start hook would work on the original's database.
func TestStartRestartRefuseOtherDB(t *testing.T) {
	p := ownDBProject(t, "wordpress", true, "define( 'DB_NAME', 'shop' );")
	calls := stubDocker(t, "running")
	hooks := stubHookExec(t, true, nil)
	if err := start(p, startOpts{}); err == nil || err.Error() != otherDBMsg {
		t.Errorf("start: %v", err)
	}
	if err := restartProject(p, startOpts{}); err == nil || err.Error() != otherDBMsg {
		t.Errorf("restart: %v", err)
	}
	if len(*calls)+len(*hooks) != 0 {
		t.Errorf("calls %q hooks %q", *calls, *hooks)
	}
}

// A registered copy that lost its git-ignored config.local.yaml (git clean -fdx) is named after the
// original again: nothing may run, by folder or by name, until create --from repairs it.
func TestLostLocalConfig(t *testing.T) {
	src, dst := copyFixture(t, nil)
	if _, err := createFromShop(t, "--name=wt"); err != nil {
		t.Fatal(err)
	}
	reg, _ := registry.Load()
	want := copyMessage(reg["wt"].Path, src)
	os.Remove(filepath.Join(dst, ".lodev", "config.local.yaml"))
	calls := stubDocker(t, "running")
	for _, args := range [][]string{{"start"}, {"restart"}, {"stop"}, {"stop", "wt"}, {"restart", "wt"}, {"remove", "wt", "--yes"},
		{"exec", "-p", "wt", "true"}, {"snapshot", "create", "-p", "wt"}, {"describe", "wt"}, {"url", "wt"}} {
		if err := runRoot(t, args...); err == nil || !strings.HasSuffix(err.Error(), strings.TrimPrefix(want, reg["wt"].Path)) {
			t.Errorf("%v: %v", args, err)
		}
	}
	if len(*calls) != 0 {
		t.Errorf("reached Docker: %q", *calls)
	}
	if err := runRoot(t, "create", "--from=shop", "--name=other"); err == nil || err.Error() != "this folder is registered as wt: run lodev create --from=shop without --name to repair it" {
		t.Errorf("another name: %v", err)
	}
	for _, lost := range []string{"config.local.yaml", ""} { // "" is all of .lodev, where git ignores it
		os.RemoveAll(filepath.Join(dst, ".lodev", lost))
		if _, err := createFromShop(t, "--name="); err != nil { // runRoot keeps the last --name
			t.Fatalf("repair without %q: %v", lost, err)
		}
		if p, err := config.LoadProject(dst); err != nil || p.Name != "wt" {
			t.Errorf("repair without %q: %+v %v", lost, p, err)
		}
	}
	if _, err := createFromShop(t); err == nil || err.Error() != "already initialized (.lodev/config.yaml exists)" {
		t.Errorf("nothing to repair: %v", err)
	}
}

// The advice is easy to follow from a subfolder of the copy, which must not become a project.
func TestCreateFromSubfolder(t *testing.T) {
	src, dst := copyFixture(t, nil)
	writeFile(t, config.ProjectPath(dst), magentoShop)
	for _, root := range []string{src, dst} {
		sub := filepath.Join(root, "app", "code")
		os.MkdirAll(sub, 0o755)
		t.Chdir(sub)
		if _, err := createFromShop(t); err == nil || !strings.HasPrefix(err.Error(), "this folder is inside ") || !strings.HasSuffix(err.Error(), ": run lodev create --from=shop in the copy's own folder") {
			t.Errorf("%v", err)
		}
	}
	if reg, _ := registry.Load(); len(reg) != 1 {
		t.Errorf("registry %v", reg)
	}
	// A worktree inside the original's folder is a folder of its own.
	nested := filepath.Join(src, ".worktrees", "nested")
	writeFile(t, filepath.Join(nested, ".git"), "gitdir: x\n")
	t.Chdir(nested)
	if _, err := createFromShop(t); err != nil {
		t.Errorf("nested worktree: %v", err)
	}
}

// ~/.lodev/config.yaml is lodev's own: a folder in the home is not inside a project.
func TestCreateFromUnderHome(t *testing.T) {
	copyFixture(t, nil)
	home := t.TempDir()
	if err := os.Rename(config.Home(), filepath.Join(home, ".lodev")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LODEV_HOME", filepath.Join(home, ".lodev"))
	writeFile(t, config.GlobalPath(), "tld: test\n")
	dst := filepath.Join(home, "Sites", "wt")
	os.MkdirAll(dst, 0o755)
	t.Chdir(dst)
	if _, err := createFromShop(t); err != nil {
		t.Error(err)
	}
}

// WordPress also reads a wp-config.php one level above its folder.
func TestCheckOwnDBAboveDocroot(t *testing.T) {
	p := ownDBProject(t, "wordpress", true, "define( 'DB_NAME', 'shop' );")
	p.Docroot = "web"
	if err := checkOwnDB(p); err == nil || err.Error() != otherDBMsg {
		t.Errorf("%v", err)
	}
	writeFile(t, filepath.Join(p.Root, "web", "wp-config.php"), "define( 'DB_NAME', 'shop_feature' );")
	if err := checkOwnDB(p); err != nil {
		t.Errorf("the docroot's own file wins: %v", err)
	}
}

// The container's DB_DATABASE is what every getenv() and Laravel read.
func TestCheckOwnDBEnvironment(t *testing.T) {
	p := ownDBProject(t, "laravel", true, "")
	writeFile(t, dotenvPath(p), "DB_DATABASE=shop\n")
	if err := checkOwnDB(p); err == nil || err.Error() != otherEnvMsg {
		t.Errorf("%v", err)
	}
	writeFile(t, dotenvPath(p), "DB_DATABASE=shop_feature\n")
	if err := checkOwnDB(p); err != nil {
		t.Errorf("its own: %v", err)
	}
}

// A cached Laravel config wins over the environment.
func TestCheckOwnDBLaravelCache(t *testing.T) {
	p := ownDBProject(t, "laravel", true, "")
	other := t.TempDir()
	writeFile(t, config.ProjectPath(other), shopConf)
	register(t, "shop", other)
	cache := filepath.Join(p.Root, "bootstrap", "cache", "config.php")
	for body, want := range map[string]string{
		"'database' => 'shop',":                                "bootstrap/cache/config.php was cached with database shop, not this copy's own shop_feature: delete it",
		"'database' => 'shop_feature',\n'database' => 'shop',": "",
		"'database' => '0',":                                   "",
	} {
		writeFile(t, cache, body)
		if err := checkOwnDB(p); (err == nil) != (want == "") || err != nil && err.Error() != want {
			t.Errorf("%q: %v", body, err)
		}
	}
}

// A file that names the original's containers would send the copy's traffic there.
func TestCreateFromOwnContainers(t *testing.T) {
	_, dst := copyFixture(t, map[string]string{
		".lodev/varnish.vcl":   ".host = \"lodev-shop-web\";\n",
		".lodev/nginx/b.conf":  "proxy_pass http://lodev-shop-web-web; # project shop-web\n",
		"app/etc/env.php":      "'host' => 'lodev-shop-varnish',\n",
		".lodev/nginx/up.conf": "server lodev-shop-web:80;\n",
	})
	writeFile(t, config.ProjectPath(dst), magentoShop)
	writeFile(t, filepath.Join(dst, ".lodev/nginx/up.conf"), "server lodev-shop-web:80; # the branch's\n")
	register(t, "shop-web", t.TempDir())
	stderr, err := createFromShop(t)
	if err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]string{
		".lodev/varnish.vcl":   ".host = \"lodev-shop-feature-web\";\n",
		".lodev/nginx/b.conf":  "proxy_pass http://lodev-shop-web-web; # project shop-web\n",
		"app/etc/env.php":      "'host' => 'lodev-shop-feature-varnish',\n",
		".lodev/nginx/up.conf": "server lodev-shop-web:80; # the branch's\n",
	} {
		if got := readAt(t, dst, rel); got != want {
			t.Errorf("%s: %q", rel, got)
		}
	}
	if n := strings.Count(stderr, "names a container of shop"); n != 1 {
		t.Errorf("%d warnings in %q", n, stderr)
	}
	mustContain(t, stderr, ".lodev/nginx/up.conf names a container of shop: change lodev-shop-web to lodev-shop-feature-web")
}

// What a branch deleted stays deleted; what git never had is copied.
func TestCreateFromKeepsDeletions(t *testing.T) {
	src, dst := copyFixture(t, map[string]string{".lodev/hooks/post-start.d/10-old.sh": "x\n", ".lodev/php/local.ini": "y\n"})
	git := func(args ...string) {
		c := exec.Command("git", append([]string{"-C", src, "-c", "core.excludesFile=/dev/null"}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Skipf("git: %v %s", err, out)
		}
	}
	git("init", "-q")
	git("add", ".lodev/config.yaml", ".lodev/hooks")
	// A branch from before .lodev/ needs everything, as committed: its values must not reach git. A
	// first run that fails half way does not make the rest look deleted by the branch.
	bad := filepath.Join(src, ".lodev", "zz")
	writeFile(t, bad, "x")
	os.Chmod(bad, 0)
	if _, err := createFromShop(t, "--yes"); err == nil {
		t.Skip("an unreadable file can be read here (root)")
	}
	os.Remove(bad)
	if _, err := createFromShop(t, "--yes"); err != nil {
		t.Fatal(err)
	}
	readAt(t, dst, ".lodev/hooks/post-start.d/10-old.sh")
	if readAt(t, dst, ".lodev/config.yaml") != magentoShop {
		t.Error("a committed file was changed")
	}
	reg, _ := registry.Load()
	delete(reg, "shop-feature")
	reg.Save()

	os.RemoveAll(filepath.Join(dst, ".lodev"))
	writeFile(t, config.ProjectPath(dst), magentoShop)
	if _, err := createFromShop(t, "--yes"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, ".lodev/hooks/post-start.d/10-old.sh")); err == nil {
		t.Error("a hook the branch deleted came back")
	}
	readAt(t, dst, ".lodev/php/local.ini")
}

func TestCreateFromOverrideDomainsWin(t *testing.T) {
	_, dst := copyFixture(t, map[string]string{".lodev/config.staging.yaml": "domains: [shop.test, b2b.test]\n"})
	_, err := createFromShop(t)
	if want := "domains in .lodev/config.staging.yaml win over this copy's own: remove them there, then run lodev create --from=shop again"; err == nil || err.Error() != want {
		t.Fatalf("%v", err)
	}
	if reg, _ := registry.Load(); len(reg) != 1 {
		t.Errorf("registered with the original's domains: %v", reg)
	}
	writeFile(t, filepath.Join(dst, ".lodev/config.staging.yaml"), "php: \"8.4\"\n")
	if _, err := createFromShop(t); err != nil {
		t.Error(err)
	}
}

// A name that makes no valid domain changes nothing, so a better one works.
func TestCreateFromBadDomain(t *testing.T) {
	_, dst := copyFixture(t, nil)
	for name, want := range map[string]string{
		"shop-":   `domain "shop-.test" is invalid (lowercase host name ending in .test); pick another with --name`,
		"mailpit": `domain "mailpit.test" is reserved by lodev; pick another with --name`,
	} {
		if _, err := createFromShop(t, "--name="+name); err == nil || err.Error() != want {
			t.Errorf("%s: %v", name, err)
		}
		if left, _ := os.ReadDir(dst); len(left) != 0 {
			t.Errorf("%s wrote %v", name, left)
		}
	}
	if _, err := createFromShop(t, "--name=shop2"); err != nil {
		t.Error(err)
	}
}

// cp -R brings the original's app config along: it is kept, but shared values are named.
func TestCreateFromSharedAppConfig(t *testing.T) {
	env := "'id_prefix' => 'f53_', 'dbname' => 'shop'"
	for _, c := range []struct{ typ, file, src, have, want string }{
		{"magento", "app/etc/env.php", env, env, "app/etc/env.php was kept, with values of shop: set dbname to shop_feature and id_prefix to shop_feature_"},
		{"magento", "app/etc/env.php", env, "'id_prefix' => 'f53_', 'dbname' => 'shop_feature'", "app/etc/env.php was kept, with values of shop: set dbname to shop_feature and id_prefix to shop_feature_"},
		{"magento", "app/etc/env.php", env, "'id_prefix' => 'mine_', 'dbname' => 'shop_feature'", ""},
		{"laravel", ".env", "APP_URL=https://shop.test\n", "APP_URL=https://shop.test\n", ".env was kept, with values of shop: set APP_URL to https://shop-feature.test and REDIS_PREFIX to shop-feature-"},
		{"laravel", ".env", "APP_URL=https://shop.test\n", "APP_URL=https://shop-feature.test\nREDIS_PREFIX=x-\n", ""},
	} {
		src, dst := copyFixture(t, map[string]string{c.file: c.src})
		writeFile(t, config.ProjectPath(src), strings.Replace(magentoShop, "type: magento", "type: "+c.typ, 1))
		writeFile(t, filepath.Join(dst, c.file), c.have)
		stderr, err := createFromShop(t)
		if err != nil || readAt(t, dst, c.file) != c.have {
			t.Fatalf("%s: %v", c.file, err)
		}
		if got := strings.Contains(stderr, "was kept"); got != (c.want != "") || !strings.Contains(stderr, c.want) {
			t.Errorf("%s with %q: %q", c.file, c.have, stderr)
		}
	}
}

// The copy's domains live in config.local.yaml: a change must not reach the committed config.yaml.
func TestConfigDomainsInCopy(t *testing.T) {
	src, dst := copyFixture(t, nil)
	if _, err := createFromShop(t); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(dst, ".lodev", "config.local.yaml")
	committed := readAt(t, dst, ".lodev/config.yaml")
	if _, stderr, err := runConfig(t, newConfigCmd, "--add-domains=b2b.shop-feature.test"); err != nil || strings.Contains(stderr, "overridden") {
		t.Fatalf("%q %v", stderr, err)
	}
	p, err := config.LoadProject(dst)
	if err != nil || !slices.Equal(p.Domains, []string{"shop-feature.test", "b2b.shop-feature.test"}) || readAt(t, dst, ".lodev/config.yaml") != committed {
		t.Errorf("%+v %v", p, err)
	}
	reg, _ := registry.Load()
	reg["shop"] = registry.Entry{Path: src, Domains: []string{"shop.test"}}
	reg.Save()
	before := readAt(t, local)
	if _, _, err := runConfig(t, newConfigCmd, "--add-domains=shop.test"); err == nil || readAt(t, local) != before {
		t.Errorf("a refused change was kept: %v\n%s", err, readAt(t, local))
	}
}

// A copy whose name is lost stays a copy after the original is gone from the registry.
func TestLostNameWithoutOriginal(t *testing.T) {
	_, dst := copyFixture(t, nil)
	if _, err := createFromShop(t); err != nil {
		t.Fatal(err)
	}
	reg, _ := registry.Load()
	if reg["shop-feature"].CopyOf != "shop" {
		t.Fatalf("registry %+v", reg)
	}
	delete(reg, "shop")
	reg.Save()
	os.Remove(filepath.Join(dst, ".lodev", "config.local.yaml"))
	wd, _ := os.Getwd()
	want := wd + " is a copy of project shop: run lodev create --from=shop in it to give it its own name"
	if err := runRoot(t, "restart"); err == nil || err.Error() != want {
		t.Errorf("restart: %v", err)
	}
	if _, err := createFromShop(t); err != nil {
		t.Fatalf("repair: %v", err)
	}
	if p, err := currentProject(); err != nil || p.Name != "shop-feature" {
		t.Errorf("%+v %v", p, err)
	}
	// Its user can still rename it.
	setLocalName(dst, "wt2", []string{"wt2.test"})
	if p, err := currentProject(); err != nil || p.Name != "wt2" {
		t.Errorf("renamed: %+v %v", p, err)
	}
}

// Commands that go through every project must not take the original for its copy.
func TestLostNameOfRunningCopy(t *testing.T) {
	src, dst := copyFixture(t, nil)
	if _, err := createFromShop(t); err != nil {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(dst, ".lodev", "config.local.yaml"))
	if err := retargetTLD("test", "localhost", io.Discard); err == nil || !strings.HasPrefix(err.Error(), "project shop-feature: ") || !strings.Contains(err.Error(), "is a copy of project shop") {
		t.Errorf("tld: %v", err)
	}
	if readAt(t, src, ".lodev/config.yaml") != magentoShop {
		t.Error("the tld moved halfway")
	}
	if name, err := writeRoutesFromCompose(dst); err == nil || name != "" {
		t.Errorf("routes written for %q", name)
	}
	runs := stubPoweroff(t, map[string]string{"lodev-shop-feature-web": dst})
	if err := runRoot(t, "poweroff"); err != nil {
		t.Fatal(err)
	}
	if all := strings.Join(*runs, "\n"); strings.Contains(all, "-p lodev-shop ") || len(*runs) == 0 {
		t.Errorf("poweroff ran %q", *runs)
	}
}

// Through a symlink, the copy's name would be written into the original.
func TestCreateFromSymlinks(t *testing.T) {
	src, dst := copyFixture(t, map[string]string{".lodev/.env": "A=1\n"})
	link := filepath.Join(dst, ".lodev")
	if err := os.Symlink(filepath.Join(src, ".lodev"), link); err != nil {
		t.Fatal(err)
	}
	if _, err := createFromShop(t); err == nil || err.Error() != ".lodev is a symlink, and a copy needs a folder of its own: delete the link, then run lodev create --from=shop again" {
		t.Errorf("%v", err)
	}
	os.Remove(link)
	// The source keeps its own settings behind links.
	shared := t.TempDir()
	for _, f := range []string{".env", "config.local.yaml"} {
		writeFile(t, filepath.Join(shared, f), "A: 1\n")
		os.Remove(filepath.Join(src, ".lodev", f))
		os.Symlink(filepath.Join(shared, f), filepath.Join(src, ".lodev", f))
	}
	writeFile(t, filepath.Join(shared, ".env"), "A=1\n")
	if _, err := createFromShop(t, "--yes"); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{".env", "config.local.yaml"} {
		if fi, err := os.Lstat(filepath.Join(dst, ".lodev", f)); err != nil || !fi.Mode().IsRegular() {
			t.Errorf("%s: %v %v", f, fi, err)
		}
	}
	if readAt(t, shared, "config.local.yaml") != "A: 1\n" {
		t.Error("written through the source's link")
	}
	if _, err := os.Stat(config.ProjectPath(src)); err != nil {
		t.Error(err)
	}
}

func TestCreateFromLinkedAppConfig(t *testing.T) {
	env := "'id_prefix' => 'f53_', 'dbname' => 'shop'"
	src, dst := copyFixture(t, map[string]string{"app/etc/env.php": env})
	os.MkdirAll(filepath.Join(dst, "app/etc"), 0o755)
	os.Symlink(filepath.Join(src, "app/etc/env.php"), filepath.Join(dst, "app/etc/env.php"))
	stderr, err := createFromShop(t)
	if err != nil || readAt(t, src, "app/etc/env.php") != env {
		t.Fatal(err)
	}
	mustContain(t, stderr, "app/etc/env.php is a symlink: give this copy a file of its own, then set dbname to shop_feature and id_prefix to shop_feature_")
}

// Every container of the original is renamed, its extra services too; another project's is not.
func TestCopyEditContainers(t *testing.T) {
	e := copyEdit{from: "shop", name: "shop-feature", others: []string{"shop-admin", "shop-feature"}}
	in := "lodev-shop-web lodev-shop-solr-1 lodev-shop-admin-web lodev-shop-feature-web lodev-shopping-web lodev-shop"
	want := "lodev-shop-feature-web lodev-shop-feature-solr-1 lodev-shop-admin-web lodev-shop-feature-web lodev-shopping-web lodev-shop"
	if got := string(e.apply([]byte(in))); got != want {
		t.Errorf("%s", got)
	}
}

func TestCreateFromContainerName(t *testing.T) {
	_, dst := copyFixture(t, map[string]string{".lodev/solr.compose.yml": "services:\n  solr: {image: solr, container_name: lodev-shop-solr}\n  db:\n    container_name: shop-pg\n"})
	stderr, err := createFromShop(t, "--yes")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, readAt(t, dst, ".lodev/solr.compose.yml"), "container_name: lodev-shop-feature-solr")
	mustContain(t, stderr, ".lodev/solr.compose.yml: container_name shop-pg can exist only once: give this copy another")
	if strings.Contains(stderr, "container_name lodev-shop-feature-solr") {
		t.Errorf("%s", stderr)
	}
}

// Without id_prefix Magento derives it from the folder, /app in every container.
func TestCreateFromMagentoWithoutPrefix(t *testing.T) {
	for body, warns := range map[string]bool{
		"'dbname' => 'shop', 'backend' => 'Magento\\\\Framework\\\\Cache\\\\Backend\\\\Redis'": true,
		"'dbname' => 'shop'": false,
		"'dbname' => 'shop', 'id_prefix' => 'a_', 'backend' => 'Redis'": false,
	} {
		copyFixture(t, map[string]string{"app/etc/env.php": body})
		stderr, err := createFromShop(t)
		want := "app/etc/env.php has no cache id_prefix, so both sites would share one cache: after the first start, run lodev magento setup:config:set --cache-id-prefix=shop_feature_ --page-cache-id-prefix=shop_feature_"
		if err != nil || strings.Contains(stderr, want) != warns {
			t.Errorf("%s: %v %q", body, err, stderr)
		}
	}
}

// Only another database of lodev's own MySQL is a mistake: not an SQLite file, another server or engine.
func TestCheckOwnDBOtherServers(t *testing.T) {
	for env, ok := range map[string]bool{
		"DB_DATABASE=/app/database/database.sqlite\n":                  true,
		"DB_DATABASE=:memory:\n":                                       true,
		"DB_CONNECTION=pgsql\nDB_DATABASE=shop\n":                      true,
		"DB_HOST=db.example.com\nDB_DATABASE=shop\n":                   true,
		"DB_HOST=lodev-mysql\nDB_CONNECTION=mysql\nDB_DATABASE=shop\n": false,
		"DB_URL=mysql://root:root@mysql/shop\n":                        false,
		"DB_URL=pgsql://root:root@pg/shop\n":                           true,
	} {
		p := ownDBProject(t, "laravel", true, "")
		writeFile(t, dotenvPath(p), env)
		if err := checkOwnDB(p); (err == nil) != ok {
			t.Errorf("%q: %v", env, err)
		}
	}
	p := ownDBProject(t, "laravel", true, "")
	writeFile(t, filepath.Join(p.Root, ".env"), "DB_URL=mysql://root:root@mysql:3306/shop\n")
	if err := checkOwnDB(p); err == nil || err.Error() != ".env: DB_URL uses database shop, not this copy's own shop_feature: set it to shop_feature there, or in .lodev/.env if the file is committed" {
		t.Errorf("%v", err)
	}
	p.Services = nil
	if err := checkOwnDB(p); err != nil {
		t.Errorf("no shared database: %v", err)
	}
}

// The default connection is found by its key, wherever it stands; another database is kept.
func TestMagentoDefaultConnection(t *testing.T) {
	const erpFirst = "'db' => ['connection' => ['erp' => ['host' => 'x', 'dbname' => 'erp'], 'default' => ['host' => 'mysql', 'dbname' => 'DB'], 'indexer' => ['dbname' => 'DB']]]"
	for _, src := range []string{"shop", "shop_staging"} { // the app's own config is the truth, not lodev's guess
		p := ownDBProject(t, "magento", true, strings.ReplaceAll(erpFirst, "DB", src))
		if err := checkOwnDB(p); err == nil || !strings.HasPrefix(err.Error(), "app/etc/env.php uses database "+src+",") {
			t.Errorf("%s: %v", src, err)
		}
		got := string(ownAppConfig(p, copyEdit{from: "shop", name: p.Name}, []byte(strings.ReplaceAll(erpFirst, "DB", src))))
		if want := strings.ReplaceAll(erpFirst, "DB", "shop_feature"); got != want {
			t.Errorf("%s", got)
		}
	}
	// Another connection on a registered project's database is that project's data.
	p := ownDBProject(t, "magento", true, "'default' => ['dbname' => 'shop_feature'], 'indexer' => ['dbname' => 'shop']")
	register(t, "shop", t.TempDir())
	if err := checkOwnDB(p); err == nil || !strings.HasPrefix(err.Error(), "app/etc/env.php uses database shop,") {
		t.Errorf("indexer: %v", err)
	}
}

// Symfony, Prisma and others read a URL; the last file they load wins.
func TestCheckOwnDBURLInAnyApp(t *testing.T) {
	const url = "DATABASE_URL=\"mysql://root:root@lodev-mysql:3306/%s?serverVersion=8\"\n"
	for _, c := range []struct {
		typ, env, local, lodev string
		ok                     bool
	}{
		{"php", "shop", "", "", false},
		{"nextjs", "shop", "", "", false},
		{"php", "shop", "shop_feature", "", true},
		{"php", "shop_feature", "shop", "", false},
		{"php", "shop", "", "shop_feature", true}, // the container's environment wins
	} {
		p := ownDBProject(t, c.typ, true, "")
		for f, db := range map[string]string{".env": c.env, ".env.local": c.local, ".lodev/.env": c.lodev} {
			if db != "" {
				writeFile(t, filepath.Join(p.Root, f), strings.Replace(url, "%s", db, 1))
			}
		}
		if err := checkOwnDB(p); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c, err)
		}
	}
	p := ownDBProject(t, "php", true, "")
	writeFile(t, filepath.Join(p.Root, ".env"), strings.Replace(url, "%s", "shop", 1))
	want := ".env: DATABASE_URL uses database shop, not this copy's own shop_feature: set it to shop_feature there, or in .lodev/.env if the file is committed"
	if err := checkOwnDB(p); err == nil || err.Error() != want {
		t.Errorf("%v", err)
	}
	writeFile(t, filepath.Join(p.Root, ".env"), "DATABASE_URL=mysql://app:!ChangeMe!@127.0.0.1:3306/app\n") // Symfony's template
	if err := checkOwnDB(p); err != nil {
		t.Errorf("not lodev's server: %v", err)
	}
}

// A value over several lines (a Passport key) is no reason to miss the rest of .env.
func TestLaravelMultilineEnv(t *testing.T) {
	const env = "PASSPORT_PRIVATE_KEY=\"-----BEGIN\nabc\n-----END\"\nDB_URL=mysql://root:root@mysql/%s # main\n"
	p := ownDBProject(t, "laravel", true, "")
	writeFile(t, filepath.Join(p.Root, ".env"), strings.Replace(env, "%s", "shop", 1))
	if err := checkOwnDB(p); err == nil || !strings.Contains(err.Error(), "DB_URL uses database shop,") {
		t.Errorf("%v", err)
	}
	got := string(ownAppConfig(p, copyEdit{from: "shop", name: p.Name}, []byte(strings.Replace(env, "%s", "shop", 1))))
	mustContain(t, got, "-----BEGIN\nabc\n-----END", "DB_URL=mysql://root:root@mysql/shop_feature\n")
}

// wp-config.php can leave DB_NAME to another file: Bedrock's .env is checked, any other is named.
func TestWordpressDBNameElsewhere(t *testing.T) {
	p := ownDBProject(t, "wordpress", true, "<?php require __DIR__ . '/wp-config-local.php';")
	writeFile(t, filepath.Join(p.Root, ".env"), "DB_NAME='shop'\n")
	if err := checkOwnDB(p); err == nil || err.Error() != ".env uses database shop, not this copy's own shop_feature: set DB_NAME to shop_feature, or to getenv('DB_DATABASE') if the file is committed" {
		t.Errorf("%v", err)
	}
	_, dst := copyFixture(t, map[string]string{"wp-config.php": "<?php require 'wp-config-local.php';"})
	src, _ := registry.Load()
	writeFile(t, config.ProjectPath(src["shop"].Path), "name: shop\ntype: wordpress\nphp: \"8.3\"\nservices: [mysql]\n")
	stderr, err := createFromShop(t)
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, stderr, "wp-config.php does not set DB_NAME itself: make sure the file that does names shop_feature, not shop's database")
	readAt(t, dst, "wp-config.php")
}

// A project started by an older lodev has no links to its own services: the copy's answer for them.
func TestCreateFromSharedServiceName(t *testing.T) {
	extras := map[string]string{
		".lodev/solr.compose.yml":  "services:\n  solr: {image: solr, networks: [lodev, default]}\n  own: {image: x}\n",
		".lodev/node.compose.yaml": "services:\n  node:\n    networks:\n      lodev: {}\n  web:\n    networks: [lodev, default]\n",
	}
	for _, c := range []struct {
		name, full string
		running    bool
		want       int
	}{
		{"older lodev", "services: {}\n", true, 2},
		{"this lodev", "services: {web: {external_links: ['lodev-shop-web:web']}}\n", true, 0},
		{"stopped", "services: {}\n", false, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			files := maps.Clone(extras)
			files[".lodev/lodev.compose-full.yml"] = c.full
			copyFixture(t, files)
			defer func(o func(string) bool) { containerRunning = o }(containerRunning)
			containerRunning = func(n string) bool { return c.running && n == "lodev-shop-web" }
			stderr, err := createFromShop(t, "--yes")
			if err != nil {
				t.Fatal(err)
			}
			if n := strings.Count(stderr, "is on the lodev network"); n != c.want {
				t.Errorf("%d warnings, want %d: %s", n, c.want, stderr)
			}
			if c.want > 0 {
				mustContain(t, stderr,
					"service solr is on the lodev network in both projects, and shop was started by an older lodev, so solr in shop reaches either one: run lodev restart shop",
					"service node is on the lodev network")
			}
		})
	}
}
