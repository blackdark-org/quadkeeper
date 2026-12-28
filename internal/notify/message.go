package notify

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/blackdark-org/quadkeeper/internal/state"
)

// severities are the message types of Apprise, least important first.
var severities = []string{"info", "success", "warning", "failure"}

func (a Apprise) compose(changes []state.Change) message {
	changes = slices.Clone(changes)
	slices.SortStableFunc(changes, func(a, b state.Change) int { return cmp.Compare(severity(b), severity(a)) })
	worst := changes[0]
	title := fmt.Sprintf("%s %s: %d changes", icon(worst), a.Sender, len(changes))
	if len(changes) == 1 {
		title = fmt.Sprintf("%s %s: %s", icon(worst), a.Sender, strings.TrimSpace(worst.Component+" "+headline(worst.Now)))
	}

	sameCommit := !slices.ContainsFunc(changes, func(c state.Change) bool { return c.Now.Commit != worst.Now.Commit })
	var body strings.Builder
	for _, c := range changes {
		body.WriteString(entry(c))
		if !sameCommit && c.Now.Commit != "" {
			body.WriteString(" · " + a.commit(c.Now.Commit))
		}
		for _, detail := range append([]string{c.Now.Reason}, c.Now.Problems...) {
			if strings.TrimSpace(detail) != "" {
				body.WriteString("\n  - " + code(shorten(detail)))
			}
		}
		body.WriteString("\n")
	}
	if sameCommit && worst.Now.Commit != "" {
		body.WriteString("\nCommit " + a.commit(worst.Now.Commit))
	}
	return message{
		Title: title, Body: strings.TrimSpace(body.String()), Type: severities[severity(worst)], Format: "markdown", Tag: a.Tag,
	}
}

func severity(c state.Change) int {
	name := "info"
	switch {
	case c.Now.Status == state.Held || c.Now.Status == state.RunsFail || c.Now.NeedsAttention() && len(c.Now.Problems) > 0:
		name = "failure"
	case c.Now.NeedsAttention():
		name = "warning"
	case c.IsRecovery() || c.Now.Status == state.Ready:
		name = "success"
	}
	return slices.Index(severities, name)
}

func isDown(c state.Condition) bool {
	return c.NeedsAttention() && len(c.Problems) > 0 && (c.Status == state.Ready || c.Status == state.Unconfirmed)
}

// headline does not call a component ready when one of its services is down.
func headline(c state.Condition) string {
	if isDown(c) {
		return "does not work"
	}
	return string(c.Status)
}

func icon(c state.Change) string {
	if isDown(c.Now) {
		return "❌"
	}
	switch c.Now.Status {
	case state.Ready, state.RunsWork:
		return "✅"
	case state.Unconfirmed:
		return "🔄"
	case state.Pending:
		return "⏳"
	case state.RolledBack:
		return "⏪"
	case state.Suspended:
		return "⏸️"
	case state.Removed:
		return "🗑️"
	default:
		return "❌"
	}
}

func entry(c state.Change) string {
	text := "- " + icon(c) + " "
	if c.Component != "" {
		text += "**" + c.Component + "** "
	}
	text += headline(c.Now)
	if c.Previous != nil && headline(*c.Previous) != headline(c.Now) {
		text += fmt.Sprintf(" (was %s)", headline(*c.Previous))
	}
	return text
}

// code shows text from other programs as it is, whatever Markdown it contains.
func code(text string) string {
	return "`" + strings.Join(strings.Fields(strings.ReplaceAll(text, "`", "'")), " ") + "`"
}

func shorten(text string) string {
	const most = 500
	if runes := []rune(text); len(runes) > most {
		return string(runes[:most]) + "…"
	}
	return text
}

func (a Apprise) commit(id string) string {
	short := code(fmt.Sprintf("%.8s", id))
	if page := commitPage(a.Repository, id); page != "" {
		return "[" + short + "](" + page + ")"
	}
	return short
}

// remoteAddress finds the host and the path in https://host/path and ssh://git@host:22/path, or in git@host:path.
var remoteAddress = regexp.MustCompile(
	`^(?:(?:https?|ssh)://(?:[^@/]+@)?([^:/]+)(?::\d+)?/|(?:[^@/]+@)?([^:/]+):)/*([^/]+/.+?)(?:\.git)?/*$`)

// commitPage is empty for hosts whose web pages are unknown.
func commitPage(repository, id string) string {
	m := remoteAddress.FindStringSubmatch(repository)
	if m == nil {
		return ""
	}
	host, path := strings.ToLower(m[1]+m[2]), m[3]
	infix, known := map[string]string{"github.com": "/commit/", "gitlab.com": "/-/commit/", "codeberg.org": "/commit/"}[host]
	if !known {
		return ""
	}
	return "https://" + host + "/" + path + infix + id
}
