package cmd

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"lodev/internal/config"
	"lodev/internal/ui"
)

// seedURLsNote is the file in the project's home folder that says a seed's URLs still have to be
// moved: start loads the data early and can move them only once the web container runs, so a start
// that ends in between, or a step that fails, leaves it to the next start.
const seedURLsNote = ".lodev-seed-urls"

func seedURLsFile(g *config.Global, p *config.Project) string {
	return filepath.Join(projectHome(g, p), seedURLsNote)
}

// foreignSeed reports whether seed is another project's data, with that project's URLs.
func foreignSeed(p *config.Project, seed *snapshotEntry) bool {
	made := seed.meta.Project
	if dir := filepath.Dir(seed.dir); made == "" && filepath.Dir(dir) == snapshotsRoot() { // an older lodev names it only there
		made = filepath.Base(dir)
	}
	if made == "" {
		ui.Info("seed: snapshot %s does not say which project made it (an older lodev did): its URLs and search index prefix are kept", seed.name)
	}
	return made != "" && made != p.Name
}

// deferSeedURLs notes that p's database has another project's URLs.
func deferSeedURLs(g *config.Global, p *config.Project) error {
	// First: it moves an older lodev's home only while the new one does not exist.
	if err := migrateHome(g, p); err != nil {
		return err
	}
	f := seedURLsFile(g, p)
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		return err
	}
	return os.WriteFile(f, nil, 0o644)
}

// seedURLsPending reports whether p's database still has another project's URLs.
func seedURLsPending(g *config.Global, p *config.Project) bool {
	_, err := os.Stat(seedURLsFile(g, p))
	return err == nil
}

// dropSeedURLs forgets the note: p's database gets other data.
func dropSeedURLs(g *config.Global, p *config.Project) error {
	if err := os.Remove(seedURLsFile(g, p)); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// moveSeedURLs moves the URLs deferSeedURLs noted to p's domain. A failure only warns: the site runs.
func moveSeedURLs(g *config.Global, p *config.Project) error {
	if !seedURLsPending(g, p) {
		return nil
	}
	err := afterImport(p, dbTarget{p.DB(), p.DBName()}, true)
	var kept urlsKept
	switch {
	case errors.As(err, &kept):
		ui.Warn("seed: %s", kept.advice("run lodev restart"))
		if kept.retry {
			return nil
		}
	case err != nil:
		ui.Warn("seed: %v; lodev restart tries again", err)
		return nil
	}
	return dropSeedURLs(g, p)
}
