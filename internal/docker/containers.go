package docker

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"lodev/internal/config"
	"lodev/internal/ui"
)

// output is Output, swapped in tests.
var output = Output

// ProjectContainers is the IDs of composeProject's containers (lodev-<name>), running or not.
func ProjectContainers(composeProject string) ([]string, error) {
	return fields(output("ps", "-aq", "--filter", "label=com.docker.compose.project="+composeProject))
}

// ContainerState is name's Docker state, or "" when it does not exist (or Docker is down).
func ContainerState(name string) string {
	out, _ := output("ps", "-a", "--filter", "name=^"+name+"$", "--format", "{{.State}}")
	return out
}

// RunningWebContainers is the names of the running project web containers.
func RunningWebContainers() ([]string, error) {
	return fields(output("ps", "--filter", "name=^lodev-.*-web$", "--format", "{{.Names}}"))
}

// LodevContainers is the names of every lodev container, running or not.
func LodevContainers() ([]string, error) {
	return fields(output("ps", "-a", "--filter", "name=^lodev-", "--format", "{{.Names}}"))
}

// ContainerImages is the image of every container, running or not, as docker ps names it.
func ContainerImages() ([]string, error) {
	return fields(output("ps", "-a", "--format", "{{.Image}}"))
}

// ServiceStates maps each shared-stack (lodev-services) compose service with a container to its state.
func ServiceStates() (map[string]string, error) {
	out, err := output("ps", "-a", "--filter", "label=com.docker.compose.project=lodev-services", "--format", `{{.Label "com.docker.compose.service"}}\t{{.State}}`)
	if err != nil {
		return nil, err
	}
	states := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		if svc, st, ok := strings.Cut(l, "\t"); ok {
			states[svc] = st
		}
	}
	return states, nil
}

// ContainerIP is name's first network IP, or "" when it has none (or does not exist).
func ContainerIP(name string) string {
	out, _ := output("inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}", name)
	ip, _, _ := strings.Cut(strings.TrimSpace(out), " ")
	return ip
}

// forwarderScript relays 3306 to database %[1]s and exits after 30 minutes with no established
// connection on 3306 (state 01, port 0CEA in /proc/net/tcp); BusyBox nc in traefik's image does the relay.
const forwarderScript = `nc -lk -p 3306 -e nc %[1]s 3306 &
idle=0
while sleep 10; do
  if awk '$4=="01" && ($2 ~ /:0CEA$/ || $3 ~ /:0CEA$/) {f=1} END {exit !f}' /proc/net/tcp /proc/net/tcp6 2>/dev/null
  then idle=0; else idle=$((idle+10)); fi
  [ "$idle" -ge 1800 ] && exit 0
done`

func forwarderName(db string) string { return config.ServiceContainer(db) + "-forward" }

// ForwardPort is the 127.0.0.1 port of shared database db's forwarder, started when none runs.
func ForwardPort(db string) (string, error) {
	name := forwarderName(db)
	if port, err := forwardedPort(name); err == nil {
		return port, nil
	}
	_, runErr := output("run", "-d", "--rm", "--name", name, "--network", "lodev", "-p", "127.0.0.1::3306",
		"--entrypoint", "sh", "traefik:v3", "-c", fmt.Sprintf(forwarderScript, db))
	port, err := forwardedPort(name)
	// A concurrent start won the name: its container exists before it starts, so wait for its port.
	for i := 0; err != nil && runErr != nil && strings.Contains(runErr.Error(), "is already in use") && i < 30; i++ {
		time.Sleep(100 * time.Millisecond)
		port, err = forwardedPort(name)
	}
	if err != nil && runErr != nil {
		return "", runErr
	}
	return port, err
}

func forwardedPort(name string) (string, error) {
	out, err := output("port", name, "3306")
	if err != nil {
		return "", err
	}
	first, _, _ := strings.Cut(out, "\n")
	_, port, err := net.SplitHostPort(strings.TrimSpace(first))
	return port, err
}

// RemoveForwarders removes the database forwarders; a missing one is not an error.
func RemoveForwarders() {
	_, _ = output("rm", "-f", forwarderName("mysql"), forwarderName("mariadb"))
}

// ExecSQL runs sql as root in the shared database db ("mysql" or "mariadb"; MariaDB 11 has no mysql client).
func ExecSQL(db, sql string) error {
	_, err := output("exec", config.ServiceContainer(db), db, "-uroot", "-proot", "-e", sql)
	return err
}

// MongoURI is the shared MongoDB's root login (MONGO_INITDB_ROOT_* in the services compose).
const MongoURI = "mongodb://root:root@localhost:27017/?authSource=admin"

// DBEmpty reports whether name in the shared database service has no tables (no collections in
// MongoDB); a database that does not exist is empty too.
func DBEmpty(service, name string) (bool, error) {
	args := []string{"exec", config.ServiceContainer(service), service, "-uroot", "-proot", "-N", "-e",
		"SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='" + name + "'"}
	if service == "mongodb" {
		args = []string{"exec", config.ServiceContainer(service), "mongosh", MongoURI, "--quiet", "--eval",
			"db.getSiblingDB('" + name + "').getCollectionNames().length"}
	}
	out, err := output(args...)
	if err != nil {
		return false, err
	}
	n, err := strconv.Atoi(out)
	if err != nil {
		return false, fmt.Errorf("count the tables of %s in %s: %q is not a number", name, service, out)
	}
	return n == 0, nil
}

// DBVersion is the server version of the shared database service, as it reports it; only
// MariaDB's -MariaDB-<build> suffix is cut (11.4.2-MariaDB-ubu2404 is 11.4.2).
func DBVersion(service string) (string, error) {
	args := []string{"exec", config.ServiceContainer(service), service, "-uroot", "-proot", "-N", "-e", "SELECT VERSION()"}
	if service == "mongodb" {
		args = []string{"exec", config.ServiceContainer(service), "mongosh", MongoURI, "--quiet", "--eval", "db.version()"}
	}
	out, err := output(args...)
	if err != nil {
		return "", err
	}
	v, _, _ := strings.Cut(strings.TrimSpace(out), "-MariaDB")
	if v == "" {
		return "", fmt.Errorf("%s gave no version", config.ServiceContainer(service))
	}
	return v, nil
}

// ComposeDown takes composeProject down by name; without -f compose reads the cwd's compose.yaml and .env, so it runs in an empty dir.
func ComposeDown(composeProject string) error {
	ids, err := ProjectContainers(composeProject)
	if err != nil {
		return err
	}
	nets, err := output("network", "ls", "-q", "--filter", "label=com.docker.compose.project="+composeProject)
	if err != nil {
		return err
	}
	if len(ids) == 0 && strings.TrimSpace(nets) == "" { // compose would only warn "No resource found to remove"
		return nil
	}
	dir, err := os.MkdirTemp("", "lodev-down-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	s := ui.Stream("compose down " + composeProject)
	var out bytes.Buffer
	err = runTo(io.MultiWriter(s, &out), "compose", "--progress", "plain", "--env-file", os.DevNull, "--project-directory", dir, "-p", composeProject, "down")
	s.End(err, ContainerStates(out.String(), "Removed")...)
	return err
}

// ContainerStates is "<name> <state>" for each "Container <name> <State>" line of compose's plain
// progress whose State is one of states.
func ContainerStates(out string, states ...string) []string {
	var names []string
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) == 3 && f[0] == "Container" && slices.Contains(states, f[2]) {
			names = append(names, f[1]+" "+strings.ToLower(f[2]))
		}
	}
	return names
}

func fields(out string, err error) ([]string, error) {
	if err != nil {
		return nil, err
	}
	return strings.Fields(out), nil
}
