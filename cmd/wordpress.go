package cmd

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	"lodev/internal/config"
	"lodev/internal/docker"
	"lodev/internal/ui"
)

// wpFlags: no plugin or theme of the dump runs, plugin tables count, and guid stays (feeds use it as an ID).
var wpFlags = []string{"--all-tables-with-prefix", "--skip-columns=guid", "--skip-plugins", "--skip-themes", "--report-changed-only"}

// wordpressPairs lists the search-replace pairs that move the stored URLs olds to https://domain:
// host first, plain and JSON-escaped (page builders store that), then http to https.
func wordpressPairs(domain string, olds ...string) ([][2]string, error) {
	var pairs [][2]string
	var hosts []string
	http := false
	for _, old := range olds {
		u, err := url.Parse(old)
		if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
			return nil, fmt.Errorf("%q is not an http(s) URL", old)
		}
		http = http || u.Scheme == "http"
		if u.Host != domain && !slices.Contains(hosts, u.Host) {
			hosts = append(hosts, u.Host)
			pairs = append(pairs, [2]string{"//" + u.Host, "//" + domain}, [2]string{`\/\/` + u.Host, `\/\/` + domain})
		}
	}
	if http {
		pairs = append(pairs, [2]string{"http://" + domain, "https://" + domain}, [2]string{`http:\/\/` + domain, `https:\/\/` + domain})
	}
	return pairs, nil
}

// wordpressAfterImport runs after db-import into a WordPress project's own database: it moves the
// dump's URLs to the project's domain. The import is done by then, so what keeps wp from running
// only warns.
func wordpressAfterImport(p *config.Project, t dbTarget) error {
	skip := func(reason, advice string) error {
		ui.Warn("WordPress: %s; the dump keeps its own URLs: %s", reason, advice)
		return nil
	}
	const again = "fix it, then import again"
	if web := p.WebContainer(); !containerRunning(web) {
		return skip(web+" is not running", "run lodev start, then import again")
	}
	user, _ := p.ContainerUser()
	conf := map[string]string{}
	for _, k := range []string{"DB_NAME", "DB_HOST", "table_prefix"} {
		v, err := dockerOutput(docker.ExecArgs(p.ComposeProject(), composeFile(p), "web", user, p.WorkDir(), false,
			// lodev's php shows errors on stdout: a notice must not read as the value.
			[]string{"php", "-d", "display_errors=stderr", "/usr/local/bin/wp", "config", "get", k})...)
		if err != nil {
			return skip(fmt.Sprintf("could not read wp-config.php (%v)", err), again)
		}
		conf[k] = v
	}
	// wp writes to the database wp-config.php names, which can be another project's or production.
	host, _, _ := strings.Cut(conf["DB_HOST"], ":")
	if conf["DB_NAME"] != t.db || host != t.service && host != config.ServiceContainer(t.service) {
		return skip(fmt.Sprintf("wp-config.php uses database %s on %s, not %s on %s", conf["DB_NAME"], host, t.db, t.service), again)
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
		return skip("the site is multisite", "run lodev wp search-replace for each site's domain")
	}
	// Not wp option get: a WP_HOME constant would hide the stored value.
	var olds []string
	for _, k := range []string{"home", "siteurl"} {
		v, err := t.query(fmt.Sprintf("SELECT option_value FROM `%s`.`%soptions` WHERE option_name='%s'", t.db, prefix, k))
		if err != nil {
			return skip(fmt.Sprintf("could not read %s from %s.%soptions (%v)", k, t.db, prefix, err), "check $table_prefix in wp-config.php, then import again")
		}
		olds = append(olds, v)
	}
	domain := p.Domains[0]
	pairs, err := wordpressPairs(domain, olds...)
	if err != nil {
		return skip(err.Error(), "run lodev wp search-replace <old url> https://"+domain)
	}
	if len(pairs) == 0 {
		return nil
	}
	s := ui.Stream("WordPress: search-replace")
	for _, pair := range pairs {
		if err = execInWeb(p, append([]string{"wp", "search-replace", pair[0], pair[1]}, wpFlags...), s); err != nil {
			break
		}
	}
	if err == nil {
		// A persistent object cache still holds the old URLs.
		err = execInWeb(p, []string{"wp", "cache", "flush", "--skip-plugins", "--skip-themes"}, s)
	}
	s.End(err)
	if err != nil {
		return fmt.Errorf("WordPress: search-replace: %w", err)
	}
	ui.Info("WordPress: URLs → https://%s", domain)
	return nil
}
