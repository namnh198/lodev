package cmd

import (
	"cmp"
	"fmt"
	"net"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"lodev/internal/commands"
	"lodev/internal/config"
	"lodev/internal/registry"
)

// serviceInfo is one of a project's own compose services, as docker ps reports it.
type serviceInfo struct{ Name, State, Ports, Image string }

// sharedPorts are the in-network ports of the shared services describe lists for a project.
var sharedPorts = map[string]string{"mysql": "3306", "mariadb": "3306", "redis": "6379", "opensearch": "9200", "elasticsearch": "9200", "rabbitmq": "5672", "mongodb": "27017"}

func stat(state string) string {
	switch state {
	case "running":
		return "OK"
	case "":
		return "stopped"
	}
	return state
}

// projectDescription is what describe shows about a project: its table and -j both render it.
type projectDescription struct {
	Name            string             `json:"name"`
	Path            string             `json:"path"`
	Type            string             `json:"type"`
	PHP             string             `json:"php"`
	Webserver       string             `json:"webserver"`
	Docroot         string             `json:"docroot"`
	NodeJS          string             `json:"nodejs"`
	User            string             `json:"user"`
	PerformanceMode string             `json:"performance_mode"`
	VolumeDirs      []string           `json:"volume_dirs"`
	URLs            []string           `json:"urls"`
	Services        []describedService `json:"services"`
	Tools           []describedTool    `json:"tools"`
}

// describedService is a container the project uses; an empty field does not apply to it.
type describedService struct {
	Name     string `json:"name"`
	Status   string `json:"status"` // Docker's state, stopped when there is no container
	URL      string `json:"url"`
	InDocker string `json:"in_docker"`
	Host     string `json:"host"`  // its published address on the host
	Ports    string `json:"ports"` // docker ps' ports, for a service of the project's own compose
	Image    string `json:"image"`
	User     string `json:"user"`
	Password string `json:"password"`
	Database string `json:"database"`
}

// describedTool is a shared web tool: phpMyAdmin, Mongo Express, Mailpit.
type describedTool struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	SMTP string `json:"smtp"`
}

// describe gathers what describe shows; state gives a container's Docker state ("" = none).
func describe(p *config.Project, g *config.Global, state func(string) string, extra []serviceInfo) projectDescription {
	status := func(s string) string { return cmp.Or(s, "stopped") }
	d := projectDescription{Name: p.Name, Path: p.Root, Type: p.Type, PHP: p.PHP, Webserver: p.Webserver,
		Docroot: cmp.Or(p.Docroot, "."), NodeJS: p.NodeJS, PerformanceMode: p.EffectivePerformanceMode(g),
		VolumeDirs: []string{}, URLs: []string{}, Services: []describedService{}, Tools: []describedTool{}}
	d.User, _ = p.ContainerUser()
	for _, dir := range p.VolumeDirsFor(g) {
		d.VolumeDirs = append(d.VolumeDirs, dir.Path)
	}
	for _, dom := range p.WebDomains() {
		d.URLs = append(d.URLs, "https://"+dom)
	}

	web := describedService{Name: "web", Status: status(state(p.WebContainer())), InDocker: "web"}
	if len(d.URLs) > 0 {
		web.URL, web.InDocker = d.URLs[0], "web:80"
	}
	d.Services = append(d.Services, web)
	if db := p.DB(); db != "" {
		host, st := "", state(config.ServiceContainer(db))
		if g.DBPort(db) != "" || st == "running" {
			if h, port := dbAddress(g, db); port != "" {
				host = net.JoinHostPort(h, port)
			}
		}
		d.Services = append(d.Services, describedService{Name: db, Status: status(st),
			InDocker: db + ":3306", Host: host, Image: g.Image(db), User: "root", Password: "root", Database: p.DBName()})
	}
	if p.Uses("mongodb") {
		host := ""
		if g.Ports.MongoDB != "" {
			host = "127.0.0.1:" + g.Ports.MongoDB
		}
		d.Services = append(d.Services, describedService{Name: "mongodb", Status: status(state("lodev-mongodb")),
			InDocker: "mongodb:" + sharedPorts["mongodb"], Host: host, Image: g.Image("mongodb"), User: "root", Password: "root"})
	}
	for _, svc := range []string{"redis", "opensearch", "elasticsearch", "rabbitmq"} {
		if !p.Uses(svc) {
			continue
		}
		s := describedService{Name: svc, Status: status(state(config.ServiceContainer(svc))), InDocker: svc + ":" + sharedPorts[svc], Image: g.Image(svc)}
		if svc == "rabbitmq" {
			s.URL, s.User, s.Password = "https://rabbitmq."+g.TLD, "guest", "guest"
		}
		d.Services = append(d.Services, s)
	}
	for _, e := range extra {
		d.Services = append(d.Services, describedService{Name: e.Name, Status: status(e.State), InDocker: e.Name, Ports: e.Ports, Image: e.Image})
	}

	if g.Services["phpmyadmin"] {
		d.Tools = append(d.Tools, describedTool{Name: "phpMyAdmin", URL: "https://phpmyadmin." + g.TLD})
	}
	if g.Services["mongo-express"] {
		d.Tools = append(d.Tools, describedTool{Name: "Mongo Express", URL: "https://mongo." + g.TLD})
	}
	if g.Services["mailpit"] {
		d.Tools = append(d.Tools, describedTool{Name: "Mailpit", URL: "https://mailpit." + g.TLD, SMTP: "mailpit:1025"})
	}
	return d
}

// describeRows builds the SERVICE | STAT | URL/PORT | INFO rows; state gives a container's Docker state ("" = none).
func describeRows(p *config.Project, g *config.Global, state func(string) string, extra []serviceInfo) [][]string {
	d := describe(p, g, state, extra)
	var rows [][]string
	for _, s := range d.Services {
		var addr, info []string
		if s.URL != "" {
			addr = append(addr, s.URL)
		}
		addr = append(addr, "InDocker: "+s.InDocker)
		if s.Host != "" {
			addr = append(addr, "Host: "+s.Host)
		} else if s.Name == "mysql" || s.Name == "mariadb" {
			addr = append(addr, "Host: lodev tableplus etc. open it, or set ports."+s.Name)
		}
		if s.Ports != "" {
			addr = append(addr, s.Ports)
		}
		if s.Name == "web" {
			info = []string{fmt.Sprintf("%s PHP %s", d.Type, d.PHP), "Server: " + d.Webserver, fmt.Sprintf("Docroot: '%s'", d.Docroot)}
			if d.NodeJS != "" {
				info = append(info, "Node.js: "+d.NodeJS)
			}
			perf := d.PerformanceMode
			if len(d.VolumeDirs) > 0 {
				perf += " (" + strings.Join(d.VolumeDirs, ", ") + ")"
			}
			info = append(info, "User: "+d.User, "Performance: "+perf)
		} else {
			info = []string{s.Image}
			if s.User != "" {
				info = append(info, fmt.Sprintf("User/Pass: '%s/%s'", s.User, s.Password))
			}
			if s.Database != "" {
				info = append(info, "Database: "+s.Database)
			}
		}
		rows = append(rows, []string{s.Name, stat(s.Status), strings.Join(addr, "\n"), strings.Join(info, "\n")})
	}
	for _, t := range d.Tools {
		addr := t.URL
		if t.SMTP != "" {
			addr += "\nSMTP: " + t.SMTP
		}
		rows = append(rows, []string{t.Name, "", addr, ""})
	}
	if len(d.URLs) > 0 {
		rows = append(rows, []string{"Project URLs", "", strings.Join(d.URLs, "\n"), ""})
	}
	return rows
}

// projectExtraServices lists the project's compose services other than web, by name.
func projectExtraServices(p *config.Project) ([]serviceInfo, error) {
	out, err := dockerOutput("ps", "-a", "--filter", "label=com.docker.compose.project=lodev-"+p.Name,
		"--format", "{{.Label \"com.docker.compose.service\"}}\t{{.State}}\t{{.Ports}}\t{{.Image}}")
	if err != nil {
		return nil, err
	}
	var svcs []serviceInfo
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 4 || f[0] == "web" {
			continue
		}
		svcs = append(svcs, serviceInfo{f[0], f[1], f[2], f[3]})
	}
	slices.SortFunc(svcs, func(a, b serviceInfo) int { return strings.Compare(a.Name, b.Name) })
	return svcs, nil
}

// describeTarget is the named registry project, or the one in the current folder.
func describeTarget(args []string) (*config.Project, error) {
	if len(args) == 0 {
		return currentProject()
	}
	reg, err := registry.Load()
	if err != nil {
		return nil, err
	}
	e, ok := reg[args[0]]
	if !ok {
		return nil, fmt.Errorf("unknown project %q (see lodev list)", args[0])
	}
	return config.LoadProject(e.Path)
}

func init() {
	var asJSON bool
	c := &cobra.Command{
		Use:     "describe [project]",
		Aliases: []string{"status", "st", "desc"},
		Short:   "Show a project's URLs, services and how to reach them",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			p, err := describeTarget(args)
			if err != nil {
				return err
			}
			g, err := config.LoadGlobal()
			if err != nil {
				return err
			}
			extra, _ := projectExtraServices(p) // Docker down: no extra rows, like the other states
			if asJSON {
				return printJSON(c.OutOrStdout(), describe(p, g, containerState, extra))
			}
			primary := ""
			if d := p.WebDomains(); len(d) > 0 {
				primary = " https://" + d[0]
			}
			w := c.OutOrStdout()
			fmt.Fprintf(w, "Project: %s %s%s\nDocker platform: %s\nRouter: traefik\nlodev version: %s\n",
				p.Name, commands.ShortPath(p.Root), primary, dockerValue("info", "--format", "{{.OperatingSystem}}"), lodevVersion())
			printTable(w, []string{"SERVICE", "STAT", "URL/PORT", "INFO"}, describeRows(p, g, containerState, extra))
			return nil
		},
	}
	c.Flags().BoolVarP(&asJSON, "json", "j", false, "print JSON: the project, its services with their addresses and credentials, and the shared tools")
	rootCmd.AddCommand(c)
}
