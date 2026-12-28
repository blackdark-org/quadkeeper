package host

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

type output struct{ stdout, stderr string }

// run returns an error that holds what the program wrote to stderr. Arguments stay out of it, they can hold credentials.
func run(ctx context.Context, env []string, name string, args ...string) (output, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), env...)
	return finish(cmd, name, args)
}

func runWithInput(ctx context.Context, input []byte, name string, args ...string) (output, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = bytes.NewReader(input)
	return finish(cmd, name, args)
}

func finish(cmd *exec.Cmd, name string, args []string) (output, error) {
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	out := output{stdout.String(), strings.TrimSpace(stderr.String())}
	if err != nil {
		verb := name
		if len(args) > 0 {
			verb += " " + args[0]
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
