package cmd

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"lodev/internal/config"
	"lodev/internal/hosts"
	"lodev/internal/registry"
	"lodev/internal/ui"
)

// tldMove is one project's planned switch to the new TLD.
type tldMove struct {
	name string
	p    *config.Project
	// oldWeb is the web domains before the move: the rest of the registry entry is VIRTUAL_HOSTs
	oldWeb []string
	// docs are the config files that set domains, already edited, not yet written
	docs []*config.Doc
}

// retargetTLD moves every registered project from oldTLD to newTLD: their configs and the
// registry, the global tld, /etc/hosts, and whatever runs. Everything is checked before anything
// is written; a project that cannot move stops the whole change.
func retargetTLD(oldTLD, newTLD string, out io.Writer) error {
	if err := config.CheckTLD(newTLD); err != nil {
		return err
	}
	if oldTLD == newTLD {
		fmt.Fprintf(out, "tld is already .%s\n", newTLD)
		return nil
	}
	if newTLD == "local" && setupOS == "darwin" {
		fmt.Fprintln(out, ".local is resolved by mDNS on macOS: lookups can be slow or skip /etc/hosts; .test avoids it")
	}
	reg, err := registry.Load()
	if err != nil {
		return err
	}
	var moves []tldMove
	var skipped []string
	for _, name := range reg.Names() {
		// Its restart would stop the original.
		if _, err := loadOwn(reg[name].Path); errors.As(err, new(copyError)) {
			return fmt.Errorf("project %s: %w", name, err)
		}
		m, err := planTLDMove(name, reg[name].Path, oldTLD, newTLD)
		if errors.Is(err, fs.ErrNotExist) {
			ui.Warn("skipped %s: %s is gone (its /etc/hosts entry moves anyway)", name, config.ProjectPath(reg[name].Path))
			skipped = append(skipped, name)
			continue
		}
		if err != nil {
			return err
		}
		moves = append(moves, m)
	}

	for _, m := range moves {
		if err := m.write(); err != nil {
			return err
		}
		e := m.entry(reg[m.name].Domains, oldTLD, newTLD)
		e.CopyOf = reg[m.name].CopyOf
		reg[m.name] = e
	}
	for _, name := range skipped { // no config to read: move what the registry remembers
		e := reg[name]
		for i, d := range e.Domains {
			if base, ok := strings.CutSuffix(d, "."+oldTLD); ok {
				e.Domains[i] = base + "." + newTLD
			}
		}
		reg[name] = e
	}
	if err := reg.Save(); err != nil {
		return err
	}
	g, err := config.OpenDoc(config.GlobalPath())
	if err != nil {
		return err
	}
	g.Set([]string{"tld"}, newTLD)
	data, err := g.Bytes()
	if err == nil {
		err = g.Write(data)
	}
	if err != nil {
		return err
	}

	// The configs are on newTLD now: from here on a failure is finished by rerunning with --from-tld.
	rerun := fmt.Sprintf("rerun: lodev config-global --tld=%s --from-tld=%s", newTLD, oldTLD)
	// The same list servicesUp writes on newTLD, so its later write changes nothing (no second sudo prompt).
	blocks := []hosts.Block{{Name: "lodev-services", Domains: union(config.ReservedDomainsFor(newTLD), movedSharedHosts(oldTLD, newTLD))}}
	for _, m := range moves {
		blocks = append(blocks, hosts.Block{Name: m.name, Domains: reg[m.name].Domains})
	}
	for _, name := range skipped {
		blocks = append(blocks, hosts.Block{Name: name, Domains: reg[name].Domains})
	}
	if err := hosts.ApplyAll(blocks); err != nil { // one write: one sudo prompt, one backup of the original
		return fmt.Errorf("%w; %s", err, rerun)
	}
	var errs []error
	if containerRunning("lodev-traefik") {
		if err := servicesUpFn(); err != nil {
			errs = append(errs, err)
		}
	}
	running, err := runningWebContainers()
	if err != nil { // Docker down: nothing runs, so nothing needs a restart
		fmt.Fprintf(out, "could not list running projects (%v); start them to use the new domains\n", err)
	}
	for _, m := range moves {
		if containsString(running, config.WebContainer(m.name)) {
			if err := m.restart(); err != nil { // keep going: the others still need their new domains
				errs = append(errs, fmt.Errorf("restart %s: %w", m.name, err))
			}
		}
	}
	fmt.Fprintf(out, "TLD changed .%s → .%s: %d project(s) updated\n", oldTLD, newTLD, len(moves))
	if len(errs) > 0 {
		return fmt.Errorf("%w; %s", errors.Join(errs...), rerun)
	}
	return nil
}

// movedSharedHosts is the shared VIRTUAL_HOSTs of the merged services file moved from oldTLD to newTLD;
// none without that file or when it does not read on oldTLD (servicesUp then reports why).
func movedSharedHosts(oldTLD, newTLD string) []string {
	full, err := os.ReadFile(servicesFullFile())
	if err != nil {
		return nil
	}
	vs, err := virtualServices(full, "lodev-services", oldTLD, nil)
	if err != nil {
		return nil
	}
	var hs []string
	for _, v := range vs {
		for _, h := range v.Hosts {
			hs = append(hs, strings.TrimSuffix(h, "."+oldTLD)+"."+newTLD)
		}
	}
	return hs
}

// write saves the project's edited config files.
func (m tldMove) write() error {
	for _, d := range m.docs {
		data, err := d.Bytes()
		if err == nil {
			err = d.Write(data)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// entry is the project's registry entry on newTLD; old is the domains it had there.
func (m tldMove) entry(old []string, oldTLD, newTLD string) registry.Entry {
	return registry.Entry{Path: m.p.Root, Domains: slices.Concat(m.p.WebDomains(), m.extraHosts(old, oldTLD, newTLD))}
}

func (m tldMove) restart() error { return restartFn(m.p, startOpts{}) }

// extraHosts is the services' VIRTUAL_HOSTs among the registry entry's domains, moved to newTLD.
func (m tldMove) extraHosts(entry []string, oldTLD, newTLD string) []string {
	var out []string
	for _, d := range entry {
		if slices.Contains(m.oldWeb, d) || slices.Contains(m.p.WebDomains(), d) {
			continue
		}
		if base, ok := strings.CutSuffix(d, "."+oldTLD); ok {
			d = base + "." + newTLD
		}
		out = append(out, d)
	}
	return out
}

// planTLDMove reads one project, overrides included, and works out its domains on newTLD,
// without writing.
func planTLDMove(name, root, oldTLD, newTLD string) (tldMove, error) {
	data, err := os.ReadFile(config.ProjectPath(root))
	if err != nil {
		return tldMove{}, err
	}
	moveDomains := func(file string) (domains []string, found bool, err error) {
		var raw struct {
			Domains []string `yaml:"domains"`
		}
		if b, err := os.ReadFile(file); err != nil {
			return nil, false, err
		} else if err := yaml.Unmarshal(b, &raw); err != nil {
			return nil, false, fmt.Errorf("project %s: %w", name, err)
		}
		for _, d := range raw.Domains {
			if strings.HasSuffix(d, "."+newTLD) { // moved by an earlier run that failed later on
				domains = append(domains, d)
				continue
			}
			base, ok := strings.CutSuffix(d, "."+oldTLD)
			if !ok {
				return nil, false, fmt.Errorf("project %s: domain %q does not end in .%s", name, d, oldTLD)
			}
			domains = append(domains, base+"."+newTLD)
		}
		return domains, len(raw.Domains) > 0, nil
	}
	m := tldMove{name: name}
	own, hasDomains, err := moveDomains(config.ProjectPath(root))
	if err != nil {
		return tldMove{}, err
	}
	effective := own // the last file that sets domains wins, as when the project is read
	files, err := config.OverrideFiles(root)
	if err != nil {
		return tldMove{}, fmt.Errorf("project %s: %w", name, err)
	}
	for _, f := range files {
		ds, found, err := moveDomains(f)
		if err != nil {
			return tldMove{}, err
		}
		if !found {
			continue
		}
		d, err := config.OpenDoc(f)
		if err != nil {
			return tldMove{}, err
		}
		d.Set([]string{"domains"}, ds)
		m.docs = append(m.docs, d)
		effective = ds
	}
	var vErr *config.ValidationError
	p, err := config.ParseWithOverrides(root, data) // validated below against newTLD, not the current one
	if err != nil && !errors.As(err, &vErr) {
		return tldMove{}, fmt.Errorf("project %s: %w", name, err)
	}
	if hasDomains {
		d, err := config.OpenDoc(config.ProjectPath(root))
		if err != nil {
			return tldMove{}, err
		}
		d.Set([]string{"domains"}, own)
		m.docs = append(m.docs, d)
	}
	m.oldWeb = p.WebDomains()
	if len(effective) > 0 {
		p.Domains = effective
	} else {
		p.Domains = []string{p.Name + "." + newTLD}
	}
	if err := p.ValidateTLD(newTLD); err != nil {
		return tldMove{}, fmt.Errorf("project %s: %w", name, err)
	}
	m.p = p
	return m, nil
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
