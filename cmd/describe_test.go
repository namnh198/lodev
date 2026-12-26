package cmd

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"lodev/internal/config"
)

func describeProject(webserver string, services ...string) *config.Project {
	return &config.Project{
		Name: "laravel", Type: "laravel", PHP: "8.4", Webserver: webserver, Docroot: "public",
		Domains: []string{"laravel.test"}, Services: services,
	}
}

func rowNamed(t *testing.T, rows [][]string, name string) []string {
	t.Helper()
	for _, r := range rows {
		if r[0] == name {
			return r
		}
	}
	t.Fatalf("no %q row in %v", name, rows)
	return nil
}

func TestDescribeRows(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	g, _ := config.LoadGlobal()
	g.Ports.MySQL = "3306"
	running := func(string) string { return "running" }

	rows := describeRows(describeProject("nginx", "mysql", "redis"), g, running, nil)
	var names []string
	for _, r := range rows {
		names = append(names, r[0])
	}
	if want := []string{"web", "mysql", "redis", "phpMyAdmin", "Mailpit", "Project URLs"}; !slices.Equal(names, want) {
		t.Fatalf("rows %v", names)
	}
	web := rowNamed(t, rows, "web")
	if web[1] != "OK" || !strings.HasPrefix(web[2], "https://laravel.test") {
		t.Errorf("web %q", web)
	}
	for _, s := range []string{"laravel PHP 8.4", "Server: nginx", "Docroot: 'public'"} {
		if !strings.Contains(web[3], s) {
			t.Errorf("web info %q lacks %q", web[3], s)
		}
	}
	db := rowNamed(t, rows, "mysql")
	if !strings.Contains(db[2], "InDocker: mysql:3306") || !strings.Contains(db[2], "Host: 127.0.0.1:3306") ||
		!strings.Contains(db[3], "mysql:8.0") || !strings.Contains(db[3], "Database: laravel") {
		t.Errorf("mysql %q", db)
	}

	stopped := describeRows(describeProject("nginx", "mysql", "redis"), g, func(string) string { return "" }, nil)
	if s := rowNamed(t, stopped, "web")[1]; s != "stopped" {
		t.Errorf("no container: STAT %q", s)
	}

	maria := describeRows(describeProject("nginx", "mariadb"), g, running, nil)
	if info := rowNamed(t, maria, "mariadb")[3]; !strings.Contains(info, "mariadb:11.4") {
		t.Errorf("mariadb info %q", info)
	}

	cli := describeRows(describeProject("none", "mysql"), g, running, nil)
	for _, r := range cli {
		if r[0] == "Project URLs" || strings.Contains(strings.Join(r, " "), "https://laravel.test") {
			t.Errorf("CLI project shows a URL: %q", r)
		}
	}

	extra := describeRows(describeProject("nginx"), g, running, []serviceInfo{{"adminer", "running", "8080/tcp", "adminer"}})
	ad := rowNamed(t, extra, "adminer")
	if ad[1] != "OK" || !strings.Contains(ad[2], "InDocker: adminer") || ad[3] != "adminer" {
		t.Errorf("adminer %q", ad)
	}
}

func TestDescribeTarget(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	saveProjects(t, []string{"a"}, nil)
	t.Chdir(t.TempDir())
	p, err := describeTarget([]string{"a"})
	if err != nil || p.Name != "a" {
		t.Fatalf("p %v, err %v", p, err)
	}
	if _, err := describeTarget([]string{"nope"}); err == nil || err.Error() != `unknown project "nope" (see lodev list)` {
		t.Fatalf("unknown: %v", err)
	}
}

func TestDescribeMongoDB(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	g, _ := config.LoadGlobal()
	g.Ports.MongoDB = "27017"
	running := func(string) string { return "running" }
	p := describeProject("nginx", "mongodb")
	if rowsHave(describeRows(p, g, running, nil), "Mongo Express") {
		t.Error("Mongo Express row while it is disabled")
	}
	g.Services["mongo-express"] = true
	rows := describeRows(p, g, running, nil)
	m := rowNamed(t, rows, "mongodb")
	for _, s := range []string{"InDocker: mongodb:27017", "Host: 127.0.0.1:27017"} {
		if !strings.Contains(m[2], s) {
			t.Errorf("mongodb port %q lacks %q", m[2], s)
		}
	}
	for _, s := range []string{"mongo:8", "User/Pass: 'root/root'"} {
		if !strings.Contains(m[3], s) {
			t.Errorf("mongodb info %q lacks %q", m[3], s)
		}
	}
	if me := rowNamed(t, rows, "Mongo Express"); me[2] != "https://mongo.test" {
		t.Errorf("Mongo Express %q", me)
	}
}

func TestDescribePerformance(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "package.json"), []byte("{}"), 0o644)
	p := describeProject("nginx")
	p.Type, p.Root = "magento", root
	state := func(string) string { return "" }
	web := func(g *config.Global) string { return rowNamed(t, describeRows(p, g, state, nil), "web")[3] }

	mustContain(t, web(&config.Global{PerformanceMode: "bind"}), "Performance: bind (var, generated, node_modules)")
	mustContain(t, web(&config.Global{PerformanceMode: "none"}), "Performance: none")
}

func rowsHave(rows [][]string, name string) bool {
	for _, r := range rows {
		if r[0] == name {
			return true
		}
	}
	return false
}

// The table, cell by cell, as it was before describe gathered its data in projectDescription.
func TestDescribeRowsExact(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	g, _ := config.LoadGlobal()
	g.Ports.MySQL = "3306"
	g.PerformanceMode = "none"
	p := describeProject("nginx", "mysql", "rabbitmq")
	p.NodeJS, p.User = "20", "dev"
	rows := describeRows(p, g, func(c string) string {
		if c == "lodev-rabbitmq" {
			return ""
		}
		return "running"
	}, []serviceInfo{{"adminer", "exited", "8080/tcp", "adminer"}})
	want := [][]string{
		{"web", "OK", "https://laravel.test\nInDocker: web:80", "laravel PHP 8.4\nServer: nginx\nDocroot: 'public'\nNode.js: 20\nUser: dev\nPerformance: none"},
		{"mysql", "OK", "InDocker: mysql:3306\nHost: 127.0.0.1:3306", "mysql:8.0\nUser/Pass: 'root/root'\nDatabase: laravel"},
		{"rabbitmq", "stopped", "https://rabbitmq.test\nInDocker: rabbitmq:5672", g.Image("rabbitmq") + "\nUser/Pass: 'guest/guest'"},
		{"adminer", "exited", "InDocker: adminer\n8080/tcp", "adminer"},
		{"phpMyAdmin", "", "https://phpmyadmin.test", ""},
		{"Mailpit", "", "https://mailpit.test\nSMTP: mailpit:1025", ""},
		{"Project URLs", "", "https://laravel.test", ""},
	}
	if len(rows) != len(want) {
		t.Fatalf("rows %q", rows)
	}
	for i := range want {
		if !slices.Equal(rows[i], want[i]) {
			t.Errorf("row %d\n got %q\nwant %q", i, rows[i], want[i])
		}
	}
}

// describe and config show one effective config: a project without nodejs gets the global node_version.
func TestDescribeEffectiveNodeJS(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	g, _ := config.LoadGlobal()
	g.NodeVersion = "22"
	p := describeProject("nginx", "mysql")
	if d := describe(p, g, func(string) string { return "" }, nil); d.NodeJS != "22" || d.Docroot != p.Effective(g).Docroot {
		t.Errorf("nodejs %q, docroot %q", d.NodeJS, d.Docroot)
	}
}

// A search engine lodev builds shows the image its container runs, not the image it is built from.
func TestDescribeSearchRunImage(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	g, _ := config.LoadGlobal()
	running := func(string) string { return "running" }
	for svc, want := range map[string]string{"opensearch": "lodev/opensearch:2", "elasticsearch": "lodev/elasticsearch:7.17.28"} {
		p := describeProject("nginx", "mysql", svc)
		var got string
		for _, s := range describe(p, g, running, nil).Services {
			if s.Name == svc {
				got = s.Image
			}
		}
		if got != want {
			t.Errorf("%s image = %q, want %q", svc, got, want)
		}
		mustContain(t, rowNamed(t, describeRows(p, g, running, nil), svc)[3], want)
	}
}

func TestDescribeValkey(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	g, _ := config.LoadGlobal()
	p := describeProject("nginx", "mysql", "valkey")
	row := rowNamed(t, describeRows(p, g, func(string) string { return "running" }, nil), "valkey")
	mustContain(t, strings.Join(row, " "), "valkey:6379", "valkey/valkey:8-alpine")
}

// describe shows the published port, else a direct address of a running database, else how to reach it.
func TestDescribeDBHost(t *testing.T) {
	oldProbe, oldIP := tcpReachable, containerIP
	t.Cleanup(func() { tcpReachable, containerIP = oldProbe, oldIP })
	containerIP = func(string) string { return "" }
	for _, c := range []struct {
		name, port, state string
		up                bool
		host, row         string
	}{
		{"published", "3310", "running", true, "127.0.0.1:3310", "Host: 127.0.0.1:3310"},
		{"direct", "", "running", true, "lodev-mysql.orb.local:3306", "Host: lodev-mysql.orb.local:3306"},
		{"unreachable", "", "running", false, "", "Host: lodev tableplus etc. open it, or set ports.mysql"},
		{"stopped", "", "", true, "", "Host: lodev tableplus etc. open it, or set ports.mysql"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("LODEV_HOME", t.TempDir())
			g, _ := config.LoadGlobal()
			g.Ports.MySQL = c.port
			probed := false
			tcpReachable = func(addr string) bool { probed = true; return c.up && addr == "lodev-mysql.orb.local:3306" }
			state := func(string) string { return c.state }
			p := describeProject("nginx", "mysql")
			if got := describe(p, g, state, nil).Services[1].Host; got != c.host {
				t.Errorf("host %q, want %q", got, c.host)
			}
			if c.state == "" && probed {
				t.Error("probed a stopped database")
			}
			if addr := rowNamed(t, describeRows(p, g, state, nil), "mysql")[2]; !strings.Contains(addr, c.row) {
				t.Errorf("row %q lacks %q", addr, c.row)
			}
		})
	}
}
