// Package component describes the files of one component and what they mean to systemd.
package component

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
)

const (
	settingsFile = "component.toml"
	// Drop-ins apply in the order of their names, so this one has to sort last.
	pinFile = "zzz-quadkeeper-image.conf"
)

type File struct {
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
)

var (
	quadletTypes     = []string{".container", ".pod", ".network", ".volume", ".image"}
	unsupportedTypes = []string{".build", ".kube"}
	plainTypes       = []string{".service", ".timer", ".socket", ".path", ".target", ".mount", ".automount", ".slice"}
	validName        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
)

// New builds a component from its files in Git. problem is set when Git holds something that is not a regular file.
func New(name string, files []File, problem string) Component {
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
	slices.SortFunc(c.Files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	if c.Problem == "" {
		c.Problem = c.check()
	}
	return c
}

func (c Component) check() string {
	if !validName.MatchString(c.Name) || strings.HasSuffix(c.Name, ".d") {
		return "a component name may only contain letters, digits, dots, underscores and hyphens, and may not end in .d"
	}
	for _, f := range c.Files {
		ext := path.Ext(f.Path)
		kind := Classify(f.Path)
		dir := path.Base(path.Dir(f.Path))
		switch {
		case slices.Contains(unsupportedTypes, ext) && !strings.HasSuffix(dir, ".d"):
			return fmt.Sprintf("%s: %s files are not supported", f.Path, ext)
		case (kind == Quadlet || kind == Plain) && strings.Contains(path.Base(f.Path), "@"):
			return f.Path + ": template units are not supported"
		case slices.Contains(quadletTypes, "."+strings.TrimSuffix(dir, ".d")) && strings.HasSuffix(dir, ".d"):
			return f.Path + ": this drop-in would apply to every component"
		case path.Base(f.Path) == pinFile:
			return f.Path + ": the name is reserved"
		}
	}
	return ""
}

// Classify tells where a file belongs. Quadlet searches its directories recursively, systemd does not.
func Classify(p string) Kind {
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

func (c Component) File(p string) (File, bool) {
	i, ok := slices.BinarySearchFunc(c.Files, p, func(f File, p string) int { return strings.Compare(f.Path, p) })
	if !ok {
		return File{}, false
	}
	return c.Files[i], true
}

// UnitFiles returns the file names systemd and Quadlet know this component's units by.
func (c Component) UnitFiles() []string {
	var names []string
	for _, f := range c.Files {
		if k := Classify(f.Path); k == Quadlet || k == Plain {
			names = append(names, path.Base(f.Path))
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
