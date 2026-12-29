// Package unitfile reads systemd unit files and Quadlet files.
package unitfile

import (
	"fmt"
	"slices"
	"strings"
)

type Entry struct{ Section, Key, Value string }

// File holds the entries of one unit in order. Append the entries of its drop-ins to get the merged unit.
type File []Entry

func Parse(data []byte) (File, error) {
	var file File
	section := ""
	lines := strings.Split(string(data), "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if line == "" || isComment(line) {
			continue
		}
		if strings.HasPrefix(line, "[") {
			if !strings.HasSuffix(line, "]") {
				return nil, fmt.Errorf("line %d: section header is not closed", i+1)
			}
			section = line[1 : len(line)-1]
			continue
		}
		start := i + 1
		for strings.HasSuffix(line, `\`) {
			line = strings.TrimSuffix(line, `\`) + " "
			i++
			// systemd skips comments between continued lines.
			for i < len(lines) && isComment(strings.TrimSpace(lines[i])) {
				i++
			}
			if i >= len(lines) {
				break
			}
			line += strings.TrimSpace(lines[i])
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || section == "" {
			return nil, fmt.Errorf("line %d: expected a section header or key=value", start)
		}
		file = append(file, Entry{section, strings.TrimSpace(key), strings.TrimSpace(value)})
	}
	return file, nil
}

func isComment(line string) bool {
	return strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";")
}

func (f File) HasSection(section string) bool {
	return slices.ContainsFunc(f, func(e Entry) bool { return e.Section == section })
}

// Last returns the value that counts for a key that takes one value.
func (f File) Last(section, key string) string {
	value := ""
	for _, e := range f {
		if e.Section == section && e.Key == key {
			value = e.Value
		}
	}
	return value
}
