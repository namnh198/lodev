package cmd

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"lodev/internal/config"
	"lodev/internal/ui"
)

func TestMagentoSQL(t *testing.T) {
	want := []string{
		"UPDATE `shop`.`core_config_data` SET value='https://shop.test/' WHERE path IN ('web/unsecure/base_url','web/secure/base_url','web/unsecure/base_link_url','web/secure/base_link_url')",
		"UPDATE `shop`.`core_config_data` SET value=NULL WHERE path IN ('web/unsecure/base_static_url','web/secure/base_static_url','web/unsecure/base_media_url','web/secure/base_media_url')",
		"DELETE FROM `shop`.`core_config_data` WHERE path='web/cookie/cookie_domain'",
		"DELETE FROM `shop`.`core_config_data` WHERE path LIKE 'system/smtp/%'",
		"INSERT INTO `shop`.`core_config_data` (scope,scope_id,path,value) VALUES ('default',0,'system/smtp/disable','0'),('default',0,'system/smtp/transport','smtp'),('default',0,'system/smtp/host','mailpit'),('default',0,'system/smtp/port','1025'),('default',0,'system/smtp/auth','none')",
		"DELETE FROM `shop`.`core_config_data` WHERE path IN ('catalog/search/opensearch_server_hostname','catalog/search/opensearch_server_port','catalog/search/opensearch_enable_auth','catalog/search/opensearch_index_prefix')",
		"INSERT INTO `shop`.`core_config_data` (scope,scope_id,path,value) VALUES ('default',0,'catalog/search/opensearch_server_hostname','opensearch'),('default',0,'catalog/search/opensearch_server_port','9200'),('default',0,'catalog/search/opensearch_enable_auth','0'),('default',0,'catalog/search/opensearch_index_prefix','shop')",
	}
	if got := magentoSQL("shop", "", "https://shop.test/", "opensearch", "opensearch", "shop", nil); !slices.Equal(got, want) {
		t.Errorf("got\n%s", strings.Join(got, "\n"))
	}
	if got := magentoSQL("shop", "m2_", "https://shop.test/", "opensearch", "opensearch", "shop", nil); !strings.Contains(got[0], "`shop`.`m2_core_config_data`") {
		t.Errorf("prefix: %s", got[0])
	}
	if got := magentoSQL("shop", "", "https://shop.test/", "elasticsearch8", "opensearch", "shop", nil); !strings.Contains(got[len(got)-1], "'catalog/search/elasticsearch8_server_hostname','opensearch'") {
		t.Errorf("elasticsearch8: %s", got[len(got)-1])
	}
	// A project on the elasticsearch service points the engine there.
	if got := magentoSQL("shop", "", "https://shop.test/", "elasticsearch7", "elasticsearch", "shop", nil); !strings.Contains(got[len(got)-1], "'catalog/search/elasticsearch7_server_hostname','elasticsearch'") {
		t.Errorf("elasticsearch host: %q", got[len(got)-1])
	}
	if got := magentoSQL("shop", "", "https://shop.test/", "", "opensearch", "shop", nil); len(got) != 5 {
		t.Errorf("no engine must leave search alone: %q", got)
	}
}

// stubMagento answers the prefix read with prefix, the search engine read with engine, and records SQL and web-container commands.
func stubMagento(t *testing.T, webUp bool, prefix, engine string) (sql, web *[]string) {
	t.Helper()
	oldOut, oldRun, oldTo, oldUp, oldReady, oldExec := dockerOutput, dockerRun, dockerRunTo, containerRunning, userReady, dbExec
	t.Cleanup(func() {
		dockerOutput, dockerRun, dockerRunTo, containerRunning, userReady, dbExec = oldOut, oldRun, oldTo, oldUp, oldReady, oldExec
	})
	userReady = func(*config.Project, string) bool { return true }
	containerRunning = func(c string) bool { return webUp || !strings.HasSuffix(c, "-web") }
	var s, w []string
	dbExec = func(_ dbTarget, sql string) error {
		if strings.HasPrefix(sql, "UPDATE") || strings.HasPrefix(sql, "DELETE") || strings.HasPrefix(sql, "INSERT") {
			s = append(s, sql)
		}
		return nil
	}
	dockerOutput = func(a ...string) (string, error) {
		if slices.Contains(a, "-r") {
			w = append(w, a[len(a)-1])
			return prefix, nil
		}
		if strings.HasPrefix(a[len(a)-1], "SELECT") {
			return engine, nil
		}
		return "", nil
	}
	dockerRun = func(a ...string) error { w = append(w, strings.Join(a[len(a)-3:], " ")); return nil }
	dockerRunTo = func(out io.Writer, a ...string) error {
		w = append(w, strings.Join(a[len(a)-3:], " "))
		io.WriteString(out, "Flushed cache types\n")
		return nil
	}
	return &s, &w
}

func magentoProject() *config.Project {
	return &config.Project{Name: "shop", Type: "magento", Webserver: "nginx", Services: []string{"mysql"}, Domains: []string{"shop.test"}}
}

func TestMagentoAfterImport(t *testing.T) {
	sql, web := stubMagento(t, true, "m2_", "")
	_, e, restore := ui.Capture(false)
	err := magentoAfterImport(magentoProject(), dbTarget{"mysql", "shop"}, false)
	restore()
	if err != nil {
		t.Fatal(err)
	}
	if want := "Magento: cache:flush\nFlushed cache types\n◇ Magento: cache:flush [0s]\n"; e.String() != want {
		t.Errorf("stderr %q, want %q", e.String(), want)
	}
	if len(*sql) != 7 || !strings.Contains((*sql)[0], "`m2_core_config_data`") {
		t.Errorf("sql %q", *sql)
	}
	wantPHP := `$e = include "app/etc/env.php"; echo $e["db"]["table_prefix"] ?? "";`
	if len(*web) != 2 || (*web)[0] != wantPHP || (*web)[1] != "php bin/magento cache:flush" {
		t.Errorf("web %q", *web)
	}
	sql, web = stubMagento(t, false, "ignored", "")
	if err := magentoAfterImport(magentoProject(), dbTarget{"mysql", "shop"}, false); err != nil || len(*sql) != 7 || len(*web) != 0 {
		t.Errorf("web down: sql %q web %q %v", *sql, *web, err)
	}
	if !strings.Contains((*sql)[0], "`shop`.`core_config_data`") {
		t.Errorf("web down must use no prefix: %s", (*sql)[0])
	}
}

func TestMagentoSearchEngine(t *testing.T) {
	for engine, want := range map[string]string{"elasticsearch7": "elasticsearch7_server_hostname", "NULL": "opensearch_server_hostname"} {
		sql, _ := stubMagento(t, true, "", engine)
		if err := magentoAfterImport(magentoProject(), dbTarget{"mysql", "shop"}, false); err != nil || len(*sql) != 7 || !strings.Contains((*sql)[6], want) {
			t.Errorf("%s: %v, sql %q", engine, err, *sql)
		}
	}
	sql, _ := stubMagento(t, true, "", "elasticsuite")
	o, _, restore := ui.Capture(false)
	defer restore()
	if err := magentoAfterImport(magentoProject(), dbTarget{"mysql", "shop"}, false); err != nil || len(*sql) != 5 {
		t.Errorf("elasticsuite: %v, sql %q", err, *sql)
	}
	mustContain(t, o.String(), `Magento: search engine "elasticsuite": set its host yourself`)
}

func TestMagentoPrefixRejected(t *testing.T) {
	sql, _ := stubMagento(t, true, "a;DROP", "")
	err := magentoAfterImport(magentoProject(), dbTarget{"mysql", "shop"}, false)
	if err == nil || err.Error() != `Magento: table prefix "a;DROP" is not valid` || len(*sql) != 0 {
		t.Errorf("%v, sql %q", err, *sql)
	}
}

func TestDBImportMagento(t *testing.T) {
	root := newShop(t)
	f := filepath.Join(t.TempDir(), "d.sql")
	os.WriteFile(f, []byte("SELECT 1;\n"), 0o644)
	run := func(conf string, args ...string) []string {
		writeShop(t, root, conf)
		stubDBStream(t, "")
		sql, web := stubMagento(t, true, "", "")
		if _, _, err := runConfig(t, newDBImportCmd, append([]string{"-f", f}, args...)...); err != nil {
			t.Fatal(err)
		}
		return append(*sql, *web...)
	}
	magento := strings.Replace(shopConf, "type: php", "type: magento", 1) + "domains: [shop.test]\nhooks:\n  post-db-import: [\"echo hook\"]\n"
	got := run(magento)
	if len(got) < 4 || !strings.HasPrefix(got[0], "UPDATE") || !strings.Contains(strings.Join(got, "|"), "cache:flush") ||
		!strings.HasSuffix(strings.Join(got, "|"), "echo hook") {
		t.Errorf("magento, then hook: %q", got)
	}
	for _, c := range []struct {
		conf string
		args []string
	}{{shopConf, nil}, {magento, []string{"other"}}, {magento, []string{"--no-magento"}}} {
		if got := run(c.conf, c.args...); slices.ContainsFunc(got, func(s string) bool { return strings.HasPrefix(s, "UPDATE") }) {
			t.Errorf("%v: Magento step ran: %q", c.args, got)
		}
	}
}

// lodev's PHP shows errors on stdout; a missing env.php must not end up as the "prefix".
func TestMagentoPrefixReadSendsErrorsToStderr(t *testing.T) {
	oldOut, oldUp, oldRun, oldReady, oldExec := dockerOutput, containerRunning, dockerRun, userReady, dbExec
	t.Cleanup(func() {
		dockerOutput, containerRunning, dockerRun, userReady, dbExec = oldOut, oldUp, oldRun, oldReady, oldExec
	})
	userReady = func(*config.Project, string) bool { return true }
	containerRunning = func(string) bool { return true }
	dockerRun = func(...string) error { return nil }
	dbExec = func(dbTarget, string) error { return nil }
	var phpArgs []string
	dockerOutput = func(a ...string) (string, error) {
		if slices.Contains(a, "-r") {
			phpArgs = a
		}
		return "", nil
	}
	if err := magentoAfterImport(magentoProject(), dbTarget{"mysql", "shop"}, false); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(phpArgs, "display_errors=stderr") {
		t.Errorf("php args %q", phpArgs)
	}
}

// A copy knows its domains: a store view on a subdomain keeps it.
func TestMagentoSQLSubdomains(t *testing.T) {
	got := magentoSQL("shop", "", "https://wt.test/", "", "opensearch", "shop", []string{"en.wt.test", "de.wt.test"})
	paths := "path IN ('web/unsecure/base_url','web/secure/base_url','web/unsecure/base_link_url','web/secure/base_link_url')"
	want := []string{
		"UPDATE `shop`.`core_config_data` SET value='https://en.wt.test/' WHERE " + paths + " AND value LIKE 'http%://en.%'",
		"UPDATE `shop`.`core_config_data` SET value='https://de.wt.test/' WHERE " + paths + " AND value LIKE 'http%://de.%'",
		"UPDATE `shop`.`core_config_data` SET value='https://wt.test/' WHERE " + paths + " AND value NOT IN ('https://en.wt.test/','https://de.wt.test/')",
	}
	if !slices.Equal(got[:3], want) {
		t.Errorf("got\n%s", strings.Join(got[:3], "\n"))
	}
	p := &config.Project{Domains: []string{"wt.test", "en.wt.test", "b2b.test"}}
	if subs := subdomains(p); !slices.Equal(subs, []string{"en.wt.test"}) {
		t.Errorf("%q", subs)
	}
}
