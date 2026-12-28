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
		err = printStatus(stdout, status)
	}
	if err != nil {
		return fail(stderr, err)
	}
	return exitCode(status)
}

func printStatus(w io.Writer, status reconcile.Status) error {
	if status.FetchError != "" {
		fmt.Fprintf(w, "The repository could not be fetched, this is commit %.8s: %s\n\n", status.Commit, status.FetchError)
	}
	for _, problem := range status.Errors {
		fmt.Fprintf(w, "The last run had an error: %s\n\n", problem)
	}
	if len(status.Components) == 0 {
		_, err := fmt.Fprintln(w, "no components")
		return err
	}
	table := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "COMPONENT\tSTATE\tCOMMIT\tRUNNING\tREASON")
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
		fmt.Fprintf(table, "%s\t%s\t%.8s\t%d/%d\t%s\n", c.Name, c.State, c.Commit, running, len(c.Services), strings.Join(reasons, "; "))
	}
	return table.Flush()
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
