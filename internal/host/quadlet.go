package host

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/blackdark-org/quadkeeper/internal/component"
	"github.com/blackdark-org/quadkeeper/internal/unitfile"
)

type Quadlet struct{ User User }

var generators = []string{"/usr/libexec/podman/quadlet", "/usr/lib/podman/quadlet"}

// Generate runs Podman's generator over the Quadlet files below dir and writes the units to out.
// It returns the units by the path of their source, relative to dir. A file that is missing there was rejected.
func (q Quadlet) Generate(ctx context.Context, dir, out string) (map[string]component.GeneratedUnit, error) {
	if _, err := q.generate(ctx, dir, out); err != nil && !failedWithStatus(err) {
		return nil, err
	}
	entries, err := os.ReadDir(out)
	if err != nil {
		return nil, err
	}
	units := map[string]component.GeneratedUnit{}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		text, err := os.ReadFile(filepath.Join(out, e.Name()))
		if err != nil {
			return nil, err
		}
		unit, err := unitfile.Parse(text)
		if err != nil {
			continue // Podman copies some lines that systemd would not accept
		}
		if source, err := filepath.Rel(dir, unit.Last("Unit", "SourcePath")); err == nil {
			units[source] = component.GeneratedUnit{Name: e.Name(), Text: text}
		}
	}
	return units, nil
}

// Problems returns why the generator rejects files below dir, by file name.
// It is a second call because the generator is silent when it writes to a directory.
func (q Quadlet) Problems(ctx context.Context, dir string) (map[string]string, error) {
	out, err := q.generate(ctx, dir, "--dryrun")
	if err != nil && !failedWithStatus(err) {
		return nil, err
	}
	return parseProblems(out.stderr, dir), nil
}

var conversionError = regexp.MustCompile(`(?m)converting "([^"]+)": (.*)$`)

func parseProblems(stderr, dir string) map[string]string {
	problems := map[string]string{}
	for _, match := range conversionError.FindAllStringSubmatch(stderr, -1) {
		problems[match[1]] = strings.ReplaceAll(match[2], dir+"/", "")
	}
	return problems
}

func (q Quadlet) generate(ctx context.Context, dir, target string) (output, error) {
	var args []string
	if !q.User.Root {
		args = append(args, "-user")
	}
	for _, generator := range generators {
		if _, err := os.Stat(generator); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		return run(ctx, []string{"QUADLET_UNIT_DIRS=" + dir}, generator, append(args, target)...)
	}
	return output{}, errors.New("podman's Quadlet generator is not installed")
}

// Verify checks plain units in dir and returns why systemd rejects them, by unit name.
func (q Quadlet) Verify(ctx context.Context, dir string, units []string) (map[string]string, error) {
	if len(units) == 0 {
		return nil, nil
	}
	if _, err := q.verify(ctx, dir, units); err == nil || !failedWithStatus(err) {
		return nil, err
	}
	problems := map[string]string{}
	for _, unit := range units {
		if out, err := q.verify(ctx, dir, []string{unit}); err != nil {
			problems[unit] = strings.ReplaceAll(strings.ReplaceAll(out.stderr, dir+"/", ""), "\n", "; ")
		}
	}
	return problems, nil
}

func (q Quadlet) verify(ctx context.Context, dir string, units []string) (output, error) {
	args := []string{"verify", "--man=no"}
	if !q.User.Root {
		args = append(args, "--user")
	}
	for _, unit := range units {
		args = append(args, path.Join(dir, unit))
	}
	// The empty entry at the end keeps the default directories.
	return run(ctx, []string{"SYSTEMD_UNIT_PATH=" + dir + ":"}, "systemd-analyze", args...)
}
