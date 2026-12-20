// Package templates renders lodev's embedded compose and webserver templates.
package templates

import (
	"bytes"
	"embed"
	"maps"
	"slices"
	"strconv"
	"strings"
	"text/template"

	"lodev/internal/config"
)

// FS holds the templates and the files lodev copies as they are (db.cnf, global-config.yaml).
//
//go:embed *.tmpl db.cnf global-config.yaml
var FS embed.FS

var tmpl = template.Must(template.New("").Funcs(template.FuncMap{
	"q": strconv.Quote, // a Go-quoted string is a valid YAML double-quoted scalar
	// dataMount is a data service's data mount: its mount path, else its named volume.
	"dataMount": func(g *config.Global, svc string) string {
		s, _ := config.Lookup(svc)
		if p := g.MountPath(svc); p != "" {
			return strconv.Quote(p + ":" + s.DataTarget)
		}
		return config.DataVolume(svc) + ":" + s.DataTarget
	},
}).ParseFS(FS, "*.tmpl"))

func render(name string, data any) ([]byte, error) {
	var b bytes.Buffer
	if err := tmpl.ExecuteTemplate(&b, name, data); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func SharedCompose(g *config.Global, home string) ([]byte, error) {
	heap, err := config.HeapSize(g.Memory.OpenSearch)
	if err != nil {
		return nil, err
	}
	heapES, err := config.HeapSize(g.Memory.Elasticsearch)
	if err != nil {
		return nil, err
	}
	return render("services-compose.yaml.tmpl", struct {
		G            *config.Global
		Home         string
		Heap, HeapES string
	}{g, home, heap, heapES})
}

// GeneratedMarker is the first line of every lodev-generated file; removing it opts the file out of regeneration.
const GeneratedMarker = "# lodev-generated: delete this line to manage this file yourself"

// customDirs is where each webserver reads user snippets inside the container.
var customDirs = map[string]string{"nginx": "/etc/nginx/custom.d", "apache": "/etc/apache2/custom.d"}

// Volume mounts Subpath of the named Docker volume lodev created on the project folder Dir (relative to the root).
type Volume struct{ Name, Dir, Subpath string }

// Mounts is the web container's web mounts: the host folders and volumes start prepares for it.
type Mounts struct {
	HomeDir string // host folder mounted as /var/lib/lodev/home: caches and histories only
	// GlobalHomeAdditional and ProjectHomeAdditional are copied into the container's home at every start;
	// the project one is start's copy of .lodev/homeadditional, empty when the project has none.
	GlobalHomeAdditional, ProjectHomeAdditional string
	GlobalHooks                                 string // ~/.lodev/hooks: scripts every project runs on its hook events
	// ApacheSnapshot is start's copy of the apache config (webserver.conf, custom.d/), mounted
	// instead of the repo files; empty for nginx, whose config stays mounted from .lodev/.
	ApacheSnapshot string
	Volumes        []Volume
}

type ProjectInput struct {
	Project    *config.Project
	ExtraHosts []string
	CAFile     string
	Image      string
	User       string
	UID, GID   int
	Mounts
	// Env is the project's own variables (config.yaml, then .lodev/.env); they override lodev's.
	Env map[string]string
}

// cacheHome is where the web container mounts the project's web/<name>-web folder.
const cacheHome = "/var/lib/lodev/home"

// webEnv is the web service's KEY=value list: lodev's variables, then Env sorted by key.
// A $ is doubled so compose does not interpolate it.
func webEnv(in ProjectInput) []string {
	p := in.Project
	db := p.DB()
	if db == "" {
		db = "mysql"
	}
	kv := [][2]string{
		{"LODEV_PHP", p.PHP}, {"LODEV_WEBSERVER", p.Webserver}, {"LODEV_USER", in.User},
		{"LODEV_UID", strconv.Itoa(in.UID)}, {"LODEV_GID", strconv.Itoa(in.GID)}, {"LODEV_WORKDIR", p.WorkDir()},
		{"PHP_IDE_CONFIG", "serverName=" + p.IDEServerName()},
		{"DB_HOST", db}, {"DB_PORT", "3306"}, {"DB_DATABASE", p.DBName()}, {"DB_USERNAME", "root"}, {"DB_PASSWORD", "root"},
		{"REDIS_HOST", "redis"}, {"OPENSEARCH_HOST", p.SearchHost()},
		{"MONGODB_URI", "mongodb://root:root@mongodb:27017/?authSource=admin"},
		{"MAIL_HOST", "mailpit"}, {"MAIL_PORT", "1025"},
		{"HISTFILE", cacheHome + "/.bash_history"}, {"MYSQL_HISTFILE", cacheHome + "/.mysql_history"},
		{"COMPOSER_CACHE_DIR", cacheHome + "/.cache/composer"}, {"npm_config_cache", cacheHome + "/.npm"},
		{"YARN_CACHE_FOLDER", cacheHome + "/.cache/yarn"}, {"pnpm_config_store_dir", cacheHome + "/.local/share/pnpm/store"},
	}
	if p.Varnish {
		kv = append(kv, [2]string{"VARNISH_HOST", p.VarnishContainer()})
	}
	if p.OpcacheValidateTimestamps != nil && !*p.OpcacheValidateTimestamps {
		kv = append(kv, [2]string{"LODEV_OPCACHE_VALIDATE", "0"})
	}
	if len(p.CronLines()) > 0 {
		kv = append(kv, [2]string{"LODEV_CRON", "1"})
	}
	if len(p.Daemons()) > 0 {
		kv = append(kv, [2]string{"LODEV_DAEMONS", "1"})
	}
	if p.Type == "nextjs" {
		// The dev server's fetch reaches other projects' https domains, served with lodev's CA.
		kv = append(kv, [2]string{"NODE_EXTRA_CA_CERTS", "/etc/lodev/rootCA.pem"})
		// The healthcheck waits for the Next server on this port, not php-fpm's /phpstatus.
		kv = append(kv, [2]string{"LODEV_NEXTJS_PORT", strconv.Itoa(p.EffectiveContainerPort())})
	}
	if len(p.ExposedHosts()) > 0 {
		for _, e := range slices.SortedFunc(slices.Values(p.WebExtraExposedPorts), func(a, b config.ExposedPort) int { return strings.Compare(a.Name, b.Name) }) {
			kv = append(kv, [2]string{"LODEV_EXPOSED_" + strings.ToUpper(strings.ReplaceAll(e.Name, "-", "_")) + "_URL", "https://" + e.Name + "." + p.Domains[0]})
		}
	}
	if len(in.Volumes) > 0 {
		dirs := make([]string, len(in.Volumes))
		for i, v := range in.Volumes {
			dirs[i] = v.Dir
		}
		kv = append(kv, [2]string{"LODEV_VOLUME_DIRS", strings.Join(dirs, " ")})
	}
	extra := maps.Clone(in.Env)
	for i := range kv {
		if v, ok := extra[kv[i][0]]; ok {
			kv[i][1] = v
			delete(extra, kv[i][0])
		}
	}
	for _, k := range slices.Sorted(maps.Keys(extra)) {
		kv = append(kv, [2]string{k, extra[k]})
	}
	out := make([]string, len(kv))
	for i, e := range kv {
		out[i] = e[0] + "=" + strings.ReplaceAll(e[1], "$", "$$")
	}
	return out
}

func ProjectCompose(in ProjectInput) ([]byte, error) {
	return render("project-compose.yaml.tmpl", struct {
		P          *config.Project
		ExtraHosts []string
		CAFile     string
		Image      string
		User       string
		UID, GID   int
		Mounts
		CustomDir map[string]string
		Env       []string
		Cron      bool
	}{in.Project, in.ExtraHosts, in.CAFile, in.Image, in.User, in.UID, in.GID, in.Mounts, customDirs,
		webEnv(in), len(in.Project.CronLines()) > 0})
}

// DaemonsConf is the supervisor program file for p's web_extra_daemons.
func DaemonsConf(p *config.Project) ([]byte, error) {
	return render("daemons.conf.tmpl", p)
}

// DaemonScript is the shell script supervisor runs for d: cd to its directory, then exec the command line.
// The nextjs one starts with GeneratedMarker (supervisor runs it with bash, so the shebang can follow).
func DaemonScript(p *config.Project, d config.Daemon) []byte {
	marker := ""
	if d.Name == config.NextjsDaemon {
		marker = GeneratedMarker + "\n"
	}
	return []byte(marker + "#!/bin/bash\ncd '" + strings.ReplaceAll(p.DaemonDir(d), "'", `'\''`) + "' || exit 1\nexec " + d.Command + "\n")
}

// WebserverConfig returns the nginx/apache config for p, or nil for webserver none.
func WebserverConfig(p *config.Project) ([]byte, error) {
	var name string
	switch {
	case p.Webserver == "apache":
		name = "apache-vhost.conf.tmpl"
	case p.Webserver == "nginx" && p.Type == "nextjs":
		return render("nginx-nextjs.conf.tmpl", struct{ Port int }{p.EffectiveContainerPort()})
	case p.Webserver == "nginx" && p.Type == "magento":
		name = "nginx-magento.conf.tmpl"
	case p.Webserver == "nginx":
		name = "nginx-default.conf.tmpl"
	default:
		return nil, nil
	}
	root := p.WorkDir()
	if p.Docroot != "" {
		root += "/" + strings.Trim(p.Docroot, "/")
	}
	return render(name, struct{ Root, WorkDir string }{root, p.WorkDir()})
}

// UserPart is one file from .lodev/web-images/, appended to the generated Dockerfile.
type UserPart struct {
	Name    string // path shown in the "# --- Name ---" header
	Content []byte
}

// WebBuildDockerfile renders the per-project web image Dockerfile.
func WebBuildDockerfile(p *config.Project, parts []UserPart) ([]byte, error) {
	var pkgs []string
	for _, e := range p.PHPExtensions {
		pkgs = append(pkgs, "php"+p.PHP+"-"+e)
	}
	pkgs = append(pkgs, p.Packages...)
	type part struct{ Name, Content string }
	ps := make([]part, len(parts))
	for i, u := range parts {
		c := string(u.Content)
		if !strings.HasSuffix(c, "\n") {
			c += "\n"
		}
		ps[i] = part{u.Name, c}
	}
	return render("web-build.Dockerfile.tmpl", struct {
		Base, NodeJS, Packages string
		Parts                  []part
	}{config.PHPImage(p.PHP), p.NodeJS, strings.Join(pkgs, " "), ps})
}

// VarnishVCL is p's default .lodev/varnish.vcl; its first line is GeneratedMarker.
func VarnishVCL(p *config.Project) ([]byte, error) {
	return render("varnish.vcl.tmpl", struct {
		Marker string
		P      *config.Project
	}{GeneratedMarker, p})
}

func TraefikDynamic(certNames []string) ([]byte, error) {
	return render("traefik-dynamic.yaml.tmpl", certNames)
}

// TraefikRoute sends HTTPS requests for Hosts to the backend at URL.
type TraefikRoute struct {
	Name  string
	Hosts []string
	URL   string
}

// Rule is Traefik's router rule matching any of Hosts.
func (r TraefikRoute) Rule() string {
	hs := make([]string, len(r.Hosts))
	for i, h := range r.Hosts {
		hs[i] = "Host(`" + h + "`)"
	}
	return strings.Join(hs, " || ")
}

// TraefikRoutes renders one dynamic-config file holding a router and a service per route.
func TraefikRoutes(rs []TraefikRoute) ([]byte, error) {
	return render("traefik-routes.yaml.tmpl", rs)
}
