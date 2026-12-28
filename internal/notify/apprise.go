// Package notify tells people about changes through an Apprise API server.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/state"
)

// ErrPartly means that Apprise accepted the message, but at least one of the services behind it did not.
var ErrPartly = errors.New("Apprise could not reach every service")

type Apprise struct {
	// URL is the address to post to, for example http://apprise:8000/notify/home. URLFile names a file that holds it.
	URL     string
	URLFile string
	Tag     string
	// OnlyProblems leaves out changes that are neither a problem nor the end of one.
	OnlyProblems bool
	// Sender says which host and user the message is about.
	Sender string
}

type message struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	Type  string `json:"type"`
	Tag   string `json:"tag,omitempty"`
}

var client = http.Client{Timeout: 15 * time.Second}

// Send puts all changes into one message.
func (a Apprise) Send(ctx context.Context, changes []state.Change) error {
	if a.OnlyProblems {
		changes = slices.DeleteFunc(slices.Clone(changes), func(c state.Change) bool {
			return !c.Now.NeedsAttention() && !c.IsRecovery()
		})
	}
	if len(changes) == 0 {
		return nil
	}
	address := a.URL
	if a.URLFile != "" {
		data, err := os.ReadFile(a.URLFile)
		if err != nil {
			return err
		}
		address = strings.TrimSpace(string(data))
	}
	body, err := json.Marshal(a.compose(changes))
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return errors.New("the address of the Apprise server is not valid")
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return withoutAddress(err)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
	switch response.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusNoContent:
		return errors.New("Apprise has no services configured under this address")
	case http.StatusFailedDependency:
		return ErrPartly
	default:
		return fmt.Errorf("Apprise answered %s", response.Status)
	}
}

// withoutAddress removes the address from an error, because it can contain a password or a token.
func withoutAddress(err error) error {
	var wrapped *url.Error
	if errors.As(err, &wrapped) {
		return wrapped.Err
	}
	return err
}

// severities are the message types of Apprise, least important first.
var severities = []string{"info", "success", "warning", "failure"}

func (a Apprise) compose(changes []state.Change) message {
	worst := 0
	var lines []string
	for _, c := range changes {
		worst = max(worst, slices.Index(severities, severity(c)))
		lines = append(lines, line(c))
	}
	title := fmt.Sprintf("%s: %d changes", a.Sender, len(changes))
	if len(changes) == 1 {
		title = strings.TrimSpace(fmt.Sprintf("%s: %s %s", a.Sender, changes[0].Component, headline(changes[0].Now)))
	}
	return message{Title: title, Body: strings.Join(lines, "\n"), Type: severities[worst], Tag: a.Tag}
}

func severity(c state.Change) string {
	switch {
	case c.Now.Status == state.Held || c.Now.Status == state.RunsFail || c.Now.NeedsAttention() && len(c.Now.Problems) > 0:
		return "failure"
	case c.Now.NeedsAttention():
		return "warning"
	case c.IsRecovery() || c.Now.Status == state.Ready:
		return "success"
	default:
		return "info"
	}
}

// headline does not call a component ready when one of its services is down.
func headline(c state.Condition) string {
	if c.NeedsAttention() && len(c.Problems) > 0 && (c.Status == state.Ready || c.Status == state.Unconfirmed) {
		return "does not work"
	}
	return string(c.Status)
}

func line(c state.Change) string {
	var b strings.Builder
	if c.Component != "" {
		b.WriteString(c.Component + ": ")
	}
	b.WriteString(headline(c.Now))
	if c.Previous != nil && c.Previous.Status != c.Now.Status {
		fmt.Fprintf(&b, " (was %s)", c.Previous.Status)
	}
	if c.Now.Commit != "" {
		fmt.Fprintf(&b, ", commit %.8s", c.Now.Commit)
	}
	for _, detail := range append([]string{c.Now.Reason}, c.Now.Problems...) {
		if detail != "" {
			b.WriteString("\n  " + shorten(detail))
		}
	}
	return b.String()
}

func shorten(text string) string {
	const most = 500
	if runes := []rune(text); len(runes) > most {
		return string(runes[:most]) + "…"
	}
	return text
}
