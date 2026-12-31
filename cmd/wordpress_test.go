package cmd

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"lodev/internal/config"
	"lodev/internal/ui"
)

// hostSwap is the search-replace argv for one old host (as a regex): the end check keeps longer hosts.
func hostSwap(quoted, end string) []string {
	return []string{`(\\?/\\?/)` + quoted + `(?![A-Za-z0-9-]|\.[A-Za-z0-9]` + end + `)`, "${1}blog.test", "--regex"}
}

func TestWordpressSwaps(t *testing.T) {
	www := [][]string{hostSwap(`www\.example\.com`, "|:[0-9]")}
	scheme := [][]string{{"http://blog.test", "https://blog.test"}, {`http:\/\/blog.test`, `https:\/\/blog.test`}}
	for _, c := range []struct {
		name string
		olds []string
		want [][]string
	}{
		{"https", []string{"https://www.example.com", "https://www.example.com"}, www},
		{"http", []string{"http://www.example.com", "http://www.example.com"}, slices.Concat(www, scheme)},
		{"core in a subfolder", []string{"https://www.example.com", "https://www.example.com/wp"}, www},
		{"already local", []string{"https://blog.test", "https://blog.test"}, nil},
		{"local over http", []string{"http://blog.test", "http://blog.test"}, scheme},
		{"port", []string{"http://localhost", "http://localhost:8080"},
			slices.Concat([][]string{hostSwap("localhost", "|:[0-9]"), hostSwap("localhost:8080", "")}, scheme)},
	} {
		if got, err := wordpressSwaps("blog.test", c.olds...); err != nil || !slices.EqualFunc(got, c.want, slices.Equal[[]string]) {
			t.Errorf("%s: %q %v", c.name, got, err)
		}
	}
	for _, bad := range []string{"", "NULL", "www.example.com", "ftp://example.com", "https://"} {
		if _, err := wordpressSwaps("blog.test", bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// stubWordpress answers wp config get from conf, the stored URLs with home and the multisite check with blogs, and records the wp commands that change something.
func stubWordpress(t *testing.T, webUp bool, conf map[string]string, home string, blogs int) *[]string {
	t.Helper()
	oldOut, oldRun, oldTo, oldUp, oldReady := dockerOutput, dockerRun, dockerRunTo, containerRunning, userReady
	t.Cleanup(func() {
		dockerOutput, dockerRun, dockerRunTo, containerRunning, userReady = oldOut, oldRun, oldTo, oldUp, oldReady
	})
	userReady = func(*config.Project, string) bool { return true }
	containerRunning = func(c string) bool { return webUp || !strings.HasSuffix(c, "-web") }
	dockerOutput = func(a ...string) (string, error) {
		last := a[len(a)-1]
		switch {
		case slices.Contains(a, "config") && slices.Contains(a, "get"):
			// lodev's php shows errors on stdout: a notice must not read as the value.
			if !slices.Contains(a, "display_errors=stderr") {
				t.Errorf("wp config get without display_errors=stderr: %q", a)
			}
			if v, ok := conf[last]; ok {
				return v, nil
			}
			return "", errors.New("'wp-config.php' not found")
		case strings.Contains(last, "information_schema"):
			return strconv.Itoa(blogs), nil
		case strings.Contains(last, "option_value"):
			if home == "no table" {
				return "", errors.New("table doesn't exist")
			}
			return home, nil
		}
		return "", nil
	}
	var web []string
	dockerRunTo = func(_ io.Writer, a ...string) error {
		if i := slices.Index(a, "wp"); i >= 0 {
			web = append(web, strings.Join(a[i:], " "))
		} else { // a hook step
			web = append(web, a[len(a)-1])
		}
		return nil
	}
	dockerRun = func(a ...string) error { web = append(web, a[len(a)-1]); return nil }
	return &web
}

func wordpressConf() map[string]string {
	return map[string]string{"DB_NAME": "blog", "DB_HOST": "mysql", "table_prefix": "wp_"}
}

func wordpressProject() *config.Project {
	return &config.Project{Name: "blog", Type: "wordpress", Webserver: "nginx", Services: []string{"mysql"}, Domains: []string{"blog.test"}}
}

func TestWordpressAfterImport(t *testing.T) {
	for _, host := range []string{"mysql", "mysql:3306", "lodev-mysql"} {
		conf := wordpressConf()
		conf["DB_HOST"] = host
		web := stubWordpress(t, true, conf, "https://www.example.com", 0)
		o, e, restore := ui.Capture(false)
		err := wordpressAfterImport(wordpressProject(), dbTarget{"mysql", "blog"})
		restore()
		if err != nil {
			t.Fatal(err)
		}
		swap := `wp search-replace (\\?/\\?/)www\.example\.com(?![A-Za-z0-9-]|\.[A-Za-z0-9]|:[0-9]) ${1}blog.test --regex `
		flags := " --skip-columns=guid --skip-plugins --skip-themes --report-changed-only"
		want := []string{swap + "--all-tables-with-prefix --skip-tables=wp_options" + flags, swap + "wp_options" + flags}
		if !slices.Equal(*web, want) {
			t.Errorf("DB_HOST %s: web %q", host, *web)
		}
		mustContain(t, o.String(), "WordPress: URLs → https://blog.test")
		mustContain(t, e.String(), "WordPress: search-replace")
	}
}

// home and siteurl say what to replace: a run that stops before the end must leave them for the next.
func TestWordpressOptionsLast(t *testing.T) {
	stubWordpress(t, true, wordpressConf(), "http://www.example.com", 0)
	var tables []string
	dockerRunTo = func(_ io.Writer, a ...string) error {
		tables = append(tables, map[bool]string{true: "options", false: "rest"}[slices.Contains(a, "wp_options")])
		return nil
	}
	_, _, restore := ui.Capture(false)
	defer restore()
	if err := wordpressAfterImport(wordpressProject(), dbTarget{"mysql", "blog"}); err != nil || !slices.Equal(tables, []string{"rest", "rest", "rest", "options", "options", "options"}) {
		t.Errorf("%q %v", tables, err)
	}
}

// wp looks for WordPress in the project folder and above, never in a docroot below it.
func TestWordpressPath(t *testing.T) {
	for name, c := range map[string]struct {
		files []string
		want  bool
	}{
		"core in the docroot": {[]string{"web/wp-load.php"}, true},
		"wp-cli.yml knows it": {[]string{"web/wp-load.php", "wp-cli.yml"}, false},
		"bedrock":             {[]string{"web/wp/wp-load.php", "wp-cli.yml"}, false},
		"no core there":       {nil, false},
	} {
		stubWordpress(t, true, wordpressConf(), "https://www.example.com", 0)
		p := wordpressProject()
		p.Root, p.Docroot = t.TempDir(), "web"
		for _, f := range c.files {
			writeFile(t, filepath.Join(p.Root, f), "x")
		}
		var with, runs int
		count := func(a []string) {
			if slices.Contains(a, "wp") || slices.Contains(a, "/usr/local/bin/wp") {
				runs++
				if slices.Contains(a, "--path=web") {
					with++
				}
			}
		}
		out, to := dockerOutput, dockerRunTo
		dockerOutput = func(a ...string) (string, error) { // the key is last for the stub
			count(a)
			return out(slices.DeleteFunc(slices.Clone(a), func(s string) bool { return s == "--path=web" })...)
		}
		dockerRunTo = func(w io.Writer, a ...string) error { count(a); return to(w, a...) }
		_, _, restore := ui.Capture(false)
		err := wordpressAfterImport(p, dbTarget{"mysql", "blog"})
		restore()
		if err != nil || runs != 5 || with != map[bool]int{true: runs, false: 0}[c.want] {
			t.Errorf("%s: %d of %d runs with --path, %v", name, with, runs, err)
		}
	}
}

// A persistent object cache keeps the old URLs, but it is on the shared Redis: a flush there can empty
// other projects' queues and sessions, so lodev never runs one.
func TestWordpressObjectCacheWarns(t *testing.T) {
	for _, dir := range []string{"web/wp-content", "web/app"} {
		web := stubWordpress(t, true, wordpressConf(), "https://www.example.com", 0)
		p := wordpressProject()
		p.Root, p.Docroot = t.TempDir(), "web"
		writeFile(t, filepath.Join(p.Root, dir, "object-cache.php"), "<?php")
		_, e, restore := ui.Capture(false)
		err := wordpressAfterImport(p, dbTarget{"mysql", "blog"})
		restore()
		if err != nil || strings.Contains(strings.Join(*web, "|"), "cache flush") {
			t.Errorf("web %q %v", *web, err)
		}
		mustContain(t, e.String(), "WordPress: "+dir+"/object-cache.php can still hold the old URLs: run lodev wp cache flush (on the shared redis or valkey it can also empty other projects' data)")
	}
}

// The import is done by then: what lodev cannot fix is reported, never replaced elsewhere or failed.
func TestWordpressAfterImportSkips(t *testing.T) {
	with := func(k, v string) map[string]string { c := wordpressConf(); c[k] = v; return c }
	for _, c := range []struct {
		name  string
		webUp bool
		conf  map[string]string
		home  string
		blogs int
		want  string
	}{
		{"stopped", false, wordpressConf(), "https://www.example.com", 0, "lodev-blog-web is not running; the data keeps its own URLs: run lodev start, then import again"},
		{"no wp-config.php", true, nil, "https://www.example.com", 0, "could not read wp-config.php ('wp-config.php' not found); the data keeps its own URLs: fix it, then import again"},
		{"another database", true, with("DB_NAME", "shop"), "https://www.example.com", 0, "wp-config.php uses database shop on mysql, not blog on mysql; the data keeps its own URLs: fix it, then import again"},
		{"remote host", true, with("DB_HOST", "db.example.com"), "https://www.example.com", 0, "wp-config.php uses database blog on db.example.com, not blog on mysql;"},
		{"other prefix", true, wordpressConf(), "no table", 0, "could not read home from blog.wp_options"},
		{"multisite", true, wordpressConf(), "https://www.example.com", 1, "the site is multisite; the data keeps its own URLs: run lodev wp search-replace for each site's domain"},
		{"no URL", true, wordpressConf(), "", 0, `"" is not an http(s) URL`},
		{"already local", true, wordpressConf(), "https://blog.test", 0, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			web := stubWordpress(t, c.webUp, c.conf, c.home, c.blogs)
			o, e, restore := ui.Capture(false)
			err := wordpressAfterImport(wordpressProject(), dbTarget{"mysql", "blog"})
			restore()
			got := o.String() + e.String()
			if kept := (urlsKept{}); errors.As(err, &kept) {
				got, err = kept.advice("import again"), nil
			}
			if err != nil || len(*web) != 0 {
				t.Errorf("web %q %v", *web, err)
			}
			mustContain(t, got, c.want)
			if c.want == "" && got != "" {
				t.Errorf("output %q", got)
			}
		})
	}
}

func TestWordpressPrefixRejected(t *testing.T) {
	conf := wordpressConf()
	conf["table_prefix"] = "a;DROP"
	web := stubWordpress(t, true, conf, "https://www.example.com", 0)
	err := wordpressAfterImport(wordpressProject(), dbTarget{"mysql", "blog"})
	if err == nil || err.Error() != `WordPress: table prefix "a;DROP" is not valid` || len(*web) != 0 {
		t.Errorf("%v, web %q", err, *web)
	}
}

func TestWordpressSearchReplaceFails(t *testing.T) {
	stubWordpress(t, true, wordpressConf(), "https://www.example.com", 0)
	runs := 0
	dockerRunTo = func(io.Writer, ...string) error { runs++; return errors.New("exit status 1") }
	_, _, restore := ui.Capture(false)
	defer restore()
	if err := wordpressAfterImport(wordpressProject(), dbTarget{"mysql", "blog"}); err == nil || runs != 1 {
		t.Errorf("runs %d, err %v; want the first failure to stop the rest", runs, err)
	}
}

func TestDBImportWordpress(t *testing.T) {
	root := newShop(t)
	f := filepath.Join(t.TempDir(), "d.sql")
	os.WriteFile(f, []byte("SELECT 1;\n"), 0o644)
	run := func(conf string, args ...string) string {
		writeShop(t, root, conf)
		stubDBStream(t, "")
		c := wordpressConf()
		c["DB_NAME"] = "shop"
		web := stubWordpress(t, true, c, "https://www.example.com", 0)
		if _, _, err := runConfig(t, newDBImportCmd, append([]string{"-f", f}, args...)...); err != nil {
			t.Fatal(err)
		}
		return strings.Join(*web, "|")
	}
	wordpress := strings.Replace(shopConf, "type: php", "type: wordpress", 1) + "domains: [shop.test]\nhooks:\n  post-db-import: [\"echo hook\"]\n"
	got := run(wordpress)
	if !strings.HasPrefix(got, `wp search-replace (\\?/\\?/)www\.example\.com(`) || !strings.HasSuffix(got, "|echo hook") {
		t.Errorf("wordpress, then hook: %q", got)
	}
	// What keeps wp from running only warns, and the hooks still run.
	writeShop(t, root, wordpress)
	stubDBStream(t, "")
	web := stubWordpress(t, true, wordpressConf(), "https://www.example.com", 0) // its DB_NAME is blog
	if _, stderr, err := runConfig(t, newDBImportCmd, "-f", f); err != nil || !strings.Contains(stderr, "warning: WordPress: wp-config.php uses database blog") || !slices.Equal(*web, []string{"echo hook"}) {
		t.Errorf("skip: %q %v web %q", stderr, err, *web)
	}
	for _, c := range []struct {
		conf string
		args []string
	}{{shopConf, nil}, {wordpress, []string{"other"}}, {wordpress, []string{"--no-wordpress"}}} {
		if got := run(c.conf, c.args...); strings.Contains(got, "search-replace") {
			t.Errorf("%v: WordPress step ran: %q", c.args, got)
		}
	}
}
