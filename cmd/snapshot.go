package cmd

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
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

// snapshotRename moves snapshot dirs; swapped in tests to fail a rename.
var snapshotRename = os.Rename

// A letter or digit first: "." and ".." would point at the project's or every project's folder.
var snapshotNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

type snapshotMeta struct {
	Created  time.Time `json:"created"`
	Services []string  `json:"services"`
	Lodev    string    `json:"lodev"`
	// Versions is each service's server version at the dump; a snapshot from an older lodev has none.
	Versions map[string]string `json:"versions,omitempty"`
}

// snapshotTargets are the project's own databases: its SQL database and its MongoDB one.
func snapshotTargets(p *config.Project) []dbTarget {
	var out []dbTarget
	if db := p.DB(); db != "" {
		out = append(out, dbTarget{db, p.DBName()})
	}
	if p.Uses("mongodb") {
		out = append(out, dbTarget{"mongodb", p.DBName()})
	}
	return out
}

// snapshotsRoot holds every project's snapshots.
func snapshotsRoot() string { return filepath.Join(config.Home(), "snapshots") }

// projectSnapshots holds project's snapshots.
func projectSnapshots(project string) string { return filepath.Join(snapshotsRoot(), project) }

func snapshotDir(project, name string) string { return filepath.Join(projectSnapshots(project), name) }

// snapshotFile is the file a new snapshot dumps service to, zstd-compressed.
func snapshotFile(service string) string {
	if service == "mongodb" {
		return "mongodb.archive.zst"
	}
	return service + ".sql.zst"
}

// snapshotPath finds service's dump in dir: the .zst file, else the .gz one an older lodev wrote.
func snapshotPath(dir, service string) string {
	zst := filepath.Join(dir, snapshotFile(service))
	gz := strings.TrimSuffix(zst, ".zst") + ".gz"
	if _, err := os.Stat(zst); err != nil {
		if _, err := os.Stat(gz); err == nil {
			return gz
		}
	}
	return zst
}

// snapshotCheckOut is where checkSnapshotFile draws its progress; swapped in tests.
var snapshotCheckOut io.Writer = os.Stderr

// endBar ends a progress bar over f that stopped before f's end (a reader failed), so what follows starts on its own line.
func endBar(w io.Writer, f *os.File, size int64) {
	if at, err := f.Seek(0, io.SeekCurrent); err == nil && at < size {
		fmt.Fprintln(w)
	}
}

// checkSnapshotFile reads the whole compressed stream, so a truncated or corrupt file is found before a restore drops anything.
func checkSnapshotFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	var r io.Reader = f
	tty := stderrIsTerminal()
	if tty { // off a terminal the check stays silent: it only prints when something is damaged
		name := filepath.Join(filepath.Base(filepath.Dir(path)), filepath.Base(path))
		// A damaged file can read to its end and still fail, so the bar's end line claims only the read.
		r = ui.Progress(snapshotCheckOut, true, "Checking "+name, "Read "+name, fi.Size(), f)
		defer endBar(snapshotCheckOut, f, fi.Size())
	}
	zr, err := compress.ReaderOf(r, strings.TrimPrefix(filepath.Ext(path), "."))
	if err != nil {
		return err
	}
	defer zr.Close()
	n, err := io.Copy(io.Discard, zr)
	if err == nil && n == 0 { // an empty zstd file reads cleanly, and no real dump is empty
		err = errors.New("it is empty")
	}
	return err
}

type snapshotEntry struct {
	name, dir string
	meta      snapshotMeta
	size      int64
}

// snapshotsOf lists a project's snapshots, newest first.
func snapshotsOf(project string) ([]snapshotEntry, error) {
	dirs, err := os.ReadDir(projectSnapshots(project))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var out []snapshotEntry
	for _, d := range dirs {
		if strings.HasPrefix(d.Name(), ".") {
			continue // snapshotCreate's temp dir
		}
		dir := snapshotDir(project, d.Name())
		b, err := os.ReadFile(filepath.Join(dir, "meta.json"))
		if err != nil {
			continue // not a snapshot (or a half one)
		}
		e := snapshotEntry{name: d.Name(), dir: dir}
		if json.Unmarshal(b, &e.meta) != nil {
			continue
		}
		for _, s := range e.meta.Services {
			if fi, err := os.Stat(snapshotPath(dir, s)); err == nil {
				e.size += fi.Size()
			}
		}
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b snapshotEntry) int { return b.meta.Created.Compare(a.meta.Created) })
	return out, nil
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGT"[exp])
}

func snapshotProject(c *cobra.Command) (*config.Project, error) {
	if name, _ := c.Flags().GetString("project"); name != "" {
		return projectArg([]string{name})
	}
	return currentProject()
}

func snapshotCreate(c *cobra.Command, args []string) error {
	p, err := snapshotProject(c)
	if err != nil {
		return err
	}
	name := time.Now().Format("20060102-150405")
	if len(args) > 0 {
		name = args[0]
	}
	force, _ := c.Flags().GetBool("force")
	return createSnapshot(p, name, force)
}

// createSnapshot dumps p's databases into snapshot name; force replaces one of the same name.
func createSnapshot(p *config.Project, name string, force bool) error {
	if !snapshotNameRe.MatchString(name) {
		return fmt.Errorf("snapshot name %q: use A-Z a-z 0-9 . _ -", name)
	}
	targets := snapshotTargets(p)
	if len(targets) == 0 {
		return fmt.Errorf("project %s has no database to snapshot", p.Name)
	}
	for _, t := range targets {
		if !containerRunning(config.ServiceContainer(t.service)) {
			return fmt.Errorf("%s is not running (lodev service enable %s)", config.ServiceContainer(t.service), t.service)
		}
	}
	dir := snapshotDir(p.Name, name)
	_, statErr := os.Stat(dir)
	if statErr == nil {
		if !force {
			return fmt.Errorf("snapshot %s exists (--force replaces it)", name)
		}
	}
	// Dump next to it first: --force drops the old snapshot only once the new one is complete. No
	// snapshot name starts with a dot, so this never clashes with one.
	tmp := snapshotDir(p.Name, "."+name+".tmp")
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return err
	}
	meta := snapshotMeta{Created: time.Now(), Lodev: lodevVersion(), Versions: map[string]string{}}
	for _, t := range targets {
		if err := dumpFile(t, filepath.Join(tmp, snapshotFile(t.service))); err != nil {
			os.RemoveAll(tmp) // a half snapshot would look like a good one
			return fmt.Errorf("snapshot %s: %s: %w", name, t.service, err)
		}
		meta.Services = append(meta.Services, t.service)
		// The running server's, not the configured version: the two can differ.
		if v, err := dbVersion(t.service); err != nil {
			ui.Warn("snapshot %s: the %s version is unknown (%v)", name, t.service, err)
		} else {
			meta.Versions[t.service] = v
		}
	}
	b, _ := json.MarshalIndent(meta, "", "  ")
	if err := os.WriteFile(filepath.Join(tmp, "meta.json"), b, 0o644); err != nil {
		os.RemoveAll(tmp)
		return err
	}
	if err := swapSnapshot(p.Name, name, tmp, statErr == nil); err != nil {
		return err
	}
	ui.Success("Snapshot %s of %s: %s", name, p.Name, strings.Join(meta.Services, ", "))
	return nil
}

// swapSnapshot moves the complete snapshot tmp to name. An old snapshot is set aside first and
// put back if the new one cannot take its place, so --force never ends with neither.
func swapSnapshot(project, name, tmp string, replace bool) error {
	dir := snapshotDir(project, name)
	if !replace {
		return snapshotRename(tmp, dir)
	}
	old := snapshotDir(project, "."+name+".old")
	if err := os.RemoveAll(old); err != nil {
		return err
	}
	if err := snapshotRename(dir, old); err != nil {
		return err
	}
	if err := snapshotRename(tmp, dir); err != nil {
		if rerr := snapshotRename(old, dir); rerr != nil {
			return fmt.Errorf("%w; the old snapshot is in %s", err, old)
		}
		os.RemoveAll(tmp)
		return err
	}
	return os.RemoveAll(old)
}

// restoreSnapshot loads services' dumps from snapshot s over p's databases. Every file is
// checked before the first drop, so a damaged snapshot changes nothing.
func restoreSnapshot(p *config.Project, s snapshotEntry, services []string) error {
	paths := map[string]string{} // the file checked is the file restored
	for _, svc := range services {
		paths[svc] = snapshotPath(s.dir, svc)
		if err := checkSnapshotFile(paths[svc]); err != nil {
			return fmt.Errorf("snapshot %s: %s is damaged (%w); nothing was changed", s.name, filepath.Base(paths[svc]), err)
		}
	}
	for _, svc := range services {
		t := dbTarget{svc, p.DBName()}
		f, err := os.Open(paths[svc])
		if err != nil {
			return err
		}
		err = dropDB(t) // a restore gives back the snapshot's database, not a merge with it
		if err == nil {
			err = restoreStreamed(t, f, nil)
		}
		f.Close()
		if err != nil {
			return fmt.Errorf("restore %s: %s: %w", s.name, svc, err)
		}
	}
	return nil
}

// resetDBs keeps p's databases in a pre-reset snapshot, then drops them and creates the SQL one
// empty again, ready for the seed.
func resetDBs(p *config.Project, seed *snapshotEntry) error {
	if err := createSnapshot(p, "pre-reset-"+time.Now().Format("20060102-150405"), false); err != nil {
		return err
	}
	for _, t := range snapshotTargets(p) {
		if err := dropDB(t); err != nil {
			return err
		}
		if t.service != "mongodb" {
			if err := dbExec(t.service, fmt.Sprintf("CREATE DATABASE IF NOT EXISTS `%s`", t.db)); err != nil {
				return err
			}
		}
	}
	if seed == nil {
		ui.Info("no seed snapshot: the databases of %s are empty (lodev snapshot create %s makes one)", p.Name, seedSnapshot)
	}
	return nil
}

// seedSnapshot is the snapshot start loads into a project database that has no tables.
const seedSnapshot = "seed"

// seedOf is the snapshot start seeds project from: name (--seed-snapshot), which must exist, or
// else the one named seed, if the project has it (nil if not). A name with a / is a snapshot
// folder anywhere, e.g. another project's: no snapshot name has one.
func seedOf(project, name string) (*snapshotEntry, error) {
	if strings.Contains(name, "/") {
		return snapshotAt(name)
	}
	snaps, _ := snapshotsOf(project)
	i := slices.IndexFunc(snaps, func(s snapshotEntry) bool { return s.name == cmp.Or(name, seedSnapshot) })
	switch {
	case i >= 0:
		return &snaps[i], nil
	case name == "":
		return nil, nil
	}
	return nil, fmt.Errorf("no snapshot %s for %s (lodev snapshot list shows them)", name, project)
}

// snapshotAt reads the snapshot folder at path (relative to the current folder, or ~/), and checks
// every dump its meta.json lists, whole: --reset-db drops the databases before the seed loads.
// The folder is only read, never copied.
func snapshotAt(path string) (*snapshotEntry, error) {
	dir := path
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		dir = filepath.Join(home, rest)
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	e := snapshotEntry{name: path, dir: dir}
	b, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil || json.Unmarshal(b, &e.meta) != nil {
		return nil, fmt.Errorf("--seed-snapshot %s is not a lodev snapshot folder: it has no readable meta.json (pass a folder lodev snapshot create made)", path)
	}
	if len(e.meta.Services) == 0 {
		return nil, fmt.Errorf("--seed-snapshot %s: its meta.json lists no databases (pass a folder lodev snapshot create made)", path)
	}
	for _, svc := range e.meta.Services {
		f := snapshotPath(dir, svc)
		if _, err := os.Stat(f); err != nil {
			return nil, fmt.Errorf("--seed-snapshot %s: %s is missing (the folder is incomplete; copy the whole snapshot)", path, filepath.Base(f))
		}
		if err := checkSnapshotFile(f); err != nil {
			return nil, fmt.Errorf("--seed-snapshot %s: %s is damaged (%w); nothing was changed", path, filepath.Base(f), err)
		}
	}
	return &e, nil
}

// waitSeedDBs waits for the databases a reset or the seed will touch. With auto_create_db on,
// ensureProjectDB has already waited for the SQL one.
func waitSeedDBs(p *config.Project, g *config.Global, reset bool, seed *snapshotEntry) error {
	if seed == nil && !reset {
		return nil
	}
	for _, t := range snapshotTargets(p) {
		if t.service != "mongodb" && g.AutoCreateDB {
			continue
		}
		if err := waitDB(t.service, g); err != nil {
			return err
		}
	}
	return nil
}

// seedEmptyDBs restores the seed snapshot into each of p's databases that is empty, and reports
// whether it restored any. A failure only warns: the site still starts, and an empty database
// gets the seed again on the next start.
func seedEmptyDBs(p *config.Project, seed *snapshotEntry) bool {
	if seed == nil {
		return false
	}
	targets := snapshotTargets(p)
	for _, svc := range seed.meta.Services {
		if !slices.ContainsFunc(targets, func(t dbTarget) bool { return t.service == svc }) {
			ui.Info("seed: snapshot %s holds %s, which %s does not use; skipped", seed.name, svc, p.Name)
		}
	}
	var empty []string
	for _, t := range targets {
		if !slices.Contains(seed.meta.Services, t.service) {
			continue
		}
		ok, err := dbEmpty(t.service, t.db)
		if err != nil {
			ui.Warn("seed: %v", err)
			continue
		}
		if ok {
			empty = append(empty, t.service)
		}
	}
	if len(empty) == 0 {
		return false
	}
	if err := restoreSnapshot(p, *seed, empty); err != nil {
		retry := "lodev snapshot restore " + seed.name
		if strings.Contains(seed.name, "/") { // a folder: snapshot restore takes only names
			retry = "lodev restart --seed-snapshot=" + seed.name
		}
		ui.Warn("seed: %v; run %s to try again", err, retry)
		return false
	}
	ui.Success("Seeded %s (%s) from snapshot %s", p.DBName(), strings.Join(empty, ", "), seed.name)
	return true
}

// dropDB removes t's database, so tables or collections created after the snapshot go too.
func dropDB(t dbTarget) error {
	if t.service == "mongodb" {
		_, err := dockerOutput(dbExecArgs(t, "mongosh", docker.MongoURI, "--quiet", "--eval",
			fmt.Sprintf("db.getSiblingDB('%s').dropDatabase()", t.db))...)
		return err
	}
	return dbExec(t.service, fmt.Sprintf("DROP DATABASE IF EXISTS `%s`", t.db))
}

func dumpFile(t dbTarget, path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600) // the project's data
	if err != nil {
		return err
	}
	if err := dumpTo(t, f, "zst", nil); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func newSnapshotCmd() *cobra.Command {
	c := &cobra.Command{Use: "snapshot", Short: "Save and restore a project's databases"}
	c.PersistentFlags().StringP("project", "p", "", "a registered project instead of the one here")

	create := &cobra.Command{
		Use:   "create [name]",
		Short: "Dump the project's databases into a snapshot (default name: the time)",
		Args:  cobra.MaximumNArgs(1),
		RunE:  snapshotCreate,
	}
	create.Flags().Bool("force", false, "replace a snapshot of the same name")

	list := &cobra.Command{
		Use:   "list",
		Short: "List the project's snapshots, newest first",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			p, err := snapshotProject(c)
			if err != nil {
				return err
			}
			snaps, err := snapshotsOf(p.Name)
			if err != nil {
				return err
			}
			if asJSON, _ := c.Flags().GetBool("json"); asJSON {
				type database struct {
					Type    string  `json:"type"`
					Version *string `json:"version"` // null: unknown, as for a snapshot from an older lodev
				}
				type snapshot struct {
					Name      string     `json:"name"`
					Created   time.Time  `json:"created"`
					Size      int64      `json:"size"`
					Databases []database `json:"databases"`
				}
				out := []snapshot{}
				for _, s := range snaps {
					e := snapshot{Name: s.name, Created: s.meta.Created, Size: s.size, Databases: []database{}}
					for _, svc := range s.meta.Services {
						var v *string
						if ver, ok := s.meta.Versions[svc]; ok {
							v = &ver
						}
						e.Databases = append(e.Databases, database{svc, v})
					}
					out = append(out, e)
				}
				return printJSON(c.OutOrStdout(), out)
			}
			rows := make([][]string, len(snaps))
			for i, s := range snaps {
				dbs := make([]string, len(s.meta.Services))
				for j, svc := range s.meta.Services {
					dbs[j] = svc + " " + cmp.Or(s.meta.Versions[svc], "-")
				}
				rows[i] = []string{s.name, s.meta.Created.Format("2006-01-02 15:04"), humanSize(s.size), strings.Join(dbs, ", ")}
			}
			printTable(c.OutOrStdout(), []string{"NAME", "CREATED", "SIZE", "DATABASES"}, rows)
			return nil
		},
	}

	list.Flags().BoolP("json", "j", false, "print JSON: each snapshot's name, created time, size in bytes and databases")

	restore := &cobra.Command{
		Use:   "restore [name]",
		Short: "Load a snapshot over the project's databases (default: the newest)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			p, err := snapshotProject(c)
			if err != nil {
				return err
			}
			snaps, err := snapshotsOf(p.Name)
			if err != nil {
				return err
			}
			i := 0
			if len(args) > 0 {
				i = slices.IndexFunc(snaps, func(s snapshotEntry) bool { return s.name == args[0] })
			}
			if len(snaps) == 0 {
				return fmt.Errorf("no snapshots for %s", p.Name)
			}
			if i < 0 {
				return fmt.Errorf("no snapshot %s for %s", args[0], p.Name)
			}
			s := snaps[i]
			var over []string
			for _, svc := range s.meta.Services {
				over = append(over, p.DBName()+" ("+svc+")")
			}
			yes, _ := c.Flags().GetBool("yes")
			if err := confirmTyped(fmt.Sprintf("Restore %s over %s? Type 'yes':", s.name, strings.Join(over, ", ")), yes); err != nil {
				return err
			}
			if err := restoreSnapshot(p, s, s.meta.Services); err != nil {
				return err
			}
			ui.Success("Restored %s into %s", s.name, strings.Join(over, ", "))
			if noHooks, _ := c.Flags().GetBool("no-hooks"); noHooks {
				return nil
			}
			return runHooks(p, "post-snapshot-restore")
		},
	}
	restore.Flags().Bool("yes", false, "do not ask before overwriting the databases")
	restore.Flags().Bool("no-hooks", false, "do not run the post-snapshot-restore hooks")

	del := &cobra.Command{
		Use:   "delete <name>",
		Short: "Delete a snapshot",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			p, err := snapshotProject(c)
			if err != nil {
				return err
			}
			dir := snapshotDir(p.Name, args[0])
			if _, err := os.Stat(filepath.Join(dir, "meta.json")); err != nil || !snapshotNameRe.MatchString(args[0]) {
				return fmt.Errorf("no snapshot %s for %s", args[0], p.Name)
			}
			return os.RemoveAll(dir)
		},
	}
	c.AddCommand(create, list, restore, del)
	return c
}

func init() { rootCmd.AddCommand(newSnapshotCmd()) }
