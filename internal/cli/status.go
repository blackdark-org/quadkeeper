package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/reconcile"
)

func statusCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := newFlags("status", stderr)
	asJSON := flags.Bool("json", false, "print JSON")
	if code, ok := parse(flags, args); !ok {
		return code
	}
	runner, err := newRunner(stdout)
	if err != nil {
		return fail(stderr, err)
	}
	status, err := runner.Status(ctx)
	if err != nil {
		return fail(stderr, err)
	}
	if *asJSON {
		err = printJSON(stdout, status)
	} else {
		err = printStatus(stdout, status, runner.Now())
	}
	if err != nil {
		return fail(stderr, err)
	}
	return exitCode(status)
}

func printStatus(w io.Writer, status reconcile.Status, now time.Time) error {
	hasRun := !status.LastRun.IsZero()
	if hasRun {
		printLastRun(w, status, now)
	} else if _, err := fmt.Fprintln(w, "No run has finished yet"); err != nil {
		return err
	}
	if len(status.Components) == 0 && !hasRun {
		return nil
	}
	fmt.Fprintln(w)
	if len(status.Components) == 0 {
		_, err := fmt.Fprintln(w, "no components")
		return err
	}
	table := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "COMPONENT\tSTATE\tRUNNING\tREASON")
	for _, c := range status.Components {
		running := 0
		for _, s := range c.Services {
			if s.Running {
				running++
			}
		}
		reasons := c.Problems()
		if c.Reason != "" {
			reasons = append(reasons, c.Reason)
		}
		fmt.Fprintf(table, "%s\t%s\t%d/%d\t%s\n", c.Name, c.State, running, len(c.Services), strings.Join(reasons, "; "))
	}
	return table.Flush()
}

func printLastRun(w io.Writer, status reconcile.Status, now time.Time) {
	fmt.Fprintf(w, "Last run:         %s\n", age(now.Sub(status.LastRun)))
	if status.Commit != "" {
		fmt.Fprintf(w, "Last commit seen: %.8s\n", status.Commit)
	}
	if status.FetchError != "" {
		fmt.Fprintf(w, "The repository could not be fetched: %s\n", status.FetchError)
	}
	for _, problem := range status.Errors {
		fmt.Fprintf(w, "The last run had an error: %s\n", problem)
	}
}

func age(d time.Duration) string {
	const day = 24 * time.Hour
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return ago(d/time.Minute, "minute")
	case d < day:
		return ago(d/time.Hour, "hour")
	default:
		return ago(d/day, "day")
	}
}

func ago(count time.Duration, unit string) string {
	if count != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s ago", count, unit)
}

func historyCommand(args []string, stdout, stderr io.Writer) int {
	flags := newFlags("history", stderr)
	asJSON := flags.Bool("json", false, "print JSON")
	name := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		name, args = args[0], args[1:]
	}
	if code, ok := parse(flags, args); !ok {
		return code
	}
	runner, err := newRunner(io.Discard)
	if err != nil {
		return fail(stderr, err)
	}
	history, err := runner.History(name)
	if err != nil {
		return fail(stderr, err)
	}
	if *asJSON {
		err = printJSON(stdout, history)
	} else {
		err = printHistory(stdout, history)
	}
	if err != nil {
		return fail(stderr, err)
	}
	return exitOK
}

func printHistory(w io.Writer, history []reconcile.History) error {
	table := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "TIME\tCOMPONENT\tRESULT\tCOMMIT\tREASON")
	for _, h := range history {
		fmt.Fprintf(table, "%s\t%s\t%s\t%.8s\t%s\n", h.Time.Local().Format(time.DateTime), h.Component, h.Result, h.Commit, h.Reason)
	}
	return table.Flush()
}

func printJSON(w io.Writer, value any) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}
