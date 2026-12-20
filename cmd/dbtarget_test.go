package cmd

import (
	"errors"
	"strings"
	"testing"
)

// stubOutput records dockerOutput's argv and replies reply.
func stubOutput(t *testing.T, reply string) *string {
	t.Helper()
	got := new(string)
	old := dockerOutput
	t.Cleanup(func() { dockerOutput = old })
	dockerOutput = func(args ...string) (string, error) { *got = strings.Join(args, " "); return reply, nil }
	return got
}

// MariaDB 11 has no mysql client: each database runs its own.
func TestDBExecSQL(t *testing.T) {
	for db, want := range map[string]string{
		"mysql":   "exec -e MYSQL_PWD=root lodev-mysql mysql -uroot -e SELECT 1",
		"mariadb": "exec -e MYSQL_PWD=root lodev-mariadb mariadb -uroot -e SELECT 1",
	} {
		got := stubOutput(t, "")
		if err := execSQL(dbTarget{db, ""}, "SELECT 1"); err != nil || *got != want {
			t.Errorf("%s: argv %q %v", db, *got, err)
		}
	}
	dockerOutput = func(...string) (string, error) { return "", errors.New("access denied") }
	if err := execSQL(dbTarget{"mysql", ""}, "SELECT 1"); err == nil || err.Error() != "access denied" {
		t.Errorf("err %v", err)
	}
}

// A database is empty when it has no tables (SQL) or no collections (MongoDB); a missing one counts 0 too.
func TestDBTargetEmpty(t *testing.T) {
	for _, c := range []struct {
		service, reply, argv string
		empty                bool
	}{
		{"mysql", "0", "exec -e MYSQL_PWD=root lodev-mysql mysql -uroot -N -e SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='shop'", true},
		{"mariadb", "12", "exec -e MYSQL_PWD=root lodev-mariadb mariadb -uroot -N -e SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='shop'", false},
		{"mongodb", "0", "exec lodev-mongodb mongosh mongodb://root:root@localhost:27017/?authSource=admin --quiet --eval db.getSiblingDB('shop').getCollectionNames().length", true},
		{"mongodb", "3", "exec lodev-mongodb mongosh mongodb://root:root@localhost:27017/?authSource=admin --quiet --eval db.getSiblingDB('shop').getCollectionNames().length", false},
	} {
		got := stubOutput(t, c.reply)
		if empty, err := databaseEmpty(dbTarget{c.service, "shop"}); err != nil || empty != c.empty || *got != c.argv {
			t.Errorf("%s %s: %v %v, argv %q", c.service, c.reply, empty, err, *got)
		}
	}
	stubOutput(t, "Warning: something")
	if _, err := databaseEmpty(dbTarget{"mysql", "shop"}); err == nil {
		t.Error("a reply that is not a count must be an error, not a guess")
	}
	dockerOutput = func(...string) (string, error) { return "", errors.New("access denied") }
	if _, err := databaseEmpty(dbTarget{"mysql", "shop"}); err == nil || err.Error() != "access denied" {
		t.Errorf("err %v", err)
	}
}

// serverVersion keeps the version the server reports, cutting only MariaDB's -MariaDB-<build> suffix.
func TestDBTargetVersion(t *testing.T) {
	for _, c := range []struct{ service, reply, argv, want string }{
		{"mysql", "8.0.36-28\n", "exec -e MYSQL_PWD=root lodev-mysql mysql -uroot -N -e SELECT VERSION()", "8.0.36-28"},
		{"mariadb", "11.4.2-MariaDB-ubu2404\n", "exec -e MYSQL_PWD=root lodev-mariadb mariadb -uroot -N -e SELECT VERSION()", "11.4.2"},
		{"mongodb", "8.0.4\n", "exec lodev-mongodb mongosh mongodb://root:root@localhost:27017/?authSource=admin --quiet --eval db.version()", "8.0.4"},
	} {
		got := stubOutput(t, c.reply)
		if v, err := serverVersion(dbTarget{c.service, ""}); err != nil || v != c.want || *got != c.argv {
			t.Errorf("%s %q: %q %v, argv %q", c.service, c.reply, v, err, *got)
		}
	}
	stubOutput(t, "  \n")
	if _, err := serverVersion(dbTarget{"mysql", ""}); err == nil || err.Error() != "lodev-mysql gave no version" {
		t.Errorf("empty reply: %v", err)
	}
	dockerOutput = func(...string) (string, error) { return "", errors.New("access denied") }
	if _, err := serverVersion(dbTarget{"mysql", ""}); err == nil || err.Error() != "access denied" {
		t.Errorf("err %v", err)
	}
}

// Every SQL call passes the root password in the environment, never on the command line.
func TestDBTargetQuery(t *testing.T) {
	got := stubOutput(t, "opensearch")
	v, err := dbTarget{"mariadb", "shop"}.query("SELECT 1")
	if err != nil || v != "opensearch" || *got != "exec -e MYSQL_PWD=root lodev-mariadb mariadb -uroot -N -e SELECT 1" {
		t.Errorf("%q %v, argv %q", v, err, *got)
	}
}
