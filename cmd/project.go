package cmd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"lodev/internal/certs"
	"lodev/internal/commands"
	"lodev/internal/config"
	"lodev/internal/docker"
	"lodev/internal/hosts"
	"lodev/internal/registry"
	"lodev/internal/templates"
	"lodev/internal/ui"
	"lodev/internal/update"
)

var defaultServices = map[string][]string{
	"magento":   {"mysql", "redis", "opensearch"},
	"laravel":   {"mysql", "redis"},
	"wordpress": {"mysql"},
	"php":       {"mysql"},
}

// typeServices is defaultServices[typ] with mysql swapped for mariadb, and opensearch for
// elasticsearch, when the global config has the first off and the second on, so start does not
// turn the first back on. A global config that fails to load keeps the defaults: start reports it.
func typeServices(typ string) []string {
	svcs := slices.Clone(defaultServices[typ])
	g, err := config.LoadGlobal()
	if err != nil {
		return svcs
	}
	for _, pair := range [][2]string{{"mysql", "mariadb"}, {"opensearch", "elasticsearch"}} {
		if i := slices.Index(svcs, pair[0]); i >= 0 && !g.Services[pair[0]] && g.Services[pair[1]] {
			svcs[i] = pair[1]
		}
	}
	return svcs
}

func currentProject() (*config.Project, error) {
	wd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	root, err := config.FindRoot(wd)
	if err != nil {
		return nil, err
	}
	return config.LoadProject(root)
}

// projectArg is the project named in args (looked up in the registry), or the current folder's.
func projectArg(args []string) (*config.Project, error) {
	if len(args) == 0 {
		return currentProject()
	}
	reg, err := registry.Load()
	if err != nil {
		return nil, err
	}
	e, ok := reg[args[0]]
	if !ok {
		return nil, fmt.Errorf("unknown project %q (see: lodev list)", args[0])
	}
	return config.LoadProject(e.Path)
}

// existingProject is projectArg for start and restart: the project must have a .lodev/config.yaml
// and be registered with lodev (lodev create does both). It is looked up by folder, so a project
// renamed in its config.yaml still starts (and retires its old name).
func existingProject(args []string) (*config.Project, error) {
	if len(args) > 0 {
		return projectArg(args)
	}
	wd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	root, err := config.FindRoot(wd)
	if err != nil {
		return nil, errors.New("project does not exist: no .lodev/config.yaml in this folder or above (run lodev create)")
	}
	reg, err := registry.Load()
	if err != nil {
		return nil, err
	}
	if !registered(reg, root) {
		return nil, fmt.Errorf("project does not exist: %s is not registered with lodev (run lodev create)", root)
	}
	return config.LoadProject(root)
}

func registered(reg registry.Registry, root string) bool {
	for _, e := range reg {
		if registry.SamePath(e.Path, root) {
			return true
		}
	}
	return false
}

// registerProject adds p to the registry, refusing a name or domain another project uses.
func registerProject(p *config.Project) error {
	reg, err := registry.Load()
	if err != nil {
		return err
	}
	if err := reg.Conflict(p); err != nil {
		return err
	}
	reg.Put(p)
	return reg.Save()
}

// WebserverConfFile is the generated webserver config, mounted into the container.
func WebserverConfFile(p *config.Project) string {
	return filepath.Join(p.Root, ".lodev", p.Webserver+"-webserver.conf")
}

func composeBase(p *config.Project) string {
	return filepath.Join(p.Root, ".lodev", "lodev.compose-base.yml")
}

func composeFull(p *config.Project) string {
	return filepath.Join(p.Root, ".lodev", "lodev.compose-full.yml")
}

// composeFile is the merged file every compose call uses.
// Projects last started by an older lodev only have the legacy file.
func composeFile(p *config.Project) string {
	full := composeFull(p)
	if _, err := os.Stat(full); err != nil {
		if _, lerr := os.Stat(composeLegacy(p)); lerr == nil {
			return composeLegacy(p)
		}
	}
	return full
}
func composeLegacy(p *config.Project) string { return filepath.Join(p.Root, ".lodev", "compose.yaml") }

var composeConfig = func(args ...string) (string, error) { return docker.Output(args...) }

// extraComposeFiles lists the user's dir/*.compose.{yml,yaml}, sorted.
func extraComposeFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var files []string
	for _, e := range entries { // ReadDir is sorted by name
		n := e.Name()
		if e.Type().IsRegular() && (strings.HasSuffix(n, ".compose.yml") || strings.HasSuffix(n, ".compose.yaml")) {
			files = append(files, filepath.Join(dir, n))
		}
	}
	return files, nil
}

// mergeComposeFiles writes full only if `docker compose config` over base+extra succeeds.
func mergeComposeFiles(project, base, full string, extra []string) error {
	out, err := composeConfig(docker.ComposeConfigArgs(project, append([]string{base}, extra...))...)
	if err != nil {
		return err
	}
	// compose config drops comments: put the header back.
	header := "# generated by lodev. Do NOT change anything\n# Merged from " + filepath.Base(base) +
		" and the *.compose.yml files here: edit those instead.\n"
	return writePrivate(full, []byte(header+out+"\n"))
}

func mergeCompose(p *config.Project) error {
	extra, err := extraComposeFiles(filepath.Join(p.Root, ".lodev"))
	if err != nil {
		return err
	}
	return mergeComposeFiles(p.ComposeProject(), composeBase(p), composeFull(p), extra)
}

var dockerOutput = docker.Output

// removeProjectImage drops the built web image; a project that never built one has none.
func removeProjectImage(name string) error {
	if _, err := dockerOutput("rmi", config.ProjectImage(name)); err != nil && !strings.Contains(err.Error(), "No such image") {
		return err
	}
	return nil
}

// dropStaleProjectImage removes a no-longer-needed project image once compose
// runs the container on img; it is a no-op while img is still the project image.
func dropStaleProjectImage(p *config.Project, img string) error {
	if img == config.ProjectImage(p.Name) {
		return nil
	}
	return removeProjectImage(p.Name)
}

func userWarning(name, from string) string {
	if from == "" {
		return ""
	}
	return fmt.Sprintf("%q is not a valid container user name; using %q (set user: in .lodev/config.yaml to choose another)", from, name)
}

var userPoll = time.Second

// userReady reports whether the entrypoint has created user in the web container.
var userReady = func(p *config.Project, user string) bool {
	_, err := docker.Output(docker.ExecArgs(p.ComposeProject(), composeFile(p), "web", "", "", false, []string{"id", "-u", user})...)
	return err == nil
}

// waitForUser blocks until the entrypoint has created user, so ssh/exec right after start work.
func waitForUser(p *config.Project, user string, timeout time.Duration) error {
	for deadline := time.Now().Add(timeout); ; time.Sleep(userPoll) {
		if userReady(p, user) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("user %q was not created in the web container; check: docker logs %s", user, p.WebContainer())
		}
	}
}

func projectCompose(p *config.Project, sub ...string) error {
	return dockerRun(docker.ComposeArgs(p.ComposeProject(), composeFile(p), sub...)...)
}

// composeDownByName: without -f, compose reads compose.yaml and .env from the cwd, so it gets an empty dir.
func composeDownByName(project string) error {
	dir, err := os.MkdirTemp("", "lodev-down-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	return dockerRun("compose", "--env-file", os.DevNull, "--project-directory", dir, "-p", project, "down")
}

// dbExec runs sql as root in the shared database db ("mysql" or "mariadb"; MariaDB 11 has no mysql client).
func dbExec(db, sql string) error {
	_, err := dockerOutput("exec", config.ServiceContainer(db), db, "-uroot", "-proot", "-e", sql)
	return err
}

// newProjectConfig fills unset values from what is detected in root.
func newProjectConfig(root, name, typ, php, webserver, docroot string) (*config.Project, error) {
	if name == "" {
		if name = config.SanitizeName(filepath.Base(root)); name == "" {
			return nil, fmt.Errorf("cannot derive a project name from folder %q; use --name", filepath.Base(root))
		}
	}
	if typ == "" {
		typ = config.DetectType(root)
	}
	if php == "" {
		php = "8.4"
	}
	switch docroot {
	case "":
		docroot = config.DefaultDocroot(typ)
	case ".":
		docroot = ""
	}
	p := &config.Project{
		Name: name, Type: typ, PHP: php, Webserver: webserver,
		Docroot: docroot, Services: typeServices(typ), Root: root,
	}
	p.ApplyDefaults()
	return p, p.Validate()
}

// generated reports whether path is missing or still carries the lodev marker as its first line.
func generated(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	first, _, _ := strings.Cut(string(b), "\n")
	return first == templates.GeneratedMarker
}

func writeWebserverConf(p *config.Project) error {
	if p.Webserver == "none" {
		return nil
	}
	path := WebserverConfFile(p)
	if !generated(path) {
		ui.Info(".lodev/%s-webserver.conf is user-managed; not regenerating", p.Webserver)
		return nil
	}
	conf, err := templates.WebserverConfig(p)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, conf, 0o644)
}

func varnishVCLFile(p *config.Project) string { return filepath.Join(p.Root, ".lodev", "varnish.vcl") }

// writeVarnishVCL writes the default VCL while Varnish is on and lodev still owns the file.
func writeVarnishVCL(p *config.Project) error {
	if !p.Varnish {
		return nil
	}
	path := varnishVCLFile(p)
	if !generated(path) {
		ui.Info(".lodev/varnish.vcl is user-managed; not regenerating")
		return nil
	}
	vcl, err := templates.VarnishVCL(p)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, vcl, 0o644)
}

// writeDaemons rewrites .lodev/daemons/ (a script per daemon, web_extra_daemons and the type's, plus daemons.conf) and removes it when there are none.
// The folder itself is kept: a running container bind-mounts it, and a new inode would leave it looking at a deleted folder.
func writeDaemons(p *config.Project) error {
	dir := filepath.Join(p.Root, ".lodev", "daemons")
	daemons := p.Daemons()
	userScript := userNextjsScript(p) // never rewritten or deleted, whatever the type
	if len(daemons) == 0 && !userScript {
		return os.RemoveAll(dir)
	}
	conf, err := templates.DaemonsConf(p)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	stale, err := filepath.Glob(filepath.Join(dir, "*.sh"))
	if err != nil {
		return err
	}
	for _, f := range append(stale, filepath.Join(dir, "daemons.conf")) {
		if userScript && f == nextjsScriptFile(p) {
			continue
		}
		if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	for _, d := range daemons {
		if userScript && d.Name == config.NextjsDaemon {
			ui.Info(".lodev/daemons/nextjs.sh is user-managed; not regenerating")
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, d.Name+".sh"), templates.DaemonScript(p, d), 0o755); err != nil {
			return err
		}
	}
	if len(daemons) == 0 {
		return nil
	}
	return os.WriteFile(filepath.Join(dir, "daemons.conf"), conf, 0o644)
}

// userNextjsScript reports whether the user took nextjs.sh over by deleting its marker line.
func userNextjsScript(p *config.Project) bool {
	path := nextjsScriptFile(p)
	if generated(path) {
		return false
	}
	b, _ := os.ReadFile(path)
	// An older lodev wrote nextjs.sh without the marker (dev server on 3000 only): that one is still lodev's.
	legacy := config.Daemon{Name: config.NextjsDaemon, Command: fmt.Sprintf("sh -c '%s && PORT=%d exec %s run dev'",
		p.NodeInstallCommand(), config.NextjsPort, p.NodePackageManager())}
	return "\n"+string(b) != strings.TrimPrefix(string(templates.DaemonScript(p, legacy)), templates.GeneratedMarker)
}

// nextjsScriptFile is the nextjs daemon's script; deleting its marker line takes it over.
func nextjsScriptFile(p *config.Project) string {
	return filepath.Join(p.Root, ".lodev", "daemons", config.NextjsDaemon+".sh")
}

// writeLodevGitignore ignores generated files; a webserver conf is listed only while lodev owns it.
func writeLodevGitignore(p *config.Project) error {
	dir := filepath.Join(p.Root, ".lodev")
	s := "# Generated by lodev on every `lodev start`; do not edit.\n/lodev.compose-base.yml\n/lodev.compose-full.yml\n/web-build/\n/crontab\n/daemons/*\n/.env\n/config.*.yaml\n" +
		"# each <ws>-webserver.conf below is listed only while it carries the marker\n"
	if userNextjsScript(p) {
		s = strings.Replace(s, "/daemons/*\n", "/daemons/*\n!/daemons/nextjs.sh\n", 1)
	}
	for _, ws := range []string{"nginx", "apache"} {
		if generated(filepath.Join(dir, ws+"-webserver.conf")) {
			s += "/" + ws + "-webserver.conf\n"
		}
	}
	if generated(varnishVCLFile(p)) {
		s += "/varnish.vcl\n"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(s), 0o644)
}

var (
	containerRunning = docker.Running
	servicesUpFn     = servicesUp
)

// ensureServices brings the shared services up unless traefik, every enabled service and every
// service p needs already run; `lodev service start` is the way to apply config changes to them.
func ensureServices(p *config.Project) error {
	g, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	for _, db := range p.Services {
		if other := otherDB[db]; other != "" && !g.Services[db] && g.Services[other] && dbPortPublished(g) {
			return fmt.Errorf("project %s uses %s, which is off while %s is on and a database publishes a host port: switch it with lodev config --remove-services=%s --add-services=%s, or run lodev service enable %s", p.Name, db, other, db, other, db)
		}
	}
	needed := append(append([]string{"traefik"}, g.EnabledServices()...), p.Services...)
	if !slices.ContainsFunc(needed, func(svc string) bool { return !containerRunning(config.ServiceContainer(svc)) }) {
		if !oldTraefik() {
			return nil
		}
		ui.Info("Recreating Traefik to read routes from files (one-time after upgrading lodev)")
	}
	if err := servicesUpFn(); err != nil {
		return err
	}
	for _, svc := range p.Services {
		if !g.Services[svc] {
			if err := startService(svc); err != nil {
				return err
			}
			ui.Info("hint: %s is disabled globally; started it for now. Run `lodev service enable %s` to keep it on.", svc, svc)
			if w := typedMappingWarning(g, svc); w != "" {
				ui.Warn("%s", w)
			}
		}
	}
	return nil
}

// startOpts picks the images start rebuilds without the layer cache, whether hooks run, and
// whether the commands from the project's repo are approved without asking.
type startOpts struct{ project, base, noHooks bool }

func start(p *config.Project, rebuild startOpts) error {
	if err := checkLodevVersion(p); err != nil {
		return err
	}
	user, from := p.ContainerUser()
	if w := userWarning(user, from); w != "" {
		ui.Warn("%s", w)
	}
	warnCommittedLocalKeys(p)
	if p.OpcacheValidateTimestamps != nil && !*p.OpcacheValidateTimestamps {
		ui.Warn("opcache.validate_timestamps is off: code changes need lodev restart")
	}
	reg, err := registry.Load()
	if err != nil {
		return err
	}
	if err := reg.Conflict(p); err != nil {
		return err
	}
	if err := ensureServices(p); err != nil {
		return err
	}
	g, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	warnNextjs(p, g)
	if err := ensurePHPImage(p.PHP, g.NodeVersion, rebuild.base); err != nil {
		return err
	}
	img, err := docker.EnsureProjectImage(p, rebuild.project)
	if err != nil {
		return err
	}
	if err := ensureProjectDB(p, g); err != nil {
		return err
	}
	if p.Webserver != "none" {
		if err := writeWebserverConf(p); err != nil {
			return err
		}
		if err := writeVarnishVCL(p); err != nil {
			return err
		}
		legacy := filepath.Join(p.Root, ".lodev", "webserver.conf")
		if err := os.Remove(legacy); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	// Also creates the bind-mounted php/ and <webserver>/ dirs, and brings projects made before them up to date.
	if err := scaffold(p.Root, p.Webserver); err != nil {
		return err
	}
	if err := writeLodevGitignore(p); err != nil {
		return err
	}
	// The web container mounts the CA: a missing one would become a root-owned folder.
	if err := certs.EnsureCA(); err != nil {
		return err
	}
	ca, err := certs.CAFile()
	if err != nil {
		return err
	}
	env, err := projectEnv(p)
	if err != nil {
		return err
	}
	if err := writeCrontab(p); err != nil {
		return err
	}
	if err := writeDaemons(p); err != nil {
		return err
	}
	mounts, err := prepareMounts(g, p, img)
	if err != nil {
		return err
	}
	in := templates.ProjectInput{
		Project:    p,
		ExtraHosts: union(reg.AllDomains(), p.WebDomains()),
		CAFile:     ca,
		Image:      img,
		User:       user,
		UID:        os.Getuid(),
		GID:        os.Getgid(),
		Mounts:     mounts,
		Env:        env,
	}
	svcs, err := publish(p, reg, in)
	if err != nil {
		return err
	}
	if err := os.Remove(composeLegacy(p)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	warnWorkDirMove(p)
	if err := projectCompose(p, "up", "-d", "--remove-orphans"); err != nil {
		return err
	}
	if err := writeProjectRoutes(p, svcs); err != nil {
		return err
	}
	if err := waitWeb(p, g); err != nil {
		return err
	}
	if err := waitForUser(p, user, 10*time.Second); err != nil {
		return err
	}
	syncXdebug(p)
	if err := dropStaleProjectImage(p, img); err != nil {
		ui.Warn("could not remove the old project image: %v", err)
	}
	announceStarted(p)
	if rebuild.noHooks {
		return nil
	}
	return runHooks(p, "post-start")
}

// Swapped in tests.
var (
	ensurePHPImage = docker.EnsurePHPImage
	ensureCert     = certs.Ensure
	applyHosts     = hosts.Apply
)

// renderProjectCompose writes the base compose file and merges the user's *.compose.yml over it.
func renderProjectCompose(p *config.Project, in templates.ProjectInput) error {
	data, err := templates.ProjectCompose(in)
	if err != nil {
		return err
	}
	if err := writePrivate(composeBase(p), data); err != nil { // it carries .lodev/.env's values
		return err
	}
	return mergeCompose(p)
}

var routeNameRe = regexp.MustCompile(`^[a-z0-9-]+$`)

// projectVirtualServices reads the routed services of p's merged compose file and their hosts,
// refusing a host that p's web route or a shared service already has.
func projectVirtualServices(p *config.Project) ([]virtualService, []string, error) {
	full, err := os.ReadFile(composeFull(p))
	if err != nil {
		return nil, nil, err
	}
	warnTraefikLabels(full)
	svcs, err := virtualServices(full, p.ComposeProject(), config.TLD(), []string{"web", "varnish"})
	if err != nil {
		return nil, nil, err
	}
	var svcHosts []string
	for _, v := range svcs {
		// Policy: router names are kept to a-z 0-9 - (and the _ lodev puts after the project name).
		if !routeNameRe.MatchString(v.Service) {
			return nil, nil, fmt.Errorf("service %s: name must be a-z, 0-9, - to get a route", v.Service)
		}
		for _, h := range v.Hosts {
			if slices.Contains(p.WebDomains(), h) {
				return nil, nil, fmt.Errorf("service %s: VIRTUAL_HOST %s is already a domain of project %s", v.Service, h, p.Name)
			}
		}
		svcHosts = append(svcHosts, v.Hosts...)
	}
	shared, err := sharedVirtualHosts()
	if err != nil && !errors.Is(err, fs.ErrNotExist) { // no shared stack merged yet
		return nil, nil, err
	}
	for _, h := range slices.Concat(p.WebDomains(), svcHosts) {
		if slices.Contains(shared, h) {
			return nil, nil, fmt.Errorf("domain %s is already used by a shared service", h)
		}
	}
	return svcs, svcHosts, nil
}

// union is a and b sorted, without repeats.
func union(a, b []string) []string {
	return slices.Compact(slices.Sorted(slices.Values(slices.Concat(a, b))))
}

func announceStarted(p *config.Project) {
	if p.Webserver == "none" {
		ui.Success("Started project %s. Shell: lodev ssh", p.Name)
		return
	}
	urls := make([]string, len(p.WebDomains()))
	for i, d := range p.WebDomains() {
		urls[i] = "https://" + d
	}
	ui.Success("Started project %s. URL: %s", p.Name, strings.Join(urls, ", "))
}

// publish makes p's domains reachable: it renders p's compose files, gets a cert for the web
// domains and the services' VIRTUAL_HOSTs, writes /etc/hosts and the registry (retiring a renamed
// project's old name), and renders again when the registry has hosts new to extra_hosts. It returns
// the services that get a route once the containers run.
func publish(p *config.Project, reg registry.Registry, in templates.ProjectInput) ([]virtualService, error) {
	if err := renderProjectCompose(p, in); err != nil {
		return nil, err
	}
	// The merged file names the services' VIRTUAL_HOSTs: they need the cert, /etc/hosts and the registry.
	svcs, svcHosts, err := projectVirtualServices(p)
	if err != nil {
		return nil, err
	}
	if err := reg.Conflict(p, svcHosts...); err != nil {
		return nil, err
	}
	routed := slices.Concat(p.WebDomains(), svcHosts)
	if len(routed) > 0 {
		if err := ensureCert(p.Name, routed); err != nil {
			return nil, err
		}
		if err := certs.SyncTraefik(); err != nil {
			return nil, err
		}
	}
	// Empty for CLI projects without routed services, which also clears a block left from an earlier webserver.
	if err := applyHosts(p.Name, routed); err != nil {
		return nil, err
	}
	dropped := reg.Put(p, svcHosts...)
	for _, old := range dropped {
		// Renamed project: retire the old name's container, hosts block and cert (its database is kept).
		ui.Info("Project was renamed from %s; removing its old container, hosts entries and certificate.", old)
		if err := composeDownByName("lodev-" + old); err != nil {
			return nil, err
		}
		if err := retire(old); err != nil {
			return nil, err
		}
	}
	if err := reg.Save(); err != nil {
		return nil, err
	}
	// The virtual hosts are new to extra_hosts: render and merge again so the containers resolve them.
	if all := reg.AllDomains(); slices.ContainsFunc(all, func(h string) bool { return !slices.Contains(in.ExtraHosts, h) }) {
		in.ExtraHosts = all
		if err := renderProjectCompose(p, in); err != nil {
			return nil, err
		}
	}
	return svcs, nil
}

// retire removes what the host keeps for the project name: its image, hosts block, cert and route.
// The containers, database and web mounts are the caller's.
func retire(name string) error {
	if err := removeProjectImage(name); err != nil {
		return err
	}
	if err := applyHosts(name, nil); err != nil {
		return err
	}
	if err := certs.Remove(name); err != nil {
		return err
	}
	if err := removeProjectRoutes(name); err != nil {
		return err
	}
	return certs.SyncTraefik()
}

func deleteProject(p *config.Project, dropDB, dropVolumes, yes bool) error {
	reg, err := registry.Load()
	if err != nil {
		return err
	}
	// A copy (clone, worktree, cp -R) shares the name; never tear down the original.
	if err := reg.Conflict(p); err != nil {
		return fmt.Errorf("refusing to delete: %w", err)
	}
	// A project never started with the new lodev only has the legacy file.
	if _, err := os.Stat(composeFile(p)); err == nil {
		if err := projectCompose(p, "down"); err != nil {
			return err
		}
	}
	if err := retire(p.Name); err != nil {
		return err
	}
	delete(reg, p.Name)
	if err := reg.Save(); err != nil {
		return err
	}
	if err := removeMounts(p, dropVolumes, yes); err != nil {
		return err
	}
	if dropDB && p.DB() != "" && confirm(fmt.Sprintf("Drop database %s?", p.DBName()), yes) {
		if err := dbExec(p.DB(), fmt.Sprintf("DROP DATABASE IF EXISTS `%s`", p.DBName())); err != nil {
			return err
		}
		ui.Success("Dropped database %s", p.DBName())
	}
	return nil
}

var errNameWithAll = errors.New("cannot use a project name with --all")

// startFn is start, swappable in tests of the --all paths.
var startFn = start

// restartFn stops and starts p with its hooks; swapped in tests.
var restartFn = restartProject

// runningVersion is the lodev version being run; swapped in tests.
var runningVersion = func() string { return Version }

// checkLodevVersion refuses a lodev outside the project's lodev_version_constraint.
func checkLodevVersion(p *config.Project) error {
	if p.LodevVersionConstraint == "" {
		return nil
	}
	c, err := update.ParseConstraint(p.LodevVersionConstraint)
	if err != nil {
		return fmt.Errorf("lodev_version_constraint %q is invalid: %w", p.LodevVersionConstraint, err)
	}
	v := runningVersion()
	base, ok := update.ReleaseBase(v)
	if !ok {
		ui.Warn("lodev %s is a development build; not checking lodev_version_constraint", v)
		return nil
	}
	if !c.Allows(base) {
		return fmt.Errorf("project %s needs lodev %s (this is %s): run lodev self-upgrade", p.Name, p.LodevVersionConstraint, v)
	}
	return nil
}

func restartProject(p *config.Project, o startOpts) error {
	if err := checkLodevVersion(p); err != nil {
		return err
	}
	// A stopped project has nothing to prepare for its stop.
	if !o.noHooks && containerRunning(p.WebContainer()) {
		if err := runHooks(p, "pre-stop"); err != nil {
			return fmt.Errorf("%w (lodev restart --no-hooks restarts anyway)", err)
		}
	}
	if err := stopProject(p); err != nil {
		return err
	}
	return startFn(p, o)
}

// stopProject stops p's containers and drops its routes: Traefik answers 404 for a stopped project.
func stopProject(p *config.Project) error {
	if err := projectCompose(p, "stop"); err != nil {
		return err
	}
	return removeProjectRoutes(p.Name)
}

// forAll runs fn on every registry project; one failure does not stop the rest.
func forAll(fn func(*config.Project) error) error {
	reg, err := registry.Load()
	if err != nil {
		return err
	}
	var failed []string
	for _, name := range reg.Names() {
		ui.Info("Starting project %s", name)
		p, err := config.LoadProject(reg[name].Path)
		if errors.Is(err, fs.ErrNotExist) {
			ui.Warn("%s: %v (skipped)", name, err)
			continue
		}
		if err == nil {
			err = fn(p)
		}
		if err != nil {
			ui.Error("%s: %v", name, err)
			failed = append(failed, name)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("failed: %s", strings.Join(failed, ", "))
	}
	return nil
}

// allThenServiceURLs runs fn on every project, then lists the shared services once.
func allThenServiceURLs(fn func(*config.Project) error) error {
	err := forAll(fn)
	if perr := printServiceURLs(); err == nil {
		err = perr
	}
	return err
}

func status(name string) string {
	out, _ := dockerOutput("ps", "-a", "--filter", "name=^lodev-"+name+"-web$", "--format", "{{.State}}")
	if out == "" {
		return "stopped"
	}
	return out
}

func init() {
	var name, typ, php, webserver, docroot string
	var noAsk, createYes bool
	createCmd := &cobra.Command{
		Use:     "create",
		Aliases: []string{"init"},
		Short:   "Create .lodev/config.yaml for the project in the current folder",
		Args:    cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			root, err := os.Getwd()
			if err != nil {
				return err
			}
			if _, err := os.Stat(config.ProjectPath(root)); err == nil {
				return withLock(func() error { return registerExisting(root, createYes) })
			}
			p, err := newProjectConfig(root, name, typ, php, webserver, docroot)
			if err != nil {
				return err
			}
			if !noAsk && stdinTTY() {
				set := map[string]bool{}
				c.Flags().Visit(func(f *pflag.Flag) { set[f.Name] = true })
				if err := askProject(os.Stdin, os.Stdout, p, set); err != nil {
					return err
				}
			}
			if err := config.SaveProject(p); err != nil {
				return err
			}
			if err := scaffold(root, p.Webserver); err != nil {
				return err
			}
			if err := writeLodevGitignore(p); err != nil {
				return err
			}
			err = withLock(func() error {
				// The folder may already hold a repo's .lodev files: ask as registerExisting does.
				if err := confirmRepoCommands(p, createYes); err != nil {
					return err
				}
				return registerProject(p)
			})
			if err != nil {
				return err
			}
			ui.Success("Created .lodev/config.yaml (%s, PHP %s, %s)\nRun: lodev start", p.Type, p.PHP, p.Webserver)
			return nil
		},
	}
	createCmd.Flags().StringVar(&name, "name", "", "project name (default: folder name)")
	createCmd.Flags().StringVar(&typ, "type", "", "laravel | wordpress | magento | php (default: detected)")
	createCmd.Flags().StringVar(&php, "php", "", "PHP version (default 8.4)")
	createCmd.Flags().StringVar(&webserver, "webserver", "", "nginx | apache | none (default nginx)")
	createCmd.Flags().StringVar(&docroot, "docroot", "", `document root relative to the project; "." for the project root (default: by type)`)
	_ = createCmd.MarkFlagDirname("docroot")
	createCmd.Flags().BoolVar(&noAsk, "no-ask", false, "do not prompt; use flags and detected values")
	createCmd.Flags().BoolVar(&createYes, "yes", false, "approve the commands the project's repo runs")

	var rebuild, rebuildBase, startAll, startNoHooks bool
	startCmd := &cobra.Command{
		Use:     "start [name]",
		Aliases: []string{"up"},
		Short:   "Start the project (current folder or [name]), or every project with --all (and the shared services if needed)",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if startAll {
				if len(args) > 0 {
					return errNameWithAll
				}
				return withLock(func() error {
					return allThenServiceURLs(func(p *config.Project) error { return startFn(p, startOpts{noHooks: startNoHooks}) })
				})
			}
			p, err := existingProject(args)
			if err != nil {
				return err
			}
			// --rebuild-base cleans the project image too: it is built on the base.
			opts := startOpts{project: rebuild || rebuildBase, base: rebuildBase, noHooks: startNoHooks}
			return withLock(func() error { return startFn(p, opts) })
		},
	}
	startCmd.Flags().BoolVar(&rebuild, "rebuild", false, "rebuild the project image without the build cache")
	startCmd.Flags().BoolVar(&rebuildBase, "rebuild-base", false, "also rebuild the shared PHP image(s) without the cache (fresh PHP packages; slow)")
	startCmd.Flags().BoolVar(&startAll, "all", false, "start every project lodev knows")
	startCmd.Flags().BoolVar(&startNoHooks, "no-hooks", false, "do not run the post-start hooks")
	startCmd.MarkFlagsMutuallyExclusive("all", "rebuild")
	startCmd.MarkFlagsMutuallyExclusive("all", "rebuild-base")

	var stopNoHooks bool
	stopCmd := &cobra.Command{
		Use:   "stop [name]",
		Short: "Stop the project container (current folder or [name])",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			p, err := projectArg(args)
			if err != nil {
				return err
			}
			if !stopNoHooks && containerRunning(p.WebContainer()) {
				// Nothing is stopped yet: a failing pre-stop hook keeps the project running.
				if err := runHooks(p, "pre-stop"); err != nil {
					return fmt.Errorf("%w (lodev stop --no-hooks stops anyway)", err)
				}
			}
			return stopProject(p)
		},
	}
	stopCmd.Flags().BoolVar(&stopNoHooks, "no-hooks", false, "do not run the pre-stop hooks")

	var restartAll bool
	var restartNoHooks bool
	restart := func(p *config.Project) error {
		o := startOpts{noHooks: restartNoHooks}
		if restartNoHooks {
			return restartProject(p, o)
		}
		return restartFn(p, o)
	}
	restartCmd := &cobra.Command{
		Use:   "restart [name]",
		Short: "Stop and start the project (current folder or [name]), or every project with --all",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if restartAll {
				if len(args) > 0 {
					return errNameWithAll
				}
				return withLock(func() error { return allThenServiceURLs(restart) })
			}
			p, err := existingProject(args)
			if err != nil {
				return err
			}
			return withLock(func() error { return restart(p) })
		},
	}
	restartCmd.Flags().BoolVar(&restartAll, "all", false, "restart every project lodev knows")
	restartCmd.Flags().BoolVar(&restartNoHooks, "no-hooks", false, "do not run the pre-stop and post-start hooks")

	var dropDB, dropVolumes, yes bool
	removeCmd := &cobra.Command{
		Use:     "remove [name]",
		Aliases: []string{"down"},
		Short:   "Remove the project container, hosts entries and certificate (current folder or [name])",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			p, err := projectArg(args)
			if err != nil {
				return err
			}
			return withLock(func() error { return deleteProject(p, dropDB, dropVolumes, yes) })
		},
	}
	removeCmd.Flags().BoolVar(&dropDB, "db", false, "also drop the project database")
	removeCmd.Flags().BoolVar(&dropVolumes, "volumes", false, "also delete the project's performance_mode volumes (asks first)")
	removeCmd.Flags().BoolVar(&yes, "yes", false, "skip confirmation")

	listCmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ps"},
		Short:   "List projects",
		Args:    cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			reg, err := registry.Load()
			if err != nil {
				return err
			}
			var rows [][]string
			for _, name := range reg.Names() {
				e := reg[name]
				typ := "missing"
				if p, err := config.LoadProject(e.Path); err == nil {
					typ = p.Type
				}
				domains := strings.Join(e.Domains, "\n")
				if domains == "" {
					domains = "CLI"
				}
				rows = append(rows, []string{name, status(name), typ, domains, commands.ShortPath(e.Path)})
			}
			printTable(c.OutOrStdout(), []string{"NAME", "STATUS", "TYPE", "DOMAINS", "PATH"}, rows)
			return nil
		},
	}

	rootCmd.AddCommand(createCmd, startCmd, stopCmd, restartCmd, removeCmd, listCmd)
}

// warnWorkDirMove warns once, before the web container is recreated, when it ran the project in
// another folder: paths cached by the app and the IDE's path mapping still point there.
func warnWorkDirMove(p *config.Project) {
	cur, err := dockerOutput("inspect", "--format", "{{.Config.WorkingDir}}", p.WebContainer())
	if err != nil || cur == "" || cur == p.WorkDir() {
		return
	}
	ui.Warn("the project moves in the web container: %s → %s (working_dir)\n"+
		"flush caches that hold paths (Magento: bin/magento cache:flush) and update your IDE's path mapping", cur, p.WorkDir())
}

// registerExisting is lodev create in a folder that already has a .lodev/config.yaml (a cloned
// project, or one lodev remove dropped): it registers that config as it is.
func registerExisting(root string, yes bool) error {
	reg, err := registry.Load()
	if err != nil {
		return err
	}
	if registered(reg, root) {
		return errors.New("already initialized (.lodev/config.yaml exists)")
	}
	p, err := config.LoadProject(root)
	if err != nil {
		return err
	}
	ui.Warn(".lodev/config.yaml already exists: registering the project with it as it is")
	if err := confirmRepoCommands(p, yes); err != nil {
		return err
	}
	if err := registerProject(p); err != nil {
		return err
	}
	ui.Success("Registered %s (%s, PHP %s, %s)\nRun: lodev start", p.Name, p.Type, p.PHP, p.Webserver)
	return nil
}

// ensureProjectDB waits for the project's SQL database and creates it, unless auto_create_db is
// off (the user manages databases; db-import still creates its own).
func ensureProjectDB(p *config.Project, g *config.Global) error {
	db := p.DB()
	if db == "" || !g.AutoCreateDB {
		return nil
	}
	if err := waitDB(db, g); err != nil {
		return err
	}
	return dbExec(db, fmt.Sprintf("CREATE DATABASE IF NOT EXISTS `%s`", p.DBName()))
}
