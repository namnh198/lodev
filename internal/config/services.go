package config

import "slices"

// Pairs are the service pairs: a project uses one member of each, never both.
var Pairs = [][2]string{{"mysql", "mariadb"}, {"opensearch", "elasticsearch"}}

// DefaultServices are the shared services a new project of each type uses.
var DefaultServices = map[string][]string{
	"magento":   {"mysql", "redis", "opensearch"},
	"laravel":   {"mysql", "redis"},
	"wordpress": {"mysql"},
	"php":       {"mysql"},
}

// TypeServices is DefaultServices[typ], taking a pair's second member while g has only that one on.
func TypeServices(typ string, g *Global) []string {
	svcs := slices.Clone(DefaultServices[typ])
	for _, pair := range Pairs {
		if i := slices.Index(svcs, pair[0]); i >= 0 && !g.Services[pair[0]] && g.Services[pair[1]] {
			svcs[i] = pair[1]
		}
	}
	return svcs
}

// SearchHost is the shared search engine p reaches: elasticsearch when p uses it, else opensearch.
func (p *Project) SearchHost() string {
	if p.Uses("elasticsearch") {
		return "elasticsearch"
	}
	return "opensearch"
}

// DBPort is the host port database db publishes ("" for none).
func (g *Global) DBPort(db string) string {
	return map[string]string{"mysql": g.Ports.MySQL, "mariadb": g.Ports.MariaDB}[db]
}

// OtherDB is the other member of database db's pair ("" when db is not mysql or mariadb).
func OtherDB(db string) string { return map[string]string{"mysql": "mariadb", "mariadb": "mysql"}[db] }

// BlockingDB is the database that keeps db off: the other one while it is on and a database publishes a host port.
func (g *Global) BlockingDB(db string) string {
	if other := OtherDB(db); other != "" && g.Services[other] && (g.DBPort(db) != "" || g.DBPort(other) != "") {
		return other
	}
	return ""
}
