// Package cli is the command line of quadkeeper.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"text/tabwriter"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/gitrepo"
	"github.com/blackdark-org/quadkeeper/internal/host"
	"github.com/blackdark-org/quadkeeper/internal/reconcile"
	"github.com/blackdark-org/quadkeeper/internal/render"
)

const usage = `quadkeeper keeps the Podman services of this user in line with a Git repository.

Usage:
  quadkeeper run --repo <path> [--host <name>] [--allow-empty]
  quadkeeper validate [--repo <path>]   check a repository for all hosts, for example in CI
  quadkeeper status [--json]
  quadkeeper retry <component>     try a failed version again
  quadkeeper suspend <component>   leave a component alone
  quadkeeper resume <component>    undo suspend

retry, suspend and resume take effect with the next run.
run and status exit with 1 when a component needs attention.
`

const (
	exitOK        = 0
	exitAttention = 1
	exitUsage     = 2
)

// Main runs one command and returns the exit code.
func Main(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	switch args[0] {
	case "run":
		return runCommand(ctx, args[1:], stdout, stderr)
	case "validate":
		return validateCommand(ctx, args[1:], stdout, stderr)
	case "status":
		return statusCommand(ctx, args[1:], stdout, stderr)
	case "retry":
		return changeCommand(ctx, args, stderr, (*reconcile.Runner).Retry)
	case "suspend":
		return changeCommand(ctx, args, stderr, (*reconcile.Runner).Suspend)
	case "resume":
		return changeCommand(ctx, args, stderr, (*reconcile.Runner).Resume)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return exitOK
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n%s", args[0], usage)
		return exitUsage
	}
}

func runCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := newFlags("run", stderr)
	repo := flags.String("repo", "", "path of a local Git repository")
	hostName := flags.String("host", "", "name of this host in hosts.toml (default: its host name)")
	allowEmpty := flags.Bool("allow-empty", false, "remove all components when Git has none")
	if code, ok := parse(flags, args); !ok {
		return code
	}
	if *repo == "" {
		fmt.Fprintln(stderr, "run: --repo is required")
		return exitUsage
	}
	runner, err := newRunner(stdout)
	if err != nil {
		return fail(stderr, err)
	}
	snapshot, err := readSnapshot(*repo, *hostName, runner.User)
	if err != nil {
		return fail(stderr, err)
	}
	if err := runner.Run(ctx, snapshot, reconcile.Options{AllowEmpty: *allowEmpty}); err != nil {
		return fail(stderr, err)
	}
	status, err := runner.Status(ctx)
	if err != nil {
		return fail(stderr, err)
	}
	return exitCode(status)
}

func readSnapshot(repo, hostName, user string) (reconcile.Snapshot, error) {
	if hostName == "" {
		var err error
		if hostName, err = os.Hostname(); err != nil {
			return reconcile.Snapshot{}, err
		}
	}
	tree, err := gitrepo.ReadLocal(repo, render.Paths...)
	if err != nil {
		return reconcile.Snapshot{}, err
	}
	repository, err := render.Load(tree)
	if err != nil {
		return reconcile.Snapshot{}, err
	}
	components, err := repository.Components(render.Instance{Host: hostName, User: user}, render.Decrypt)
	return reconcile.Snapshot{Commit: tree.Commit, Components: components}, err
}

func validateCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := newFlags("validate", stderr)
	repo := flags.String("repo", ".", "path of a local Git repository")
	if code, ok := parse(flags, args); !ok {
		return code
	}
	tree, err := gitrepo.ReadLocal(*repo, render.Paths...)
	if err != nil {
		return fail(stderr, err)
	}
	repository, err := render.Load(tree)
	if err != nil {
		return fail(stderr, err)
	}
	dir, err := os.MkdirTemp("", "quadkeeper-*")
	if err != nil {
		return fail(stderr, err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	findings, err := reconcile.CheckRepository(ctx, repository, func(isRoot bool) reconcile.Quadlet {
		return host.Quadlet{User: host.User{Root: isRoot}}
	}, dir)
	if err != nil {
		return fail(stderr, err)
	}
	return printFindings(stdout, findings)
}

func printFindings(w io.Writer, findings []reconcile.Finding) int {
	code, errorCount := exitOK, 0
	for _, f := range findings {
		level := "warning"
		if !f.IsWarning {
			level, code = "error", exitAttention
			errorCount++
		}
		fmt.Fprintf(w, "%s: %s: %s: %s\n", level, f.Instance, f.Component, f.Text)
	}
	fmt.Fprintf(w, "%d errors, %d warnings\n", errorCount, len(findings)-errorCount)
	return code
}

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
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		err = encoder.Encode(status)
	} else {
		err = printStatus(stdout, status)
	}
	if err != nil {
		return fail(stderr, err)
	}
	return exitCode(status)
}

func changeCommand(ctx context.Context, args []string, stderr io.Writer, change func(*reconcile.Runner, context.Context, string) error) int {
	flags := newFlags(args[0], stderr)
	if err := flags.Parse(args[1:]); errors.Is(err, flag.ErrHelp) {
		return exitOK
	} else if err != nil {
		return exitUsage
	}
	if flags.NArg() != 1 {
		fmt.Fprintf(stderr, "%s: expected the name of one component\n", args[0])
		return exitUsage
	}
	runner, err := newRunner(io.Discard)
	if err != nil {
		return fail(stderr, err)
	}
	if err := change(runner, ctx, flags.Arg(0)); err != nil {
		return fail(stderr, err)
	}
	return exitOK
}

func newFlags(name string, stderr io.Writer) *flag.FlagSet {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	return flags
}

func parse(flags *flag.FlagSet, args []string) (code int, ok bool) {
	switch err := flags.Parse(args); {
	case errors.Is(err, flag.ErrHelp):
		return exitOK, false
	case err != nil:
		return exitUsage, false
	case flags.NArg() > 0:
		fmt.Fprintf(flags.Output(), "%s: unexpected argument %q\n", flags.Name(), flags.Arg(0))
		return exitUsage, false
	}
	return exitOK, true
}

func newRunner(log io.Writer) (*reconcile.Runner, error) {
	user, paths, err := host.Current()
	if err != nil {
		return nil, err
	}
	return &reconcile.Runner{
		Systemd: host.Systemd{User: user},
		Podman:  host.Podman{},
		Quadlet: host.Quadlet{User: user},
		Paths:   paths,
		User:    user.Name,
		Now:     time.Now,
		Sleep:   time.Sleep,
		Log:     func(format string, args ...any) { fmt.Fprintf(log, format+"\n", args...) },
	}, nil
}

func printStatus(w io.Writer, status reconcile.Status) error {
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
		fmt.Fprintf(table, "%s\t%s\t%.8s\t%d/%d\t%s\n", c.Name, c.State, c.Commit, running, len(c.Services), c.Reason)
	}
	return table.Flush()
}

func exitCode(status reconcile.Status) int {
	if status.NeedsAttention() {
		return exitAttention
	}
	return exitOK
}

func fail(stderr io.Writer, err error) int {
	fmt.Fprintln(stderr, "error:", err)
	return exitAttention
}
