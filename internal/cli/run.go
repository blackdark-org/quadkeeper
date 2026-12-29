package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/gitrepo"
	"github.com/blackdark-org/quadkeeper/internal/host"
	"github.com/blackdark-org/quadkeeper/internal/metrics"
	"github.com/blackdark-org/quadkeeper/internal/notify"
	"github.com/blackdark-org/quadkeeper/internal/reconcile"
	"github.com/blackdark-org/quadkeeper/internal/render"
	"github.com/blackdark-org/quadkeeper/internal/serve"
	"github.com/blackdark-org/quadkeeper/internal/settings"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

func runCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := newFlags("run", stderr)
	repo := flags.String("repo", "", "use this local Git repository instead of the one in the settings")
	hostName := flags.String("host", "", "name of this host in hosts.toml (default: from the settings, or its host name)")
	allowEmpty := flags.Bool("allow-empty", false, "remove all components when Git has none")
	if code, ok := parse(flags, args); !ok {
		return code
	}
	load := settings.Load
	if *repo != "" {
		load = settings.LoadOptional
	}
	i, err := newInstance(stdout, load, *hostName)
	if err != nil {
		return fail(stderr, err)
	}
	status, err := i.run(ctx, source(i.config, *repo, i.runner), reconcile.Options{AllowEmpty: *allowEmpty})
	if err != nil {
		return exitAttention
	}
	return exitCode(status)
}

func serveCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if code, ok := parse(newFlags("serve", stderr), args); !ok {
		return code
	}
	i, err := newInstance(stdout, settings.Load, "")
	if err != nil {
		return fail(stderr, err)
	}
	secret, err := i.config.Serve.WebhookSecret()
	if err != nil {
		return fail(stderr, err)
	}
	listener, err := net.Listen("tcp", i.config.Serve.Listen)
	if err != nil {
		return fail(stderr, err)
	}
	i.runner.Log.Info("serving", "address", listener.Addr().String(), "interval", i.config.Serve.Interval.String(), "webhooks", len(secret) > 0)
	from := source(i.config, "", i.runner)
	server := serve.Server{
		Interval: i.config.Serve.Interval.Duration,
		Secret:   secret,
		Run:      func(ctx context.Context) { _, _ = i.run(ctx, from, reconcile.Options{}) },
		Metrics:  i.serveMetrics,
	}
	if err := server.Serve(ctx, listener); err != nil {
		return fail(stderr, err)
	}
	return exitOK
}

// instance is a runner with the settings that apply to it.
type instance struct {
	runner *reconcile.Runner
	config settings.Settings
}

func newInstance(log io.Writer, load func(string) (settings.Settings, error), hostName string) (instance, error) {
	runner, err := newRunner(log)
	if err != nil {
		return instance{}, err
	}
	config, err := load(runner.Paths.Settings)
	if err != nil {
		return instance{}, err
	}
	if err := config.Export(); err != nil {
		return instance{}, err
	}
	if hostName != "" {
		config.Host = hostName
	}
	if n := config.Notifications; n.URL != "" || n.URLFile != "" {
		runner.Notify = notify.Apprise{
			URL: n.URL, URLFile: n.URLFile, Tag: n.Tag, OnlyProblems: n.OnlyProblems,
			Sender: fmt.Sprintf("%s (%s)", config.Host, runner.User), Repository: config.Repository,
		}.Send
	}
	return instance{runner, config}, nil
}

// run logs its errors, because it has nobody to return them to in the permanent mode.
func (i instance) run(ctx context.Context, from reconcile.Source, options reconcile.Options) (reconcile.Status, error) {
	runErr := i.runner.Run(ctx, from, options)
	if runErr != nil {
		i.runner.Log.Error("the run had errors", "reason", runErr.Error())
	}
	if ctx.Err() != nil {
		return reconcile.Status{}, ctx.Err()
	}
	status, err := i.runner.Status(ctx)
	if err == nil && i.config.Metrics.File != "" {
		var text bytes.Buffer
		if err = metrics.Write(&text, status, Version()); err == nil {
			err = state.WriteFile(i.config.Metrics.File, text.Bytes(), 0o644)
		}
	}
	if err != nil {
		i.runner.Log.Error("the result of the run cannot be reported", "reason", err.Error())
	}
	return status, errors.Join(runErr, err)
}

func (i instance) serveMetrics(w http.ResponseWriter, r *http.Request) {
	status, err := i.runner.Status(r.Context())
	if err != nil {
		i.runner.Log.Error("metrics are not available", "reason", err.Error())
		http.Error(w, "the status is not available, see the log", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", metrics.ContentType)
	_ = metrics.Write(w, status, Version())
}

// source reads the components from localRepo, or from the repository in the settings if that is empty.
func source(config settings.Settings, localRepo string, runner *reconcile.Runner) reconcile.Source {
	remote := gitrepo.Remote{
		URL: config.Repository, Branch: config.Branch,
		Username: config.Git.Username, PasswordFile: config.Git.PasswordFile, SSHKeyFile: config.Git.SSHKeyFile,
		Dir: filepath.Join(runner.Paths.State, "git"),
	}
	return func(ctx context.Context) (snapshot reconcile.Snapshot, err error) {
		var tree gitrepo.Tree
		var fetchError error
		switch {
		case localRepo != "":
			tree, err = gitrepo.ReadLocal(localRepo, render.Paths...)
		case config.Repository == "":
			err = errors.New("the settings name no repository")
		default:
			tree, fetchError, err = remote.Read(ctx, render.Paths...)
		}
		if err != nil {
			return snapshot, err
		}
		if fetchError != nil {
			snapshot.FetchError = fetchError.Error()
		}
		repository, err := render.Load(tree)
		if err != nil {
			return snapshot, err
		}
		snapshot.Commit = tree.Commit
		snapshot.Components, err = repository.Components(render.Instance{Host: config.Host, User: runner.User}, render.Decrypt)
		return snapshot, err
	}
}

func newRunner(log io.Writer) (*reconcile.Runner, error) {
	user, paths, err := host.Current()
	if err != nil {
		return nil, err
	}
	return &reconcile.Runner{
		Systemd: host.Systemd{User: user},
		Podman:  host.Podman{Home: paths.Home},
		Quadlet: host.Quadlet{User: user},
		Paths:   paths,
		User:    user.Name,
		Now:     time.Now,
		Sleep:   time.Sleep,
		Log:     newLogger(log),
	}, nil
}

// newLogger writes JSON to the journal and text to everything else.
func newLogger(w io.Writer) *slog.Logger {
	if f, ok := w.(*os.File); ok && isJournal(f) {
		return slog.New(slog.NewJSONHandler(w, nil))
	}
	return slog.New(slog.NewTextHandler(w, nil))
}

// isJournal follows systemd.exec(5): JOURNAL_STREAM is inherited, so it has to be compared with the file.
func isJournal(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && os.Getenv("JOURNAL_STREAM") == fmt.Sprintf("%d:%d", stat.Dev, stat.Ino)
}
