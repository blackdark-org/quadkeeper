package cli

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/blackdark-org/quadkeeper/internal/gitrepo"
	"github.com/blackdark-org/quadkeeper/internal/host"
	"github.com/blackdark-org/quadkeeper/internal/reconcile"
	"github.com/blackdark-org/quadkeeper/internal/render"
)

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
