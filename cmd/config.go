package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"gopkg.in/yaml.v3"

	"lodev/internal/atomicfile"
	"lodev/internal/config"
	"lodev/internal/registry"
	"lodev/internal/ui"
)

const notAProject = "no lodev project here (.lodev/config.yaml not found). Create it first: lodev create"

// change sets key to value, or deletes key when del is set.
type change struct {
	key   []string
	value any
	del   bool
}

// localKeys are kept in .lodev/config.local.yaml (git-ignored), never in the committed config.yaml.
var localKeys = []string{"enable_xdebug", "opcache_validate_timestamps"}

func localConfigPath(root string) string {
	return filepath.Join(filepath.Dir(config.ProjectPath(root)), "config.local.yaml")
}

// localDefault is what a local key means when no file sets it.
func localDefault(key string) bool { return key != "enable_xdebug" }

func localValue(p *config.Project, key string) bool {
	if key == "enable_xdebug" {
		return p.EnableXdebug
	}
	return p.OpcacheValidateTimestamps == nil || *p.OpcacheValidateTimestamps
}

// setLocal makes the merged value of local key true or false by editing config.local.yaml only:
// the key is removed when want is its default, and written explicitly when it is not or when
// config.yaml or another override would still win. restore puts the file back as it was;
// with several keys, run the restores in reverse.
func setLocal(root, key string, want bool) (restore func() error, err error) {
	path := localConfigPath(root)
	prev, rerr := os.ReadFile(path)
	mode := os.FileMode(0o644)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	restore = func() error {
		switch {
		case rerr == nil:
			return atomicfile.Write(path, prev, mode)
		case errors.Is(rerr, os.ErrNotExist):
			if err := os.Remove(path); !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		return nil
	}
	d, err := config.OpenDoc(path)
	if err != nil {
		return restore, err
	}
	explicit := want != localDefault(key)
	for {
		if explicit {
			d.Set([]string{key}, want)
		} else {
			d.Delete([]string{key})
		}
		if explicit || rerr == nil { // removing a key never creates the file
			data, err := d.Bytes()
			if err == nil {
				err = d.Write(data)
			}
			if err != nil {
				return restore, err
			}
		}
		cur, err := loadProjectForEdit(root)
		if err != nil {
			return restore, err
		}
		if localValue(cur, key) == want {
			return restore, nil
		}
		if explicit { // an override sorting after config.local.yaml sets it too
			won, err := config.OverriddenKeys(root)
			if err != nil {
				return restore, err
			}
			ui.Warn("%s is overridden by .lodev/%s", key, won[key])
			return restore, nil
		}
		explicit = true
	}
}

// warnCommittedLocalKeys warns about each local key that config.yaml itself holds.
func warnCommittedLocalKeys(p *config.Project) {
	data, err := os.ReadFile(config.ProjectPath(p.Root))
	if err != nil {
		return
	}
	var top map[string]any
	if yaml.Unmarshal(data, &top) != nil {
		return
	}
	for _, k := range localKeys {
		if _, ok := top[k]; ok {
			ui.Warn("%s in .lodev/config.yaml is committed with the project; move it to .lodev/config.local.yaml", k)
		}
	}
}

func applyChanges(d *config.Doc, changes []change) {
	for _, c := range changes {
		if c.del {
			d.Delete(c.key)
		} else {
			d.Set(c.key, c.value)
		}
	}
}

func shown(v string) string {
	if v == "" {
		return "(unset)"
	}
	return v
}

// diffLines lists "key: old → new" for every key whose value differs; rows are {key, value}.
func diffLines(old, new [][2]string) []string {
	was := map[string]string{}
	for _, r := range old {
		was[r[0]] = r[1]
	}
	var out []string
	for _, r := range new {
		if was[r[0]] != r[1] {
			out = append(out, fmt.Sprintf("%s: %s → %s", r[0], shown(was[r[0]]), shown(r[1])))
		}
	}
	return out
}

func printDiff(w io.Writer, diff []string, hint string) {
	if len(diff) == 0 {
		fmt.Fprintln(w, "nothing changed")
		return
	}
	for _, l := range diff {
		fmt.Fprintln(w, l)
	}
	fmt.Fprintln(w, hint)
}

// listForDiff shows a list as [a b], or "" when empty.
func listForDiff(l []string) string {
	if len(l) == 0 {
		return ""
	}
	return "[" + strings.Join(l, " ") + "]"
}

func listForTable(l []string) string { return strings.Join(l, "\n") }

// projectValues is the effective project config as {key, value} rows in file order.
func projectValues(p *config.Project, list func([]string) string) [][2]string {
	return [][2]string{
		{"name", p.Name}, {"type", p.Type}, {"php", p.PHP}, {"webserver", p.Webserver},
		{"docroot", p.Docroot}, {"container_port", strconv.Itoa(p.EffectiveContainerPort())},
		{"domains", list(p.Domains)}, {"services", list(p.Services)},
		{"nodejs", p.NodeJS}, {"php_extensions", list(p.PHPExtensions)},
		{"packages", list(p.Packages)}, {"user", p.User},
		{"working_dir", p.WorkDir()}, {"php_ide_config", p.IDEServerName()},
		{"enable_xdebug", strconv.FormatBool(p.EnableXdebug)},
		{"opcache_validate_timestamps", strconv.FormatBool(p.OpcacheValidateTimestamps == nil || *p.OpcacheValidateTimestamps)},
		{"varnish", strconv.FormatBool(p.Varnish)}, {"varnish_version", p.VarnishVersion},
		{"cron", strconv.FormatBool(p.Cron)},
		{"performance_mode", p.PerformanceMode}, {"volume_dirs", list(p.VolumeDirs)},
	}
}

func valueRows(rows [][2]string) [][]string {
	out := make([][]string, len(rows))
	for i, r := range rows {
		out[i] = []string{r[0], r[1]}
	}
	return out
}

// projectJSON is config -j: the keys projectValues lists, typed, plus the override files laid over config.yaml.
func projectJSON(p *config.Project, overrides []string) any {
	list := func(l []string) []string { return append([]string{}, l...) } // [], not null
	return struct {
		Name                      string   `json:"name"`
		Type                      string   `json:"type"`
		PHP                       string   `json:"php"`
		Webserver                 string   `json:"webserver"`
		Docroot                   string   `json:"docroot"`
		ContainerPort             int      `json:"container_port"`
		Domains                   []string `json:"domains"`
		Services                  []string `json:"services"`
		NodeJS                    string   `json:"nodejs"`
		PHPExtensions             []string `json:"php_extensions"`
		Packages                  []string `json:"packages"`
		User                      string   `json:"user"`
		WorkingDir                string   `json:"working_dir"`
		PHPIDEConfig              string   `json:"php_ide_config"`
		EnableXdebug              bool     `json:"enable_xdebug"`
		OpcacheValidateTimestamps bool     `json:"opcache_validate_timestamps"`
		Varnish                   bool     `json:"varnish"`
		VarnishVersion            string   `json:"varnish_version"`
		Cron                      bool     `json:"cron"`
		PerformanceMode           string   `json:"performance_mode"`
		VolumeDirs                []string `json:"volume_dirs"`
		Overrides                 []string `json:"overrides"`
	}{p.Name, p.Type, p.PHP, p.Webserver, p.Docroot, p.EffectiveContainerPort(), list(p.Domains), list(p.Services),
		p.NodeJS, list(p.PHPExtensions), list(p.Packages), p.User, p.WorkDir(), p.IDEServerName(), localValue(p, "enable_xdebug"),
		localValue(p, "opcache_validate_timestamps"), p.Varnish, p.VarnishVersion, p.Cron,
		p.PerformanceMode, list(p.VolumeDirs), overrides}
}

// anyFlagChanged reports whether c got one of its own flags other than except: an inherited one
// (--debug) changes nothing.
func anyFlagChanged(c *cobra.Command, except ...string) bool {
	changed := false
	c.LocalFlags().VisitAll(func(f *pflag.Flag) { changed = changed || f.Changed && !slices.Contains(except, f.Name) })
	return changed
}

// editList applies --<name>, --add-<name>, --remove-<name> (in that order) to cur.
func editList(c *cobra.Command, name string, cur []string) ([]string, bool) {
	fl := c.Flags()
	if !fl.Changed(name) && !fl.Changed("add-"+name) && !fl.Changed("remove-"+name) {
		return nil, false
	}
	out := slices.Clone(cur)
	if fl.Changed(name) {
		out, _ = fl.GetStringSlice(name)
	}
	add, _ := fl.GetStringSlice("add-" + name)
	for _, v := range add {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	rm, _ := fl.GetStringSlice("remove-" + name)
	out = slices.DeleteFunc(out, func(v string) bool { return slices.Contains(rm, v) })
	return out, true
}

// projectChanges turns the changed flags into changes; lists start from old's effective values.
func projectChanges(c *cobra.Command, old *config.Project) ([]change, error) {
	fl := c.Flags()
	var out []change
	for _, s := range []struct{ flag, key string }{
		{"type", "type"}, {"php-version", "php"}, {"webserver", "webserver"},
		{"docroot", "docroot"}, {"nodejs-version", "nodejs"}, {"user", "user"},
		{"varnish-version", "varnish_version"}, {"performance-mode", "performance_mode"},
	} {
		if !fl.Changed(s.flag) {
			continue
		}
		v, _ := fl.GetString(s.flag)
		switch {
		case s.key == "docroot" && (v == "" || v == "."):
			out = append(out, change{key: []string{"docroot"}, value: ""})
		case v == "" && (s.key == "type" || s.key == "php"):
			return nil, fmt.Errorf("--%s cannot be empty", s.flag)
		case v == "":
			out = append(out, change{key: []string{s.key}, del: true})
		default:
			out = append(out, change{key: []string{s.key}, value: v})
		}
	}
	if fl.Changed("container-port") {
		v, _ := fl.GetString("container-port")
		n, err := strconv.Atoi(v)
		switch {
		case v == "":
			out = append(out, change{key: []string{"container_port"}, del: true})
		case err != nil:
			return nil, fmt.Errorf("--container-port %q is not a number", v)
		default:
			out = append(out, change{key: []string{"container_port"}, value: n})
		}
	}
	for _, k := range []string{"varnish", "cron"} {
		if !fl.Changed(k) {
			continue
		}
		v, _ := fl.GetString(k)
		on, err := strconv.ParseBool(v)
		if v != "" && err != nil {
			return nil, fmt.Errorf("--%s %q is not true or false", k, v)
		}
		if on {
			out = append(out, change{key: []string{k}, value: true})
		} else {
			out = append(out, change{key: []string{k}, del: true})
		}
	}
	for _, k := range localKeys {
		flag := strings.ReplaceAll(k, "_", "-")
		if !fl.Changed(flag) {
			continue
		}
		v, _ := fl.GetString(flag)
		want := localDefault(k)
		if v != "" {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return nil, fmt.Errorf("--%s %q is not true or false", flag, v)
			}
			want = b
		}
		out = append(out, change{key: []string{k}, value: want})
	}
	for _, l := range []struct {
		flag, key string
		cur       []string
	}{
		{"domains", "domains", old.Domains}, {"services", "services", old.Services},
		{"php-extensions", "php_extensions", old.PHPExtensions}, {"packages", "packages", old.Packages},
		{"volume-dirs", "volume_dirs", old.VolumeDirs},
	} {
		v, ok := editList(c, l.flag, l.cur)
		switch {
		case !ok:
		case len(v) == 0 && l.key == "services":
			out = append(out, change{key: []string{"services"}, value: []string{}})
		case len(v) == 0:
			out = append(out, change{key: []string{l.key}, del: true})
		default:
			out = append(out, change{key: []string{l.key}, value: v})
		}
	}
	return out, nil
}

// loadProjectForEdit reads the project config with its overrides laid over; a file that only
// fails validation is returned as is, so the command can fix it.
func loadProjectForEdit(root string) (*config.Project, error) {
	p, err := config.LoadProject(root)
	if ve := (*config.ValidationError)(nil); err != nil && !errors.As(err, &ve) {
		return nil, err
	}
	return p, nil
}

// applyProjectConfig writes changes to old's config.yaml when the result, overrides laid over it,
// is valid and differs. A changed key that an override wins over is saved too, with a warning.
// Local keys go to config.local.yaml instead, and are put back if the result is not saved.
func applyProjectConfig(old *config.Project, all []change) (diff []string, p *config.Project, err error) {
	var changes []change
	var restores []func() error
	defer func() {
		if err == nil {
			return
		}
		for i := len(restores) - 1; i >= 0; i-- {
			if rerr := restores[i](); rerr != nil {
				err = errors.Join(err, rerr)
			}
		}
	}()
	for _, c := range all {
		if !slices.Contains(localKeys, c.key[0]) {
			changes = append(changes, c)
			continue
		}
		r, err := setLocal(old.Root, c.key[0], c.value.(bool))
		restores = append(restores, r)
		if err != nil {
			return nil, nil, err
		}
	}
	d, err := config.OpenDoc(config.ProjectPath(old.Root))
	if err != nil {
		return nil, nil, err
	}
	before, err := d.Bytes()
	if err != nil {
		return nil, nil, err
	}
	applyChanges(d, changes)
	data, err := d.Bytes()
	if err != nil {
		return nil, nil, err
	}
	if p, err = config.ParseWithOverrides(old.Root, data); err != nil {
		return nil, nil, fmt.Errorf("not saved: %w", err)
	}
	reg, err := registry.Load()
	if err != nil {
		return nil, nil, err
	}
	if err := reg.Conflict(p); err != nil {
		return nil, nil, fmt.Errorf("not saved: %w", err)
	}
	diff = diffLines(projectValues(old, listForDiff), projectValues(p, listForDiff))
	won, err := config.OverriddenKeys(old.Root)
	if err != nil {
		return nil, nil, err
	}
	var warns []string
	for _, c := range changes {
		if file, ok := won[c.key[0]]; ok && !bytes.Equal(before, data) {
			warns = append(warns, fmt.Sprintf("%s is overridden by .lodev/%s", c.key[0], file))
		}
	}
	if len(diff) == 0 && len(warns) == 0 {
		return nil, p, nil
	}
	if !bytes.Equal(before, data) {
		if err := d.Write(data); err != nil {
			return nil, nil, err
		}
	}
	for _, w := range warns {
		ui.Warn("%s", w)
	}
	return diff, p, nil
}

func projectWarnings(c *cobra.Command, p *config.Project) {
	if c.Flags().Changed("docroot") && p.Docroot != "" {
		if _, err := os.Stat(filepath.Join(p.Root, p.Docroot)); errors.Is(err, os.ErrNotExist) {
			ui.Warn("docroot %s does not exist yet", p.Docroot)
		}
	}
	if c.Flags().Changed("user") && p.User != "" {
		if name := config.SanitizeUser(p.User); name != p.User {
			ui.Warn("user %q will be %s in the container", p.User, name)
		}
	}
}

func newConfigCmd() *cobra.Command {
	c := &cobra.Command{
		Use:           "config",
		Short:         "Show or change the project's .lodev/config.yaml",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(c *cobra.Command, _ []string) error {
			wd, err := os.Getwd()
			if err != nil {
				return err
			}
			root, err := config.FindRoot(wd)
			if err != nil {
				return errors.New(notAProject)
			}
			asJSON, _ := c.Flags().GetBool("json")
			changes := anyFlagChanged(c, "json")
			if asJSON && changes {
				return errors.New("--json only shows the config: run the change without it")
			}
			if !changes {
				p, err := loadProjectForEdit(root)
				if err != nil {
					return err
				}
				files, err := config.OverrideFiles(root)
				if err != nil {
					return err
				}
				names := make([]string, len(files))
				for i, f := range files {
					names[i] = filepath.Base(f)
				}
				if asJSON {
					return printJSON(c.OutOrStdout(), projectJSON(p, names))
				}
				printTable(c.OutOrStdout(), []string{"KEY", "VALUE"}, valueRows(projectValues(p, listForTable)))
				if len(names) > 0 {
					fmt.Fprintln(c.OutOrStdout(), "overrides: "+strings.Join(names, ", "))
				}
				return nil
			}
			return withLock(func() error {
				old, err := loadProjectForEdit(root)
				if err != nil {
					return err
				}
				changes, err := projectChanges(c, old)
				if err != nil {
					return err
				}
				diff, p, err := applyProjectConfig(old, changes)
				if err != nil {
					return err
				}
				hint := "Applies on the next lodev start"
				if status(p.Name) == "running" {
					hint = "Run: lodev restart to apply"
				}
				printDiff(c.OutOrStdout(), diff, hint)
				if len(diff) > 0 {
					projectWarnings(c, p)
				}
				return nil
			})
		},
	}
	f := c.Flags()
	f.BoolP("json", "j", false, "print the values lodev uses as JSON (local keys, overrides and defaults included)")
	f.String("type", "", "laravel | wordpress | magento | php")
	f.String("php-version", "", "PHP version ("+strings.Join(config.SupportedPHP, ", ")+")")
	f.String("webserver", "", `nginx | apache | none ("" = nginx)`)
	f.String("docroot", "", `document root relative to the project; "." or "" for the project root`)
	_ = c.MarkFlagDirname("docroot")
	f.String("container-port", "", `Next.js dev server port, type nextjs only ("" = 3000 for nextjs, 80 otherwise)`)
	f.String("nodejs-version", "", `Node.js version: lts | latest | current | 20 | 20.11 ("" removes Node.js)`)
	f.String("user", "", `shell user in the web container ("" = your host username)`)
	f.String("varnish", "", `put Varnish in front of the web server: true | false ("" = false)`)
	f.String("cron", "", `run cron_jobs (or the type's default job) in the web container: true | false ("" = false)`)
	f.String("varnish-version", "", `Varnish version, e.g. 7.6 or 9.1 ("" = `+config.DefaultVarnishVersion+`)`)
	f.String("performance-mode", "", `bind | none: keep var, generated, node_modules and volume-dirs in Docker volumes ("" = the global value)`)
	for _, k := range localKeys {
		f.String(strings.ReplaceAll(k, "_", "-"), "", "true | false, saved in .lodev/config.local.yaml, not config.yaml ("+k+`; "" = `+strconv.FormatBool(localDefault(k))+")")
	}
	for _, l := range []struct{ name, what string }{
		{"domains", "domains (.<tld>)"}, {"services", "shared services"},
		{"php-extensions", "PHP extensions"}, {"packages", "apt packages"},
		{"volume-dirs", "folders kept in Docker volumes besides the defaults (with performance_mode bind)"},
	} {
		f.StringSlice(l.name, nil, "replace the "+l.what)
		f.StringSlice("add-"+l.name, nil, "add "+l.what)
		f.StringSlice("remove-"+l.name, nil, "remove "+l.what)
	}
	return c
}

// versionedServices and dataServices name the shared services with a version and with data, for flags and rows.
var (
	versionedServices = config.Names(func(s config.Service) bool { return s.DefaultVersion != "" })
	dataServices      = config.Names(func(s config.Service) bool { return s.DataTarget != "" })
)

// globalValues is the effective global config as {key, value} rows.
func globalValues(g *config.Global) [][2]string {
	rows := [][2]string{
		{"ports.http", strconv.Itoa(g.Ports.HTTP)}, {"ports.https", strconv.Itoa(g.Ports.HTTPS)},
		{"ports.dashboard", strconv.Itoa(g.Ports.Dashboard)}, {"ports.mysql", g.Ports.MySQL},
		{"ports.mariadb", g.Ports.MariaDB}, {"ports.mongodb", g.Ports.MongoDB},
	}
	for _, s := range config.Names(nil) {
		rows = append(rows, [2]string{"services." + s, strconv.FormatBool(g.Services[s])})
	}
	for _, s := range versionedServices {
		rows = append(rows, [2]string{"versions." + s, g.Versions[s]})
	}
	rows = append(rows, [2]string{"memory.opensearch", g.Memory.OpenSearch}, [2]string{"memory.elasticsearch", g.Memory.Elasticsearch}, [2]string{"update_check", strconv.FormatBool(g.UpdateCheck)},
		[2]string{"auto_create_db", strconv.FormatBool(g.AutoCreateDB)},
		[2]string{"node_version", g.NodeVersion}, [2]string{"container_timeout", g.ContainerTimeout}, [2]string{"tld", g.TLD},
		[2]string{"use_docker_compose_system", strconv.FormatBool(g.UseDockerComposeSystem)},
		[2]string{"use_docker_buildx_system", strconv.FormatBool(g.UseDockerBuildxSystem)})
	rows = append(rows, [2]string{"performance_mode", g.PerformanceMode}, [2]string{"data_dir", g.DataPath()})
	for _, s := range dataServices {
		rows = append(rows, [2]string{"mount_paths." + s, g.MountPaths[s]})
	}
	return rows
}

// loadGlobalForEdit reads the global config; one that only fails validation is returned as is.
func loadGlobalForEdit() (*config.Global, error) {
	data, err := os.ReadFile(config.GlobalPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	g, err := config.ParseGlobal(data)
	if ve := (*config.ValidationError)(nil); err != nil && !errors.As(err, &ve) {
		return nil, fmt.Errorf("%s: %w", config.GlobalPath(), err)
	}
	return g, nil
}

// applyGlobalConfig writes changes to the global config when the result is valid and differs.
func applyGlobalConfig(old *config.Global, changes []change) (diff []string, g *config.Global, err error) {
	d, err := config.OpenDoc(config.GlobalPath())
	if err != nil {
		return nil, nil, err
	}
	if old.MountVolume {
		// Write out the mount_paths an older lodev's mount_volume: true meant, before the user's changes.
		legacy := []change{{key: []string{"mount_volume"}, del: true}}
		for _, s := range dataServices {
			legacy = append(legacy, change{key: []string{"mount_paths", s}, value: old.MountPaths[s]})
		}
		changes = append(legacy, changes...)
	}
	applyChanges(d, changes)
	data, err := d.Bytes()
	if err != nil {
		return nil, nil, err
	}
	if g, err = config.ParseGlobal(data); err != nil {
		return nil, nil, fmt.Errorf("not saved: %w", err)
	}
	if diff = diffLines(globalValues(old), globalValues(g)); len(diff) == 0 {
		return nil, g, nil
	}
	return diff, g, d.Write(data)
}

// warnProjectsUsing warns about every registered project that uses svc.
func warnProjectsUsing(svc string) error {
	reg, err := registry.Load()
	if err != nil {
		return err
	}
	for _, name := range reg.Names() {
		if p, err := config.LoadProject(reg[name].Path); err == nil && p.Uses(svc) {
			ui.Warn("project %s uses %s", name, svc)
		}
	}
	return nil
}

func checkServices(names []string) error {
	for _, s := range names {
		if !isShared(s) {
			return fmt.Errorf("unknown service %q (allowed: %s)", s, strings.Join(config.Names(nil), ", "))
		}
	}
	return nil
}

// globalChanges turns the changed flags into changes.
func globalChanges(c *cobra.Command) ([]change, error) {
	fl := c.Flags()
	var out []change
	set := func(key []string, flag string, v any) {
		if s, _ := fl.GetString(flag); s == "" {
			out = append(out, change{key: key, del: true})
		} else {
			out = append(out, change{key: key, value: v})
		}
	}
	for _, p := range []string{"http", "https", "dashboard"} {
		flag := p + "-port"
		if !fl.Changed(flag) {
			continue
		}
		v, _ := fl.GetString(flag)
		n, err := strconv.Atoi(v)
		if v != "" && err != nil {
			return nil, fmt.Errorf("--%s %q is not a number", flag, v)
		}
		set([]string{"ports", p}, flag, n)
	}
	for _, p := range []string{"mysql", "mariadb", "mongodb"} {
		if flag := p + "-port"; fl.Changed(flag) {
			v, _ := fl.GetString(flag)
			set([]string{"ports", p}, flag, v)
		}
	}
	for _, s := range versionedServices {
		if flag := s + "-version"; fl.Changed(flag) {
			v, _ := fl.GetString(flag)
			set([]string{"versions", s}, flag, v)
		}
	}
	if fl.Changed("data-dir") {
		v, _ := fl.GetString("data-dir")
		set([]string{"data_dir"}, "data-dir", v)
	}
	for _, s := range dataServices {
		if flag := s + "-mount-path"; fl.Changed(flag) {
			v, _ := fl.GetString(flag)
			set([]string{"mount_paths", s}, flag, v)
		}
	}
	if fl.Changed("container-timeout") {
		v, _ := fl.GetString("container-timeout")
		set([]string{"container_timeout"}, "container-timeout", v)
	}
	if fl.Changed("node-version") {
		v, _ := fl.GetString("node-version")
		set([]string{"node_version"}, "node-version", v)
	}
	if fl.Changed("performance-mode") {
		v, _ := fl.GetString("performance-mode")
		set([]string{"performance_mode"}, "performance-mode", v)
	}
	for _, s := range []string{"opensearch", "elasticsearch"} {
		if flag := s + "-memory"; fl.Changed(flag) {
			v, _ := fl.GetString(flag)
			set([]string{"memory", s}, flag, v)
		}
	}
	for _, k := range []string{"update_check", "auto_create_db", "use_docker_compose_system", "use_docker_buildx_system"} {
		flag := strings.ReplaceAll(k, "_", "-")
		if !fl.Changed(flag) {
			continue
		}
		v, _ := fl.GetString(flag)
		b, err := strconv.ParseBool(v)
		if v != "" && err != nil {
			return nil, fmt.Errorf("--%s %q is not true or false", flag, v)
		}
		set([]string{k}, flag, b)
	}
	on, _ := fl.GetStringSlice("enable-services")
	off, _ := fl.GetStringSlice("disable-services")
	if err := checkServices(append(slices.Clone(on), off...)); err != nil {
		return nil, err
	}
	for _, s := range on {
		if slices.Contains(off, s) {
			return nil, fmt.Errorf("--enable-services and --disable-services both name %s", s)
		}
		out = append(out, change{key: []string{"services", s}, value: true})
	}
	for _, s := range off {
		out = append(out, change{key: []string{"services", s}, value: false})
	}
	return out, nil
}

func newConfigGlobalCmd() *cobra.Command {
	c := &cobra.Command{
		Use:           "config-global",
		Short:         "Show or change the global ~/.lodev/config.yaml",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(c *cobra.Command, _ []string) error {
			if !anyFlagChanged(c) {
				g, err := loadGlobalForEdit()
				if err != nil {
					return err
				}
				printTable(c.OutOrStdout(), []string{"KEY", "VALUE"}, valueRows(globalValues(g)))
				return nil
			}
			fl := c.Flags()
			if fl.Changed("from-tld") && !fl.Changed("tld") {
				return errors.New("--from-tld needs --tld")
			}
			if fl.Changed("tld") { // before any save: a bad --tld must not leave the other flags half-applied
				v, _ := fl.GetString("tld")
				if err := config.CheckTLD(v); err != nil {
					return err
				}
			}
			changes, err := globalChanges(c)
			if err != nil {
				return err
			}
			return withLock(func() error {
				if len(changes) > 0 || !fl.Changed("tld") {
					if err := saveGlobalChanges(c, changes); err != nil {
						return err
					}
				}
				if !fl.Changed("tld") {
					return nil
				}
				// The TLD moves every project, /etc/hosts and running containers, not just the key.
				newTLD, _ := fl.GetString("tld")
				oldTLD, _ := fl.GetString("from-tld")
				if oldTLD == "" {
					g, err := loadGlobalForEdit()
					if err != nil {
						return err
					}
					oldTLD = g.TLD
				}
				return retargetTLD(oldTLD, newTLD, c.OutOrStdout())
			})
		},
	}
	f := c.Flags()
	f.String("http-port", "", `host HTTP port ("" = 80)`)
	f.String("https-port", "", `host HTTPS port ("" = 443)`)
	f.String("dashboard-port", "", `Traefik dashboard port ("" = 10999)`)
	f.String("mysql-port", "", `publish MySQL on this host port ("" = not published)`)
	f.String("mariadb-port", "", `publish MariaDB on this host port ("" = not published)`)
	f.String("mongodb-port", "", `publish MongoDB on this host port ("" = not published)`)
	for _, s := range config.Services {
		if s.DefaultVersion != "" {
			f.String(s.Name+"-version", "", fmt.Sprintf(`%s version, e.g. %s ("" = default)`, s.Name, s.DefaultVersion))
		}
	}
	f.String("container-timeout", "", `how long lodev waits for containers to turn healthy, e.g. 120s or 3m ("" = 120s)`)
	f.String("node-version", "", `Node.js in the web image: lts | latest | current | 26 | 22.11 ("" = 26)`)
	f.String("opensearch-memory", "", `OpenSearch memory limit: 1g | 2g | 3g | 4g ("" = 2g)`)
	f.String("elasticsearch-memory", "", `Elasticsearch memory limit: 1g | 2g | 3g | 4g ("" = 2g)`)
	f.String("update-check", "", `check for new lodev versions: true | false ("" = true)`)
	f.String("auto-create-db", "", `lodev start/restart create the project's database: true | false ("" = true)`)
	f.String("use-docker-compose-system", "", `run the system docker compose instead of lodev's pinned one: true | false ("" = false)`)
	f.String("use-docker-buildx-system", "", `run the system docker buildx instead of lodev's pinned one: true | false ("" = false)`)
	f.String("performance-mode", "", `bind | none: project folders in Docker volumes ("" = bind on macOS, none elsewhere)`)
	f.String("data-dir", "", `folder for project homes and mounted service data ("" = ~/.lodev/data)`)
	_ = c.MarkFlagDirname("data-dir")
	for _, s := range dataServices {
		f.String(s+"-mount-path", "", fmt.Sprintf(`keep %s data in this folder: absolute, ~/..., or relative to data_dir ("" = its Docker volume)`, s))
		_ = c.MarkFlagDirname(s + "-mount-path")
	}
	f.StringSlice("enable-services", nil, "turn shared services on ("+strings.Join(config.Names(nil), ", ")+")")
	f.StringSlice("disable-services", nil, "turn shared services off (data is kept)")
	f.String("tld", "", `TLD for every domain, e.g. test or local; moves all projects, /etc/hosts and running containers`)
	f.String("from-tld", "", "with --tld: the TLD the projects are on now (after editing tld in the file by hand)")
	return c
}

// hostOS is swapped in tests.
var hostOS = runtime.GOOS

// saveGlobalChanges applies the flags other than --tld to ~/.lodev/config.yaml and reports them.
func saveGlobalChanges(c *cobra.Command, changes []change) error {
	old, err := loadGlobalForEdit()
	if err != nil {
		return err
	}
	diff, g, err := applyGlobalConfig(old, changes)
	if err != nil {
		return err
	}
	if g != nil && g.DataPath() != old.DataPath() {
		ui.Warn("data_dir changed: existing data stays in %s", old.DataPath())
	}
	// The new folder is empty, so services up would copy the stale Docker volume into it.
	for _, svc := range dataServices {
		if g != nil && old.MountPath(svc) != "" && g.MountPath(svc) != "" && old.MountPath(svc) != g.MountPath(svc) {
			ui.Warn("%s data folder changed: move %s to %s before `lodev service start`, or %s starts from its old Docker volume",
				svc, old.MountPath(svc), g.MountPath(svc), svc)
		}
	}
	if g != nil && hostOS == "darwin" && g.MountPath("mysql") != "" && g.MountPath("mysql") != old.MountPath("mysql") {
		ui.Warn("MySQL 8 refuses its Docker volume's data on a case-insensitive folder, the macOS default (lower_case_table_names): lodev service start will not copy it into one")
	}
	printDiff(c.OutOrStdout(), diff, "Run: lodev service start to apply")
	if len(diff) == 0 {
		return nil
	}
	off, _ := c.Flags().GetStringSlice("disable-services")
	for _, s := range off {
		if err := warnProjectsUsing(s); err != nil {
			return err
		}
	}
	return nil
}

func init() {
	rootCmd.AddCommand(newConfigCmd(), newConfigGlobalCmd())
}
