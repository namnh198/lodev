package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"lodev/internal/compress"
	"lodev/internal/config"
	"lodev/internal/ui"
)

func TestSnapshotTargets(t *testing.T) {
	p := &config.Project{Name: "shop", Services: []string{"mysql"}}
	if got := snapshotTargets(p); !slices.Equal(got, []dbTarget{{"mysql", "shop"}}) {
		t.Errorf("mysql: %v", got)
	}
	p.Services = []string{"mariadb", "mongodb"}
	if got := snapshotTargets(p); !slices.Equal(got, []dbTarget{{"mariadb", "shop"}, {"mongodb", "shop"}}) {
		t.Errorf("mariadb+mongodb: %v", got)
	}
}

// snapshotShop is the shop project with services, docker stubbed: dumps write "DUMP <svc>",
// restores record what they read; failOn fails the call whose args contain it.
func snapshotShop(t *testing.T, services, failOn string) (root string, restored *[]string) {
	t.Helper()
	root = newShop(t)
	writeShop(t, root, strings.Replace(shopConf, "services: [mysql]", "services: ["+services+"]", 1))
	stubDBStream(t, "")
	var got []string
	dockerStream = func(args []string, r io.Reader, w, _ io.Writer) error {
		if failOn != "" && slices.Contains(args, failOn) {
			return errors.New("boom")
		}
		if w != nil {
			io.WriteString(w, "DUMP "+args[len(args)-1])
		}
		if r != nil {
			b, _ := io.ReadAll(r)
			got = append(got, string(b))
		}
		return nil
	}
	return root, &got
}

func TestSnapshotCreate(t *testing.T) {
	snapshotShop(t, "mysql", "")
	if _, _, err := runConfig(t, newSnapshotCmd, "create", "before"); err != nil {
		t.Fatal(err)
	}
	dir := snapshotDir("shop", "before")
	// The project's data, readable by the user only.
	if fi, err := os.Stat(filepath.Join(dir, "mysql.sql.zst")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("dump: %v %v", fi, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "mysql.sql.zst")); !bytes.HasPrefix(b, []byte{0x28, 0xb5, 0x2f, 0xfd}) {
		t.Errorf("not zstd: %q", b)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v", fi.Mode())
	}
	var m snapshotMeta
	b, _ := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err := json.Unmarshal(b, &m); err != nil || !slices.Equal(m.Services, []string{"mysql"}) || m.Created.IsZero() {
		t.Errorf("meta %s %v", b, err)
	}
	if _, _, err := runConfig(t, newSnapshotCmd, "create", "before"); err == nil || err.Error() != "snapshot before exists (--force replaces it)" {
		t.Errorf("exists: %v", err)
	}
	if _, _, err := runConfig(t, newSnapshotCmd, "create", "before", "--force"); err != nil {
		t.Errorf("--force: %v", err)
	}
	if _, _, err := runConfig(t, newSnapshotCmd, "create", "a/b"); err == nil || err.Error() != `snapshot name "a/b": use A-Z a-z 0-9 . _ -` {
		t.Errorf("bad name: %v", err)
	}
	if _, _, err := runConfig(t, newSnapshotCmd, "create"); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(filepath.Dir(dir))
	if len(entries) != 2 || !regexp.MustCompile(`^\d{8}-\d{6}$`).MatchString(entries[0].Name()) {
		t.Errorf("default name: %v", entries)
	}
}

func TestSnapshotNoDatabase(t *testing.T) {
	root := newShop(t)
	writeShop(t, root, strings.Replace(shopConf, "services: [mysql]", "services: [redis]", 1))
	if _, _, err := runConfig(t, newSnapshotCmd, "create"); err == nil || err.Error() != "project shop has no database to snapshot" {
		t.Errorf("err = %v", err)
	}
}

// snapshotTime is when the test snapshots were made; only their order matters.
var snapshotTime = time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)

// writeSnapshot writes a snapshot as an older lodev did: gzip files (<service>.sql.gz).
func writeSnapshot(t *testing.T, name string, created time.Time, services ...string) {
	t.Helper()
	writeSnapshotAs(t, "gz", name, created, services...)
}

func writeSnapshotAs(t *testing.T, format, name string, created time.Time, services ...string) {
	t.Helper()
	dir := snapshotDir("shop", name)
	os.MkdirAll(dir, 0o755)
	for _, s := range services {
		var buf bytes.Buffer
		zw, err := compress.Writer(&buf, format)
		if err != nil {
			t.Fatal(err)
		}
		zw.Write([]byte("dump of " + s))
		zw.Close()
		os.WriteFile(filepath.Join(dir, strings.TrimSuffix(snapshotFile(s), ".zst")+"."+format), buf.Bytes(), 0o644)
	}
	b, _ := json.Marshal(snapshotMeta{Created: created, Services: services, Lodev: "dev"})
	os.WriteFile(filepath.Join(dir, "meta.json"), b, 0o644)
}

func TestSnapshotList(t *testing.T) {
	snapshotShop(t, "mysql", "")
	writeSnapshot(t, "old", snapshotTime.Add(-time.Hour), "mysql")
	writeSnapshot(t, "new", snapshotTime, "mysql", "mongodb")
	out, _, err := runConfig(t, newSnapshotCmd, "list")
	if err != nil || !strings.Contains(out, "NAME") || !strings.Contains(out, "DATABASES") || strings.Index(out, "new") > strings.Index(out, "old") ||
		!strings.Contains(out, "mysql -, mongodb -") {
		t.Errorf("list:\n%s %v", out, err)
	}
}

func TestSnapshotRestore(t *testing.T) {
	root, restored := snapshotShop(t, "mysql", "")
	writeShop(t, root, shopConf+"hooks:\n  post-snapshot-restore: [\"echo restored\"]\n")
	writeSnapshot(t, "old", snapshotTime.Add(-time.Hour), "mysql")
	writeSnapshot(t, "new", snapshotTime, "mysql")
	ran := stubHookExec(t, true, nil)
	if _, _, err := runConfig(t, newSnapshotCmd, "restore"); err == nil || err.Error() != "aborted" || len(*restored) != 0 {
		t.Errorf("without --yes and no answer: %v %q", err, *restored)
	}
	if _, _, err := runConfig(t, newSnapshotCmd, "restore", "--yes"); err != nil || len(*restored) != 1 || (*restored)[0] != "dump of mysql" || len(*ran) != 1 {
		t.Errorf("newest: %q hooks %q %v", *restored, *ran, err)
	}
	if _, _, err := runConfig(t, newSnapshotCmd, "restore", "old", "--yes", "--no-hooks"); err != nil || len(*ran) != 1 {
		t.Errorf("--no-hooks: %q %v", *ran, err)
	}
}

// New snapshots are zstd; the gzip ones an older lodev wrote still restore.
func TestSnapshotRestoreBothFormats(t *testing.T) {
	_, restored := snapshotShop(t, "mysql", "")
	writeSnapshot(t, "old", snapshotTime.Add(-time.Hour), "mysql")
	writeSnapshotAs(t, "zst", "new", snapshotTime, "mysql")
	for _, name := range []string{"old", "new"} {
		*restored = nil
		if _, _, err := runConfig(t, newSnapshotCmd, "restore", name, "--yes"); err != nil || !slices.Equal(*restored, []string{"dump of mysql"}) {
			t.Errorf("%s: %q %v", name, *restored, err)
		}
	}
	out, _, err := runConfig(t, newSnapshotCmd, "list")
	if err != nil || strings.Contains(out, " 0 B") {
		t.Errorf("list counts both formats:\n%s %v", out, err)
	}
}

func TestSnapshotRestorePartialFailure(t *testing.T) {
	root, _ := snapshotShop(t, "mysql, mongodb", "mongorestore")
	writeShop(t, root, strings.Replace(shopConf, "services: [mysql]", "services: [mysql, mongodb]", 1)+"hooks:\n  post-snapshot-restore: [\"echo restored\"]\n")
	writeSnapshot(t, "both", snapshotTime, "mysql", "mongodb")
	ran := stubHookExec(t, true, nil)
	_, _, err := runConfig(t, newSnapshotCmd, "restore", "both", "--yes")
	if err == nil || !strings.Contains(err.Error(), "mongodb") || len(*ran) != 0 {
		t.Errorf("err %v, hooks %q", err, *ran)
	}
}

func TestSnapshotRestoreDamagedZstdDropsNothing(t *testing.T) {
	_, restored := snapshotShop(t, "mysql", "")
	writeSnapshotAs(t, "zst", "bad", snapshotTime, "mysql")
	f := filepath.Join(snapshotDir("shop", "bad"), "mysql.sql.zst")
	b, _ := os.ReadFile(f)
	os.WriteFile(f, b[:len(b)-8], 0o644)
	var out []string
	dbExec = func(_ dbTarget, sql string) error { out = append(out, sql); return nil }
	_, _, err := runConfig(t, newSnapshotCmd, "restore", "bad", "--yes")
	if err == nil || err.Error() != "snapshot bad: mysql.sql.zst is damaged (unexpected EOF); nothing was changed" {
		t.Errorf("err %v", err)
	}
	// An empty file reads as an empty zstd stream: it must not let the restore drop the database.
	os.WriteFile(f, nil, 0o644)
	_, _, err = runConfig(t, newSnapshotCmd, "restore", "bad", "--yes")
	if err == nil || err.Error() != "snapshot bad: mysql.sql.zst is damaged (it is empty); nothing was changed" {
		t.Errorf("empty: %v", err)
	}
	if strings.Contains(strings.Join(out, "\n"), "DROP") || len(*restored) != 0 {
		t.Errorf("changed something: %q %q", out, *restored)
	}
}

// A damaged snapshot file must be found before the first drop, not after the database is gone.
func TestSnapshotRestoreDamagedDropsNothing(t *testing.T) {
	root, restored := snapshotShop(t, "mysql, mongodb", "")
	writeShop(t, root, strings.Replace(shopConf, "services: [mysql]", "services: [mysql, mongodb]", 1))
	writeSnapshot(t, "bad", snapshotTime, "mysql", "mongodb")
	f := filepath.Join(snapshotDir("shop", "bad"), "mongodb.archive.gz")
	b, _ := os.ReadFile(f)
	os.WriteFile(f, b[:len(b)-8], 0o644)
	var out []string
	dockerOutput = func(a ...string) (string, error) { out = append(out, strings.Join(a, " ")); return "", nil }
	dbExec = func(_ dbTarget, sql string) error { out = append(out, sql); return nil }
	_, _, err := runConfig(t, newSnapshotCmd, "restore", "bad", "--yes")
	want := "snapshot bad: mongodb.archive.gz is damaged (unexpected EOF); nothing was changed"
	if err == nil || err.Error() != want {
		t.Errorf("err %v, want %s", err, want)
	}
	if all := strings.Join(out, "\n"); strings.Contains(all, "DROP") || strings.Contains(all, "dropDatabase") || len(*restored) != 0 {
		t.Errorf("changed something: %s %q", all, *restored)
	}
}

func TestSnapshotDelete(t *testing.T) {
	snapshotShop(t, "mysql", "")
	writeSnapshot(t, "x", snapshotTime, "mysql")
	if _, _, err := runConfig(t, newSnapshotCmd, "delete", "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(snapshotDir("shop", "x")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("still there: %v", err)
	}
	if _, _, err := runConfig(t, newSnapshotCmd, "delete", "x"); err == nil || err.Error() != "no snapshot x for shop" {
		t.Errorf("unknown: %v", err)
	}
}

func TestSnapshotRestoreNone(t *testing.T) {
	snapshotShop(t, "mysql", "")
	if _, _, err := runConfig(t, newSnapshotCmd, "restore", "--yes"); err == nil || err.Error() != "no snapshots for shop" {
		t.Errorf("err = %v", err)
	}
}

func TestSnapshotDotNamesRejected(t *testing.T) {
	snapshotShop(t, "mysql", "")
	for _, n := range []string{".", "..", ".hidden"} {
		if _, _, err := runConfig(t, newSnapshotCmd, "create", n, "--force"); err == nil || !strings.Contains(err.Error(), "snapshot name") {
			t.Errorf("create %q: %v", n, err)
		}
		if _, _, err := runConfig(t, newSnapshotCmd, "delete", n); err == nil {
			t.Errorf("delete %q accepted", n)
		}
	}
}

// Restore gives back the snapshot's database: tables added since then must go, so it drops first.
func TestSnapshotRestoreDropsFirst(t *testing.T) {
	root, _ := snapshotShop(t, "mysql, mongodb", "")
	writeShop(t, root, strings.Replace(shopConf, "services: [mysql]", "services: [mysql, mongodb]", 1))
	writeSnapshot(t, "both", snapshotTime, "mysql", "mongodb")
	var out []string
	dockerOutput = func(a ...string) (string, error) { out = append(out, strings.Join(a, " ")); return "", nil }
	dbExec = func(_ dbTarget, sql string) error { out = append(out, sql); return nil }
	if _, _, err := runConfig(t, newSnapshotCmd, "restore", "both", "--yes"); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(out, "\n")
	if !strings.Contains(all, "DROP DATABASE IF EXISTS `shop`") || !strings.Contains(all, "db.getSiblingDB('shop').dropDatabase()") {
		t.Errorf("no drops:\n%s", all)
	}
	if i, j := strings.Index(all, "DROP DATABASE"), strings.Index(all, "CREATE DATABASE"); i < 0 || j < i {
		t.Errorf("drop must come before create:\n%s", all)
	}
}

// TestSnapshotForceKeepsOldOnFailure: --force replaces a snapshot only once the new one is complete.
func TestSnapshotForceKeepsOldOnFailure(t *testing.T) {
	snapshotShop(t, "mysql", "")
	if _, _, err := runConfig(t, newSnapshotCmd, "create", "before"); err != nil {
		t.Fatal(err)
	}
	dockerStream = func([]string, io.Reader, io.Writer, io.Writer) error { return errors.New("boom") }
	if _, _, err := runConfig(t, newSnapshotCmd, "create", "before", "--force"); err == nil {
		t.Fatal("no error")
	}
	snaps, err := snapshotsOf("shop")
	if err != nil || len(snaps) != 1 || snaps[0].name != "before" {
		t.Fatalf("snapshots %+v %v", snaps, err)
	}
	f, err := os.Open(filepath.Join(snapshotDir("shop", "before"), "mysql.sql.zst"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := compress.ReaderOf(f, "zst")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(zr); !strings.HasPrefix(string(b), "DUMP ") {
		t.Errorf("old dump %q", b)
	}
	if entries, _ := os.ReadDir(filepath.Dir(snapshotDir("shop", "before"))); len(entries) != 1 {
		t.Errorf("left over: %v", entries)
	}
	// A temp dir a crash left behind (meta.json written, not yet renamed) is not a snapshot.
	tmp := snapshotDir("shop", ".x.tmp")
	os.MkdirAll(tmp, 0o755)
	os.WriteFile(filepath.Join(tmp, "meta.json"), []byte(`{"services":["mysql"]}`), 0o644)
	if snaps, _ := snapshotsOf("shop"); len(snaps) != 1 {
		t.Errorf("temp dir listed: %+v", snaps)
	}
}

// TestSnapshotForceRenameFails: if the new snapshot cannot take the old one's place, the old one comes back.
func TestSnapshotForceRenameFails(t *testing.T) {
	snapshotShop(t, "mysql", "")
	if _, _, err := runConfig(t, newSnapshotCmd, "create", "before"); err != nil {
		t.Fatal(err)
	}
	first, _ := snapshotsOf("shop")
	old := snapshotRename
	t.Cleanup(func() { snapshotRename = old })
	snapshotRename = func(from, to string) error {
		if filepath.Base(from) == ".before.tmp" {
			return errors.New("rename failed")
		}
		return os.Rename(from, to)
	}
	if _, _, err := runConfig(t, newSnapshotCmd, "create", "before", "--force"); err == nil {
		t.Fatal("no error")
	}
	snaps, _ := snapshotsOf("shop")
	if len(snaps) != 1 || snaps[0].name != "before" || !snaps[0].meta.Created.Equal(first[0].meta.Created) {
		t.Fatalf("snapshots %+v", snaps)
	}
	if _, err := os.Stat(snapshotDir("shop", ".before.old")); !os.IsNotExist(err) {
		t.Errorf(".before.old left: %v", err)
	}
}

// seedStart is a startable shop on mysql and mongodb with a seed snapshot of both; empty says which
// databases have no tables. It returns the dumps restored, the SQL run and the hooks run.
func seedStart(t *testing.T, empty map[string]bool) (p *config.Project, restored, sql *[]string, hooks *[][]string) {
	t.Helper()
	p, _ = startStubs(t, "services:\n  web:\n    networks: {lodev: {}, default: {}}\n")
	p.Services = []string{"mysql", "mongodb"}
	p.Hooks = map[string][]config.HookStep{"post-snapshot-restore": {{Run: "seeded"}}, "post-start": {{Run: "started"}}}
	writeSnapshot(t, "seed", snapshotTime, "mysql", "mongodb")
	hooks = stubHookExec(t, true, nil)
	stubDBStream(t, "")
	var got, ran []string
	dockerStream = func(args []string, r io.Reader, _, _ io.Writer) error {
		if r != nil {
			b, _ := io.ReadAll(r)
			got = append(got, string(b))
		}
		return nil
	}
	dbExec = func(_ dbTarget, s string) error { ran = append(ran, s); return nil }
	old := dbEmpty
	t.Cleanup(func() { dbEmpty = old })
	dbEmpty = func(t dbTarget) (bool, error) { return empty[t.service], nil }
	return p, &got, &ran, hooks
}

// Only a database with no tables gets the seed: one with data is never dropped.
func TestStartSeedsEmptyDatabases(t *testing.T) {
	p, restored, sql, hooks := seedStart(t, map[string]bool{"mysql": true})
	if err := start(p, startOpts{}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(*restored, []string{"dump of mysql"}) {
		t.Errorf("restored %q", *restored)
	}
	if all := strings.Join(*sql, "\n"); !strings.Contains(all, "DROP DATABASE IF EXISTS `shop`") {
		t.Errorf("sql %s", all)
	}
	var steps []string
	for _, h := range *hooks {
		steps = append(steps, h[len(h)-1])
	}
	if !slices.Equal(steps, []string{"seeded", "started"}) {
		t.Errorf("hooks %q", steps)
	}
}

// With auto_create_db off the user manages the databases: start seeds nothing.
func TestStartSeedsNothingWithoutAutoCreateDB(t *testing.T) {
	p, restored, _, hooks := seedStart(t, map[string]bool{"mysql": true, "mongodb": true})
	writeGlobalFile(t, "auto_create_db: false\n")
	if err := start(p, startOpts{}); err != nil || len(*restored) != 0 || len(*hooks) != 1 {
		t.Errorf("restored %q, hooks %q, %v", *restored, *hooks, err)
	}
}

// A damaged seed warns and the site still starts; the empty database gets the seed on the next start.
func TestStartDamagedSeedWarns(t *testing.T) {
	p, restored, sql, _ := seedStart(t, map[string]bool{"mysql": true})
	f := filepath.Join(snapshotDir("shop", "seed"), "mysql.sql.gz")
	b, _ := os.ReadFile(f)
	os.WriteFile(f, b[:len(b)-8], 0o644)
	_, stderr, restore := ui.Capture(false)
	defer restore()
	if err := start(p, startOpts{}); err != nil {
		t.Fatal(err)
	}
	mustContain(t, stderr.String(), "seed: snapshot seed: mysql.sql.gz is damaged (unexpected EOF); nothing was changed; run lodev snapshot restore seed to try again")
	if len(*restored) != 0 || strings.Contains(strings.Join(*sql, "\n"), "DROP") {
		t.Errorf("restored %q, sql %q", *restored, *sql)
	}
}

// --reset-db keeps the old data in a pre-reset snapshot before the first drop, then seeds the
// emptied databases.
func TestStartResetDB(t *testing.T) {
	p, restored, events, hooks := seedStart(t, map[string]bool{"mysql": true, "mongodb": true})
	writeGlobalFile(t, "auto_create_db: false\n") // an explicit reset still runs
	dockerStream = func(args []string, r io.Reader, w, _ io.Writer) error {
		if w != nil {
			*events = append(*events, "dump "+args[len(args)-1])
		}
		if r != nil {
			b, _ := io.ReadAll(r)
			*restored = append(*restored, string(b))
		}
		return nil
	}
	var waited []string
	oldWait := waitServicesFn
	t.Cleanup(func() { waitServicesFn = oldWait })
	waitServicesFn = func(s []string, _ time.Duration) error { waited = append(waited, s...); return nil }
	if err := start(p, startOpts{resetDB: true}); err != nil {
		t.Fatal(err)
	}
	// auto_create_db off: the databases are still waited for before the dump.
	if !slices.Contains(waited, "mysql") || !slices.Contains(waited, "mongodb") {
		t.Errorf("waited %q", waited)
	}
	all := strings.Join(*events, "\n")
	if i, j := strings.Index(all, "dump shop"), strings.Index(all, "DROP DATABASE IF EXISTS `shop`"); i < 0 || j < i || !strings.Contains(all, "CREATE DATABASE IF NOT EXISTS `shop`") {
		t.Errorf("events:\n%s", all)
	}
	snaps, _ := snapshotsOf("shop")
	if !slices.ContainsFunc(snaps, func(s snapshotEntry) bool { return strings.HasPrefix(s.name, "pre-reset-") }) {
		t.Errorf("no pre-reset snapshot: %v", snaps)
	}
	if !slices.Equal(*restored, []string{"dump of mysql", "dump of mongodb"}) || len(*hooks) != 2 {
		t.Errorf("restored %q, hooks %q", *restored, *hooks)
	}
}

// Without a seed snapshot a reset leaves the databases empty, and says so.
func TestStartResetDBWithoutSeed(t *testing.T) {
	p, restored, _, _ := seedStart(t, map[string]bool{"mysql": true, "mongodb": true})
	os.RemoveAll(snapshotDir("shop", "seed"))
	out, _, restore := ui.Capture(false)
	defer restore()
	if err := start(p, startOpts{resetDB: true, noHooks: true}); err != nil || len(*restored) != 0 {
		t.Fatalf("restored %q %v", *restored, err)
	}
	mustContain(t, out.String(), "no seed snapshot: the databases of shop are empty (lodev snapshot create seed makes one)")
}

func TestStartResetDBFlags(t *testing.T) {
	stubStart(t)
	for args, want := range map[string]string{
		"start --reset-db":       "--reset-db drops the project's databases: confirm it in a terminal, or pass --yes",
		"start --reset-db --all": "if any flags in the group [all reset-db] are set none of the others can be; [all reset-db] were all set",
	} {
		t.Run(args, func(t *testing.T) {
			if err := runRoot(t, strings.Fields(args)...); err == nil || err.Error() != want {
				t.Errorf("%v", err)
			}
		})
	}
}

// --seed-snapshot=<name> seeds the empty databases from that snapshot instead of "seed".
func TestStartSeedSnapshotByName(t *testing.T) {
	p, restored, _, hooks := seedStart(t, map[string]bool{"mysql": true, "mongodb": true})
	os.RemoveAll(snapshotDir("shop", "seed"))
	writeSnapshot(t, "golden", snapshotTime, "mysql")
	out, _, restore := ui.Capture(false)
	defer restore()
	if err := start(p, startOpts{seed: "golden"}); err != nil || !slices.Equal(*restored, []string{"dump of mysql"}) {
		t.Fatalf("restored %q %v", *restored, err)
	}
	mustContain(t, out.String(), "Seeded shop (mysql) from snapshot golden")
	var steps []string
	for _, h := range *hooks {
		steps = append(steps, h[len(h)-1])
	}
	if !slices.Equal(steps, []string{"seeded", "started"}) {
		t.Errorf("post-snapshot-restore must run after a --seed-snapshot load, before post-start: %q", steps)
	}
	*restored = nil
	if err := start(p, startOpts{}); err != nil || len(*restored) != 0 {
		t.Errorf("without the flag, only a snapshot named seed seeds: %q %v", *restored, err)
	}
}

// A seed that is not there stops start before it builds or starts anything.
func TestStartSeedSnapshotMissing(t *testing.T) {
	p, restored, _, _ := seedStart(t, map[string]bool{"mysql": true})
	built := false
	ensurePHPImage = func(string, string, bool) error { built = true; return nil }
	err := start(p, startOpts{seed: "nope"})
	if err == nil || err.Error() != "no snapshot nope for shop (lodev snapshot list shows them)" || built || len(*restored) != 0 {
		t.Errorf("built %v, restored %q, %v", built, *restored, err)
	}
}

// --reset-db with --seed-snapshot drops the databases and loads that snapshot.
func TestStartResetDBSeedSnapshot(t *testing.T) {
	p, restored, _, _ := seedStart(t, map[string]bool{"mysql": true, "mongodb": true})
	os.RemoveAll(snapshotDir("shop", "seed"))
	writeSnapshot(t, "golden", snapshotTime, "mongodb")
	if err := start(p, startOpts{resetDB: true, seed: "golden", noHooks: true}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(*restored, []string{"dump of mongodb"}) {
		t.Errorf("restored %q", *restored)
	}
}

func TestSeedSnapshotFlags(t *testing.T) {
	for _, cmd := range []string{"start", "restart"} {
		t.Run(cmd+" --all", func(t *testing.T) {
			stubStart(t)
			want := "if any flags in the group [all seed-snapshot] are set none of the others can be; [all seed-snapshot] were all set"
			if err := runRoot(t, cmd, "--seed-snapshot=golden", "--all"); err == nil || err.Error() != want {
				t.Errorf("%v", err)
			}
		})
		t.Run(cmd, func(t *testing.T) {
			got := stubStart(t)
			register(t, "shop", newShop(t))
			var seed string
			startFn = func(_ *config.Project, o startOpts) error { seed = o.seed; return nil }
			restartFn = startFn
			if err := runRoot(t, cmd, "--seed-snapshot=golden"); err != nil || seed != "golden" || len(*got) != 0 {
				t.Errorf("seed %q, stubbed %q, %v", seed, *got, err)
			}
		})
	}
}

// restart checks --seed-snapshot before it stops the project, so a typo leaves the site up.
func TestRestartSeedSnapshotMissingStopsNothing(t *testing.T) {
	root := newShop(t)
	p, _ := config.LoadProject(root)
	got := stubStart(t)
	oldRun := dockerRun
	t.Cleanup(func() { dockerRun = oldRun })
	var stopped bool
	dockerRun = func(...string) error { stopped = true; return nil }
	err := restartProject(p, startOpts{seed: "nope"})
	if err == nil || err.Error() != "no snapshot nope for shop (lodev snapshot list shows them)" || stopped || len(*got) != 0 {
		t.Errorf("stopped %v, started %q, %v", stopped, *got, err)
	}
}

// snapshotElsewhere moves a snapshot of shop to a folder outside ~/.lodev, as one copied from
// another project or machine.
func snapshotElsewhere(t *testing.T, services ...string) string {
	t.Helper()
	writeSnapshot(t, "src", snapshotTime, services...)
	dir := filepath.Join(t.TempDir(), "golden")
	if err := os.Rename(snapshotDir("shop", "src"), dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

// --seed-snapshot=<path> seeds from a snapshot folder anywhere, which it only reads.
func TestStartSeedSnapshotFromPath(t *testing.T) {
	p, restored, _, _ := seedStart(t, map[string]bool{"mysql": true, "mongodb": true})
	os.RemoveAll(snapshotDir("shop", "seed"))
	dir := snapshotElsewhere(t, "mysql")
	out, _, restore := ui.Capture(false)
	defer restore()
	if err := start(p, startOpts{seed: dir}); err != nil || !slices.Equal(*restored, []string{"dump of mysql"}) {
		t.Fatalf("restored %q %v", *restored, err)
	}
	mustContain(t, out.String(), "Seeded shop (mysql) from snapshot "+dir)
	if _, err := os.Stat(filepath.Join(dir, "mysql.sql.gz")); err != nil {
		t.Errorf("source folder changed: %v", err)
	}
	if snaps, _ := snapshotsOf("shop"); len(snaps) != 0 {
		t.Errorf("copied into the project's snapshots: %v", snaps)
	}
	// A relative path is read from the current folder.
	*restored = nil
	t.Chdir(filepath.Dir(dir))
	if err := start(p, startOpts{seed: "./golden"}); err != nil || len(*restored) != 1 {
		t.Errorf("relative: %q %v", *restored, err)
	}
}

// A folder that is not a whole snapshot stops start before it builds or touches anything.
func TestStartSeedSnapshotBadPath(t *testing.T) {
	p, restored, sql, _ := seedStart(t, map[string]bool{"mysql": true})
	built := false
	ensurePHPImage = func(string, string, bool) error { built = true; return nil }
	empty := t.TempDir()
	incomplete := snapshotElsewhere(t, "mysql", "mongodb")
	os.Remove(filepath.Join(incomplete, "mongodb.archive.gz"))
	noDBs := t.TempDir()
	os.WriteFile(filepath.Join(noDBs, "meta.json"), []byte(`{"services": []}`), 0o644)
	// A damaged dump is found before --reset-db drops anything.
	damaged := snapshotElsewhere(t, "mysql")
	b, _ := os.ReadFile(filepath.Join(damaged, "mysql.sql.gz"))
	os.WriteFile(filepath.Join(damaged, "mysql.sql.gz"), b[:len(b)-8], 0o644)
	notSnapshot := " is not a lodev snapshot folder: it has no readable meta.json (pass a folder lodev snapshot create made)"
	for path, want := range map[string]string{
		empty:                        "--seed-snapshot " + empty + notSnapshot,
		filepath.Join(empty, "nope"): "--seed-snapshot " + filepath.Join(empty, "nope") + notSnapshot,
		noDBs:                        "--seed-snapshot " + noDBs + ": its meta.json lists no databases (pass a folder lodev snapshot create made)",
		incomplete:                   "--seed-snapshot " + incomplete + ": mongodb.archive.zst is missing (the folder is incomplete; copy the whole snapshot)",
		damaged:                      "--seed-snapshot " + damaged + ": mysql.sql.gz is damaged (unexpected EOF); nothing was changed",
	} {
		built, *restored, *sql = false, nil, nil
		err := start(p, startOpts{seed: path, resetDB: true})
		if err == nil || err.Error() != want || built || len(*restored) != 0 || len(*sql) != 0 {
			t.Errorf("%s: built %v, restored %q, sql %q, %v", path, built, *restored, *sql, err)
		}
	}
}

// A snapshot of a project with other databases loads the ones this project has, and says what it skipped.
func TestStartSeedSnapshotServiceMismatch(t *testing.T) {
	p, restored, _, _ := seedStart(t, map[string]bool{"mysql": true, "mongodb": true})
	os.RemoveAll(snapshotDir("shop", "seed"))
	dir := snapshotElsewhere(t, "mariadb", "mongodb")
	out, _, restore := ui.Capture(false)
	defer restore()
	if err := start(p, startOpts{seed: dir}); err != nil || !slices.Equal(*restored, []string{"dump of mongodb"}) {
		t.Fatalf("restored %q %v", *restored, err)
	}
	mustContain(t, out.String(), "seed: snapshot "+dir+" holds mariadb, which shop does not use; skipped")
}

// stubDBVersions makes each database server report replies[service] as its version, or fail.
func stubDBVersions(t *testing.T, replies map[string]string, fail error) {
	t.Helper()
	old := dbVersion
	t.Cleanup(func() { dbVersion = old })
	dbVersion = func(t dbTarget) (string, error) { return replies[t.service], fail }
}

func readMeta(t *testing.T, name string) snapshotMeta {
	t.Helper()
	var m snapshotMeta
	b, err := os.ReadFile(filepath.Join(snapshotDir("shop", name), "meta.json"))
	if err != nil || json.Unmarshal(b, &m) != nil {
		t.Fatalf("meta %s %v", b, err)
	}
	return m
}

// A snapshot records which server version each database was dumped from, as the server reports it.
func TestSnapshotCreateRecordsVersions(t *testing.T) {
	for services, want := range map[string]map[string]string{
		"mysql":            {"mysql": "8.0.36-28"},
		"mariadb, mongodb": {"mariadb": "11.4.2", "mongodb": "8.0.4"},
	} {
		t.Run(services, func(t *testing.T) {
			snapshotShop(t, services, "")
			stubDBVersions(t, want, nil)
			if _, _, err := runConfig(t, newSnapshotCmd, "create", "before"); err != nil {
				t.Fatal(err)
			}
			if m := readMeta(t, "before"); !maps.Equal(m.Versions, want) {
				t.Errorf("versions %v", m.Versions)
			}
		})
	}
}

// A version is not worth losing a dump over: the snapshot is made without it, with a warning.
func TestSnapshotCreateVersionUnknown(t *testing.T) {
	snapshotShop(t, "mysql", "")
	stubDBVersions(t, nil, errors.New("access denied"))
	_, stderr, err := runConfig(t, newSnapshotCmd, "create", "before")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, stderr, "snapshot before: the mysql version is unknown (access denied)")
	if m := readMeta(t, "before"); len(m.Versions) != 0 || !slices.Equal(m.Services, []string{"mysql"}) {
		t.Errorf("meta %+v", m)
	}
}

// list shows each database's type and version; a snapshot from an older lodev has no version.
func TestSnapshotListVersions(t *testing.T) {
	snapshotShop(t, "mysql", "")
	writeSnapshot(t, "old", snapshotTime.Add(-time.Hour), "mysql")
	writeSnapshot(t, "new", snapshotTime, "mariadb", "mongodb")
	b, _ := json.Marshal(snapshotMeta{Created: snapshotTime, Services: []string{"mariadb", "mongodb"}, Versions: map[string]string{"mariadb": "11.4.2", "mongodb": "8.0.4"}})
	os.WriteFile(filepath.Join(snapshotDir("shop", "new"), "meta.json"), b, 0o644)
	out, _, err := runConfig(t, newSnapshotCmd, "list")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "mariadb 11.4.2, mongodb 8.0.4")
	mustContain(t, out, "mysql -")
}

// A path seed that fails to load is retried with the same flag: snapshot restore takes no path.
func TestStartSeedSnapshotPathFailureAdvice(t *testing.T) {
	p, _, _, _ := seedStart(t, map[string]bool{"mysql": true})
	os.RemoveAll(snapshotDir("shop", "seed"))
	dir := snapshotElsewhere(t, "mysql")
	dockerStream = func(_ []string, r io.Reader, _, _ io.Writer) error {
		if r != nil {
			return errors.New("boom")
		}
		return nil
	}
	_, stderr, restore := ui.Capture(false)
	defer restore()
	if err := start(p, startOpts{seed: dir}); err != nil {
		t.Fatal(err)
	}
	mustContain(t, stderr.String(), "seed: restore "+dir+": mysql: boom; run lodev restart --seed-snapshot="+dir+" to try again")
}

func TestSnapshotListJSON(t *testing.T) {
	snapshotShop(t, "mysql", "")
	out, _, err := runConfig(t, newSnapshotCmd, "list", "-j")
	if err != nil || out != "[]\n" {
		t.Fatalf("no snapshots: %q %v", out, err)
	}
	created := time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC)
	writeSnapshot(t, "old", created, "mysql")
	writeSnapshot(t, "new", created.Add(time.Hour), "mariadb", "mongodb")
	b, _ := json.Marshal(snapshotMeta{Created: created.Add(time.Hour), Services: []string{"mariadb", "mongodb"}, Versions: map[string]string{"mariadb": "11.4.2"}})
	os.WriteFile(filepath.Join(snapshotDir("shop", "new"), "meta.json"), b, 0o644)
	fi, _ := os.Stat(filepath.Join(snapshotDir("shop", "old"), "mysql.sql.gz"))

	out, _, err = runConfig(t, newSnapshotCmd, "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	type db struct {
		Type    string  `json:"type"`
		Version *string `json:"version"`
	}
	var got []struct {
		Name      string `json:"name"`
		Created   string `json:"created"`
		Size      int64  `json:"size"`
		Databases []db   `json:"databases"`
	}
	decodeJSON(t, out, &got)
	if len(got) != 2 || got[0].Name != "new" || got[1].Name != "old" {
		t.Fatalf("newest first: %+v", got)
	}
	if got[1].Created != "2026-12-01T10:30:00Z" || got[1].Size != fi.Size() {
		t.Errorf("old %+v, want size %d", got[1], fi.Size())
	}
	// null where the version is unknown: a snapshot from an older lodev, or a server that did not say.
	if d := got[0].Databases; len(d) != 2 || d[0].Type != "mariadb" || d[0].Version == nil || *d[0].Version != "11.4.2" || d[1].Type != "mongodb" || d[1].Version != nil {
		t.Errorf("new databases %+v", d)
	}
	if d := got[1].Databases; len(d) != 1 || d[0].Type != "mysql" || d[0].Version != nil {
		t.Errorf("old databases %+v", d)
	}
}

// Checking a snapshot reads every dump in full, so on a terminal it shows a progress bar per file;
// the bar ends with the read only, since a damaged file can read to its end and still fail.
func TestCheckSnapshotFileShowsProgress(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "before-upgrade")
	os.MkdirAll(dir, 0o755)
	good, bad := filepath.Join(dir, "mysql.sql.zst"), filepath.Join(dir, "mariadb.sql.zst")
	var zst bytes.Buffer
	zw, _ := compress.Writer(&zst, "zst")
	io.WriteString(zw, strings.Repeat("-- dump\n", 1000))
	zw.Close()
	os.WriteFile(good, zst.Bytes(), 0o600)
	os.WriteFile(bad, zst.Bytes()[:zst.Len()/2], 0o600) // truncated
	oldOut, oldTerm := snapshotCheckOut, stderrIsTerminal
	t.Cleanup(func() { snapshotCheckOut, stderrIsTerminal = oldOut, oldTerm })
	var out bytes.Buffer
	snapshotCheckOut, stderrIsTerminal = &out, func() bool { return false }
	if err := checkSnapshotFile(good); err != nil || out.Len() != 0 {
		t.Errorf("no terminal: %q %v, want no output", out.String(), err)
	}
	stderrIsTerminal = func() bool { return true }
	if err := checkSnapshotFile(good); err != nil || !strings.HasSuffix(out.String(), "m  Read before-upgrade/mysql.sql.zst  0.0 MB\n") {
		t.Errorf("good: %q %v", out.String(), err)
	}
	out.Reset()
	if err := checkSnapshotFile(bad); err == nil || strings.Contains(out.String(), "Checked") || !strings.HasSuffix(out.String(), "\n") {
		t.Errorf("truncated: %q %v, want an error, no Checked and the line ended", out.String(), err)
	}
}

// seedFolder starts a magento shop seeded from the snapshot folder of another project, and returns
// what ran, in order: the base URL update as "urls", the
// rest by its last word (compose up is --remove-orphans).
func seedFolder(t *testing.T, empty map[string]bool, seed func() string, fail bool) (ran []string, stderr string, err error) {
	t.Helper()
	p, _, _, _ := seedStart(t, empty)
	p.Type, p.PerformanceMode = "magento", "none"
	hookRun, exec := dockerRunTo, dbExec
	dockerRunTo = func(w io.Writer, a ...string) error {
		ran = append(ran, a[len(a)-1])
		return hookRun(w, a...)
	}
	dbExec = func(d dbTarget, sql string) error {
		if strings.Contains(sql, "web/secure/base_url") {
			ran = append(ran, "urls "+d.db+" "+strconv.FormatBool(strings.Contains(sql, "https://shop.test/")))
			if fail {
				return errors.New("no table")
			}
		}
		return exec(d, sql)
	}
	_, e, restore := ui.Capture(false)
	defer restore()
	err = start(p, startOpts{seed: seed()})
	return ran, e.String(), err
}

// snapshotFrom records in the snapshot folder dir that project made it.
func snapshotFrom(t *testing.T, project, dir string) string {
	t.Helper()
	f := filepath.Join(dir, "meta.json")
	b, _ := os.ReadFile(f)
	var m snapshotMeta
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	m.Project = project
	b, _ = json.Marshal(m)
	os.WriteFile(f, b, 0o644)
	return dir
}

// The data is loaded early in a start and its URLs are moved late: a start that ends in between, or
// a failing step, leaves it to the next one.
func TestStartMovesSeedURLsLater(t *testing.T) {
	empty := map[string]bool{"mysql": true}
	p, _, _, _ := seedStart(t, empty)
	p.Type, p.PerformanceMode, p.Hooks = "magento", "none", nil
	var updates int
	var fail error
	dbExec = func(_ dbTarget, sql string) error {
		if strings.Contains(sql, "web/secure/base_url") {
			updates++
			return fail
		}
		return nil
	}
	oldCert := ensureCert
	t.Cleanup(func() { ensureCert = oldCert })
	ensureCert = func(string, []string) error { return errors.New("host taken") }
	_, e, restore := ui.Capture(false)
	defer restore()
	dir := snapshotFrom(t, "other", snapshotElsewhere(t, "mysql"))
	if err := start(p, startOpts{seed: dir}); err == nil || updates != 0 {
		t.Fatalf("first start: %v, %d updates", err, updates)
	}
	ensureCert = oldCert
	empty["mysql"] = false
	for i, c := range []struct {
		fail error
		want int
	}{{errors.New("no table"), 1}, {nil, 2}, {nil, 2}} {
		fail = c.fail
		if err := start(p, startOpts{}); err != nil || updates != c.want {
			t.Errorf("start %d: %v, %d updates, want %d", i+2, err, updates, c.want)
		}
	}
	if strings.Contains(e.String(), "no longer in the container's home") {
		t.Errorf("lodev's own note is reported as the user's file: %s", e)
	}
	// Other data loaded in between has other URLs.
	g, _ := config.LoadGlobal()
	if err := deferSeedURLs(g, p); err != nil {
		t.Fatal(err)
	}
	writeSnapshot(t, "mine", snapshotTime, "mysql")
	if err := restoreSnapshot(p, snapshotEntry{name: "mine", dir: snapshotDir("shop", "mine")}, []string{"mysql"}); err != nil {
		t.Fatal(err)
	}
	if err := start(p, startOpts{}); err != nil || updates != 2 {
		t.Errorf("after a restore: %v, %d updates", err, updates)
	}
}

// The note about another project's URLs belongs to the SQL data: it comes and goes with it.
func TestSeedURLsFollowTheData(t *testing.T) {
	p, _, _, _ := seedStart(t, map[string]bool{"mysql": true, "mongodb": true})
	p.Type, p.PerformanceMode, p.Hooks = "magento", "none", nil
	g, _ := config.LoadGlobal()
	pending := func() bool { return seedURLsPending(g, p) }
	_, _, restore := ui.Capture(false)
	defer restore()
	dir := snapshotFrom(t, "other", snapshotElsewhere(t, "mysql", "mongodb"))
	load := dockerStream
	dockerStream = func(a []string, r io.Reader, w, e io.Writer) error {
		if slices.Contains(a, "lodev-mongodb") {
			return errors.New("no space left")
		}
		return load(a, r, w, e)
	}
	seed, err := snapshotAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	if seedEmptyDBs(p, seed); !pending() {
		t.Error("mysql is loaded, mongodb failed: its URLs are still the other project's")
	}
	dockerStream = func(a []string, r io.Reader, w, e io.Writer) error {
		if r == nil {
			io.WriteString(w, "a dump")
		}
		return load(a, r, w, e)
	}
	if err := createSnapshot(p, "before", false); err != nil {
		t.Fatal(err)
	}
	writeSnapshot(t, "mine", snapshotTime, "mysql", "mongodb")
	mine := snapshotEntry{name: "mine", dir: snapshotDir("shop", "mine")}
	if err := restoreSnapshot(p, mine, []string{"mongodb"}); err != nil || !pending() {
		t.Errorf("mongodb alone says nothing about the SQL data: %v", err)
	}
	if err := restoreSnapshot(p, mine, []string{"mysql"}); err != nil || pending() {
		t.Errorf("the project's own data: %v", err)
	}
	snaps, _ := snapshotsOf("shop")
	i := slices.IndexFunc(snaps, func(s snapshotEntry) bool { return s.name == "before" })
	if err := restoreSnapshot(p, snaps[i], []string{"mysql"}); err != nil || !pending() {
		t.Errorf("a snapshot from before the move: %v", err)
	}
}

// A snapshot from an older lodev names no project; its folder does.
func TestForeignSeed(t *testing.T) {
	t.Setenv("LODEV_HOME", t.TempDir())
	p := &config.Project{Name: "wt"}
	for _, c := range []struct {
		made, dir string
		want      bool
	}{
		{"", snapshotDir("shop", "seed"), true}, {"", snapshotDir("wt", "seed"), false}, {"", filepath.Join(t.TempDir(), "golden"), false},
		{"wt", filepath.Join(t.TempDir(), "golden"), false}, {"shop", snapshotDir("wt", "seed"), true},
	} {
		if got := foreignSeed(p, &snapshotEntry{dir: c.dir, meta: snapshotMeta{Project: c.made}}); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}

func TestSnapshotRecordsProject(t *testing.T) {
	snapshotShop(t, "mysql", "")
	if _, _, err := runConfig(t, newSnapshotCmd, "create", "a"); err != nil {
		t.Fatal(err)
	}
	if snaps, _ := snapshotsOf("shop"); len(snaps) != 1 || snaps[0].meta.Project != "shop" {
		t.Errorf("%+v", snaps)
	}
}

// Another project's data still has that project's URLs.
func TestStartSeedFolderMovesURLs(t *testing.T) {
	folder := func() string { return snapshotFrom(t, "other", snapshotElsewhere(t, "mysql", "mongodb")) }
	both := map[string]bool{"mysql": true, "mongodb": true}
	ran, _, err := seedFolder(t, both, folder, false)
	if err != nil || !slices.Equal(ran, []string{"--remove-orphans", "urls shop true", "cache:flush", "seeded", "started"}) {
		t.Errorf("ran %q %v", ran, err)
	}
	named := func() string { writeSnapshot(t, "golden", snapshotTime, "mysql"); return "golden" }
	if ran, _, err = seedFolder(t, both, named, false); err != nil || !slices.Equal(ran, []string{"--remove-orphans", "seeded", "started"}) {
		t.Errorf("the project's own snapshot: ran %q %v", ran, err)
	}
	// The project's own data has its own URLs, one per store: a folder of it is restored as it is.
	golden := func() string { return snapshotFrom(t, "shop", snapshotElsewhere(t, "mysql")) }
	if ran, _, err = seedFolder(t, both, golden, false); err != nil || !slices.Equal(ran, []string{"--remove-orphans", "seeded", "started"}) {
		t.Errorf("the project's own folder: ran %q %v", ran, err)
	}
	if ran, _, err = seedFolder(t, map[string]bool{"mongodb": true}, folder, false); err != nil || !slices.Equal(ran, []string{"--remove-orphans", "seeded", "started"}) {
		t.Errorf("only mongodb seeded: ran %q %v", ran, err)
	}
	ran, stderr, err := seedFolder(t, both, folder, true)
	if err != nil || !slices.Equal(ran, []string{"--remove-orphans", "urls shop true", "seeded", "started"}) || !strings.Contains(stderr, "warning: seed: Magento: no table") {
		t.Errorf("a failure only warns: ran %q %v, stderr %q", ran, err, stderr)
	}
}
