// Package metrics describes an instance in the text format of Prometheus.
package metrics

import (
	"bytes"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/blackdark-org/quadkeeper/internal/reconcile"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

const ContentType = "text/plain; version=0.0.4; charset=utf-8"

var states = []state.Status{state.Ready, state.Unconfirmed, state.Pending, state.RolledBack, state.Held, state.Suspended}

// writer adds the user to every sample. The files of several users of a host can then be collected together.
type writer struct {
	bytes.Buffer
	user string
	name string
}

func (w *writer) metric(name, kind, help string) {
	w.name = "quadkeeper_" + name
	fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n", w.name, help, w.name, kind)
}

var escape = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

// sample takes the labels as names and values in turn.
func (w *writer) sample(value float64, labels ...string) {
	fmt.Fprintf(w, `%s{user="%s"`, w.name, escape.Replace(w.user))
	for i := 0; i < len(labels); i += 2 {
		fmt.Fprintf(w, `,%s="%s"`, labels[i], escape.Replace(labels[i+1]))
	}
	fmt.Fprintf(w, "} %s\n", strconv.FormatFloat(value, 'f', -1, 64))
}

func number(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func Write(out io.Writer, status reconcile.Status, version string) error {
	w := &writer{user: status.User}
	w.metric("build_info", "gauge", "The version of quadkeeper.")
	w.sample(1, "version", version)
	if !status.LastRun.IsZero() {
		w.metric("last_run_timestamp_seconds", "gauge", "When the last run ended.")
		w.sample(float64(status.LastRun.Unix()))
		w.metric("last_run_duration_seconds", "gauge", "How long the last run took.")
		w.sample(status.Duration.Seconds())
		w.metric("last_run_success", "gauge", "Whether the last run had no unexpected errors. A rolled back component is not one.")
		w.sample(number(len(status.Errors) == 0))
		w.metric("fetch_success", "gauge", "Whether the last run could fetch the repository.")
		w.sample(number(status.FetchError == ""))
	}
	w.metric("notifications_pending", "gauge", "Changes that could not be sent as notifications yet.")
	w.sample(float64(status.Unsent))

	w.metric("component_state", "gauge", "1 for the state a component is in, 0 for the others.")
	for _, c := range status.Components {
		for _, s := range states {
			w.sample(number(c.State == s), "component", c.Name, "state", string(s))
		}
	}
	w.metric("service_up", "gauge", "Whether a service works: it runs, or its last job did not fail, and it is not unhealthy.")
	for _, c := range status.Components {
		for _, s := range c.Services {
			w.sample(number(s.Problem == ""), "component", c.Name, "service", s.Name)
		}
	}
	for _, counter := range []struct {
		name, help string
		value      func(state.Counts) int
	}{
		{"updates_total", "Versions that were installed and passed the first check.", func(c state.Counts) int { return c.Updates }},
		{"update_failures_total", "Versions that failed.", func(c state.Counts) int { return c.Failures }},
		{"rollbacks_total", "Rollbacks, including those that failed.", func(c state.Counts) int { return c.Rollbacks }},
	} {
		w.metric(counter.name, "counter", counter.help)
		for _, c := range status.Components {
			w.sample(float64(counter.value(c.Counts)), "component", c.Name)
		}
	}
	_, err := out.Write(w.Bytes())
	return err
}
