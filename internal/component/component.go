// Package component describes the files of one component and what they mean to systemd.
package component

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	settingsFile = "component.toml"
	// Drop-ins apply in the order of their names, so this one has to sort last.
	pinFile = "zzz-quadkeeper-image.conf"
	// ReservedPrefix starts the names of files that are still being written.
	ReservedPrefix = ".quadkeeper-"
)

type File struct {
	// Path is relative to the component. Podman secrets have one as well, see secretPath.
	Path string
	Exec bool
	Data []byte
}

type Component struct {
	Name string
	// Files are sorted by path.
	Files    []File
	Settings Settings
	// Problem says why the files cannot be used, as far as the repository alone shows it.
	Problem string
}

type Kind int

const (
	Config Kind = iota
	Quadlet
	QuadletDropIn
	Plain
	PlainDropIn
	PodmanSecret
)

const secretDir = ".podman-secrets"

// secretPath is where a component keeps the value of a Podman secret among its files, so that a secret is saved,
// compared and rolled back like any other file.
func secretPath(name string) string { return secretDir + "/" + name }

// Podman refuses secrets of this size and above.
const maxSecretSize = 512000

var (
	quadletTypes     = []string{".container", ".pod", ".network", ".volume", ".image"}
	unsupportedTypes = []string{".build", ".kube", ".artifact"}
	plainTypes       = []string{".service", ".timer", ".socket", ".path", ".target", ".mount", ".automount", ".slice"}
	// Podman ignores more kinds of space around a key than Go does.
	pathInName = regexp.MustCompile(`(?m)^[^A-Za-z\n]*(ServiceName|Alias|DefaultInstance)[^A-Za-z=\n]*=.*/`)
	validName  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
)

// New builds a component from its rendered files. problem is set when something is wrong with them already.
// secret returns the value for a key of the instance's secrets.
func New(name string, files []File, problem string, secret func(key string) ([]byte, error)) Component {
	c := Component{Name: name, Settings: DefaultSettings, Problem: problem}
	for _, f := range files {
		if f.Path != settingsFile {
			c.Files = append(c.Files, f)
			continue
		}
		settings, err := parseSettings(f.Data)
		if err == nil {
			c.Settings = settings
		} else if c.Problem == "" {
			c.Problem = settingsFile + ": " + err.Error()
		}
	}
	if c.Problem == "" {
		c.Problem = c.check()
	}
	if c.Problem == "" {
		c.Problem = c.addSecrets(secret)
	}
	slices.SortFunc(c.Files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	return c
}

func (c *Component) addSecrets(secret func(key string) ([]byte, error)) string {
	for _, name := range slices.Sorted(maps.Keys(c.Settings.PodmanSecrets)) {
		if !validName.MatchString(name) {
			return fmt.Sprintf("podman_secrets: %q is not a valid name", name)
		}
		value, err := secret(c.Settings.PodmanSecrets[name])
		if err != nil {
			return "podman_secrets: " + err.Error()
		}
		if len(value) == 0 || len(value) >= maxSecretSize {
			return fmt.Sprintf("podman_secrets: %s has %d bytes; Podman accepts 1 to %d", name, len(value), maxSecretSize-1)
		}
		c.Files = append(c.Files, File{Path: secretPath(name), Data: value})
	}
	return ""
}

// CheckName has to pass before anything uses the name of a component as the name of a directory.
func CheckName(name string) error {
	if !validName.MatchString(name) || strings.HasSuffix(name, ".d") {
		return fmt.Errorf("%q is not a valid component name: it may only contain letters, digits, dots, underscores and hyphens, and may not end in .d", name)
	}
	return nil
}

func (c Component) check() string {
	for _, f := range c.Files {
		ext := path.Ext(f.Path)
		kind := Classify(f.Path)
		dir := path.Base(path.Dir(f.Path))
		switch {
		case !filepath.IsLocal(f.Path):
			return f.Path + ": the path leads out of the component"
		case slices.Contains(unsupportedTypes, ext) && !strings.HasSuffix(dir, ".d"):
			return fmt.Sprintf("%s: %s files are not supported", f.Path, ext)
		case (kind == Quadlet || kind == Plain) && strings.Contains(path.Base(f.Path), "@"):
			return f.Path + ": template units are not supported"
		case slices.Contains(quadletTypes, "."+strings.TrimSuffix(dir, ".d")) && strings.HasSuffix(dir, ".d"):
			return f.Path + ": this drop-in would apply to every component"
		case path.Base(f.Path) == pinFile || kind == PodmanSecret || strings.Contains("/"+f.Path, "/"+ReservedPrefix):
			return f.Path + ": the name is reserved"
		case slices.ContainsFunc(c.Files, func(other File) bool { return strings.HasPrefix(other.Path, f.Path+"/") }):
			return f.Path + ": the component also has a directory of this name"
		}
		if kind == Quadlet || kind == QuadletDropIn {
			if key := pathAsName(string(f.Data)); key != "" {
				return f.Path + ": " + key + " has to be a name, not a path"
			}
		}
	}
	return c.checkRestartOn()
}

// pathAsName finds a key whose value Podman's generator uses as a file name although it leads to another directory.
// Podman skips comments and empty lines inside a continued value.
func pathAsName(text string) string {
	var joined strings.Builder
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		line, isContinued := strings.CutSuffix(line, `\`)
		joined.WriteString(line)
		if !isContinued {
			joined.WriteByte('\n')
		}
	}
	if match := pathInName.FindStringSubmatch(joined.String()); match != nil {
		return match[1]
	}
	return ""
}

func (c Component) checkRestartOn() string {
	for unit, files := range c.Settings.RestartOn {
		for _, p := range append([]string{unit}, files...) {
			if !slices.ContainsFunc(c.Files, func(f File) bool { return contains(p, f.Path) }) {
				return "restart_on: the component has no file " + p
			}
		}
	}
	return ""
}

// Classify tells where a file belongs. Quadlet searches its directories recursively, systemd does not.
func Classify(p string) Kind {
	if strings.HasPrefix(p, secretDir+"/") {
		return PodmanSecret
	}
	ext := path.Ext(p)
	dir := path.Dir(p)
	if unit, isDropIn := strings.CutSuffix(path.Base(dir), ".d"); isDropIn && ext == ".conf" {
		if slices.Contains(quadletTypes, path.Ext(unit)) {
			return QuadletDropIn
		}
		if path.Dir(dir) == "." && slices.Contains(plainTypes, path.Ext(unit)) {
			return PlainDropIn
		}
	}
	if slices.Contains(quadletTypes, ext) {
		return Quadlet
	}
	if dir == "." && slices.Contains(plainTypes, ext) {
		return Plain
	}
	return Config
}

// MisplacedUnits returns files that look like systemd units but are installed as config files.
func (c Component) MisplacedUnits() []string {
	return slices.DeleteFunc(c.Paths(), func(p string) bool {
		ext := path.Ext(p)
		if unit, isDropIn := strings.CutSuffix(path.Base(path.Dir(p)), ".d"); isDropIn && ext == ".conf" {
			ext = path.Ext(unit)
		}
		return Classify(p) != Config || ext != ".swap" && !slices.Contains(plainTypes, ext)
	})
}

func (c Component) File(p string) (File, bool) {
	i, ok := slices.BinarySearchFunc(c.Files, p, func(f File, p string) int { return strings.Compare(f.Path, p) })
	if !ok {
		return File{}, false
	}
	return c.Files[i], true
}

// HasQuadlet tells whether one of the Quadlet files has this name.
func (c Component) HasQuadlet(name string) bool {
	return slices.ContainsFunc(c.Files, func(f File) bool { return path.Base(f.Path) == name && Classify(f.Path) == Quadlet })
}

func (c Component) Paths() []string {
	paths := make([]string, len(c.Files))
	for i, f := range c.Files {
		paths[i] = f.Path
	}
	return paths
}

// Claims returns the names among files that only one component of an instance can use.
func Claims(files []string) []string {
	var names []string
	for _, p := range files {
		switch Classify(p) {
		case Quadlet, Plain:
			names = append(names, path.Base(p))
		case PodmanSecret:
			names = append(names, "Podman secret "+path.Base(p))
		}
	}
	return names
}

// Version identifies the content. The key keeps secret values from being guessed from it.
func (c Component) Version(key []byte) string {
	mac := hmac.New(sha256.New, key)
	for _, f := range c.Files {
		fmt.Fprintf(mac, "%d:%s %t %d:", len(f.Path), f.Path, f.Exec, len(f.Data))
		mac.Write(f.Data)
	}
	_, _ = io.WriteString(mac, c.Problem)
	return hex.EncodeToString(mac.Sum(nil))
}
