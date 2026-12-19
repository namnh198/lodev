package cmd

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"lodev/internal/config"
	"lodev/internal/registry"
)

func TestRestartServices(t *testing.T) {
	root := newShop(t)
	registry.Registry{"shop": {Path: root}}.Save()
	p, err := config.LoadProject(root)
	if err != nil {
		t.Fatal(err)
	}
	// The stored merge predates solr.compose.yml: -s must merge again to see it.
	if err := os.WriteFile(composeFull(p), []byte("services:\n  web: {}\n  worker: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldConfig := composeConfig
	t.Cleanup(func() { composeConfig = oldConfig })
	composeConfig = func(...string) (string, error) { return "services:\n  web: {}\n  worker: {}\n  solr: {}\n", nil }
	calls := stubDocker(t, "")
	restarts := stubStart(t)
	up := "compose --progress plain --env-file /dev/null -p lodev-shop -f " + composeFull(p) + " up -d --force-recreate --no-deps"

	for _, c := range []struct {
		args          []string
		calls, starts []string
		err           string
	}{
		{args: []string{"restart", "-s", "solr"}, calls: []string{up + " solr"}},
		{args: []string{"restart", "-s", "solr,worker"}, calls: []string{up + " solr worker"}},
		{args: []string{"restart", "-s", "solr,web"}, starts: []string{"restart shop"}},
		{args: []string{"restart", "-s", "mysql"}, err: "mysql is a shared service, not one of the project's: restart it with lodev service start"},
		{args: []string{"restart", "-s", "nope"}, err: `unknown service "nope": the project's services are solr, web, worker`},
		{args: []string{"restart", "--all", "-s", "solr"}, err: "if any flags in the group [all service] are set none of the others can be; [all service] were all set"},
	} {
		t.Run(strings.Join(c.args, " "), func(t *testing.T) {
			*calls, *restarts = nil, nil
			err := runRoot(t, c.args...)
			if c.err != "" {
				if err == nil || err.Error() != c.err {
					t.Errorf("err %v", err)
				}
			} else if err != nil {
				t.Error(err)
			}
			if !slices.Equal(*calls, c.calls) || !slices.Equal(*restarts, c.starts) {
				t.Errorf("docker %q restarts %q", *calls, *restarts)
			}
		})
	}

	t.Run("merge fails", func(t *testing.T) {
		composeConfig = func(...string) (string, error) { return "", errors.New("boom") }
		t.Cleanup(func() { composeConfig = func(...string) (string, error) { return "services:\n  solr: {}\n", nil } })
		if err := runRoot(t, "restart", "-s", "solr"); err == nil || err.Error() != "boom (run lodev start first)" {
			t.Errorf("err %v", err)
		}
	})

	t.Run("by name from another folder", func(t *testing.T) {
		*calls = nil
		t.Chdir(t.TempDir())
		if err := runRoot(t, "restart", "shop", "-s", "solr"); err != nil || !slices.Equal(*calls, []string{up + " solr"}) {
			t.Errorf("err %v docker %q", err, *calls)
		}
	})
}
