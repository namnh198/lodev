package cmd

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"lodev/internal/config"
	"lodev/internal/docker"
	"lodev/internal/templates"
	"lodev/internal/ui"
)

// projectVolumes is the names of the volumes labelled for the project, whatever the current config says.
func projectVolumes(name string) ([]string, error) {
	vols, err := labeledVolumes(false)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, v := range slices.Sorted(maps.Keys(vols)) {
		if vols[v] == name {
			out = append(out, v)
		}
	}
	return out, nil
}

// ensureVolumes creates the project's cached volume if needed and fills each missing subfolder from
// its old per-folder volume, else the host (volume_dirs only), else empty; it returns what compose
// mounts. img is the project image.
func ensureVolumes(p *config.Project, g *config.Global, img string) ([]templates.Volume, error) {
	have, err := projectVolumes(p.Name)
	if err != nil {
		return nil, err
	}
	cached := config.CachedVolume(p.Name)
	var vols []templates.Volume
	sources := map[string]string{}   // subfolder → its report line
	emptyDirs := map[string]string{} // subfolder → folder, for those that start empty
	args := []string{"run", "--rm", "--user", "0", "--entrypoint", "sh", "-v", cached + ":/c"}
	var script strings.Builder
	for _, d := range p.VolumeDirsFor(g) {
		host := filepath.Join(p.Root, filepath.FromSlash(d.Path))
		fi, err := os.Lstat(host)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if err == nil && fi.Mode()&fs.ModeSymlink != 0 {
			ui.Warn("%s is a symlink on the host; not putting it in a volume", d.Path)
			continue
		}
		sub := config.VolumeSubpath(d.Path)
		from := fmt.Sprintf("/from/%d", len(vols))
		fill := "cp -a " + from + " /c/" + sub
		switch old := config.VolumeName(p.Name, d.Path); {
		case old != cached && slices.Contains(have, old):
			args = append(args, "-v", old+":"+from+":ro")
			sources[sub] = d.Path + ": copied from volume " + old
		case d.Seed && err == nil && fi.IsDir():
			args = append(args, "-v", host+":"+from+":ro")
			sources[sub] = d.Path + ": copied from the host"
		default:
			fill = "mkdir /c/" + sub
			emptyDirs[sub] = d.Path
			sources[sub] = d.Path + ": starts empty (host files are untouched, the container no longer sees them)"
		}
		// A failed fill leaves no subfolder, so the next start retries it.
		fmt.Fprintf(&script, "if [ ! -e /c/%[1]s ]; then %[2]s || { rm -rf /c/%[1]s; exit 1; }; echo filled %[1]s; fi\n", sub, fill)
		vols = append(vols, templates.Volume{Name: cached, Dir: d.Path, Subpath: sub})
	}
	if len(vols) > 0 {
		if err := checkEngine(); err != nil {
			return nil, err
		}
		if err := ensureCachedVolume(p.Name, cached); err != nil {
			return nil, err
		}
		script.WriteString("ls -A1 /c")
		// The image's entrypoint would start supervisord: run sh itself, as root to keep the owners.
		out, err := dockerOutput(append(args, img, "-c", script.String())...)
		if err != nil {
			return nil, fmt.Errorf("prepare volume %s: %w", cached, err)
		}
		var report, extra, empty []string
		for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
			if l == "" {
				continue
			}
			if sub, ok := strings.CutPrefix(l, "filled "); ok {
				report = append(report, sources[sub])
				if d, ok := emptyDirs[sub]; ok {
					empty = append(empty, d)
				}
			} else if !slices.ContainsFunc(vols, func(v templates.Volume) bool { return v.Subpath == l }) {
				extra = append(extra, l)
			}
		}
		reportFilled(p, report, empty)
		if len(extra) > 0 {
			ui.Info("unused folders in %s: %s", cached, strings.Join(extra, ", "))
		}
	}
	var unused []string
	for _, n := range have {
		if !slices.ContainsFunc(vols, func(v templates.Volume) bool { return v.Name == n }) {
			unused = append(unused, n)
		}
	}
	if len(unused) > 0 {
		ui.Info("unused volumes: %s (docker volume rm …)", strings.Join(unused, ", "))
	}
	return vols, nil
}

// checkEngine refuses an engine below 26, which cannot mount a volume subpath.
func checkEngine() error {
	v, err := dockerServerVersion()
	if err != nil {
		return err
	}
	major, _, _ := strings.Cut(v, ".")
	if n, err := strconv.Atoi(major); err != nil || n < 26 {
		return fmt.Errorf("performance_mode bind needs Docker Engine 26 or later (found %s); upgrade Docker or run lodev config --performance-mode=none", v)
	}
	return nil
}

// ensureCachedVolume creates the project's cached volume, or checks that an existing one is the project's.
func ensureCachedVolume(project, name string) error {
	if owner, err := dockerOutput("volume", "inspect", "-f", `{{index .Labels "`+docker.ProjectLabel+`"}}`, name); err == nil {
		if owner = strings.TrimSpace(owner); owner != project {
			return fmt.Errorf("volume %s belongs to project %q (or was not made by lodev); remove the volume", name, owner)
		}
		return nil
	}
	_, err := dockerOutput("volume", "create", "--label", docker.ProjectLabel+"="+project, name)
	return err
}

// reportFilled prints the subfolders filled on this start, then what to run next for the empty ones.
func reportFilled(p *config.Project, report, empty []string) {
	if len(report) == 0 {
		return
	}
	for _, l := range report {
		ui.Info("%s", l)
	}
	var hint []string
	if p.Type != "nextjs" && slices.Contains(empty, "node_modules") && p.HasNodeLockfile() { // its daemon installs with the lockfile's manager; npm would make a package-lock.json
		hint = append(hint, "run lodev npm install")
	}
	if p.Type == "magento" && slices.Contains(empty, "generated") {
		hint = append(hint, "lodev magento setup:di:compile if you need generated code up front")
	}
	hint = append(hint, "lodev config --performance-mode=none turns it off")
	if len(p.Daemons()) > 0 {
		hint = append(hint, "daemons retry on their own, lodev restart forces it")
	}
	ui.Info("hint: %s", strings.Join(hint, "; "))
}
