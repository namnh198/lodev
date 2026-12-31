package cmd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"lodev/internal/config"
	"lodev/internal/dotenv"
	"lodev/internal/registry"
	"lodev/internal/ui"
)

// copyError is a folder whose project name belongs to another folder: a git worktree, clone or
// cp -R of project name, whose containers and database are the original's.
type copyError struct{ root, name, path string }

func (e copyError) Error() string {
	return fmt.Sprintf("%s is a copy of project %s (%s): run lodev create --from=%s in it to give it its own name", e.root, e.name, e.path, e.name)
}

// loadOwn is config.LoadProject for every command that acts on containers or databases: a folder
// whose name is another project's is a copyError, registered or not (a copy that lost its
// config.local.yaml has the original's name again).
func loadOwn(root string) (*config.Project, error) {
	p, err := config.LoadProject(root)
	if err != nil {
		return p, err
	}
	if err := errIfCopy(p); err != nil {
		return nil, err
	}
	return p, nil
}

// errIfCopy returns a copyError when p's name is registered to another folder that still exists.
func errIfCopy(p *config.Project) error {
	reg, err := registry.Load()
	if err != nil {
		return err
	}
	if path, taken := reg.Owner(p); taken {
		return copyError{p.Root, p.Name, path}
	}
	return nil
}

// createFrom is lodev create --from: it sets root up as a copy of the registered project from, with
// its own name, domains and app config. Each step only adds what root lacks, so it can run again.
func createFrom(root, from, name string, yes bool) error {
	reg, err := registry.Load()
	if err != nil {
		return err
	}
	e, ok := reg[from]
	if !ok {
		return fmt.Errorf("unknown project %q (see: lodev list)", from)
	}
	if registry.SamePath(e.Path, root) {
		return fmt.Errorf("this folder is project %s itself: run lodev create --from=%s in the copy", from, from)
	}
	if err := errIfInside(root, from); err != nil {
		return err
	}
	for own, r := range reg {
		if !registry.SamePath(r.Path, root) {
			continue
		}
		// Registered: only a copy that lost its name, or all of .lodev, has something to repair.
		if p, err := config.LoadProject(root); err == nil && p.Name == own {
			return errors.New("already initialized (.lodev/config.yaml exists)")
		}
		if name != "" && name != own {
			return fmt.Errorf("this folder is registered as %s: run lodev create --from=%s without --name to repair it", own, from)
		}
		name = own
	}
	if name == "" {
		name = config.SanitizeName(filepath.Base(root))
	}
	if err := config.CheckName(name); err != nil {
		return err
	}
	if path, taken := reg.Owner(&config.Project{Name: name, Root: root}); taken {
		return fmt.Errorf("project name %q is already used by %s; pick another with --name", name, path)
	}
	if err := copyMissing(filepath.Join(e.Path, ".lodev"), filepath.Join(root, ".lodev")); err != nil {
		return err
	}
	p, err := config.LoadProject(root)
	if err != nil {
		return err
	}
	if err := writeLodevGitignore(p); err != nil { // before config.local.yaml, which it ignores
		return err
	}
	domains, dropped := copyDomains(p.Domains, name, config.TLD())
	if err := setLocalName(root, name, domains); err != nil {
		return err
	}
	if p, err = config.LoadProject(root); err != nil {
		return err
	}
	for _, d := range dropped {
		ui.Warn("domain %s belongs to %s and was left out; if this copy needs one like it, add it to domains in .lodev/config.local.yaml", d, from)
	}
	env, err := projectEnv(p)
	if err != nil {
		return err
	}
	if db := env["DB_DATABASE"]; db != "" && db != p.DBName() {
		ui.Warn("DB_DATABASE=%s in environment: or .lodev/.env wins over this copy's own database %s: remove it unless they should share one", db, p.DBName())
	}
	if err := copyAppConfig(e.Path, p); err != nil {
		return err
	}
	if err := confirmRepoCommands(p, yes); err != nil {
		return err
	}
	if err := registerProject(p); err != nil {
		return err
	}
	ui.Success("Registered %s (%s, PHP %s, %s), a copy of %s with its own database %s\nRun: lodev start", p.Name, p.Type, p.PHP, p.Webserver, from, p.DBName())
	return nil
}

// errIfInside refuses a subfolder of a project, where the copy's advice is easily followed; a git
// checkout of its own in there (a nested worktree) is fine.
func errIfInside(root, from string) error {
	found, err := config.FindRoot(root)
	if err != nil || registry.SamePath(found, root) || registry.SamePath(filepath.Join(found, ".lodev"), config.Home()) {
		return nil
	}
	if _, err := os.Lstat(filepath.Join(root, ".git")); err == nil {
		return nil
	}
	return fmt.Errorf("this folder is inside %s: run lodev create --from=%s in the copy's own folder", found, from)
}

// copyMissing copies each file of the .lodev folder src that dst lacks, but the generated compose
// files: they name the original's containers.
func copyMissing(src, dst string) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	return walkTree(src, func(path, rel string, d fs.DirEntry) error {
		if rel == "lodev.compose-base.yml" || rel == "lodev.compose-full.yml" {
			return nil
		}
		to := filepath.Join(dst, filepath.FromSlash(rel))
		have, err := os.Lstat(to)
		switch {
		case err == nil && d.IsDir() && !have.IsDir(): // a symlink: never write through it
			return fs.SkipDir
		case err == nil:
			return nil
		case !errors.Is(err, fs.ErrNotExist):
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			t, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(t, to)
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.Mkdir(to, fi.Mode().Perm()|0o700)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(to, b, fi.Mode().Perm())
	})
}

// copyDomains moves a project's domains to a copy named name: the first becomes name.tld, those
// under the first keep their prefix, and the rest stay the original's.
func copyDomains(domains []string, name, tld string) (kept, dropped []string) {
	first, own := domains[0], name+"."+tld
	for _, d := range domains {
		if prefix, ok := strings.CutSuffix(d, "."+first); ok {
			kept = append(kept, prefix+"."+own)
		} else if d == first {
			kept = append(kept, own)
		} else {
			dropped = append(dropped, d)
		}
	}
	return kept, dropped
}

// setLocalName writes the copy's name and domains to its git-ignored config.local.yaml.
func setLocalName(root, name string, domains []string) error {
	d, err := config.OpenDoc(localConfigPath(root))
	if err != nil {
		return err
	}
	d.Set([]string{"name"}, name)
	d.Set([]string{"domains"}, domains)
	data, err := d.Bytes()
	if err != nil {
		return err
	}
	return d.Write(data)
}

// appConfigPath is the app's own config file, relative to the project, that names its database or
// cache; "" for a type without one.
func appConfigPath(p *config.Project) string {
	switch p.Type {
	case "magento":
		return "app/etc/env.php"
	case "wordpress":
		return filepath.Join(p.Docroot, "wp-config.php")
	case "laravel":
		return ".env"
	}
	return ""
}

var (
	magentoDBRe    = regexp.MustCompile(`('dbname'\s*=>\s*)'([^']*)'`)
	magentoCacheRe = regexp.MustCompile(`('id_prefix'\s*=>\s*)'[^']*'`)
	wordpressDBRe  = regexp.MustCompile(`define\(\s*['"]DB_NAME['"]\s*,\s*['"]([^'"]*)['"]\s*\)`)
)

// ownAppConfig is the original's app config data with p's own database and cache keys: on the
// original's, a hook such as setup:upgrade would migrate the original.
func ownAppConfig(p *config.Project, data []byte) []byte {
	switch p.Type {
	case "magento":
		// The first is the default connection's; another one can be a database of its own (an ERP).
		if m := magentoDBRe.FindSubmatch(data); m != nil {
			same := regexp.MustCompile(`('dbname'\s*=>\s*)'` + regexp.QuoteMeta(string(m[2])) + `'`)
			data = same.ReplaceAll(data, []byte("${1}'"+p.DBName()+"'"))
		}
		return magentoCacheRe.ReplaceAll(data, []byte("${1}'"+p.DBName()+"_'"))
	case "wordpress":
		return wordpressDBRe.ReplaceAll(data, []byte("define( 'DB_NAME', '"+p.DBName()+"' )"))
	case "laravel": // the container's DB_DATABASE already wins over .env
		data = dotenv.Set(data, "APP_URL", "https://"+p.Domains[0])
		return dotenv.Set(data, "REDIS_PREFIX", p.Name+"-")
	}
	return data
}

// copyAppConfig gives p its own version of the app config in the project folder src; one that p
// already has is kept.
func copyAppConfig(src string, p *config.Project) error {
	rel := appConfigPath(p)
	if rel == "" {
		return nil
	}
	from, to := filepath.Join(src, rel), filepath.Join(p.Root, rel)
	if _, err := os.Lstat(to); err == nil {
		return nil
	}
	fi, err := os.Stat(from)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(to, ownAppConfig(p, data), fi.Mode().Perm()); err != nil {
		return err
	}
	ui.Info("Created %s from %s's, with this copy's own values", rel, filepath.Base(src))
	return nil
}

// checkOwnDB refuses a copy whose app config still names another database: its hooks and commands
// would change the original's data. A value that is no plain string is not checked.
func checkOwnDB(p *config.Project) error {
	re := map[string]*regexp.Regexp{"magento": magentoDBRe, "wordpress": wordpressDBRe}[p.Type]
	if re == nil {
		return nil
	}
	over, err := config.OverriddenKeys(p.Root)
	if err != nil || over["name"] == "" {
		return err
	}
	rel := appConfigPath(p)
	data, err := os.ReadFile(filepath.Join(p.Root, rel))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	// Only the first: Magento's default connection, WordPress's one DB_NAME.
	if m := re.FindSubmatch(data); m != nil {
		if db := string(m[len(m)-1]); db != p.DBName() {
			return fmt.Errorf("%s uses database %s, not this copy's own %s: set it to %[3]s, or to getenv('DB_DATABASE') if the file is committed", rel, db, p.DBName())
		}
	}
	return nil
}
