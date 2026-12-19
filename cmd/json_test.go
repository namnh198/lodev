package cmd

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"lodev/internal/ui"
)

// runOut runs lodev args and returns what it printed on stdout.
func runOut(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	t.Cleanup(func() { rootCmd.SetOut(nil) })
	err := runRoot(t, args...)
	return out.String(), err
}

// decodeJSON decodes the one JSON value out holds into v, refusing color codes and trailing text.
func decodeJSON(t *testing.T, out string, v any) {
	t.Helper()
	if strings.Contains(out, "\x1b[") {
		t.Fatalf("color codes in JSON output:\n%s", out)
	}
	d := json.NewDecoder(strings.NewReader(out))
	if err := d.Decode(v); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	if d.More() {
		t.Fatalf("more than one JSON value:\n%s", out)
	}
}

type listOutput struct {
	Projects []struct {
		Name    string   `json:"name"`
		Status  string   `json:"status"`
		Type    string   `json:"type"`
		Domains []string `json:"domains"`
		Path    string   `json:"path"`
	} `json:"projects"`
	Services []struct {
		Name    string `json:"name"`
		Status  string `json:"status"`
		Address string `json:"address"`
	} `json:"services"`
}

func TestListJSON(t *testing.T) {
	root := newShop(t)
	register(t, "shop", root)
	gone := filepath.Join(t.TempDir(), "gone")
	register(t, "gone", gone)
	writeGlobalFile(t, "ports:\n  dashboard: 9999\n  mysql: \"3307\"\nservices:\n  mysql: true\n")
	old := serviceStates
	t.Cleanup(func() { serviceStates = old })
	serviceStates = func() (map[string]string, error) { return map[string]string{"traefik": "running"}, nil }
	for _, flag := range []string{"-j", "--json"} {
		out, err := runOut(t, "list", flag)
		if err != nil {
			t.Fatal(err)
		}
		var got listOutput
		decodeJSON(t, out, &got)
		if len(got.Projects) != 2 {
			t.Fatalf("projects %+v", got.Projects)
		}
		g, s := got.Projects[0], got.Projects[1]
		// A CLI-only project has no domains: an empty list, not the table's "CLI" or null.
		if g.Name != "gone" || g.Type != "missing" || g.Path != gone || g.Status != "stopped" || g.Domains == nil || len(g.Domains) != 0 {
			t.Errorf("gone %+v", g)
		}
		if s.Name != "shop" || s.Type != "php" || s.Path != root {
			t.Errorf("shop %+v", s)
		}
		if !slices.ContainsFunc(got.Services, func(v struct {
			Name    string `json:"name"`
			Status  string `json:"status"`
			Address string `json:"address"`
		}) bool {
			return v.Name == "traefik" && v.Status == "running" && v.Address == "http://localhost:9999"
		}) || !strings.Contains(out, `"address": "127.0.0.1:3307"`) {
			t.Errorf("services %+v", got.Services)
		}
	}
}

// With no projects and a broken global config, list -j still prints its object: empty lists, not null.
func TestListJSONEmpty(t *testing.T) {
	newShop(t)
	writeGlobalFile(t, "ports: [\n")
	_, stderr, restore := ui.Capture(false)
	defer restore()
	out, err := runOut(t, "list", "-j")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) != "{\n  \"projects\": [],\n  \"services\": []\n}" {
		t.Errorf("out %q", out)
	}
	mustContain(t, stderr.String(), "warning: shared services not listed:")
}

// Without -j the table is what it always was.
func TestListTableUnchanged(t *testing.T) {
	register(t, "shop", newShop(t))
	out, err := runOut(t, "list")
	if err != nil || !strings.Contains(out, "NAME") || strings.HasPrefix(strings.TrimSpace(out), "{") {
		t.Errorf("table:\n%s %v", out, err)
	}
}

func TestDescribeJSON(t *testing.T) {
	root := newShop(t)
	register(t, "shop", root)
	var got projectDescription
	out, err := runOut(t, "describe", "-j")
	if err != nil {
		t.Fatal(err)
	}
	decodeJSON(t, out, &got)
	if got.Name != "shop" || got.Path != root || got.Type != "php" || got.PHP != "8.3" || !slices.Equal(got.URLs, []string{"https://shop.test"}) {
		t.Errorf("project %+v", got)
	}
	want := []describedService{
		{Name: "web", Status: "stopped", URL: "https://shop.test", InDocker: "web:80"},
		{Name: "mysql", Status: "stopped", InDocker: "mysql:3306", Image: "mysql:8.0", User: "root", Password: "root", Database: "shop"},
	}
	if !slices.Equal(got.Services, want) {
		t.Errorf("services\n got %+v\nwant %+v", got.Services, want)
	}
	if !slices.Contains(got.Tools, describedTool{Name: "Mailpit", URL: "https://mailpit.test", SMTP: "mailpit:1025"}) {
		t.Errorf("tools %+v", got.Tools)
	}
	// Keys are snake_case and a field with nothing in it is still there, so scripts need no guessing.
	for _, k := range []string{`"in_docker": "web:80"`, `"performance_mode": `, `"volume_dirs": [`, `"host": ""`} {
		mustContain(t, out, k)
	}
	// A registered project by name, from any folder.
	t.Chdir(t.TempDir())
	if out, err := runOut(t, "describe", "shop", "--json"); err != nil || !strings.Contains(out, `"name": "shop"`) {
		t.Errorf("describe shop --json: %s %v", out, err)
	}
}

// The first run's setup lines go to stderr, so even the very first list -j prints only JSON on stdout.
func TestFirstRunKeepsStdoutForJSON(t *testing.T) {
	stubSetup(t, true, nil)
	old := firstRun
	t.Cleanup(func() { firstRun = old })
	firstRun = firstRunSetup // TestMain turns it off for every other test
	t.Chdir(t.TempDir())
	o, e, restore := ui.Capture(false)
	defer restore()
	out, err := runOut(t, "list", "-j")
	if err != nil {
		t.Fatal(err)
	}
	decodeJSON(t, out, &listOutput{})
	if o.String() != "" {
		t.Errorf("stdout got setup lines: %q", o.String())
	}
	mustContain(t, e.String(), "First run: setting up lodev in", "Created")
}

// A running project with a service of its own: statuses are Docker's, and its service has ports and image.
func TestDescribeJSONRunningWithExtraService(t *testing.T) {
	root := newShop(t)
	register(t, "shop", root)
	containerState = func(string) string { return "running" }
	dockerOutput = func(a ...string) (string, error) {
		if a[0] == "ps" {
			return "web\trunning\t\tlodev-shop\nadminer\trunning\t0.0.0.0:8080->8080/tcp\tadminer:4", nil
		}
		return "", nil
	}
	out, err := runOut(t, "describe", "-j")
	if err != nil {
		t.Fatal(err)
	}
	var got projectDescription
	decodeJSON(t, out, &got)
	want := []describedService{
		{Name: "web", Status: "running", URL: "https://shop.test", InDocker: "web:80"},
		{Name: "mysql", Status: "running", InDocker: "mysql:3306", Image: "mysql:8.0", User: "root", Password: "root", Database: "shop"},
		{Name: "adminer", Status: "running", InDocker: "adminer", Ports: "0.0.0.0:8080->8080/tcp", Image: "adminer:4"},
	}
	if !slices.Equal(got.Services, want) {
		t.Errorf("services\n got %+v\nwant %+v", got.Services, want)
	}
}
