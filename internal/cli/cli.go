// Package cli is the command line of quadkeeper.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/blackdark-org/quadkeeper/internal/reconcile"
)

const usage = `quadkeeper keeps the Podman services of this user in line with a Git repository.

Usage:
  quadkeeper run [--repo <path>] [--host <name>] [--allow-empty]
                                   fetch the repository and update this user's components
  quadkeeper validate [--repo <path>]
                                   check a repository for all hosts, for example in CI
  quadkeeper serve                 run permanently: at an interval, on webhooks, with metrics over HTTP
  quadkeeper status [--json]
  quadkeeper history [<component>] [--json]
  quadkeeper retry <component>     try a failed version again
  quadkeeper recreate <component>  replace a changed network, which restarts everything on it
  quadkeeper suspend <component>   leave a component alone
  quadkeeper resume <component>    undo suspend
  quadkeeper version

run and serve read their settings from /etc/quadkeeper/config.toml, or for other users than root from
~/.config/quadkeeper/config.toml. With run --repo <path>, a local repository is used instead and
the settings are optional. --host replaces the host name that is looked up in hosts.toml.
--allow-empty permits a run that removes every component.
retry, recreate, suspend and resume take effect with the next run.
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
	case "serve":
		return serveCommand(ctx, args[1:], stdout, stderr)
	case "validate":
		return validateCommand(ctx, args[1:], stdout, stderr)
	case "status":
		return statusCommand(ctx, args[1:], stdout, stderr)
	case "history":
		return historyCommand(args[1:], stdout, stderr)
	case "retry":
		return changeCommand(ctx, args, stderr, (*reconcile.Runner).Retry)
	case "recreate":
		return changeCommand(ctx, args, stderr, (*reconcile.Runner).Recreate)
	case "suspend":
		return changeCommand(ctx, args, stderr, (*reconcile.Runner).Suspend)
	case "resume":
		return changeCommand(ctx, args, stderr, (*reconcile.Runner).Resume)
	case "version", "--version":
		fmt.Fprintln(stdout, Version())
		return exitOK
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return exitOK
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n%s", args[0], usage)
		return exitUsage
	}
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
