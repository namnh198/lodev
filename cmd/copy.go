package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"lodev/internal/config"
	"lodev/internal/registry"
	"lodev/internal/ui"
)

// copyError is a folder whose project name belongs to another folder: a git worktree, clone or
// cp -R of project name, whose containers and database are the original's.
type copyError struct{ root, name, path string }

func (e copyError) Error() string {
	original := e.name
	if e.path != "" {
		original += " (" + e.path + ")"
	}
	return fmt.Sprintf("%s is a copy of project %s: run lodev create --from=%s in it to give it its own name", e.root, original, e.name)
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

// errIfCopy returns a copyError when p's name is another folder's that still exists, or when p is
// registered as a copy and lost the name it had.
func errIfCopy(p *config.Project) error {
	reg, err := registry.Load()
	if err != nil {
		return err
	}
	if own, e, _ := reg.At(p.Root); e.CopyOf != "" && p.Name != own {
		over, err := config.OverriddenKeys(p.Root)
		if err != nil {
			return err
		}
		if over["name"] == "" { // set there, it is a new name its user gave it
			return copyError{p.Root, e.CopyOf, reg[e.CopyOf].Path}
		}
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
	e, live := reg[from]
	own, was, known := reg.At(root)
	if !live && was.CopyOf != from { // a copy outlives its original, and can still be repaired
		return fmt.Errorf("unknown project %q (see: lodev list)", from)
	}
	if live && registry.SamePath(e.Path, root) {
		return fmt.Errorf("this folder is project %s itself: run lodev create --from=%s in the copy", from, from)
	}
	if err := errIfInside(root, from); err != nil {
		return err
	}
	// Through a link, the copy's name would be written into the original.
	if fi, err := os.Lstat(filepath.Join(root, ".lodev")); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf(".lodev is a symlink, and a copy needs a folder of its own: delete the link, then run lodev create --from=%s again", from)
	}
	if known { // only a copy that lost its name, or all of .lodev, has something to repair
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
	ed := copyEdit{from: from, name: name, own: host, others: append(reg.Names(), name)}
	if live {
		src, err := config.LoadProject(e.Path)
		if err != nil {
			return err
		}
		ed.domain = src.Domains[0]
		if err := copyMissing(e.Path, root, ed); err != nil {
			return err
		}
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
	if live {
		if err := copyAppConfig(e.Path, p, ed); err != nil {
			return err
		}
	}
	if err := warnContainers(p, ed); err != nil {
		return err
	}
	if live {
		if err := warnServiceNames(p, from, e.Path); err != nil {
			return err
		}
	}
	if err := warnNoDBName(p, from); err != nil {
		return err
	}
	if err := checkOwnDB(p); err != nil { // start refuses it; the fix can wait until then
		ui.Warn("%v", err)
	}
	if err := confirmRepoCommands(p, yes); err != nil {
		return err
	}
	if err := registerProject(p, from); err != nil {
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

// copyMissing copies each file of the project folder src's .lodev that root lacks, pointed at the
// copy by ed. What git tracks there is copied as it is, since a commit of it reaches the original,
// and only to a branch without its own .lodev/: one that has it deleted what it lacks.
func copyMissing(src, root string, ed copyEdit) error {
	from, to := filepath.Join(src, ".lodev"), filepath.Join(root, ".lodev")
	tracked := gitTracked(src)
	_, err := os.Stat(config.ProjectPath(root))
	branchHas := err == nil
	if err := os.MkdirAll(to, 0o755); err != nil {
		return err
	}
	write := func(rel string) error {
		path := filepath.Join(from, filepath.FromSlash(rel))
		fi, err := os.Stat(path)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !slices.Contains(tracked, ".lodev/"+rel) {
			b = ed.apply(b)
		}
		return os.WriteFile(filepath.Join(to, filepath.FromSlash(rel)), b, fi.Mode().Perm())
	}
	err = walkTree(from, func(path, rel string, d fs.DirEntry) error {
		if slices.Contains(generatedCompose, rel) || branchHas && slices.Contains(tracked, ".lodev/"+rel) || !branchHas && rel == "config.yaml" {
			return nil
		}
		dst := filepath.Join(to, filepath.FromSlash(rel))
		have, err := os.Lstat(dst)
		switch {
		case err == nil && d.IsDir() && !have.IsDir(): // a symlink: never write through it
			return fs.SkipDir
		case err == nil:
			return nil
		case !errors.Is(err, fs.ErrNotExist):
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 && rel != ".env" { // lodev dotenv set would write through that one
			if ok, _ := filepath.Match("config.*.yaml", rel); ok { // lodev does not read a linked override
				return nil
			}
			t, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(t, dst)
		}
		if d.IsDir() {
			fi, err := d.Info()
			if err != nil {
				return err
			}
			return os.Mkdir(dst, fi.Mode().Perm()|0o700)
		}
		return write(rel)
	})
	if err != nil || branchHas {
		return err
	}
	return write("config.yaml") // last: it marks a complete .lodev/ for a run after a failed one
}

// gitTracked lists the .lodev files git tracks in root, as .lodev/<path>; none without git.
func gitTracked(root string) []string {
	out, err := exec.Command("git", "-C", root, "-c", "core.fsmonitor=false", "ls-files", "-z", "--", ".lodev").Output()
	if err != nil {
		return nil
	}
	return strings.Split(string(out), "\x00")
}

// copyEdit points a file of project from at its copy name: its containers (lodev-<from>-web, those
// of its extra services) and its first domain, subdomains included.
type copyEdit struct {
	from, name  string
	domain, own string   // the first domain of from ("" when from is gone) and of the copy
	others      []string // projects whose containers can start the same: lodev-shop-admin-web is not shop's
}

func (ed copyEdit) apply(data []byte) []byte {
	prefix := "lodev-" + ed.from
	data = ed.containers().ReplaceAllFunc(data, func(m []byte) []byte {
		if ed.foreign(string(m)) {
			return m
		}
		return []byte("lodev-" + ed.name + strings.TrimPrefix(string(m), prefix))
	})
	return replaceHost(data, ed.domain, ed.own)
}

func (ed copyEdit) containers() *regexp.Regexp {
	return regexp.MustCompile(`lodev-` + regexp.QuoteMeta(ed.from) + `-[a-z0-9_-]+`)
}

// foreign reports whether container is that of another project whose name starts with from's.
func (ed copyEdit) foreign(container string) bool {
	return slices.ContainsFunc(ed.others, func(n string) bool {
		return strings.HasPrefix(n, ed.from+"-") && strings.HasPrefix(container, "lodev-"+n+"-")
	})
}

// replaceHost replaces the host old, also as the end of a subdomain, but not inside a longer name
// (myshop.test, shop.test.au).
func replaceHost(data []byte, old, new string) []byte {
	if old == "" {
		return data
	}
	label := func(c byte) bool {
		return c == '-' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
	}
	var out []byte
	for {
		i := bytes.Index(data, []byte(old))
		if i < 0 {
			return append(out, data...)
		}
		rest := data[i+len(old):]
		longer := i > 0 && label(data[i-1]) || len(rest) > 0 && label(rest[0]) || len(rest) > 1 && rest[0] == '.' && label(rest[1])
		out = append(out, data[:i]...)
		if longer {
			out = append(out, old...)
		} else {
			out = append(out, new...)
		}
		data = rest
	}
}

var containerNameRe = regexp.MustCompile(`container_name:\s*["']?([A-Za-z0-9_.-]+)`)

// warnContainers names what still points at the original's containers in the files the copy had,
// or that git tracks, and a fixed container_name, which only one of the two can use.
func warnContainers(p *config.Project, ed copyEdit) error {
	check := func(rel string) error {
		data, err := os.ReadFile(filepath.Join(p.Root, rel))
		if err != nil {
			return err
		}
		for _, m := range ed.containers().FindAll(data, -1) {
			if !ed.foreign(string(m)) {
				ui.Warn("%s names a container of %s: change %s to lodev-%s%s", rel, ed.from, m, p.Name, strings.TrimPrefix(string(m), "lodev-"+ed.from))
				break
			}
		}
		if ok, _ := regexp.MatchString(`\.compose\.ya?ml$`, rel); !ok {
			return nil
		}
		for _, m := range containerNameRe.FindAllSubmatch(data, -1) {
			if !strings.Contains(string(m[1]), p.Name) {
				ui.Warn("%s: container_name %s can exist only once: give this copy another", rel, m[1])
			}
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

// warnServiceNames names the extra services on the shared lodev network while from, at src, runs as an
// older lodev started it: without linkServices, its app can write to the copy's service.
func warnServiceNames(p *config.Project, from, src string) error {
	web := config.WebContainer(from)
	full, err := os.ReadFile(composeFull(&config.Project{Root: src}))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if !containerRunning(web) || strings.Contains(string(full), web+":web") {
		return nil
	}
	files, err := extraComposeFiles(filepath.Join(p.Root, ".lodev"))
	if err != nil {
		return err
	}
	for _, f := range files {
		var c struct {
			Services map[string]struct {
				Networks yaml.Node `yaml:"networks"`
			} `yaml:"services"`
		}
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		if yaml.Unmarshal(data, &c) != nil {
			continue // start reports it
		}
		for _, svc := range slices.Sorted(maps.Keys(c.Services)) {
			shared := slices.ContainsFunc(c.Services[svc].Networks.Content, func(n *yaml.Node) bool { return n.Value == "lodev" })
			if shared && svc != "web" && svc != "varnish" {
				ui.Warn("service %s is on the lodev network in both projects, and %[2]s was started by an older lodev, so %[1]s in %[2]s reaches either one: run lodev restart %[2]s", svc, from)
			}
		}
	}
	return nil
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
	if fi, err := os.Lstat(localConfigPath(root)); err == nil && !fi.Mode().IsRegular() {
		return errors.New(".lodev/config.local.yaml is not a file of its own: replace the link with one, then run lodev create --from again")
	}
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
