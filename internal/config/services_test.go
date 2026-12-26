package config

import (
	"slices"
	"testing"
)

func TestSearchHost(t *testing.T) {
	for svc, want := range map[string]string{"redis": "opensearch", "opensearch": "opensearch", "elasticsearch": "elasticsearch"} {
		if got := (&Project{Services: []string{svc}}).SearchHost(); got != want {
			t.Errorf("services [%s]: %q, want %q", svc, got, want)
		}
	}
}

func TestRedisHost(t *testing.T) {
	for svc, want := range map[string]string{"mysql": "redis", "redis": "redis", "valkey": "valkey"} {
		if got := (&Project{Services: []string{svc}}).RedisHost(); got != want {
			t.Errorf("services [%s]: %q, want %q", svc, got, want)
		}
	}
}

func TestDBPort(t *testing.T) {
	g := &Global{}
	g.Ports.MySQL, g.Ports.MariaDB = "3306", "3307"
	for db, want := range map[string]string{"mysql": "3306", "mariadb": "3307", "mongodb": ""} {
		if got := g.DBPort(db); got != want {
			t.Errorf("%s: %q, want %q", db, got, want)
		}
	}
}

func TestBlockingDB(t *testing.T) {
	g := &Global{Services: map[string]bool{"mysql": true, "mariadb": false, "redis": true}}
	if got := g.BlockingDB("mariadb"); got != "" {
		t.Errorf("no port published: %q blocks mariadb", got)
	}
	g.Ports.MariaDB = "3307" // either database's port makes the pair exclusive
	for db, want := range map[string]string{"mariadb": "mysql", "mysql": "", "redis": ""} {
		if got := g.BlockingDB(db); got != want {
			t.Errorf("%s: %q, want %q", db, got, want)
		}
	}
}

func TestOtherDB(t *testing.T) {
	for db, want := range map[string]string{"mysql": "mariadb", "mariadb": "mysql", "mongodb": ""} {
		if got := OtherDB(db); got != want {
			t.Errorf("%s: %q, want %q", db, got, want)
		}
	}
}

func TestTypeServices(t *testing.T) {
	on := func(svcs ...string) *Global {
		g := &Global{Services: map[string]bool{}}
		for _, s := range svcs {
			g.Services[s] = true
		}
		return g
	}
	cases := []struct {
		typ  string
		g    *Global
		want []string
	}{
		{"magento", on("mysql", "opensearch"), []string{"mysql", "redis", "opensearch"}},
		{"magento", on("mariadb", "elasticsearch"), []string{"mariadb", "redis", "elasticsearch"}},
		{"magento", on("mysql", "valkey", "opensearch"), []string{"mysql", "valkey", "opensearch"}},
		{"laravel", on("mysql", "redis", "valkey"), []string{"mysql", "redis"}},
		{"magento", on("mysql", "mariadb", "opensearch", "elasticsearch"), []string{"mysql", "redis", "opensearch"}}, // the first stays while on
		{"magento", on(), []string{"mysql", "redis", "opensearch"}},                                                  // the second only when on
		{"wordpress", on("mariadb"), []string{"mariadb"}},
		{"nextjs", on("mariadb"), nil},
	}
	for _, c := range cases {
		if got := TypeServices(c.typ, c.g); !slices.Equal(got, c.want) {
			t.Errorf("%s %v: %v, want %v", c.typ, c.g.Services, got, c.want)
		}
	}
	if !slices.Equal(DefaultServices["magento"], []string{"mysql", "redis", "opensearch"}) {
		t.Errorf("TypeServices changed DefaultServices: %v", DefaultServices["magento"])
	}
}
