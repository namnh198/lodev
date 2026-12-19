package cmd

import (
	"bytes"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"lodev/internal/config"
	"lodev/internal/registry"
	"lodev/internal/ui"
)

func TestRenderTable(t *testing.T) {
	out := renderTable([]string{"A", "B"}, [][]string{{"x\ny", "z"}})
	if !strings.Contains(out, "╭") || !strings.Contains(out, "A") || !strings.Contains(out, "z") {
		t.Fatalf("no border/header/cell:\n%s", out)
	}
	lines := strings.Split(out, "\n")
	xi, yi := -1, -1
	for i, l := range lines {
		if strings.Contains(l, "x") && xi < 0 {
			xi = i
		}
		if strings.Contains(l, "y") {
			yi = i
		}
	}
	if xi < 0 || yi <= xi {
		t.Fatalf("multi-line cell not split:\n%s", out)
	}
}

// The table looks as it did when lipgloss drew it: rounded border, bold headers, padded cells,
// multi-line cells, colored cells measured without their color codes.
func TestRenderTableLayout(t *testing.T) {
	restore := ui.ForceColor()
	got := renderTable([]string{"A", "B"}, nil)
	restore()
	if want := "╭───┬───╮\n│ \x1b[1mA\x1b[0m │ \x1b[1mB\x1b[0m │\n├───┼───┤\n╰───┴───╯"; got != want {
		t.Errorf("empty table:\n%q\nwant\n%q", got, want)
	}
	var buf bytes.Buffer
	printTable(&buf, []string{"NAME", "STATUS", "DOMAINS"}, [][]string{
		{"shop", paintStatus("running"), "shop.test\nen.test"},
		{"blog", "stopped", ""},
		{"café", "x", "é"},
	})
	want := `╭──────┬─────────┬───────────╮
│ NAME │ STATUS  │ DOMAINS   │
├──────┼─────────┼───────────┤
│ shop │ running │ shop.test │
│      │         │ en.test   │
│ blog │ stopped │           │
│ café │ x       │ é         │
╰──────┴─────────┴───────────╯
`
	if buf.String() != want {
		t.Errorf("table:\n%s\nwant\n%s", buf.String(), want)
	}
}

func TestListTable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("LODEV_HOME", t.TempDir())
	dir := filepath.Join(home, "sites", "shop")
	p, err := newProjectConfig(dir, "shop", "php", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := config.SaveProject(p); err != nil {
		t.Fatal(err)
	}
	registry.Registry{"shop": {Path: dir, Domains: []string{"shop.test", "en.test"}}}.Save()
	defer func(o func(string) string) { containerState = o }(containerState)
	containerState = func(string) string { return "running" }
	stubServiceStates(t, map[string]string{"traefik": "running", "mysql": "exited"})

	var buf bytes.Buffer
	rootCmd.SetOut(&buf)
	rootCmd.SetArgs([]string{"list"})
	defer func() { rootCmd.SetOut(nil); rootCmd.SetArgs(nil) }()
	if err := rootCmd.Execute(); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, "~/sites/shop") || strings.Contains(out, home) {
		t.Errorf("path not shortened:\n%s", out)
	}
	if strings.Contains(out, "\x1b[") {
		t.Errorf("ANSI codes in non-terminal output:\n%q", out)
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "shop.test") && strings.Contains(l, "en.test") {
			t.Errorf("domains share a line:\n%s", out)
		}
	}
	if !strings.Contains(out, "shop.test") || !strings.Contains(out, "en.test") {
		t.Errorf("domains missing:\n%s", out)
	}
	if strings.Index(out, "URL/PORT") < strings.Index(out, "shop.test") {
		t.Errorf("shared-service table not under the projects:\n%s", out)
	}
	mustContain(t, out, "traefik", "exited")
}

// stubServiceStates answers the shared services' states; nil acts as Docker down.
func stubServiceStates(t *testing.T, states map[string]string) {
	t.Helper()
	old := serviceStates
	t.Cleanup(func() { serviceStates = old })
	serviceStates = func() (map[string]string, error) {
		if states == nil {
			return nil, errors.New("Cannot connect to the Docker daemon")
		}
		return states, nil
	}
}

// service status, alias list, prints the shared-service table alone; with Docker down all show stopped.
func TestServiceStatus(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	stubServiceStates(t, nil)
	for _, args := range [][]string{{"service", "status"}, {"svc", "list"}} {
		var buf bytes.Buffer
		rootCmd.SetOut(&buf)
		err := runRoot(t, args...)
		rootCmd.SetOut(nil)
		if err != nil || strings.Contains(buf.String(), "PATH") {
			t.Errorf("%v: %v\n%s", args, err, buf.String())
		}
		mustContain(t, buf.String(), "URL/PORT", "traefik", "stopped")
	}
}

// list shows a running project in green and a stopped one in red, when stdout gets color.
func TestPaintStatus(t *testing.T) {
	if got := paintStatus("running"); got != "running" {
		t.Errorf("colored without a terminal: %q", got)
	}
	t.Cleanup(ui.ForceColor())
	for status, code := range map[string]string{"running": "\x1b[32m", "stopped": "\x1b[31m", "exited": "\x1b[31m"} {
		if got := paintStatus(status); !strings.HasPrefix(got, code) || !strings.Contains(got, status) {
			t.Errorf("%s: %q", status, got)
		}
	}
	if got := paintStatus("paused"); got != "paused" {
		t.Errorf("paused: %q", got)
	}
}

// The shared-service table: traefik, the enabled services, a disabled one while a project's start
// keeps it up (running, or crash-looping), then the custom ones; a service with no container is stopped.
func TestServiceRows(t *testing.T) {
	g := &config.Global{TLD: "test", Services: map[string]bool{"mysql": true, "redis": true, "mailpit": true, "mongo-express": true, "mongodb": true}}
	g.Ports.Dashboard, g.Ports.MySQL = 10999, "3306"
	states := map[string]string{"traefik": "running", "mysql": "running", "redis": "exited", "mariadb": "running", "rabbitmq": "exited", "elasticsearch": "restarting", "solr": "running"}
	want := [][]string{
		{"traefik", "running", "http://localhost:10999"},
		{"mysql", "running", "127.0.0.1:3306"},
		{"redis", "exited", ""},
		{"mailpit", "stopped", "https://mailpit.test"},
		{"mariadb", "running", ""},
		{"elasticsearch", "restarting", ""},
		{"mongodb", "stopped", ""},
		{"mongo-express", "stopped", "https://mongo.test"},
		{"solr", "running", ""},
	}
	if got := serviceRows(g, states, []string{"solr"}); !reflect.DeepEqual(got, want) {
		t.Errorf("rows:\n%q\nwant\n%q", got, want)
	}
}

// list reads the global config only for the shared services: a broken one hides them, with a warning.
func TestListBrokenGlobalConfig(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	writeFile(t, config.GlobalPath(), "ports:\n  mysql: [\n")
	_, stderr, restore := ui.Capture(false)
	defer restore()
	if err := runRoot(t, "list"); err != nil {
		t.Fatalf("list failed: %v", err)
	}
	mustContain(t, stderr.String(), "shared services not listed")
}
