package config

import "slices"

// Service is a shared service and the fixed facts about it.
type Service struct {
	Name string
	// DefaultVersion is "" for a service without a version setting.
	DefaultVersion string
	// image is the base image and runImage the lodev-built one ("" = runs the base image); %s is the version.
	image, runImage string
	// Port is the in-network port describe shows ("" for none).
	Port string
	// DataTarget is the folder it keeps its data in, in its container ("" for a service without data).
	DataTarget string
	DefaultOn  bool
	// Pair is the other service doing the same job; a project uses one of them, never both.
	Pair string
}

// Services is the shared service catalog, in listing and flag order.
var Services = []Service{
	{Name: "mysql", DefaultVersion: "8.0", image: "mysql:%s", Port: "3306", DataTarget: "/var/lib/mysql", DefaultOn: true, Pair: "mariadb"},
	{Name: "redis", DefaultVersion: "7", image: "redis:%s-alpine", Port: "6379", DataTarget: "/data", DefaultOn: true, Pair: "valkey"},
	{Name: "opensearch", DefaultVersion: "2", image: "opensearchproject/opensearch:%s", runImage: "lodev/opensearch:%s", Port: "9200",
		DataTarget: "/usr/share/opensearch/data", DefaultOn: true, Pair: "elasticsearch"},
	{Name: "mailpit", DefaultOn: true},
	{Name: "phpmyadmin", DefaultOn: true},
	{Name: "rabbitmq", DefaultVersion: "4", image: "rabbitmq:%s-management", Port: "5672", DataTarget: "/var/lib/rabbitmq"},
	{Name: "mariadb", DefaultVersion: "11.4", image: "mariadb:%s", Port: "3306", DataTarget: "/var/lib/mysql", Pair: "mysql"},
	// elasticsearch: Docker Hub has no 7 or 7.17 tag, only full versions.
	{Name: "elasticsearch", DefaultVersion: "7.17.28", image: "elasticsearch:%s", runImage: "lodev/elasticsearch:%s", Port: "9200",
		DataTarget: "/usr/share/elasticsearch/data", Pair: "opensearch"},
	{Name: "valkey", DefaultVersion: "8", image: "valkey/valkey:%s-alpine", Port: "6379", DataTarget: "/data", Pair: "redis"},
	{Name: "mongodb", DefaultVersion: "8", image: "mongo:%s", Port: "27017", DataTarget: "/data/db"},
	{Name: "mongo-express"},
}

// Lookup is the shared service called name.
func Lookup(name string) (Service, bool) {
	i := slices.IndexFunc(Services, func(s Service) bool { return s.Name == name })
	if i < 0 {
		return Service{}, false
	}
	return Services[i], true
}

// Names are the names of the shared services keep accepts (nil keeps all), in catalog order.
func Names(keep func(Service) bool) []string {
	var out []string
	for _, s := range Services {
		if keep == nil || keep(s) {
			out = append(out, s.Name)
		}
	}
	return out
}

func versioned(s Service) bool { return s.DefaultVersion != "" }
func hasData(s Service) bool   { return s.DataTarget != "" }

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
	for i, s := range svcs {
		if svc, _ := Lookup(s); svc.Pair != "" && !g.Services[s] && g.Services[svc.Pair] {
			svcs[i] = svc.Pair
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

// RedisHost is the shared Redis-protocol server p reaches: valkey when p uses it, else redis.
func (p *Project) RedisHost() string {
	if p.Uses("valkey") {
		return "valkey"
	}
	return "redis"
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
