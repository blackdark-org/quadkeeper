package component

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/blackdark-org/quadkeeper/internal/unitfile"
)

// Unit is a systemd unit that a component brings along.
type Unit struct {
	// Source is the file in the component that defines it.
	Source string `json:"source"`
	Name   string `json:"name"`
	// Run is false for jobs, which only their trigger starts, and for image units.
	Run bool `json:"run"`
	// Enable is true for plain units with an [Install] section. Quadlet's generator handles its own.
	Enable bool `json:"enable,omitempty"`
	// Healthcheck is true for containers that Podman checks, by the unit or by the image.
	Healthcheck bool `json:"healthcheck,omitempty"`
}

// Settles tells whether the unit has to stay up for a while to count as working. The others are done once they are active.
func (u Unit) Settles() bool {
	return !u.Healthcheck && slices.Contains([]string{".container", ".pod", ".service"}, path.Ext(u.Source))
}

// Generated maps the path of each Quadlet file to the unit Podman generated from it.
type Generated map[string]GeneratedUnit

type GeneratedUnit struct {
	Name string
	Text []byte
}

// Units lists all units of the component, given what Podman generated from its Quadlet files.
func (c Component) Units(generated Generated) ([]Unit, error) {
	var units []Unit
	triggered := map[string]bool{}
	for _, f := range c.Files {
		kind := Classify(f.Path)
		if kind != Quadlet && kind != Plain {
			continue
		}
		name, text := path.Base(f.Path), f.Data
		if kind == Quadlet {
			name, text = generated[f.Path].Name, generated[f.Path].Text
		}
		merged, err := c.merge(text, name+".d")
		if err != nil {
			return nil, &FileError{f.Path, err}
		}
		if target := triggers(name, merged); target != "" {
			triggered[target] = true
		}
		units = append(units, Unit{
			Source: f.Path,
			Name:   name,
			Run:    merged.Last("Service", "Type") != "oneshot" || slices.Contains([]string{".network", ".volume"}, path.Ext(f.Path)),
			Enable: kind == Plain && merged.HasSection("Install"),
		})
	}
	for i := range units {
		if triggered[units[i].Name] || path.Ext(units[i].Source) == ".image" {
			units[i].Run = false
		}
	}
	return units, nil
}

type FileError struct {
	Path string
	Err  error
}

func (e *FileError) Error() string { return e.Path + ": " + e.Err.Error() }
func (e *FileError) Unwrap() error { return e.Err }

func (c Component) merge(text []byte, dropInDir string) (unitfile.File, error) {
	merged, err := unitfile.Parse(text)
	if err != nil {
		return nil, err
	}
	for _, f := range c.Files {
		if path.Dir(f.Path) != dropInDir || path.Ext(f.Path) != ".conf" {
			continue
		}
		dropIn, err := unitfile.Parse(f.Data)
		if err != nil {
			return nil, err
		}
		merged = append(merged, dropIn...)
	}
	return merged, nil
}

func triggers(name string, unit unitfile.File) string {
	ext := path.Ext(name)
	explicit := ""
	switch ext {
	case ".timer":
		explicit = unit.Last("Timer", "Unit")
	case ".path":
		explicit = unit.Last("Path", "Unit")
	case ".socket":
		explicit = unit.Last("Socket", "Service")
	default:
		return ""
	}
	if explicit != "" {
		return explicit
	}
	return strings.TrimSuffix(name, ext) + ".service"
}

// Affected returns the names of units that have to restart when the component changes from old to c.
// restartOn names further files for some units, and dir is the absolute directory its config files are installed to.
func (c Component) Affected(old Component, units []Unit, restartOn map[string][]string, dir string) map[string]bool {
	changed := map[string]bool{}
	for _, f := range c.Files {
		if before, ok := old.File(f.Path); !ok || before.Exec != f.Exec || string(before.Data) != string(f.Data) {
			changed[f.Path] = true
		}
	}
	for _, f := range old.Files {
		if _, ok := c.File(f.Path); !ok {
			changed[f.Path] = true
		}
	}

	affected := map[string]bool{}
	pods := map[string]bool{}
	for _, u := range units {
		if c.unitChanged(u, changed, restartOn[u.Source], dir) {
			affected[u.Name] = true
			if path.Ext(u.Source) == ".pod" {
				pods[path.Base(u.Source)] = true
			}
		}
	}
	// Restarting a pod restarts its containers, so their health has to be checked anew as well.
	for _, u := range units {
		if merged, err := c.quadlet(u.Source); err == nil && pods[merged.Last("Container", "Pod")] {
			affected[u.Name] = true
		}
	}
	return affected
}

func (c Component) unitChanged(u Unit, changed map[string]bool, restartOn []string, dir string) bool {
	var text strings.Builder
	for p := range changed {
		if belongsTo(p, u) || slices.ContainsFunc(restartOn, func(listed string) bool { return contains(listed, p) }) {
			return true
		}
	}
	for _, f := range c.Files {
		if belongsTo(f.Path, u) {
			text.Write(f.Data)
			text.WriteByte('\n')
		}
	}
	words := referenceSeparators.Split(text.String(), -1)
	for p := range changed {
		switch Classify(p) {
		case Config:
			if references(words, p, dir) {
				return true
			}
		case PodmanSecret:
			if usesSecret(text.String(), path.Base(p)) {
				return true
			}
		}
	}
	return false
}

// usesSecret finds Secret=name in Quadlet files and --secret name in command lines.
func usesSecret(text, name string) bool {
	for line := range strings.Lines(text) {
		if strings.Contains(strings.ToLower(line), "secret") && slices.Contains(referenceSeparators.Split(line, -1), name) {
			return true
		}
	}
	return false
}

func belongsTo(p string, u Unit) bool {
	return p == u.Source || path.Dir(p) == u.Source+".d" || path.Dir(p) == u.Name+".d"
}

var referenceSeparators = regexp.MustCompile(`[\s:=,"']+`)

func references(words []string, file, dir string) bool {
	for _, word := range words {
		if relative, ok := strings.CutPrefix(word, "."); ok && (relative == "" || relative[0] == '/') {
			if contains(path.Clean("./"+relative), file) {
				return true
			}
			continue
		}
		if relative, ok := strings.CutPrefix(word, dir); ok && (relative == "" || relative[0] == '/') {
			if contains(path.Clean("./"+relative), file) {
				return true
			}
		}
	}
	return false
}

func contains(dirOrFile, file string) bool {
	return dirOrFile == "." || dirOrFile == file || strings.HasPrefix(file, dirOrFile+"/")
}

// FixedResourceChanged names a network or volume that differs from old. Podman cannot change one in place.
func (c Component) FixedResourceChanged(old Component) string {
	for _, f := range c.Files {
		if ext := path.Ext(f.Path); ext != ".network" && ext != ".volume" || Classify(f.Path) != Quadlet {
			continue
		}
		if _, existed := old.File(f.Path); !existed {
			continue
		}
		if !slices.EqualFunc(c.withDropIns(f.Path), old.withDropIns(f.Path), func(a, b File) bool {
			return a.Path == b.Path && string(a.Data) == string(b.Data)
		}) {
			return f.Path
		}
	}
	return ""
}

func (c Component) withDropIns(source string) []File {
	var files []File
	for _, f := range c.Files {
		if f.Path == source || path.Dir(f.Path) == source+".d" {
			files = append(files, f)
		}
	}
	return files
}
