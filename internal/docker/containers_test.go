package docker

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"lodev/internal/ui"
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

func TestContainerProjectRoot(t *testing.T) {
	got := stubOutput(t, filepath.Join("sites", "shop", ".lodev"))
	root, err := ContainerProjectRoot("lodev-shop-web")
	if err != nil || root != filepath.Join("sites", "shop") || *got != `inspect -f {{index .Config.Labels "com.docker.compose.project.working_dir"}} lodev-shop-web` {
		t.Errorf("root %q %v, argv %q", root, err, *got)
	}
}

func TestContainerIP(t *testing.T) {
	got := stubOutput(t, "172.18.0.3 ")
	if ip := ContainerIP("lodev-mysql"); ip != "172.18.0.3" || *got != "inspect -f {{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}} lodev-mysql" {
		t.Errorf("ip %q, argv %q", ip, *got)
	}
	output = func(...string) (string, error) { return "", errors.New("No such object") }
	if ip := ContainerIP("lodev-mysql"); ip != "" {
		t.Errorf("missing container: ip %q", ip)
	}
}

// Down needs no compose file: an empty project directory and no .env keep the cwd's out of it.
// A stack with neither containers nor networks left is skipped: compose would only warn.
func TestComposeDown(t *testing.T) {
	oldRun, oldOut := runTo, output
	t.Cleanup(func() { runTo, output = oldRun, oldOut })
	for _, c := range []struct {
		name, ids, nets string
		down            bool
	}{{"containers", "c1", "", true}, {"networks only", "", "n1", true}, {"nothing left", "", "", false}} {
		var runs []string
		runTo = func(w io.Writer, args ...string) error {
			runs = append(runs, strings.Join(args, " "))
			io.WriteString(w, " Container lodev-old-web Removed \n")
			return nil
		}
		output = func(args ...string) (string, error) {
			switch strings.Join(args, " ") {
			case "ps -aq --filter label=com.docker.compose.project=lodev-old":
				return c.ids, nil
			case "network ls -q --filter label=com.docker.compose.project=lodev-old":
				return c.nets, nil
			}
			t.Fatalf("unexpected docker %q", args)
			return "", nil
		}
		_, e, restore := ui.Capture(false)
		if err := ComposeDown("lodev-old"); err != nil {
			t.Fatal(err)
		}
		restore()
		downed := len(runs) == 1 && strings.HasPrefix(runs[0], "compose --progress plain --env-file "+os.DevNull+" --project-directory ") && strings.HasSuffix(runs[0], " -p lodev-old down")
		if downed != c.down || len(runs) > 1 {
			t.Errorf("%s: runs %q", c.name, runs)
		}
		if want := "compose down lodev-old\n Container lodev-old-web Removed \n◇ compose down lodev-old [0s]\n"; c.down && e.String() != want {
			t.Errorf("%s: stderr %q, want %q", c.name, e.String(), want)
		}
	}
}

func TestServiceStates(t *testing.T) {
	got := stubOutput(t, "traefik\trunning\nmysql\texited\n")
	states, err := ServiceStates()
	if err != nil || len(states) != 2 || states["traefik"] != "running" || states["mysql"] != "exited" ||
		*got != `ps -a --filter label=com.docker.compose.project=lodev-services --format {{.Label "com.docker.compose.service"}}\t{{.State}}` {
		t.Errorf("%v %v, argv %q", states, err, *got)
	}
	output = func(...string) (string, error) { return "", errors.New("Cannot connect to the Docker daemon") }
	if _, err := ServiceStates(); err == nil {
		t.Error("docker error dropped")
	}
}

func TestContainerStates(t *testing.T) {
	down := " Container lodev-shop-web Stopping \n Container lodev-shop-web Removed \nContainer lodev-shop-varnish Removed\n Network lodev-shop_default Removed \n"
	// compose up's plain progress: a recreated container ends Started, an unchanged one Running.
	up := " Network lodev-shop_default Created \n Container lodev-shop-web Recreate \n Container lodev-shop-web Recreated \n" +
		" Container lodev-shop-web Starting \n Container lodev-shop-varnish Running \n Container lodev-shop-web Started \n"
	for _, c := range []struct {
		out    string
		states []string
		want   []string
	}{
		{down, []string{"Removed"}, []string{"lodev-shop-web removed", "lodev-shop-varnish removed"}},
		{up, []string{"Started", "Running"}, []string{"lodev-shop-varnish running", "lodev-shop-web started"}},
	} {
		if got := ContainerStates(c.out, c.states...); !slices.Equal(got, c.want) {
			t.Errorf("%v: got %q, want %q", c.states, got, c.want)
		}
	}
}

// ForwardPort reuses a running forwarder, else starts one; a lost start race reuses the winner's.
func TestForwardPort(t *testing.T) {
	old := output
	t.Cleanup(func() { output = old })
	for _, c := range []struct {
		name     string
		running  bool // a forwarder answers docker port before the run
		runErr   error
		wantPort string
		wantErr  string
		wantRun  bool
	}{
		{"running", true, nil, "32768", "", false},
		{"start", false, nil, "32768", "", true},
		{"lost race", false, errors.New(`Conflict. The container name "/lodev-mysql-forward" is already in use`), "32768", "", true},
		{"start fails", false, errors.New("no such image"), "", "no such image", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			started, ran, ports := c.running, false, 0
			output = func(a ...string) (string, error) {
				switch a[0] {
				case "port":
					if a[1] != "lodev-mysql-forward" || a[2] != "3306" {
						t.Errorf("port argv %q", a)
					}
					ports++
					// The race winner's container exists before it starts: its port shows a moment later.
					if started && (c.name != "lost race" || ports > 3) {
						return "127.0.0.1:32768", nil
					}
					return "", errors.New("no such container")
				case "run":
					ran = true
					want := "run -d --rm --name lodev-mysql-forward --network lodev -p 127.0.0.1::3306 --entrypoint sh traefik:v3 -c"
					if got := strings.Join(a[:len(a)-1], " "); got != want || !strings.Contains(a[len(a)-1], "nc -lk -p 3306 -e nc mysql 3306") {
						t.Errorf("run argv %q", a)
					}
					started = c.runErr == nil || c.name == "lost race"
					return "", c.runErr
				}
				t.Fatalf("unexpected docker %q", a)
				return "", nil
			}
			port, err := ForwardPort("mysql")
			if port != c.wantPort || (err == nil) != (c.wantErr == "") || (err != nil && !strings.Contains(err.Error(), c.wantErr)) {
				t.Errorf("port %q err %v, want %q %q", port, err, c.wantPort, c.wantErr)
			}
			if ran != c.wantRun {
				t.Errorf("ran %v, want %v", ran, c.wantRun)
			}
		})
	}
}

func TestRemoveForwarders(t *testing.T) {
	got := stubOutput(t, "")
	RemoveForwarders()
	if *got != "rm -f lodev-mysql-forward lodev-mariadb-forward" {
		t.Errorf("argv %q", *got)
	}
}

// ProjectVolumes maps each labelled volume to its project; dangling ones only when asked.
func TestProjectVolumes(t *testing.T) {
	got := stubOutput(t, "lodev-shop-cached\tshop\nlodev-blog-var\tblog")
	vols, err := ProjectVolumes(false)
	if err != nil || len(vols) != 2 || vols["lodev-shop-cached"] != "shop" || vols["lodev-blog-var"] != "blog" ||
		*got != "volume ls -f label=lodev.project --format {{.Name}}\t{{.Label \"lodev.project\"}}" {
		t.Errorf("%v %v, argv %q", vols, err, *got)
	}
	stubOutput(t, "")
	if vols, err := ProjectVolumes(true); err != nil || len(vols) != 0 {
		t.Errorf("none: %v %v", vols, err)
	}
	got = stubOutput(t, "")
	ProjectVolumes(true)
	if !strings.Contains(*got, "-f dangling=true") {
		t.Errorf("dangling argv %q", *got)
	}
}
