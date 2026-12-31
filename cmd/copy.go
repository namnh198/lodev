package cmd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"lodev/internal/config"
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
	// Before anything is written: the name also has to make a domain.
	host := name + "." + config.TLD()
	if err := config.CheckHost(host, config.TLD()); err != nil {
		return fmt.Errorf("%w; pick another with --name", err)
	}
	if slices.Contains(config.ReservedDomains(), host) {
		return fmt.Errorf("domain %q is reserved by lodev; pick another with --name", host)
	}
	if path, taken := reg.Owner(&config.Project{Name: name, Root: root}); taken {
		return fmt.Errorf("project name %q is already used by %s; pick another with --name", name, path)
	}
	if err := copyMissing(e.Path, root, from, name); err != nil {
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
	if !slices.Equal(p.Domains, domains) {
		over, err := config.OverriddenKeys(root)
		if err != nil {
			return err
		}
		return fmt.Errorf("domains in .lodev/%s win over this copy's own: remove them there, then run lodev create --from=%s again", over["domains"], from)
	}
	for _, d := range dropped {
		ui.Warn("domain %s belongs to %s and was left out; if this copy needs one like it, add it to domains in .lodev/config.local.yaml", d, from)
	}
	if err := copyAppConfig(e.Path, p, from); err != nil {
		return err
	}
	if err := warnContainers(p, from); err != nil {
		return err
	}
	if err := checkOwnDB(p); err != nil { // start refuses it; the fix can wait until then
		ui.Warn("%v", err)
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

// generatedCompose are the compose files start writes: they name the project's containers.
var generatedCompose = []string{"lodev.compose-base.yml", "lodev.compose-full.yml"}

// copyMissing copies each file of project from's .lodev folder that root lacks, with the containers
// it names renamed to the copy's. A branch with its own .lodev/ keeps its deletions: of the source's
// files it only gets those git does not have.
func copyMissing(srcRoot, root, from, name string) error {
	src, dst := filepath.Join(srcRoot, ".lodev"), filepath.Join(root, ".lodev")
	var tracked []string
	if _, err := os.Stat(config.ProjectPath(root)); err == nil {
		tracked = gitTracked(srcRoot)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	return walkTree(src, func(path, rel string, d fs.DirEntry) error {
		if slices.Contains(generatedCompose, rel) || slices.Contains(tracked, ".lodev/"+rel) {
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
		return os.WriteFile(to, ownContainers(b, from, name), fi.Mode().Perm())
	})
}

// gitTracked lists the .lodev files git tracks in root, as .lodev/<path>; none without git.
func gitTracked(root string) []string {
	out, err := exec.Command("git", "-C", root, "-c", "core.fsmonitor=false", "ls-files", "-z", "--", ".lodev").Output()
	if err != nil {
		return nil
	}
	return strings.Split(string(out), "\x00")
}

// containersOf matches the containers of project name; the last group keeps lodev-shop-web-web,
// project shop-web's, from matching shop.
func containersOf(name string) *regexp.Regexp {
	return regexp.MustCompile(`lodev-` + regexp.QuoteMeta(name) + `-(web|varnish)([^a-z0-9-]|$)`)
}

// ownContainers is data with the containers of project from renamed to those of its copy name.
func ownContainers(data []byte, from, name string) []byte {
	return containersOf(from).ReplaceAll(data, []byte("lodev-"+name+"-${1}${2}"))
}

// warnContainers names the files the copy already had that send traffic to the original's containers.
func warnContainers(p *config.Project, from string) error {
	re := containersOf(from)
	check := func(rel string) error {
		data, err := os.ReadFile(filepath.Join(p.Root, rel))
		if err != nil {
			return err
		}
		if m := re.FindSubmatch(data); m != nil {
			ui.Warn("%s names a container of %s: change lodev-%[2]s-%[3]s to lodev-%[4]s-%[3]s", rel, from, m[1], p.Name)
		}
		return nil
	}
	if rel := appConfigPath(p.Root, p); rel != "" {
		if err := check(rel); err != nil {
			return err
		}
	}
	return walkTree(filepath.Join(p.Root, ".lodev"), func(_, rel string, d fs.DirEntry) error {
		if !d.Type().IsRegular() || slices.Contains(generatedCompose, rel) {
			return nil
		}
		return check(".lodev/" + rel)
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
