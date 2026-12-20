package config

import (
	"cmp"
	"reflect"
	"strconv"
	"strings"
)

// LocalKeys are kept in .lodev/config.local.yaml (git-ignored), never in the committed config.yaml.
var LocalKeys = []string{"enable_xdebug", "opcache_validate_timestamps"}

// LocalDefault is what a local key means when no file sets it.
func LocalDefault(key string) bool { return key != "enable_xdebug" }

// LocalValue is the merged value of local key.
func (p *Project) LocalValue(key string) bool {
	if key == "enable_xdebug" {
		return p.EnableXdebug
	}
	return p.OpcacheValidates()
}

// OpcacheValidates reports whether opcache.validate_timestamps stays on, PHP's default.
func (p *Project) OpcacheValidates() bool {
	return p.OpcacheValidateTimestamps == nil || *p.OpcacheValidateTimestamps
}

// Effective is the project config lodev uses, in file order; lodev config's table and -j both render it.
type Effective struct {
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
}

// Effective is p's config after its defaults; with g nil, the keys a default fills keep the file's value.
func (p *Project) Effective(g *Global) Effective {
	list := func(l []string) []string { return append([]string{}, l...) } // [], not null
	e := Effective{p.Name, p.Type, p.PHP, p.Webserver, p.Docroot, p.EffectiveContainerPort(), list(p.Domains), list(p.Services),
		p.NodeJS, list(p.PHPExtensions), list(p.Packages), p.User, p.WorkDir(), p.IDEServerName(), p.EnableXdebug,
		p.OpcacheValidates(), p.Varnish, p.VarnishVersion, p.Cron, p.PerformanceMode, list(p.VolumeDirs)}
	if g != nil {
		e.Docroot = cmp.Or(p.Docroot, ".")
		e.NodeJS = cmp.Or(p.NodeJS, g.NodeVersion) // the web image's Node.js unless the project installs its own
		e.User, _ = p.ContainerUser()
		e.PerformanceMode = p.EffectivePerformanceMode(g)
	}
	return e
}

// Rows are e as {json key, value} rows in field order; list renders a list value.
func (e Effective) Rows(list func([]string) string) [][2]string {
	v, t := reflect.ValueOf(e), reflect.TypeOf(e)
	rows := make([][2]string, t.NumField())
	for i := range rows {
		key, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		var s string
		switch f := v.Field(i).Interface().(type) {
		case string:
			s = f
		case int:
			s = strconv.Itoa(f)
		case bool:
			s = strconv.FormatBool(f)
		case []string:
			s = list(f)
		default:
			panic("Effective.Rows: no format for " + key) // a new field type needs a case here
		}
		rows[i] = [2]string{key, s}
	}
	return rows
}
