package cmd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"lodev/internal/certs"
	"lodev/internal/config"
	"lodev/internal/registry"
	"lodev/internal/ui"
)

// The footprint: what lodev keeps for a project name, and the order it goes in.

// teardown removes name's runtime and registry entry; data deleted after it, or left by a failure, is orphan data clean deletes.
func teardown(reg registry.Registry, name string) error {
	if err := composeDownByName((&config.Project{Name: name}).ComposeProject()); err != nil {
		return err
	}
	if err := removeProjectImage(name); err != nil {
		return err
	}
	if err := applyHosts(name, nil); err != nil {
		return err
	}
	if err := certs.Remove(name); err != nil {
		return err
	}
	if err := removeProjectRoutes(name); err != nil {
		return err
	}
	if err := certs.SyncTraefik(); err != nil {
		return err
	}
	delete(reg, name)
	return reg.Save()
}

// projectData is what lodev keeps for project name outside its folder: the home and snapshot
// folders that exist, and its performance_mode volumes.
func projectData(g *config.Global, name string) (dirs, vols []string, err error) {
	for _, d := range []string{webHome(g, name), projectSnapshots(name)} {
		if _, err := os.Stat(d); err == nil {
			dirs = append(dirs, d)
		}
	}
	vols, err = projectVolumes(name)
	return dirs, vols, err
}

// dataList names dirs and vols for a prompt or a message.
func dataList(dirs, vols []string) string {
	items := slices.Clone(dirs)
	if len(vols) > 0 {
		items = append(items, "volumes "+strings.Join(vols, ", "))
	}
	return strings.Join(items, ", ")
}

func deleteData(dirs, vols []string) error {
	for _, d := range dirs {
		if err := os.RemoveAll(d); err != nil {
			return err
		}
	}
	for _, v := range vols {
		if _, err := dockerOutput("volume", "rm", v); err != nil {
			return err
		}
	}
	return nil
}

// dropDBSQL drops database name; the shared databases accept it from root.
func dropDBSQL(name string) string { return fmt.Sprintf("DROP DATABASE IF EXISTS `%s`", name) }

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
