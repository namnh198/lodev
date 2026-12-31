package cmd

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"lodev/internal/config"
	"lodev/internal/docker"
	"lodev/internal/ui"
)

// wpFlags: no plugin or theme of the dump runs, and guid stays (feeds use it as an ID).
var wpFlags = []string{"--skip-columns=guid", "--skip-plugins", "--skip-themes", "--report-changed-only"}

// wordpressSwaps lists the wp search-replace arguments that move the stored URLs olds to
// https://domain: each old host, plain and JSON-escaped (page builders store that), then http to https.
func wordpressSwaps(domain string, olds ...string) ([][]string, error) {
	var swaps [][]string
	var hosts []string
	http := false
	for _, old := range olds {
		u, err := url.Parse(old)
		if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
			return nil, fmt.Errorf("%q is not an http(s) URL", old)
		}
		http = http || u.Scheme == "http"
		if u.Host == domain || slices.Contains(hosts, u.Host) {
			continue
		}
		hosts = append(hosts, u.Host)
		// A longer host that starts the same (example.com.au, localhost:8080) is another site.
		end := `[A-Za-z0-9-]|\.[A-Za-z0-9]`
		if u.Port() == "" {
			end += `|:[0-9]`
		}
		swaps = append(swaps, []string{`(\\?/\\?/)` + regexp.QuoteMeta(u.Host) + `(?!` + end + `)`, "${1}" + domain, "--regex"})
	}
	if http {
		swaps = append(swaps, []string{"http://" + domain, "https://" + domain}, []string{`http:\/\/` + domain, `https:\/\/` + domain})
	}
	return swaps, nil
}

// wpPath tells wp where WordPress is when that is a docroot below the project folder: it looks only
// there and above. A wp-cli.yml says it itself.
func wpPath(p *config.Project) []string {
	has := func(rel string) bool { _, err := os.Stat(filepath.Join(p.Root, rel)); return err == nil }
	if p.Docroot == "" || !has(filepath.Join(p.Docroot, "wp-load.php")) || has("wp-cli.yml") || has("wp-cli.local.yml") {
		return nil
	}
	return []string{"--path=" + p.Docroot}
}

// wordpressAfterImport runs after db-import into a WordPress project's own database: it moves the
// dump's URLs to the project's domain. The import is done by then, so what keeps wp from running is
// a urlsKept, which only warns.
func wordpressAfterImport(p *config.Project, t dbTarget) error {
	const fix = "fix it"
	skip := func(reason, fix string, retry bool) error { return urlsKept{"WordPress: " + reason, fix, retry} }
	if web := p.WebContainer(); !containerRunning(web) {
		return skip(web+" is not running", "run lodev start", true)
	}
	user, _ := p.ContainerUser()
	path := wpPath(p)
	conf := map[string]string{}
	for _, k := range []string{"DB_NAME", "DB_HOST", "table_prefix"} {
		v, err := dockerOutput(docker.ExecArgs(p.ComposeProject(), composeFile(p), "web", user, p.WorkDir(), false,
			// lodev's php shows errors on stdout: a notice must not read as the value.
			slices.Concat([]string{"php", "-d", "display_errors=stderr", "/usr/local/bin/wp", "config", "get"}, path, []string{k}))...)
		if err != nil {
			return skip(fmt.Sprintf("could not read wp-config.php (%v)", err), fix, true)
		}
		conf[k] = v
	}
	// wp writes to the database wp-config.php names, which can be another project's or production.
	host, _, _ := strings.Cut(conf["DB_HOST"], ":")
	if conf["DB_NAME"] != t.db || host != t.service && host != config.ServiceContainer(t.service) {
		return skip(fmt.Sprintf("wp-config.php uses database %s on %s, not %s on %s", conf["DB_NAME"], host, t.db, t.service), fix, true)
	}
	prefix := conf["table_prefix"]
	if !tablePrefixRe.MatchString(prefix) {
		return fmt.Errorf("WordPress: table prefix %q is not valid", prefix)
	}
	blogs, err := t.query(fmt.Sprintf("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='%s' AND table_name='%sblogs'", t.db, prefix))
	if err != nil {
		return fmt.Errorf("WordPress: %w", err)
	}
	if blogs != "0" {
		return skip("the site is multisite", "run lodev wp search-replace for each site's domain", false)
	}
	// Not wp option get: a WP_HOME constant would hide the stored value.
	var olds []string
	for _, k := range []string{"home", "siteurl"} {
		v, err := t.query(fmt.Sprintf("SELECT option_value FROM `%s`.`%soptions` WHERE option_name='%s'", t.db, prefix, k))
		if err != nil {
			return skip(fmt.Sprintf("could not read %s from %s.%soptions (%v)", k, t.db, prefix, err), "check $table_prefix in wp-config.php", true)
		}
		olds = append(olds, v)
	}
	domain := p.Domains[0]
	swaps, err := wordpressSwaps(domain, olds...)
	if err != nil {
		return skip(err.Error(), "run lodev wp search-replace <old url> https://"+domain, false)
	}
	if len(swaps) == 0 {
		return nil
	}
	s := ui.Stream("WordPress: search-replace")
	// The options last: home and siteurl in there tell a run after a failed one what to replace.
	options := prefix + "options"
tables:
	for _, tables := range [][]string{{"--all-tables-with-prefix", "--skip-tables=" + options}, {options}} {
		for _, swap := range swaps {
			if err = execInWeb(p, slices.Concat([]string{"wp", "search-replace"}, swap, tables, wpFlags, path), s); err != nil {
				break tables
			}
		}
	}
	s.End(err)
	if err != nil {
		return fmt.Errorf("WordPress: search-replace: %w", err)
	}
	ui.Info("WordPress: URLs → https://%s", domain)
	// lodev does not flush it: on the shared server that can empty other projects' queues and sessions.
	if caches, _ := filepath.Glob(filepath.Join(p.Root, p.Docroot, "*", "object-cache.php")); len(caches) > 0 {
		rel, _ := filepath.Rel(p.Root, caches[0])
		ui.Warn("WordPress: %s can still hold the old URLs: run lodev wp cache flush (on the shared redis or valkey it can also empty other projects' data)", rel)
	}
	return nil
}
