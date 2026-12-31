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
	magentoDBRe = regexp.MustCompile(`('dbname'\s*=>\s*)'([^']*)'`)
	// magentoMainRe is the database of the connection named default, before any array in it.
	magentoMainRe  = regexp.MustCompile(`'default'\s*=>\s*(?:\[|array\s*\()[^\[\]()]*?'dbname'\s*=>\s*'([^']*)'`)
	magentoCacheRe = regexp.MustCompile(`('id_prefix'\s*=>\s*)'([^']*)'`)
	// wordpressDBRe matches every DB_NAME define; group 1 is empty for one that is no plain string.
	wordpressDBRe      = regexp.MustCompile(`define\(\s*['"]DB_NAME['"]\s*,\s*(['"]([^'"]*)['"]\s*\))?`)
	wordpressCommentRe = regexp.MustCompile(`(?s:/\*.*?\*/)|(?m:^\s*(?://|#).*$)`)
	// lodevURLRe matches a database URL on lodev's own server: what is before the database, it, the rest.
	lodevURLRe  = regexp.MustCompile(`^((?:mysql|mariadb)2?://(?:[^/@]*@)?(?:lodev-)?(?:mysql|mariadb)(?::\d+)?/)([^?]*)(.*)$`)
	sharedRe    = regexp.MustCompile(`(?i)redis|valkey`)
	laravelDBRe = regexp.MustCompile(`'database'\s*=>\s*'([^']*)'`)
)

// dbURLs are the variables whose database wins over DB_DATABASE: Laravel's, Symfony's and Prisma's.
var dbURLs = []string{"DB_URL", "DATABASE_URL"}

// envValue is key's last value in a .env file. Line by line, unlike dotenv.Parse: apps read more
// syntax than lodev does (values over several lines), which must not hide the rest.
func envValue(data []byte, key string) string {
	re := regexp.MustCompile(`(?m)^[ \t]*(?:export[ \t]+)?` + key + `[ \t]*=[ \t]*(?:"([^"\n]*)"|'([^'\n]*)'|([^\s#]*))`)
	all := re.FindAllSubmatch(data, -1)
	if len(all) == 0 {
		return ""
	}
	m := all[len(all)-1]
	return string(m[1]) + string(m[2]) + string(m[3])
}

// magentoMainDB is the database of env.php's default connection, or the first it names.
func magentoMainDB(data []byte) string {
	if m := magentoMainRe.FindSubmatch(data); m != nil {
		return string(m[1])
	}
	if m := magentoDBRe.FindSubmatch(data); m != nil {
		return string(m[2])
	}
	return ""
}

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
		main, original := magentoMainDB(data), (&config.Project{Name: ed.from}).DBName()
		data = magentoDBRe.ReplaceAllFunc(data, func(m []byte) []byte {
			g := magentoDBRe.FindSubmatch(m)
			if db := string(g[2]); db != main && db != original { // a database of its own, such as an ERP's
				return m
			}
			return []byte(string(g[1]) + "'" + p.DBName() + "'")
		})
		return magentoCacheRe.ReplaceAll(data, []byte("${1}'"+p.DBName()+"_'"))
	case "wordpress":
		return wordpressDBRe.ReplaceAllFunc(data, func(m []byte) []byte {
			if len(wordpressDBRe.FindSubmatch(m)[1]) == 0 {
				return m
			}
			return []byte("define( 'DB_NAME', '" + p.DBName() + "' )")
		})
	case "laravel": // the container's DB_DATABASE already wins over .env
		for _, k := range dbURLs {
			if m := lodevURLRe.FindStringSubmatch(envValue(data, k)); m != nil {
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
		return []string{"url " + envValue(data, "APP_URL"), "prefix " + envValue(data, "REDIS_PREFIX")}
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

// projectDB reports whether db is the database of a registered project other than p.
func projectDB(p *config.Project, db string) (bool, error) {
	reg, err := registry.Load()
	if err != nil {
		return false, err
	}
	return db != p.DBName() && slices.ContainsFunc(reg.Names(), func(n string) bool { return (&config.Project{Name: n}).DBName() == db }), nil
}

// otherDB is the database env.php or wp-config.php names when it is not p's own. A wp-config.php
// that also reads the name from elsewhere (getenv), or names p's own in one branch, is taken to be right.
func otherDB(p *config.Project, data []byte) (string, error) {
	switch p.Type {
	case "magento":
		if db := magentoMainDB(data); db != "" && db != p.DBName() {
			return db, nil
		}
		for _, m := range magentoDBRe.FindAllSubmatch(data, -1) {
			if other, err := projectDB(p, string(m[2])); err != nil || other {
				return string(m[2]), err
			}
		}
	case "wordpress":
		db := ""
		for _, m := range dbNameDefines(data) {
			if db = string(m[2]); len(m[1]) == 0 || db == p.DBName() {
				return "", nil
			}
		}
		return db, nil
	}
	return "", nil
}

// dbNameDefines are the DB_NAME defines of a wp-config.php, comments left out.
func dbNameDefines(data []byte) [][][]byte {
	return wordpressDBRe.FindAllSubmatch(wordpressCommentRe.ReplaceAll(data, nil), -1)
}

// warnNoDBName says when lodev cannot see which database a WordPress copy uses: wp-config.php
// leaves that to another file, and it is not Bedrock's .env.
func warnNoDBName(p *config.Project, from string) error {
	rel := appConfigPath(p.Root, p)
	if p.Type != "wordpress" || rel == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(p.Root, rel))
	if err != nil {
		return err
	}
	env, _ := os.ReadFile(filepath.Join(p.Root, ".env"))
	if len(dbNameDefines(data)) == 0 && envValue(env, "DB_NAME") == "" {
		ui.Warn("%s does not set DB_NAME itself: make sure the file that does names %s, not %s's database", rel, p.DBName(), from)
	}
	return nil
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
	switch p.Type {
	case "laravel":
		if err := checkDBURL(p, env, ".env"); err != nil {
			return err
		}
		return checkLaravelCache(p)
	case "php", "nextjs": // Symfony, Prisma and others; .env.local wins over .env
		return checkDBURL(p, env, ".env.local", ".env")
	}
	rel := appConfigPath(p.Root, p)
	if rel == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(p.Root, rel))
	if err != nil {
		return err
	}
	db, err := otherDB(p, data)
	if err != nil {
		return err
	}
	if p.Type == "wordpress" && len(dbNameDefines(data)) == 0 && env["DB_NAME"] == "" { // Bedrock
		dotenvData, err := os.ReadFile(filepath.Join(p.Root, ".env"))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if rel, db = ".env", envValue(dotenvData, "DB_NAME"); db == p.DBName() {
			return nil
		}
	}
	if db != "" {
		return fmt.Errorf("%s uses database %s, not this copy's own %s: %s", rel, db, p.DBName(), appConfigAdvice(p))
	}
	return nil
}

// checkDBURL looks at the first database URL the app reads: the container's, then those of files.
func checkDBURL(p *config.Project, env map[string]string, files ...string) error {
	for _, k := range dbURLs {
		where, v := "environment: or a lodev .env file", env[k]
		for _, f := range files {
			if v != "" {
				break
			}
			data, err := os.ReadFile(filepath.Join(p.Root, f))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			where, v = f, envValue(data, k)
		}
		if m := lodevURLRe.FindStringSubmatch(v); m != nil && m[2] != p.DBName() {
			return fmt.Errorf("%s: %s uses database %s, not this copy's own %s: set it to %[4]s there, or in .lodev/.env if the file is committed", where, k, m[2], p.DBName())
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
	other := ""
	for _, m := range laravelDBRe.FindAllSubmatch(data, -1) {
		db := string(m[1])
		if db == p.DBName() {
			return nil
		}
		isProject, err := projectDB(p, db)
		if err != nil {
			return err
		}
		if isProject {
			other = db
		}
	}
	if other != "" {
		return fmt.Errorf("%s was cached with database %s, not this copy's own %s: delete it", laravelCache, other, p.DBName())
	}
	return nil
}
