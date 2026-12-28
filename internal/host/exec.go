package host

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

type output struct{ stdout, stderr string }

// commandTimeout keeps a program that hangs from blocking all later runs. A deadline that ctx already has replaces it.
const commandTimeout = 10 * time.Minute

// run returns an error that holds what the program wrote to stderr. Arguments stay out of it, they can hold credentials.
func run(ctx context.Context, env []string, name string, args ...string) (output, error) {
	return start(ctx, name, args, func(cmd *exec.Cmd) { cmd.Env = append(os.Environ(), env...) })
}

func runWithInput(ctx context.Context, input []byte, name string, args ...string) (output, error) {
	return start(ctx, name, args, func(cmd *exec.Cmd) { cmd.Stdin = bytes.NewReader(input) })
}

func withTimeout(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeoutCause(ctx, limit, fmt.Errorf("stopped after %s without a result", limit))
}

func start(ctx context.Context, name string, args []string, prepare func(*exec.Cmd)) (output, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = withTimeout(ctx, commandTimeout)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 5 * time.Second
	prepare(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	out := output{stdout.String(), strings.TrimSpace(stderr.String())}
	if err != nil {
		verb := name
		if len(args) > 0 {
			verb += " " + args[0]
		}
		if ctx.Err() != nil {
			return out, fmt.Errorf("%s: %w", verb, context.Cause(ctx))
		}
		return out, fmt.Errorf("%s: %w: %s", verb, err, lastLine(out.stderr))
	}
	return out, nil
}

func failedWithStatus(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit)
}

func lastLine(s string) string {
	return s[strings.LastIndexByte(s, '\n')+1:]
}
