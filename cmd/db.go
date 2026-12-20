package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"lodev/internal/compress"
	"lodev/internal/config"
	"lodev/internal/docker"
	"lodev/internal/ui"
)

var dbServices = []string{"mysql", "mariadb", "mongodb"}

// dbNameRe is what lodev puts between backticks in SQL and passes to the clients without escaping:
// no leading - (mysqldump would read -A as an option), no $ (invalid in MongoDB).
var dbNameRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]*$`)

const mongoURI = "--uri=" + docker.MongoURI

type dbTarget struct{ service, db string }

// dbTargetFor picks the service (-s, else the project's database) and the database (--db-name or
// the argument, else the project's).
func dbTargetFor(args []string, service, name string) (dbTarget, error) {
	p, _ := currentProject() // nil outside a project
	if service == "" {
		switch {
		case p != nil && p.DB() != "":
			service = p.DB()
		case p != nil && p.Uses("mongodb"):
			service = "mongodb"
		default:
			service = "mysql"
		}
	}
	if !slices.Contains(dbServices, service) {
		return dbTarget{}, fmt.Errorf("--service %q: use one of %s", service, strings.Join(dbServices, ", "))
	}
	t := dbTarget{service: service}
	given := name != ""
	if len(args) > 0 {
		if name != "" && name != args[0] {
			return dbTarget{}, fmt.Errorf("the database is %q as an argument and %q with --db-name; give one", args[0], name)
		}
		name, given = args[0], true
	}
	switch {
	case given:
		if !dbNameRe.MatchString(name) {
			return dbTarget{}, fmt.Errorf("database name %q: use A-Z a-z 0-9 _ - (not first)", name)
		}
		t.db = name
	case p != nil:
		t.db = p.DBName()
	default:
		return dbTarget{}, errors.New("give the database name (not in a lodev project)")
	}
	return t, nil
}

// dbExecArgs runs cmd in the service container with stdin attached; the SQL password goes in
// the environment so the client prints no "password on the command line" warning into a dump.
func dbExecArgs(t dbTarget, cmd ...string) []string {
	args := []string{"exec", "-i"}
	if t.service != "mongodb" {
		args = append(args, "-e", "MYSQL_PWD=root")
	}
	return append(append(args, config.ServiceContainer(t.service)), cmd...)
}

// dbDumpArgs is the dump command; extra (--extra-command) goes before the SQL database name, or
// at the end for MongoDB.
func dbDumpArgs(t dbTarget, extra []string) []string {
	opts := []string{"-uroot", "--single-transaction", "--routines", "--triggers", "--events", "--no-tablespaces"}
	switch t.service {
	case "mongodb":
		return dbExecArgs(t, append([]string{"mongodump", mongoURI, "--db=" + t.db, "--archive"}, extra...)...)
	case "mariadb":
		return dbExecArgs(t, sqlCmd("mariadb-dump", opts, extra, t.db)...)
	}
	return dbExecArgs(t, sqlCmd("mysqldump", opts, extra, t.db)...)
}

func dbRestoreArgs(t dbTarget, extra []string) []string {
	switch t.service {
	case "mongodb":
		// Any source database lands in t.db; --drop replaces its collections, like a SQL dump's DROP TABLE.
		return dbExecArgs(t, append([]string{"mongorestore", mongoURI, "--archive", "--drop", "--nsFrom=$db$.$col$", "--nsTo=" + t.db + ".$col$"}, extra...)...)
	case "mariadb":
		return dbExecArgs(t, sqlCmd("mariadb", []string{"-uroot"}, extra, t.db)...) // MariaDB 11 has no mysql client
	}
	return dbExecArgs(t, sqlCmd("mysql", []string{"-uroot"}, extra, t.db)...)
}

// sqlCmd is client opts... extra... db: the clients read options before the database name.
func sqlCmd(client string, opts, extra []string, db string) []string {
	return append(append(append([]string{client}, opts...), extra...), db)
}

// splitArgs splits --extra-command like a shell: words split on whitespace; '...' is literal;
// "..." keeps spaces and takes \" and \\ escapes; \ outside quotes escapes the next character.
// Nothing is expanded or run: the words reach the client as arguments.
func splitArgs(s string) ([]string, error) {
	var out []string
	var w strings.Builder
	inWord := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n':
			if inWord {
				out, inWord = append(out, w.String()), false
				w.Reset()
			}
			continue
		case c == '\\':
			if i++; i == len(s) {
				return nil, errors.New("--extra-command: trailing backslash")
			}
			w.WriteByte(s[i])
		case c == '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return nil, errors.New("--extra-command: unclosed quote")
			}
			w.WriteString(s[i+1 : i+1+j])
			i += j + 1
		case c == '"':
			for i++; ; i++ {
				if i == len(s) {
					return nil, errors.New("--extra-command: unclosed quote")
				}
				if s[i] == '"' {
					break
				}
				if s[i] == '\\' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\') {
					i++
				}
				w.WriteByte(s[i])
			}
		default:
			w.WriteByte(c)
		}
		inWord = true
	}
	if inWord {
		out = append(out, w.String())
	}
	return out, nil
}

func dbDefaultFile(t dbTarget, format string, now time.Time) string {
	ext := ".sql"
	if t.service == "mongodb" {
		ext = ".archive"
	}
	if format != "" {
		ext += "." + format
	}
	return t.db + "-" + now.Format("20060102-150405") + ext
}

// dumpTo streams t's dump to w, compressed as format ("", "gz" or "zst"). Shared by db-export and snapshot.
func dumpTo(t dbTarget, w io.Writer, format string, extra []string) error {
	zw, err := compress.Writer(w, format)
	if err != nil {
		return err
	}
	s := ui.Stream(fmt.Sprintf("dump %s (%s)", t.db, t.service))
	err = dockerStream(dbDumpArgs(t, extra), nil, zw, s)
	s.End(err)
	if err != nil {
		return err
	}
	return zw.Close()
}

// restoreFrom loads a plain, gzip or zstd dump into t in a stream block. Shared by db-import and snapshot.
func restoreFrom(t dbTarget, r io.Reader, extra []string) error {
	s := ui.Stream(fmt.Sprintf("import %s (%s)", t.db, t.service))
	err := restoreTo(t, r, extra, s)
	s.End(err)
	return err
}

// restoreTo loads a plain, gzip or zstd dump into t, creating the SQL database first; the client's
// stderr goes to errOut.
func restoreTo(t dbTarget, r io.Reader, extra []string, errOut io.Writer) error {
	zr, err := compress.Reader(r)
	if err != nil {
		return err
	}
	defer zr.Close()
	r = zr
	if t.service != "mongodb" {
		if err := dbExec(t.service, fmt.Sprintf("CREATE DATABASE IF NOT EXISTS `%s`", t.db)); err != nil {
			return err
		}
	}
	return dockerStream(dbRestoreArgs(t, extra), r, nil, errOut)
}

// dbFlags reads -s and -c and resolves the target, checking its container runs.
func dbFlags(c *cobra.Command, args []string) (dbTarget, string, error) {
	service, _ := c.Flags().GetString("service")
	format, _ := c.Flags().GetString("compress")
	if format != "" && !slices.Contains(compress.Formats, format) { // before db-export creates the file
		return dbTarget{}, "", fmt.Errorf("--compress %q: use gz or zst", format)
	}
	name, _ := c.Flags().GetString("db-name")
	t, err := dbTargetFor(args, service, name)
	if err != nil {
		return dbTarget{}, "", err
	}
	if !containerRunning(config.ServiceContainer(t.service)) {
		return dbTarget{}, "", fmt.Errorf("%s is not running (lodev service enable %s)", config.ServiceContainer(t.service), t.service)
	}
	return t, format, nil
}

func dbCmd(use, short string, run func(c *cobra.Command, t dbTarget, format string, file string, extra []string) error) *cobra.Command {
	c := &cobra.Command{
		Use:   use + " [database]",
		Short: short,
		Args:  cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			// Before Docker or the dump file: a bad quote must not leave an empty file behind.
			var extra []string
			opts, _ := c.Flags().GetStringArray("extra-command")
			for _, o := range opts {
				words, err := splitArgs(o)
				if err != nil {
					return err
				}
				extra = append(extra, words...)
			}
			t, format, err := dbFlags(c, args)
			if err != nil {
				return err
			}
			file, _ := c.Flags().GetString("file")
			return run(c, t, format, file, extra)
		},
	}
	c.Flags().StringP("service", "s", "", "mysql | mariadb | mongodb (default: the project's database)")
	c.Flags().StringP("db-name", "n", "", "the database (default: the project's); same as the [database] argument")
	c.Flags().StringP("compress", "c", "", "gz or zst: compress the dump with gzip or zstd (import detects either by itself)")
	c.Flags().StringP("file", "f", "", "dump file; - for stdout/stdin")
	c.Flags().StringArrayP("extra-command", "e", nil, `more options for the dump/restore client, split like a shell (e.g. -e '--skip-add-locks'); repeatable`)
	return c
}

func newDBExportCmd() *cobra.Command {
	return dbCmd("db-export", "Dump a database of the shared mysql, mariadb or mongodb (default: the project's)",
		func(c *cobra.Command, t dbTarget, format string, file string, extra []string) error {
			if file == "" {
				file = dbDefaultFile(t, format, time.Now())
			}
			var w io.Writer = c.OutOrStdout()
			var f *os.File
			if file != "-" {
				var err error
				if f, err = os.Create(file); err != nil {
					return err
				}
				defer f.Close()
				w = f
			}
			err := dumpTo(t, w, format, extra)
			if err == nil && f != nil {
				err = f.Close()
			}
			if err != nil {
				if f != nil {
					os.Remove(file) // a half dump would look like a good one
				}
				return fmt.Errorf("dump %s from %s: %w", t.db, t.service, err)
			}
			if f != nil {
				fmt.Fprintf(c.ErrOrStderr(), "Exported %s (%s) to %s\n", t.db, t.service, file)
			}
			return nil
		})
}

func newDBImportCmd() *cobra.Command {
	c := dbCmd("db-import", "Load a dump (plain, gzip or zstd) into a database of the shared mysql, mariadb or mongodb",
		func(c *cobra.Command, t dbTarget, _ string, file string, extra []string) error {
			var err error
			switch file {
			case "":
				return errors.New("give the dump with -f <file> (or -f - for stdin)")
			case "-":
				err = restoreFrom(t, c.InOrStdin(), extra)
			default:
				err = importFile(c.ErrOrStderr(), t, file, extra)
			}
			if err != nil {
				return fmt.Errorf("import into %s on %s: %w", t.db, t.service, err)
			}
			fmt.Fprintf(c.ErrOrStderr(), "Imported into %s (%s)\n", t.db, t.service)
			p, _ := currentProject()
			if p == nil || !isProjectDB(p, t) {
				return nil
			}
			if noMagento, _ := c.Flags().GetBool("no-magento"); p.Type == "magento" && t.service != "mongodb" && !noMagento {
				if err := magentoAfterImport(p, t); err != nil {
					return err
				}
			}
			if noHooks, _ := c.Flags().GetBool("no-hooks"); noHooks {
				return nil
			}
			return runHooks(p, "post-db-import")
		})
	c.Flags().Bool("no-hooks", false, "do not run the post-db-import hooks")
	c.Flags().Bool("no-magento", false, "Magento: keep the dump's base URLs, cookie domain, mail and search settings")
	_ = c.MarkFlagFilename("file", "sql", "gz", "zst", "archive")
	return c
}

func init() { rootCmd.AddCommand(newDBExportCmd(), newDBImportCmd()) }

// importFile loads file into t with a progress bar over its size; the client's stderr would break
// the bar, so it is shown only when the import fails.
func importFile(w io.Writer, t dbTarget, file string, extra []string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	name := filepath.Base(file)
	tty := stderrIsTerminal()
	var clientErr bytes.Buffer
	// The bar measures the file read, which can end before the client fails, so its end line claims only the read.
	pr := ui.Progress(w, tty, fmt.Sprintf("Importing %s into %s (%s)", name, t.db, t.service), "Read "+name, fi.Size(), f)
	err = restoreTo(t, pr, extra, &clientErr)
	if err != nil {
		if tty {
			fmt.Fprintln(w) // the client can stop before the bar reaches its end line
		}
		w.Write(clientErr.Bytes())
	}
	return err
}
