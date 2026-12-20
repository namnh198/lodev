package config

import "testing"

// With the global config, the unset keys show what lodev uses; without it, what the file says.
func TestEffectiveDefaults(t *testing.T) {
	old := currentUsername
	t.Cleanup(func() { currentUsername = old })
	currentUsername = func() (string, error) { return "John.Doe", nil }
	p := &Project{Name: "shop", Type: "laravel", PHP: "8.4"}
	g := &Global{PerformanceMode: "none", NodeVersion: "22"}

	e := p.Effective(g)
	if e.Docroot != "." || e.NodeJS != "22" || e.PerformanceMode != "none" || e.User != "john_doe" {
		t.Errorf("effective: docroot %q, nodejs %q, performance_mode %q, user %q", e.Docroot, e.NodeJS, e.PerformanceMode, e.User)
	}
	if f := p.Effective(nil); f.Docroot != "" || f.NodeJS != "" || f.PerformanceMode != "" || f.User != "" {
		t.Errorf("file: docroot %q, nodejs %q, performance_mode %q, user %q", f.Docroot, f.NodeJS, f.PerformanceMode, f.User)
	}

	p.Docroot, p.NodeJS, p.PerformanceMode, p.User = "public", "20", "bind", "dev"
	if e := p.Effective(g); e.Docroot != "public" || e.NodeJS != "20" || e.PerformanceMode != "bind" || e.User != "dev" {
		t.Errorf("set: docroot %q, nodejs %q, performance_mode %q, user %q", e.Docroot, e.NodeJS, e.PerformanceMode, e.User)
	}
}
