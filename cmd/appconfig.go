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
	laravelDBRe        = regexp.MustCompile(`'database'\s*=>\s*'([^']*)'`)
)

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

// ownAppConfig is the app config data of project from with its copy p's own database, cache keys
// and containers: on the original's, a hook such as setup:upgrade would migrate the original.
func ownAppConfig(p *config.Project, from string, data []byte) []byte {
	data = ownContainers(data, from, p.Name)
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

// copyAppConfig gives p its own version of the app config of project from in the folder src. One
// that p already has is kept; a warning names what it still shares with the original's.
func copyAppConfig(src string, p *config.Project, from string) error {
	rel := appConfigPath(src, p)
	if rel == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(src, rel))
	if err != nil {
		return err
	}
	if have := appConfigPath(p.Root, p); have != "" {
		mine, err := os.ReadFile(filepath.Join(p.Root, have))
		if err != nil {
			return err
		}
		theirs := sharedKeys(p.Type, data)
		if slices.ContainsFunc(sharedKeys(p.Type, mine), func(k string) bool { return slices.Contains(theirs, k) }) {
			ui.Warn("%s was kept, with values of %s: %s", have, from, appConfigAdvice(p))
		}
		return nil
	}
	fi, err := os.Stat(filepath.Join(src, rel))
	if err != nil {
		return err
	}
	to := filepath.Join(p.Root, rel)
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(to, ownAppConfig(p, from, data), fi.Mode().Perm()); err != nil {
		return err
	}
	ui.Info("Created %s from %s's, with this copy's own values", rel, from)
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

// checkOwnDB refuses a copy whose app would use another database than its own: its hooks and
// commands would change the original's data.
func checkOwnDB(p *config.Project) error {
	over, err := config.OverriddenKeys(p.Root)
	if err != nil || over["name"] == "" {
		return err
	}
	env, err := projectEnv(p)
	if err != nil {
		return err
	}
	if db := env["DB_DATABASE"]; db != "" && db != p.DBName() {
		return fmt.Errorf("DB_DATABASE is %s in environment: or a lodev .env file, not this copy's own %s: run lodev dotenv set --db-database=%[2]s", db, p.DBName())
	}
	if p.Type == "laravel" {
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
