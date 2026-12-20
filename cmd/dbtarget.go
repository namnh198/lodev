package cmd

import (
	"fmt"
	"strconv"
	"strings"

	"lodev/internal/config"
)

// mongoURI is the shared MongoDB's root login (MONGO_INITDB_ROOT_* in the services compose).
const mongoURI = "mongodb://root:root@localhost:27017/?authSource=admin"

// dbTarget is one database in a shared database: mysql, mariadb or mongodb.
type dbTarget struct{ service, db string }

func (t dbTarget) mongo() bool { return t.service == "mongodb" }

// The database queries tests stub; each knows every engine.
var (
	dbExec    = execSQL
	dbEmpty   = databaseEmpty
	dbVersion = serverVersion
)

// execArgs runs cmd in the service container with stdin attached; the SQL password goes in
// the environment so the client prints no "password on the command line" warning into a dump.
func (t dbTarget) execArgs(cmd ...string) []string {
	args := []string{"exec", "-i"}
	if !t.mongo() {
		args = append(args, "-e", "MYSQL_PWD=root")
	}
	return append(append(args, config.ServiceContainer(t.service)), cmd...)
}

// dumpArgs is the dump command; extra (--extra-command) goes before the SQL database name, or
// at the end for MongoDB.
func (t dbTarget) dumpArgs(extra []string) []string {
	opts := []string{"-uroot", "--single-transaction", "--routines", "--triggers", "--events", "--no-tablespaces"}
	switch t.service {
	case "mongodb":
		return t.execArgs(append([]string{"mongodump", "--uri=" + mongoURI, "--db=" + t.db, "--archive"}, extra...)...)
	case "mariadb":
		return t.execArgs(sqlCmd("mariadb-dump", opts, extra, t.db)...)
	}
	return t.execArgs(sqlCmd("mysqldump", opts, extra, t.db)...)
}

func (t dbTarget) restoreArgs(extra []string) []string {
	switch t.service {
	case "mongodb":
		// Any source database lands in t.db; --drop replaces its collections, like a SQL dump's DROP TABLE.
		return t.execArgs(append([]string{"mongorestore", "--uri=" + mongoURI, "--archive", "--drop", "--nsFrom=$db$.$col$", "--nsTo=" + t.db + ".$col$"}, extra...)...)
	case "mariadb":
		return t.execArgs(sqlCmd("mariadb", []string{"-uroot"}, extra, t.db)...) // MariaDB 11 has no mysql client
	}
	return t.execArgs(sqlCmd("mysql", []string{"-uroot"}, extra, t.db)...)
}

// sqlCmd is client opts... extra... db: the clients read options before the database name.
func sqlCmd(client string, opts, extra []string, db string) []string {
	return append(append(append([]string{client}, opts...), extra...), db)
}

// ext is the extension of t's uncompressed dump.
func (t dbTarget) ext() string {
	if t.mongo() {
		return ".archive"
	}
	return ".sql"
}

// create makes t's SQL database if it is missing; MongoDB makes one on its first write.
func (t dbTarget) create() error {
	if t.mongo() {
		return nil
	}
	return dbExec(t, fmt.Sprintf("CREATE DATABASE IF NOT EXISTS `%s`", t.db))
}

// drop removes t's database, its tables or collections with it.
func (t dbTarget) drop() error {
	if t.mongo() {
		_, err := dockerOutput(t.execArgs("mongosh", mongoURI, "--quiet", "--eval",
			fmt.Sprintf("db.getSiblingDB('%s').dropDatabase()", t.db))...)
		return err
	}
	return dbExec(t, dropDBSQL(t.db))
}

// sqlArgs runs t's SQL client as root with opts; the password goes in the environment, like execArgs.
func (t dbTarget) sqlArgs(opts ...string) []string {
	return append([]string{"exec", "-e", "MYSQL_PWD=root", config.ServiceContainer(t.service), t.service, "-uroot"}, opts...)
}

// query is the single value a SQL query on t's server prints.
func (t dbTarget) query(sql string) (string, error) {
	return dockerOutput(t.sqlArgs("-N", "-e", sql)...)
}

// execSQL runs sql as root on t's SQL server (MariaDB 11 has no mysql client: each runs its own).
func execSQL(t dbTarget, sql string) error {
	_, err := dockerOutput(t.sqlArgs("-e", sql)...)
	return err
}

// databaseEmpty reports whether t has no tables (no collections in MongoDB); a database that does
// not exist is empty too.
func databaseEmpty(t dbTarget) (bool, error) {
	args := t.sqlArgs("-N", "-e", "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='"+t.db+"'")
	if t.mongo() {
		args = []string{"exec", config.ServiceContainer(t.service), "mongosh", mongoURI, "--quiet", "--eval",
			"db.getSiblingDB('" + t.db + "').getCollectionNames().length"}
	}
	out, err := dockerOutput(args...)
	if err != nil {
		return false, err
	}
	n, err := strconv.Atoi(out)
	if err != nil {
		return false, fmt.Errorf("count the tables of %s in %s: %q is not a number", t.db, t.service, out)
	}
	return n == 0, nil
}

// serverVersion is the version t's server reports; only MariaDB's -MariaDB-<build> suffix is cut
// (11.4.2-MariaDB-ubu2404 is 11.4.2).
func serverVersion(t dbTarget) (string, error) {
	args := t.sqlArgs("-N", "-e", "SELECT VERSION()")
	if t.mongo() {
		args = []string{"exec", config.ServiceContainer(t.service), "mongosh", mongoURI, "--quiet", "--eval", "db.version()"}
	}
	out, err := dockerOutput(args...)
	if err != nil {
		return "", err
	}
	v, _, _ := strings.Cut(strings.TrimSpace(out), "-MariaDB")
	if v == "" {
		return "", fmt.Errorf("%s gave no version", config.ServiceContainer(t.service))
	}
	return v, nil
}
