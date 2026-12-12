package cmd

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"lodev/internal/config"
	"lodev/internal/registry"
	"lodev/internal/ui"
	"lodev/internal/update"
)

type imageInfo struct{ Ref, ID, Size string }

// goneProject is a registered project whose folder no longer exists, with the data lodev keeps for it.
type goneProject struct {
	name, path string
	dirs, vols []string
}

// unreachable is why path cannot be a deleted folder ("" if it can): Linux leaves an unmounted mount point empty.
func unreachable(path string) string {
	if !filepath.IsAbs(path) {
		return "its path is empty or relative"
	}
	parent := filepath.Dir(path)
	siblings, err := os.ReadDir(parent)
	if errors.Is(err, fs.ErrNotExist) {
		return "its parent folder " + parent + " is missing (a disk that is not mounted?)"
	}
	if err != nil {
		return "its parent folder " + parent + " cannot be read: " + err.Error()
	}
	if len(siblings) == 0 {
		return "its parent folder " + parent + " is empty (a disk that is not mounted?); if you deleted it, add any file to " + parent + " and run lodev clean again"
	}
	return ""
}

// goneProjects are the registered projects whose folder does not exist.
func goneProjects(g *config.Global, reg registry.Registry) ([]goneProject, error) {
	var out []goneProject
	for _, name := range reg.Names() {
		path := reg[name].Path
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if why := unreachable(path); why != "" {
			ui.Warn("%s (%s): %s; skipped", name, path, why)
			continue
		}
		dirs, vols, err := projectData(g, name)
		if err != nil {
			return nil, err
		}
		out = append(out, goneProject{name, path, dirs, vols})
	}
	return out, nil
}

// orphanData is lodev's data for names it no longer knows: <data>/web/<x>-web and snapshots/<x>
// folders, and volumes labelled lodev.project=<x> (shared services' volumes carry no such label).
func orphanData(g *config.Global, reg registry.Registry) (dirs, vols []string, err error) {
	known := func(name string) bool { _, ok := reg[name]; return ok }
	for dir, suffix := range map[string]string{webHomes(g): webHomeSuffix, snapshotsRoot(): ""} {
		entries, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, nil, err
		}
		for _, e := range entries {
			if name, ok := strings.CutSuffix(e.Name(), suffix); e.IsDir() && ok && !known(name) {
				dirs = append(dirs, filepath.Join(dir, e.Name()))
			}
		}
	}
	slices.Sort(dirs)
	ls, err := dockerOutput("volume", "ls", "-f", "label=lodev.project", "--format", `{{.Name}}\t{{.Label "lodev.project"}}`)
	if err != nil {
		return nil, nil, err
	}
	// Volumes are global but the registry is per LODEV_HOME: a project with a container is live somewhere.
	names, err := dockerOutput("ps", "-a", "--filter", "name=^lodev-", "--format", "{{.Names}}")
	if err != nil {
		return nil, nil, err
	}
	containers := strings.Fields(names)
	for _, l := range strings.Split(ls, "\n") {
		if v, name, ok := strings.Cut(l, "\t"); ok && name != "" && !known(name) && !slices.Contains(containers, config.WebContainer(name)) {
			vols = append(vols, v)
		}
	}
	if len(reg) == 0 && len(dirs)+len(vols) > 0 {
		ui.Warn("no project is registered in %s, so lodev cannot tell its data from a live project's; left alone. Run lodev create in each project folder to register it", config.Home())
		return nil, nil, nil
	}
	return dirs, vols, nil
}

// oldSnapshots are the snapshots of the projects whose folder exists, all but each one's newest,
// as rows of folder and size.
func oldSnapshots(reg registry.Registry) ([][]string, error) {
	var rows [][]string
	for _, name := range reg.Names() {
		if _, err := os.Stat(reg[name].Path); err != nil {
			continue
		}
		snaps, err := snapshotsOf(name)
		if err != nil {
			return nil, err
		}
		for _, e := range snaps[min(1, len(snaps)):] {
			rows = append(rows, []string{snapshotDir(name, e.name), humanSize(e.size)})
		}
	}
	return rows, nil
}

// removeGone tears gp down as lodev remove would, from its name alone (its config is gone with
// its folder). Its database stays: without the config lodev cannot tell which one it was.
func removeGone(reg registry.Registry, gp goneProject, out io.Writer) error {
	p := &config.Project{Name: gp.name}
	if err := composeDownByName(p.ComposeProject()); err != nil {
		return err
	}
	if err := retire(gp.name); err != nil {
		return err
	}
	if err := deleteData(gp.dirs, gp.vols); err != nil {
		return err
	}
	delete(reg, gp.name)
	if err := reg.Save(); err != nil {
		return err
	}
	fmt.Fprintf(out, "Removed %s\n", gp.name)
	return nil
}

// withTag gives a bare image name docker's implied :latest, so refs compare as docker images lists them.
func withTag(ref string) string {
	if i := strings.LastIndex(ref, "/"); !strings.Contains(ref[i+1:], ":") {
		return ref + ":latest"
	}
	return ref
}

// cleanKeep is what this lodev still runs on: the current PHP images, OpenSearch image, mkcert and
// the registered projects' images, plus the registry image a stable release pulled. Nightly and dev
// builds build the base image here, so no registry image is theirs.
func cleanKeep(g *config.Global, reg registry.Registry) map[string]bool {
	keep := map[string]bool{"lodev/opensearch:" + g.Versions["opensearch"]: true, "lodev/elasticsearch:" + g.Versions["elasticsearch"]: true, "lodev/mkcert:latest": true}
	if update.Stable(config.ImageTag) {
		keep[config.RegistryImage()] = true
	}
	for _, v := range config.SupportedPHP {
		keep[withTag(config.PHPImage(v))] = true
	}
	for name := range reg {
		keep[withTag(config.ProjectImage(name))] = true
	}
	return keep
}

// cleanCandidates are lodev's images (its own and the registry's) no container uses (by ref or by
// ID, as `docker ps -a` shows them) and lodev does not keep.
func cleanCandidates(imgs []imageInfo, used, keep map[string]bool) []imageInfo {
	var out []imageInfo
	for _, img := range imgs {
		if !strings.HasPrefix(img.Ref, "lodev/") && !strings.HasPrefix(img.Ref, config.RegistryRepo+":") || keep[img.Ref] {
			continue
		}
		inUse := false
		for u := range used {
			if withTag(u) == img.Ref || strings.HasPrefix(img.ID, u) || strings.HasPrefix(u, img.ID) {
				inUse = true
				break
			}
		}
		if !inUse {
			out = append(out, img)
		}
	}
	return out
}

func runClean(c *cobra.Command) error {
	dry, _ := c.Flags().GetBool("dry-run")
	yes, _ := c.Flags().GetBool("yes")
	keepCache, _ := c.Flags().GetBool("keep-cache")
	g, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	reg, err := registry.Load()
	if err != nil {
		return err
	}
	list, err := dockerOutput("images", "--filter", "reference=lodev/*", "--filter", "reference="+config.RegistryRepo, "--format", "{{.Repository}}:{{.Tag}}\t{{.ID}}\t{{.Size}}")
	if err != nil {
		return err
	}
	var imgs []imageInfo
	for _, l := range strings.Split(list, "\n") {
		if f := strings.Split(l, "\t"); len(f) == 3 {
			imgs = append(imgs, imageInfo{f[0], f[1], f[2]})
		}
	}
	ps, err := dockerOutput("ps", "-a", "--format", "{{.Image}}")
	if err != nil {
		return err
	}
	used := map[string]bool{}
	for _, u := range strings.Fields(ps) {
		used[u] = true
	}
	cands := cleanCandidates(imgs, used, cleanKeep(g, reg))
	gone, err := goneProjects(g, reg)
	if err != nil {
		return err
	}
	orphanDirs, orphanVols, err := orphanData(g, reg)
	if err != nil {
		return err
	}
	oldSnaps, err := oldSnapshots(reg)
	if err != nil {
		return err
	}
	out := c.OutOrStdout()
	if len(gone) > 0 {
		rows := make([][]string, len(gone))
		for i, gp := range gone {
			rows[i] = []string{gp.name, gp.path, strings.TrimPrefix(dataList(gp.dirs, gp.vols)+", image "+config.ProjectImage(gp.name), ", ")}
		}
		fmt.Fprintln(out, "Projects whose folder is gone (container, hosts entries, certificate and route go too):")
		printTable(out, []string{"PROJECT", "PATH", "DATA"}, rows)
		fmt.Fprintln(out, "Their databases, if any, are kept. To drop one (lodev-mariadb and mariadb for MariaDB):")
		for _, gp := range gone {
			fmt.Fprintf(out, "  docker exec lodev-mysql mysql -uroot -proot -e 'DROP DATABASE IF EXISTS `%s`'\n", (&config.Project{Name: gp.name}).DBName())
		}
	}
	if len(orphanDirs)+len(orphanVols) > 0 {
		var rows [][]string
		for _, d := range orphanDirs {
			rows = append(rows, []string{d})
		}
		for _, v := range orphanVols {
			rows = append(rows, []string{"volume " + v})
		}
		fmt.Fprintln(out, "Data of projects lodev no longer knows:")
		printTable(out, []string{"DATA"}, rows)
	}
	if len(oldSnaps) > 0 {
		fmt.Fprintln(out, "Older snapshots (each project keeps its newest):")
		printTable(out, []string{"SNAPSHOT", "SIZE"}, oldSnaps)
	}
	if len(cands) > 0 {
		rows := make([][]string, len(cands))
		for i, img := range cands {
			rows[i] = []string{img.Ref, img.Size}
		}
		printTable(out, []string{"IMAGE", "SIZE"}, rows)
	}
	if !keepCache {
		df, _ := dockerOutput("system", "df", "--format", "{{.Type}}\t{{.Reclaimable}}")
		cache := "?"
		for _, l := range strings.Split(df, "\n") {
			if t, v, ok := strings.Cut(l, "\t"); ok && t == "Build Cache" {
				cache = v
			}
		}
		fmt.Fprintf(out, "Build cache older than 7 days (of %s reclaimable): Docker's build cache, shared by every project on this machine\n", cache)
	}
	if len(cands) == 0 && len(gone) == 0 && len(orphanDirs)+len(orphanVols) == 0 && len(oldSnaps) == 0 && keepCache {
		fmt.Fprintln(out, "Nothing to clean.")
		return nil
	}
	if dry || !confirm("Delete these?", yes) {
		return nil
	}
	// One item that fails is reported; the rest still go.
	failed := 0
	fail := func(what string, err error) {
		ui.Warn("%s: %v", what, err)
		failed++
	}
	for _, gp := range gone {
		if err := removeGone(reg, gp, out); err != nil {
			fail(gp.name, err)
		}
	}
	for _, d := range orphanDirs {
		if err := deleteData([]string{d}, nil); err != nil {
			fail(d, err)
		}
	}
	for _, v := range orphanVols {
		if err := deleteData(nil, []string{v}); err != nil {
			fail(v, err)
		}
	}
	for _, row := range oldSnaps {
		if err := os.RemoveAll(row[0]); err != nil {
			fail(row[0], err)
		}
	}
	removed := 0
	for _, img := range cands {
		if _, err := dockerOutput("rmi", img.Ref); err != nil {
			ui.Warn("could not remove %s: %v", img.Ref, err)
			continue
		}
		removed++
	}
	ui.Success("Removed %d image(s)", removed)
	if !keepCache {
		// docker prints the space it reclaimed.
		if err := dockerRun("builder", "prune", "-f", "--filter", "until=168h"); err != nil {
			fail("build cache", err)
		}
	}
	if failed > 0 {
		return fmt.Errorf("clean: %d item(s) could not be removed (see the warnings above)", failed)
	}
	return nil
}

func newCleanCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "clean",
		Short: "Remove projects whose folder is gone, data of unknown projects, older snapshots, unused lodev images and old build cache",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return withLock(func() error { return runClean(c) })
		},
	}
	c.Flags().Bool("dry-run", false, "only list what would be removed")
	c.Flags().Bool("yes", false, "do not ask before removing")
	c.Flags().Bool("keep-cache", false, "leave Docker's build cache alone")
	return c
}

func init() { rootCmd.AddCommand(newCleanCmd()) }
