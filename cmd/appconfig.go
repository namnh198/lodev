package cmd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"lodev/internal/config"
	"lodev/internal/dotenv"
	"lodev/internal/registry"
	"lodev/internal/ui"
)

var (
	magentoDBRe    = regexp.MustCompile(`('dbname'\s*=>\s*)'([^']*)'`)
	magentoCacheRe = regexp.MustCompile(`('id_prefix'\s*=>\s*)'([^']*)'`)
	// wordpressDBRe matches every DB_NAME define; group 1 is empty for one that is no plain string.
	wordpressDBRe      = regexp.MustCompile(`define\(\s*['"]DB_NAME['"]\s*,\s*(['"]([^'"]*)['"]\s*\))?`)
	wordpressCommentRe = regexp.MustCompile(`(?s:/\*.*?\*/)|(?m:^\s*(?://|#).*$)`)
	// lodevURLRe matches a database URL on lodev's own server: what is before the database, it, the rest.
	lodevURLRe  = regexp.MustCompile(`^((?:mysql|mariadb)2?://(?:[^/@]*@)?(?:lodev-)?(?:mysql|mariadb)(?::\d+)?/)([^?]*)(.*)$`)
	sharedRe    = regexp.MustCompile(`(?i)redis|valkey`)
	laravelDBRe = regexp.MustCompile(`'database'\s*=>\s*'([^']*)'`)
)

// laravelURLs are the variables whose database wins over DB_DATABASE.
var laravelURLs = []string{"DB_URL", "DATABASE_URL"}

// laravelCache is Laravel's cached config, which wins over the environment and .env.
const laravelCache = "bootstrap/cache/config.php"

// appConfigPath is the app's own config file in the project folder root, relative to it, that names
// its database or cache; "" when there is none.
func appConfigPath(root string, p *config.Project) string {
	var paths []string
	switch p.Type {
	case "magento":
		paths = []string{"app/etc/env.php"}
	case "wordpress":
		paths = []string{filepath.Join(p.Docroot, "wp-config.php")}
		if p.Docroot != "" && p.Docroot != "." { // WordPress also looks one level up
			paths = append(paths, filepath.Join(filepath.Dir(p.Docroot), "wp-config.php"))
		}
	case "laravel":
		paths = []string{".env"}
	}
	for _, rel := range paths {
		if _, err := os.Stat(filepath.Join(root, rel)); err == nil {
			return rel
		}
	}
	return ""
}

// ownAppConfig is the original's app config data with its copy p's own database, cache keys, domain
// and containers: on the original's, a hook such as setup:upgrade would migrate the original.
func ownAppConfig(p *config.Project, ed copyEdit, data []byte) []byte {
	data = ed.apply(data)
	switch p.Type {
	case "magento":
		// The first is the default connection's; another one can be a database of its own (an ERP).
		if m := magentoDBRe.FindSubmatch(data); m != nil {
			same := regexp.MustCompile(`('dbname'\s*=>\s*)'` + regexp.QuoteMeta(string(m[2])) + `'`)
			data = same.ReplaceAll(data, []byte("${1}'"+p.DBName()+"'"))
		}
		return magentoCacheRe.ReplaceAll(data, []byte("${1}'"+p.DBName()+"_'"))
	case "wordpress":
		return wordpressDBRe.ReplaceAllFunc(data, func(m []byte) []byte {
			if len(wordpressDBRe.FindSubmatch(m)[1]) == 0 {
				return m
			}
			return []byte("define( 'DB_NAME', '" + p.DBName() + "' )")
		})
	case "laravel": // the container's DB_DATABASE already wins over .env
		entries, _ := dotenv.Parse(data)
		for _, k := range laravelURLs {
			v, _ := dotenv.Get(entries, k)
			if m := lodevURLRe.FindStringSubmatch(v); m != nil {
				data = dotenv.Set(data, k, m[1]+p.DBName()+m[3])
			}
		}
		data = dotenv.Set(data, "APP_URL", "https://"+p.Domains[0])
		return dotenv.Set(data, "REDIS_PREFIX", p.Name+"-")
	}
	return data
}

// appConfigAdvice says what p's app config has to hold.
func appConfigAdvice(p *config.Project) string {
	switch p.Type {
	case "magento":
		return fmt.Sprintf("set dbname to %s and id_prefix to %[1]s_", p.DBName())
	case "laravel":
		return fmt.Sprintf("set APP_URL to https://%s and REDIS_PREFIX to %s-", p.Domains[0], p.Name)
	}
	return fmt.Sprintf("set DB_NAME to %s, or to getenv('DB_DATABASE') if the file is committed", p.DBName())
}

// sharedKeys are the values in app config data that two copies must not share, besides the database
// checkOwnDB looks at; a missing one counts, since the app's default is the same in both.
func sharedKeys(typ string, data []byte) []string {
	switch typ {
	case "magento":
		var keys []string
		for _, m := range magentoCacheRe.FindAllSubmatch(data, -1) {
			keys = append(keys, string(m[2]))
		}
		return keys
	case "laravel":
		entries, _ := dotenv.Parse(data)
		url, _ := dotenv.Get(entries, "APP_URL")
		prefix, _ := dotenv.Get(entries, "REDIS_PREFIX")
		return []string{"url " + url, "prefix " + prefix}
	}
	return nil
}

// warnSharedCache says when Magento's Redis keys have no prefix: it takes one from the folder then,
// which is the same in every web container.
func warnSharedCache(p *config.Project, rel string, data []byte) {
	if p.Type == "magento" && sharedRe.Match(data) && !magentoCacheRe.Match(data) {
		ui.Warn("%s has no cache id_prefix, so both sites would share one cache: after the first start, run lodev magento setup:config:set --cache-id-prefix=%s_ --page-cache-id-prefix=%[2]s_", rel, p.DBName())
	}
}

// copyAppConfig gives p its own version of the app config in the project folder src. One that p
// already has is kept; a warning names what it still shares with the original's.
func copyAppConfig(src string, p *config.Project, ed copyEdit) error {
	rel := appConfigPath(src, p)
	if rel == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(src, rel))
	if err != nil {
		return err
	}
	if have := appConfigPath(p.Root, p); have != "" {
		if fi, err := os.Lstat(filepath.Join(p.Root, have)); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
			ui.Warn("%s is a symlink: give this copy a file of its own, then %s", have, appConfigAdvice(p))
			return nil
		}
		mine, err := os.ReadFile(filepath.Join(p.Root, have))
		if err != nil {
			return err
		}
		warnSharedCache(p, have, mine)
		theirs := sharedKeys(p.Type, data)
		if slices.ContainsFunc(sharedKeys(p.Type, mine), func(k string) bool { return slices.Contains(theirs, k) }) {
			ui.Warn("%s was kept, with values of %s: %s", have, ed.from, appConfigAdvice(p))
		}
		return nil
	}
	fi, err := os.Stat(filepath.Join(src, rel))
	if err != nil {
		return err
	}
	to := filepath.Join(p.Root, rel)
	if _, err := os.Lstat(to); err == nil { // a link to nowhere: writing would create its target
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(to, ownAppConfig(p, ed, data), fi.Mode().Perm()); err != nil {
		return err
	}
	ui.Info("Created %s from %s's, with this copy's own values", rel, ed.from)
	warnSharedCache(p, rel, data)
	return nil
}

// otherDB is the database app config data names when it is not p's own. A file that also reads the
// name from elsewhere (getenv), or names p's own in one branch, is taken to be right.
func otherDB(p *config.Project, data []byte) string {
	switch p.Type {
	case "magento": // the first is the default connection
		if m := magentoDBRe.FindSubmatch(data); m != nil && string(m[2]) != p.DBName() {
			return string(m[2])
		}
	case "wordpress":
		db := ""
		for _, m := range wordpressDBRe.FindAllSubmatch(wordpressCommentRe.ReplaceAll(data, nil), -1) {
			if db = string(m[2]); len(m[1]) == 0 || db == p.DBName() {
				return ""
			}
		}
		return db
	}
	return ""
}

// envDB is the database of lodev's shared server that DB_DATABASE in env names; "" for another
// server or engine, or an SQLite file.
func envDB(env map[string]string) string {
	db, host := env["DB_DATABASE"], env["DB_HOST"]
	if !dbNameRe.MatchString(db) || !slices.Contains([]string{"", "mysql", "mariadb"}, env["DB_CONNECTION"]) ||
		!slices.Contains([]string{"", "mysql", "mariadb", "lodev-mysql", "lodev-mariadb"}, host) {
		return ""
	}
	return db
}

// checkOwnDB refuses a copy whose app would use another database than its own: its hooks and
// commands would change the original's data.
func checkOwnDB(p *config.Project) error {
	over, err := config.OverriddenKeys(p.Root)
	if err != nil || over["name"] == "" || p.DB() == "" {
		return err
	}
	env, err := projectEnv(p)
	if err != nil {
		return err
	}
	if db := envDB(env); db != "" && db != p.DBName() {
		return fmt.Errorf("DB_DATABASE is %s in environment: or a lodev .env file, not this copy's own %s: run lodev dotenv set --db-database=%[2]s", db, p.DBName())
	}
	if p.Type == "laravel" {
		if err := checkLaravelURL(p, env); err != nil {
			return err
		}
		return checkLaravelCache(p)
	}
	rel := appConfigPath(p.Root, p)
	if rel == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(p.Root, rel))
	if err != nil {
		return err
	}
	if db := otherDB(p, data); db != "" {
		return fmt.Errorf("%s uses database %s, not this copy's own %s: %s", rel, db, p.DBName(), appConfigAdvice(p))
	}
	return nil
}

// checkLaravelURL looks at the variables that win over DB_DATABASE: the container's, then .env's.
func checkLaravelURL(p *config.Project, env map[string]string) error {
	data, err := os.ReadFile(filepath.Join(p.Root, ".env"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	entries, _ := dotenv.Parse(data) // Laravel reads more syntax than lodev: an unreadable .env has no answer
	for _, k := range laravelURLs {
		where, v := "environment: or a lodev .env file", env[k]
		if v == "" {
			where = ".env"
			v, _ = dotenv.Get(entries, k)
		}
		if m := lodevURLRe.FindStringSubmatch(v); m != nil && m[2] != p.DBName() {
			return fmt.Errorf("%s: %s uses database %s, not this copy's own %s: set it to %[4]s there", where, k, m[2], p.DBName())
		}
	}
	return nil
}

// checkLaravelCache refuses a config cached (artisan optimize) with another project's database, as
// cp -R brings along.
func checkLaravelCache(p *config.Project) error {
	data, err := os.ReadFile(filepath.Join(p.Root, laravelCache))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	reg, err := registry.Load()
	if err != nil {
		return err
	}
	other := ""
	for _, m := range laravelDBRe.FindAllSubmatch(data, -1) {
		db := string(m[1])
		if db == p.DBName() {
			return nil
		}
		for name := range reg {
			if (&config.Project{Name: name}).DBName() == db {
				other = db
			}
		}
	}
	if other != "" {
		return fmt.Errorf("%s was cached with database %s, not this copy's own %s: delete it", laravelCache, other, p.DBName())
	}
	return nil
}
