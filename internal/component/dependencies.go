package component

import (
	"slices"
	"strings"
)

// CheckDependencies reports a dependency of c that does not exist among all, or a cycle that c is part of.
func (c Component) CheckDependencies(all []Component) string {
	byName := map[string]Component{}
	for _, other := range all {
		byName[other.Name] = other
	}
	for _, name := range c.Settings.DependsOn {
		if _, ok := byName[name]; !ok {
			return "depends_on: this user has no component " + name
		}
	}
	if cycle := findCycle(c.Name, c.Name, byName, map[string]bool{}); cycle != nil {
		return "depends_on: " + strings.Join(append([]string{c.Name}, cycle...), " needs ")
	}
	return ""
}

// findCycle returns the way from one component to target.
func findCycle(from, target string, all map[string]Component, seen map[string]bool) []string {
	for _, next := range all[from].Settings.DependsOn {
		if next == target {
			return []string{target}
		}
		if seen[next] {
			continue
		}
		seen[next] = true
		if way := findCycle(next, target, all, seen); way != nil {
			return append([]string{next}, way...)
		}
	}
	return nil
}

// Order sorts names so that each comes after what it depends on. Cycles and unknown names do not matter to it.
func Order(names []string, dependsOn func(name string) []string) []string {
	var ordered []string
	seen := map[string]bool{}
	var visit func(name string)
	visit = func(name string) {
		if seen[name] {
			return
		}
		seen[name] = true
		for _, dependency := range slices.Sorted(slices.Values(dependsOn(name))) {
			visit(dependency)
		}
		if slices.Contains(names, name) {
			ordered = append(ordered, name)
		}
	}
	for _, name := range slices.Sorted(slices.Values(names)) {
		visit(name)
	}
	return ordered
}
