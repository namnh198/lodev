package docker

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// stubOutput answers every docker query with reply and records the argv in *got.
func stubOutput(t *testing.T, reply string) *string {
	t.Helper()
	got := new(string)
	old := output
	t.Cleanup(func() { output = old })
	output = func(args ...string) (string, error) { *got = strings.Join(args, " "); return reply, nil }
	return got
}

func TestContainerQueries(t *testing.T) {
	list := map[string]struct {
		query func() ([]string, error)
		argv  string
	}{
		"ProjectContainers":    {func() ([]string, error) { return ProjectContainers("lodev-shop") }, "ps -aq --filter label=com.docker.compose.project=lodev-shop"},
		"RunningWebContainers": {RunningWebContainers, "ps --filter name=^lodev-.*-web$ --format {{.Names}}"},
		"LodevContainers":      {LodevContainers, "ps -a --filter name=^lodev- --format {{.Names}}"},
		"ContainerImages":      {ContainerImages, "ps -a --format {{.Image}}"},
	}
	for name, c := range list {
		got := stubOutput(t, "a1\nb2")
		out, err := c.query()
		if err != nil || !slices.Equal(out, []string{"a1", "b2"}) || *got != c.argv {
			t.Errorf("%s: %v %v, argv %q", name, out, err, *got)
		}
		stubOutput(t, "")
		if out, err := c.query(); err != nil || len(out) != 0 {
			t.Errorf("%s with nothing listed: %v %v", name, out, err)
		}
	}
}

func TestContainerState(t *testing.T) {
	got := stubOutput(t, "exited")
	if s := ContainerState("lodev-shop-web"); s != "exited" || *got != "ps -a --filter name=^lodev-shop-web$ --format {{.State}}" {
		t.Errorf("state %q, argv %q", s, *got)
	}
	output = func(...string) (string, error) { return "", errors.New("Cannot connect to the Docker daemon") }
	if s := ContainerState("lodev-shop-web"); s != "" {
		t.Errorf("docker down: state %q", s)
	}
}

// MariaDB 11 has no mysql client: each database runs its own.
func TestExecSQL(t *testing.T) {
	for db, want := range map[string]string{
		"mysql":   "exec lodev-mysql mysql -uroot -proot -e SELECT 1",
		"mariadb": "exec lodev-mariadb mariadb -uroot -proot -e SELECT 1",
	} {
		got := stubOutput(t, "")
		if err := ExecSQL(db, "SELECT 1"); err != nil || *got != want {
			t.Errorf("%s: argv %q %v", db, *got, err)
		}
	}
	output = func(...string) (string, error) { return "", errors.New("access denied") }
	if err := ExecSQL("mysql", "SELECT 1"); err == nil || err.Error() != "access denied" {
		t.Errorf("err %v", err)
	}
}
