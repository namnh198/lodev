package cmd

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"lodev/internal/certs"
	"lodev/internal/config"
	"lodev/internal/docker"
	"lodev/internal/registry"
	"lodev/internal/templates"
	"lodev/internal/ui"
)

// PortsToCheck lists host ports to preflight; ports our own running containers hold are skipped.
func PortsToCheck(g *config.Global, traefikRunning, mysqlRunning, mariadbRunning, mongodbRunning bool) []int {
	if traefikRunning {
		return nil
	}
	ports := []int{g.Ports.HTTP, g.Ports.HTTPS, g.Ports.Dashboard}
	for _, db := range []struct {
		port    string
		running bool
	}{{g.Ports.MySQL, mysqlRunning}, {g.Ports.MariaDB, mariadbRunning}, {g.Ports.MongoDB, mongodbRunning}} {
		if db.port != "" && !db.running {
			n, _ := strconv.Atoi(db.port)
			ports = append(ports, n)
		}
	}
	return ports
}

// checkPort dials instead of binding: macOS refuses 127.0.0.1:<1024 binds to
// normal users, while a successful dial reliably means something is listening.
func checkPort(p int) error {
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(p), 300*time.Millisecond)
	if err != nil {
		return nil
	}
	c.Close()
	owner, _ := exec.Command("lsof", "-nP", "-iTCP:"+strconv.Itoa(p), "-sTCP:LISTEN").Output()
	return fmt.Errorf("port %d is in use:\n%s", p, owner)
}

// oldDBConfigLine is in the lodev.cnf an older lodev wrote with its own settings.
const oldDBConfigLine = "writes this file only when it is missing"

// shippedOldDBConfigs are the SHA-256 of each lodev.cnf an older lodev wrote (3719700, ebf948b):
// only an untouched one is lodev's to replace.
var shippedOldDBConfigs = []string{
	"3869c7475108ba4500b4cff92c9661e3a8ada305eae0d7e7ce4e88de069b16ab",
	"630db8784b9aa251aeccefeb04cf393a850b55266ee7d1184671b6ace3645b95",
}

// ensureDBConfig writes ~/.lodev/services/<db>/lodev.cnf for mysql and mariadb while it is missing
// or still generated; one without the marker is the user's (moved from the older ~/.lodev/<db>/).
// An untouched one an older lodev wrote is backed up and replaced. Created here, not by Docker,
// which would make a root-owned folder.
func ensureDBConfig() error {
	data, err := templates.FS.ReadFile("db.cnf")
	if err != nil {
		return err
	}
	for _, db := range []string{"mysql", "mariadb"} {
		f := filepath.Join(config.Home(), "services", db, "lodev.cnf")
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			return err
		}
		oldDir := filepath.Join(config.Home(), db)
		if _, err := os.Stat(f); errors.Is(err, fs.ErrNotExist) && os.Rename(filepath.Join(oldDir, "lodev.cnf"), f) == nil {
			os.Remove(oldDir) // only when now empty
		}
		if b, err := os.ReadFile(f); err == nil && strings.Contains(string(b), oldDBConfigLine) {
			if sum := sha256.Sum256(b); !slices.Contains(shippedOldDBConfigs, hex.EncodeToString(sum[:])) {
				ui.Warn("%s is an older lodev's file you edited: left as it is. To take the new one, move it aside and run lodev service start", f)
				continue
			}
			// A copy, then f rewritten in place: f is bind-mounted on its own, so a new inode would leave the server on the old one.
			bak := f + ".bak-" + time.Now().Format("20060102-150405")
			if err := os.WriteFile(bak, b, 0o644); err != nil {
				return err
			}
			ui.Warn("%s held lodev's old MySQL settings: kept as %s. The new file leaves the server's defaults; to keep a setting, copy it in, delete its lodev-generated line, then run docker restart lodev-%s", f, bak, db)
		} else if !generated(f) {
			continue
		}
		if err := os.WriteFile(f, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// portCheck is checkPort for lodev doctor; swapped in tests.
var portCheck = checkPort

// servicesUp starts and waits traefik, the enabled shared services and extra: services a project
// needs while they are off globally, so one "Shared services" block shows them all.
func servicesUp(extra ...string) error {
	if err := dockerPing(); err != nil {
		return err
	}
	g, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	for _, p := range PortsToCheck(g, containerRunning("lodev-traefik"), containerRunning("lodev-mysql"), containerRunning("lodev-mariadb"), containerRunning("lodev-mongodb")) {
		if err := portCheck(p); err != nil {
			return err
		}
	}
	data, err := templates.SharedCompose(g, config.Home())
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(servicesFile()), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(servicesFile(), data, 0o644); err != nil {
		return err
	}
	for _, old := range []string{"compose.yaml", "compose-full.yaml"} { // names before services.compose-*.yaml
		os.Remove(filepath.Join(filepath.Dir(servicesFile()), old))
	}
	if err := mergeServicesCompose(); err != nil {
		return err
	}
	full, err := os.ReadFile(servicesFullFile())
	if err != nil {
		return err
	}
	warnTraefikLabels(full)
	domains, err := servicesDomains(full)
	if err != nil {
		return err
	}
	if err := ensureCert("lodev-services", domains); err != nil {
		return err
	}
	if err := certs.SyncTraefik(); err != nil {
		return err
	}
	if err := applyHosts("lodev-services", domains); err != nil {
		return err
	}
	if err := ensureDBConfig(); err != nil {
		return err
	}
	warnImageChange(g)
	svcs := append(g.EnabledServices(), extra...)
	if err := prepareServiceData(g, svcs); err != nil {
		return err
	}
	custom, err := customServices(servicesFullFile())
	if err != nil {
		return err
	}
	up := append(append(append([]string{"up", "-d", "traefik"}, g.EnabledServices()...), custom...), extra...)
	if err := servicesComposeUp(up); err != nil {
		return err
	}
	if err := waitServicesFn(append([]string{"traefik"}, svcs...), g.ContainerWait()); err != nil {
		return err
	}
	if err := writeServicesRoutes(); err != nil {
		return err
	}
	return syncProjectRoutes()
}

// servicesDomains is the lodev-services cert and hosts block of a merged services file: the reserved
// UIs and every shared VIRTUAL_HOST, sorted and without repeats. A host a project has is refused.
func servicesDomains(full []byte) ([]string, error) {
	vs, err := virtualServices(full, "lodev-services", config.TLD(), nil)
	if err != nil {
		return nil, err
	}
	reg, err := registry.Load()
	if err != nil {
		return nil, err
	}
	var hs []string
	for _, v := range vs {
		for _, h := range v.Hosts {
			for _, name := range reg.Names() {
				if slices.Contains(reg[name].Domains, h) {
					return nil, fmt.Errorf("VIRTUAL_HOST %s of shared service %s is already used by project %q", h, v.Service, name)
				}
			}
			hs = append(hs, h)
		}
	}
	return union(config.ReservedDomains(), hs), nil
}

// removeServices removes the shared services' containers and their routes: Traefik answers 404, not 502.
func removeServices(svcs []string) error {
	if err := servicesCompose(append([]string{"rm", "-sf"}, svcs...)...); err != nil {
		return err
	}
	if err := writeServicesRoutes(); err != nil && !errors.Is(err, fs.ErrNotExist) { // no merged file: no routes to drop
		return err
	}
	return nil
}

// servicesComposeUp runs compose up, then drops the old Traefik's certs file: kept until up succeeds.
func servicesComposeUp(up []string) error {
	if err := servicesCompose(up...); err != nil {
		return err
	}
	return certs.RemoveLegacy()
}

// printServiceURLs lists the shared services' URLs; printed once, not per project start.
func printServiceURLs() error {
	g, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	fmt.Println()
	ui.Success("Traefik dashboard: http://localhost:%d", g.Ports.Dashboard)
	if g.Services["phpmyadmin"] {
		ui.Success("phpMyAdmin:        https://phpmyadmin.%s", g.TLD)
	}
	if g.Services["mailpit"] {
		ui.Success("Mailpit:           https://mailpit.%s", g.TLD)
	}
	if g.Services["rabbitmq"] {
		ui.Success("RabbitMQ:          https://rabbitmq.%s", g.TLD)
	}
	if g.Services["mongo-express"] {
		ui.Success("Mongo Express:     https://mongo.%s", g.TLD)
	}
	return nil
}

// serviceRows are the shared-service rows of lodev list and service status; states maps a compose service to its Docker state.
func serviceRows(g *config.Global, states map[string]string, custom []string) [][]string {
	var rows [][]string
	add := func(svc, url string) {
		st := states[svc]
		if st == "" {
			st = "stopped"
		}
		rows = append(rows, []string{svc, st, url})
	}
	add("traefik", fmt.Sprintf("http://localhost:%d", g.Ports.Dashboard))
	for _, svc := range config.Names(nil) {
		if st := states[svc]; !g.Services[svc] && (st == "" || st == "exited") { // a disabled one shows while a project keeps it up
			continue
		}
		url := ""
		if h, ok := serviceHosts[svc]; ok {
			url = "https://" + h + "." + g.TLD
		}
		port := g.DBPort(svc)
		if svc == "mongodb" {
			port = g.Ports.MongoDB
		}
		if port != "" {
			url = "127.0.0.1:" + port
		}
		add(svc, url)
	}
	for _, svc := range custom {
		add(svc, "")
	}
	return rows
}

// sharedServiceRows are the shared services' NAME, STATUS, URL/PORT rows; with Docker down every
// service shows stopped.
func sharedServiceRows() ([][]string, error) {
	g, err := config.LoadGlobal()
	if err != nil {
		return nil, err
	}
	states, _ := serviceStates() // Docker down: nil, so every service shows stopped
	custom, err := customServices(servicesFullFile())
	if err != nil && !errors.Is(err, fs.ErrNotExist) { // no merged file before the first service start
		ui.Warn("custom services not listed: %v", err)
	}
	return serviceRows(g, states, custom), nil
}

// printServices prints the shared-service table; with Docker down every service shows stopped.
func printServices(w io.Writer) error {
	rows, err := sharedServiceRows()
	if err != nil {
		return err
	}
	for _, r := range rows {
		r[1] = paintStatus(r[1])
	}
	printTable(w, []string{"NAME", "STATUS", "URL/PORT"}, rows)
	return nil
}

const servicesExample = `# Rename to <name>.compose.yml to merge it into the shared services; run lodev service start after editing.
# services:
#   opensearch:
#     mem_limit: 3g
#   adminer:
#     image: adminer
#     networks: [lodev, default]
#     environment:
#       VIRTUAL_HOST: adminer.test   # your tld
#       VIRTUAL_PORT: "8080"
`

// mergeServicesCompose merges ~/.lodev/services/*.compose.{yml,yaml} over the generated services.compose-base.yaml.
func mergeServicesCompose() error {
	dir := filepath.Dir(servicesFile())
	example := filepath.Join(dir, "example.compose.yml.example")
	if _, err := os.Stat(example); errors.Is(err, fs.ErrNotExist) {
		if err := os.WriteFile(example, []byte(servicesExample), 0o644); err != nil {
			return err
		}
	}
	extra, err := extraComposeFiles(dir)
	if err != nil {
		return err
	}
	return mergeComposeFiles("lodev-services", servicesFile(), servicesFullFile(), extra)
}

// customServices lists the services the user's *.compose.yml files add to the merged file: up starts
// them with the enabled shared ones, which it must name since the base also holds the disabled ones.
func customServices(full string) ([]string, error) {
	b, err := os.ReadFile(full)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Services map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", full, err)
	}
	var out []string
	for name := range doc.Services {
		if name != "traefik" && !isShared(name) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out, nil
}

// warnImageChange warns before a database container is recreated on another image (e.g. a version change).
func warnImageChange(g *config.Global) {
	for _, svc := range []string{"mysql", "mariadb", "mongodb"} {
		cur, err := dockerOutput("inspect", "-f", "{{.Config.Image}}", config.ServiceContainer(svc))
		if err != nil { // no container yet
			continue
		}
		if want := g.Image(svc); cur != want {
			ui.Warn("%s: %s → %s; a major downgrade may not read the existing data, dump it first", config.ServiceContainer(svc), cur, want)
		}
	}
}

// caseInsensitive reports whether dir's file system ignores case (macOS's and Windows' default); swapped in tests.
var caseInsensitive = func(dir string) (bool, error) {
	f, err := os.CreateTemp(dir, ".lodev-case-")
	if err != nil {
		return false, err
	}
	f.Close()
	defer os.Remove(f.Name())
	_, err = os.Stat(filepath.Join(dir, strings.ToUpper(filepath.Base(f.Name()))))
	return err == nil, nil
}

// prepareServiceData creates the data folders of svcs with a mount path and, into an empty folder,
// copies the service's old named volume once; the volume is kept. A service whose mount path was
// removed gets its folder copied back into the volume.
func prepareServiceData(g *config.Global, svcs []string) error {
	for _, svc := range svcs {
		path := g.MountPath(svc)
		if path == "" {
			if err := copyBackServiceData(g, svc); err != nil {
				return err
			}
			continue
		}
		_, statErr := os.Stat(path)
		if err := os.MkdirAll(path, 0o755); err != nil {
			return err
		}
		if (svc == "opensearch" || svc == "elasticsearch") && errors.Is(statErr, fs.ErrNotExist) {
			// They run as UID 1000 and never chown their data dir (the others do). Only a folder lodev
			// just made: chmod fails on one the service already owns.
			if err := os.Chmod(path, 0o777); err != nil {
				return err
			}
		}
		entries, err := os.ReadDir(path)
		if errors.Is(err, fs.ErrPermission) {
			continue // owned by the service's UID since its first start (Linux): it has data
		}
		if err != nil {
			return err
		}
		vol := config.DataVolume(svc)
		if len(entries) > 0 {
			continue
		}
		// Inspect first: `docker run -v` would create a missing volume.
		if _, err := dockerOutput("volume", "inspect", vol); err != nil {
			continue
		}
		if svc == "mysql" {
			ci, err := caseInsensitive(path)
			if err != nil {
				return err
			}
			if ci {
				return fmt.Errorf("mysql: not copying volume %s to %s: the folder is case-insensitive and MySQL 8 refuses its data there (lower_case_table_names); keep the volume with lodev config-global --mysql-mount-path=, or use a case-sensitive folder", vol, path)
			}
		}
		// The container is named like the volume; never copy files a running database is writing.
		if id, _ := dockerOutput("ps", "-aq", "--filter", "name=^"+vol+"$"); id != "" {
			if _, err := dockerOutput("stop", vol); err != nil {
				return err
			}
		}
		if err := dockerRun("run", "--rm", "--user", "0", "--entrypoint", "cp",
			"-v", vol+":/from", "-v", path+":/to", g.Image(svc), "-a", "/from/.", "/to/"); err != nil {
			return fmt.Errorf("copy volume %s to %s: %w (empty %s before retrying)", vol, path, err, path)
		}
		ui.Info("Copied volume %s to %s (the volume is kept)", vol, path)
	}
	return nil
}

// copyBackServiceData replaces svc's volume with the folder its container still mounts (once: the
// folder is renamed after), so removing a mount path keeps the data written to the folder.
func copyBackServiceData(g *config.Global, svc string) error {
	vol := config.DataVolume(svc)
	shared, _ := config.Lookup(svc)
	mount, err := dockerOutput("inspect", "-f", `{{range .Mounts}}{{if eq .Destination "`+shared.DataTarget+`"}}{{.Type}} {{.Source}}{{end}}{{end}}`, vol)
	path, bind := strings.CutPrefix(strings.TrimSpace(mount), "bind ")
	if err != nil || !bind {
		return nil
	}
	entries, err := os.ReadDir(path)
	switch {
	case errors.Is(err, fs.ErrNotExist), err == nil && len(entries) == 0:
		return nil
	case err != nil && !errors.Is(err, fs.ErrPermission): // unreadable = owned by the service: it has data
		return err
	}
	if _, err := dockerOutput("stop", vol); err != nil {
		return err
	}
	// The folder may hold data the service never started on: keep the volume's old data in a second volume.
	stamp := time.Now().Format("20060102-150405")
	backup := vol + "-before-" + stamp
	if err := dockerRun("run", "--rm", "--user", "0", "--entrypoint", "sh", "-v", path+":/from", "-v", vol+":/to", "-v", backup+":/keep",
		g.Image(svc), "-c", "cp -a /to/. /keep/ && find /to -mindepth 1 -delete && cp -a /from/. /to/"); err != nil {
		return fmt.Errorf("copy %s back to volume %s: %w (lodev service start retries)", path, vol, err)
	}
	kept := path + ".copied-" + stamp
	if err := os.Rename(path, kept); err != nil {
		return err
	}
	ui.Info("Copied %s back to volume %s (the folder is kept as %s, the volume's old data as volume %s)", path, vol, kept, backup)
	return nil
}

// checkDisable refuses to disable mongodb while mongo-express is on: compose would start it again (depends_on).
// checkDisable refuses to turn off a service that one staying on needs.
func checkDisable(svcs []string, g *config.Global) error {
	if slices.Contains(svcs, "mongodb") && g.Services["mongo-express"] && !slices.Contains(svcs, "mongo-express") {
		return errors.New("mongo-express needs mongodb: run `lodev service disable mongo-express` first")
	}
	return nil
}

const volumesWarning = "This deletes all shared service data: MySQL, MariaDB, Redis, Valkey, OpenSearch, Elasticsearch, RabbitMQ and MongoDB."

// removeContainersByLabel removes the containers of the project named name without its compose file.
func removeContainersByLabel(name string) error {
	ids, err := projectContainers("lodev-" + name)
	if err != nil {
		return err
	}
	return dockerRun(append([]string{"rm", "-f"}, ids...)...)
}

// poweroff takes every running project down with its own compose file, then the shared services.
func poweroff() error {
	ui.Info("Powering off lodev: stopping all projects and shared services")
	running, err := runningWebContainers()
	if err != nil {
		return err
	}
	for _, c := range running {
		name := config.ProjectOfWebContainer(c)
		ui.Info("Stopping project %s", name)
		if err := removeProjectRoutes(name); err != nil {
			return err
		}
		root, err := containerProjectRoot(c)
		if err != nil {
			return err
		}
		if p, err := config.LoadProject(root); err == nil && p.Name == name {
			// down, not stop: service stop below removes the lodev network these containers use.
			if err := projectCompose(p, "down"); err != nil {
				return err
			}
			continue
		}
		// The project folder is gone, and its compose file with it, or names another project now:
		// remove by compose's label.
		if err := removeContainersByLabel(name); err != nil {
			return err
		}
	}
	if servicesComposeFile() != "" {
		if err := servicesCompose("down"); err != nil {
			return err
		}
	}
	ui.Success("lodev is powered off")
	return nil
}

// isShared reports whether name is a shared service.
func isShared(name string) bool {
	_, ok := config.Lookup(name)
	return ok
}

// sharedServiceArgs checks every name before anything changes; repeats are dropped.
func sharedServiceArgs(args []string) ([]string, error) {
	var out []string
	for _, a := range args {
		if !isShared(a) {
			return nil, fmt.Errorf("unknown service %q (allowed: %s)", a, strings.Join(config.Names(nil), ", "))
		}
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return out, nil
}

// setServices turns svcs on or off in one config write.
func setServices(svcs []string, on bool) error {
	old, err := loadGlobalForEdit()
	if err != nil {
		return err
	}
	changes := make([]change, len(svcs))
	for i, s := range svcs {
		changes[i] = change{key: []string{"services", s}, value: on}
	}
	_, _, err = applyGlobalConfig(old, changes)
	return err
}

// typedMappingWarning says when svc's configured version rejects typed mappings (include_type_name),
// which Magento 2.4.4 sends: OpenSearch 2+ and Elasticsearch 8+. "" when it accepts them.
func typedMappingWarning(g *config.Global, svc string) string {
	v := g.Versions[svc]
	major, _ := strconv.Atoi(strings.SplitN(v, ".", 2)[0])
	switch {
	case svc == "elasticsearch" && major >= 8:
		return fmt.Sprintf("elasticsearch %s rejects typed mappings (include_type_name): apps that send them, like Magento 2.4.4, need versions.elasticsearch 7.x", v)
	case svc == "opensearch" && major >= 2:
		return fmt.Sprintf("opensearch %s rejects typed mappings (include_type_name): apps that send them, like Magento 2.4.4, need the elasticsearch service at 7.x", v)
	}
	return ""
}

// enableServices turns svcs on and brings the shared services up. Enabling one database turns the
// other off when either publishes a host port; without one they run side by side.
func enableServices(svcs []string) error {
	g, err := loadGlobalForEdit()
	if err != nil {
		return err
	}
	var off []string
	for _, db := range svcs {
		if other := g.BlockingDB(db); other != "" && !slices.Contains(svcs, other) {
			off = append(off, other)
		}
	}
	if err := setServices(svcs, true); err != nil {
		return err
	}
	for _, svc := range svcs {
		if w := typedMappingWarning(g, svc); w != "" {
			ui.Warn("%s", w)
		}
	}
	if len(off) > 0 {
		if err := setServices(off, false); err != nil {
			return err
		}
		if err := removeServices(off); err != nil {
			return err
		}
		for _, svc := range off {
			ui.Warn("%s is turned off: it and %s cannot both publish a host port (ports.mysql, ports.mariadb)", svc, config.OtherDB(svc))
			if err := warnProjectsUsing(svc); err != nil {
				return err
			}
		}
	}
	return servicesUpFn()
}

func init() {
	servicesCmd := &cobra.Command{Use: "service", Aliases: []string{"services", "svc"}, Short: "Manage the shared services stack"}

	up := &cobra.Command{
		Use:     "start",
		Aliases: []string{"up"},
		Short:   "Start Traefik and all enabled shared services",
		Args:    cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if err := withLock(func() error { return servicesUp() }); err != nil {
				return err
			}
			return printServiceURLs()
		},
	}

	var volumes, yes bool
	down := &cobra.Command{
		Use:     "stop",
		Aliases: []string{"down"},
		Short:   "Stop the shared services (data volumes are kept unless --volumes)",
		Args:    cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			running, err := runningWebContainers()
			if err != nil {
				return err
			}
			if len(running) > 0 {
				return fmt.Errorf("stop these projects first: %s", strings.Join(running, ", "))
			}
			sub := []string{"down"}
			if volumes {
				if err := confirmTyped(volumesWarning+" Type 'yes' to continue:", yes); err != nil {
					return err
				}
				sub = append(sub, "-v")
			}
			return servicesCompose(sub...)
		},
	}
	down.Flags().BoolVar(&volumes, "volumes", false, "also delete all shared service data (MySQL, MariaDB, Redis, Valkey, OpenSearch, Elasticsearch, RabbitMQ, MongoDB)")
	down.Flags().BoolVar(&yes, "yes", false, "skip confirmation")

	status := &cobra.Command{
		Use:     "status",
		Aliases: []string{"list"},
		Short:   "Show the shared services: status and URL or host port",
		Args:    cobra.NoArgs,
		RunE:    func(c *cobra.Command, _ []string) error { return printServices(c.OutOrStdout()) },
	}

	logs := &cobra.Command{
		Use:   "logs [service]",
		Short: "Follow logs of the shared services",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return dockerRun(docker.ComposeArgs("lodev-services", servicesComposeTarget(), append([]string{"logs", "-f"}, args...)...)...)
		},
	}

	enable := &cobra.Command{
		Use:   "enable <service>...",
		Short: "Enable shared services and start them",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			svcs, err := sharedServiceArgs(args)
			if err != nil {
				return err
			}
			return withLock(func() error { return enableServices(svcs) })
		},
	}

	disable := &cobra.Command{
		Use:   "disable <service>...",
		Short: "Disable shared services and remove their containers (data is kept)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			svcs, err := sharedServiceArgs(args)
			if err != nil {
				return err
			}
			g, err := config.LoadGlobal()
			if err != nil {
				return err
			}
			if err := checkDisable(svcs, g); err != nil {
				return err
			}
			if err := withLock(func() error { return setServices(svcs, false) }); err != nil {
				return err
			}
			if err := withLock(func() error { return removeServices(svcs) }); err != nil {
				return err
			}
			// phpMyAdmin's server list (PMA_HOSTS) follows the enabled databases.
			if slices.Contains(svcs, "mysql") || slices.Contains(svcs, "mariadb") {
				if err := withLock(func() error { return servicesUp() }); err != nil {
					return err
				}
			}
			for _, svc := range svcs {
				if err := warnProjectsUsing(svc); err != nil {
					return err
				}
			}
			return nil
		},
	}

	servicesCmd.AddCommand(up, down, status, logs, enable, disable)
	rootCmd.AddCommand(servicesCmd, &cobra.Command{
		Use:   "poweroff",
		Short: "Stop all projects and the shared services",
		Args:  cobra.NoArgs,
		RunE:  func(*cobra.Command, []string) error { return withLock(poweroff) },
	})
}
