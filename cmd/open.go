package cmd

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"lodev/internal/config"
	"lodev/internal/registry"
)

// serviceHosts maps lodev url's service targets to their host name on the TLD.
var serviceHosts = map[string]string{"phpmyadmin": "phpmyadmin", "mailpit": "mailpit", "rabbitmq": "rabbitmq", "mongo-express": "mongo"}

// openTarget is the URL for target: a registered project, a shared service's page, traefik's
// dashboard, or ("" ) the project here. A project wins over a service of the same name.
func openTarget(target string, reg registry.Registry, g *config.Global, here *config.Project) (string, error) {
	p := here
	if target != "" {
		e, ok := reg[target]
		switch {
		case ok:
			lp, err := config.LoadProject(e.Path)
			if err != nil {
				return "", err
			}
			p = lp
		case target == "traefik":
			return "http://localhost:" + strconv.Itoa(g.Ports.Dashboard), nil
		case serviceHosts[target] != "":
			if !g.Services[target] {
				return "", fmt.Errorf("%s is disabled (lodev service enable %s)", target, target)
			}
			return "https://" + serviceHosts[target] + "." + g.TLD, nil
		default:
			return "", fmt.Errorf("unknown target %q (a project from lodev list, or phpmyadmin, mailpit, rabbitmq, mongo-express, traefik)", target)
		}
	}
	if p == nil {
		return "", fmt.Errorf("not in a lodev project: give a project or a service")
	}
	if p.Webserver == "none" || len(p.Domains) == 0 {
		return "", fmt.Errorf("project %s has no web URL (webserver: none)", p.Name)
	}
	return "https://" + p.Domains[0], nil
}

func newURLCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "url [project|phpmyadmin|mailpit|rabbitmq|mongo-express|traefik] [/path]",
		Short: "Print a project's or a shared service's URL, with an optional /path appended",
		Args:  cobra.MaximumNArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			reg, err := registry.Load()
			if err != nil {
				return err
			}
			g, err := config.LoadGlobal()
			if err != nil {
				return err
			}
			here, copyErr := currentProject() // nil outside a project
			var target, path string
			for _, a := range args {
				p := &target
				if strings.HasPrefix(a, "/") {
					p = &path
				}
				if *p != "" {
					return fmt.Errorf("give one target and one /path at most, in any order")
				}
				*p = a
			}
			if target == "" && errors.As(copyErr, new(copyError)) {
				return copyErr
			}
			url, err := openTarget(target, reg, g, here)
			if err != nil {
				return err
			}
			fmt.Fprintln(c.OutOrStdout(), url+path)
			return nil
		},
	}
}

func init() { rootCmd.AddCommand(newURLCmd()) }
