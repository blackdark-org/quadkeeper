package host

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestProgramThatHangsIsStopped(t *testing.T) {
	ctx, cancel := withTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err := run(ctx, nil, "sleep", "20")
	if err == nil || !strings.Contains(err.Error(), "sleep 20: stopped after 50ms") {
		t.Errorf("got %v", err)
	}
	if failedWithStatus(err) {
		t.Error("it looks like the program itself failed")
	}
}

func TestEndOfTheRunIsNotAFailureOfTheProgram(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, err := run(ctx, nil, "sleep", "20"); !errors.Is(err, context.Canceled) || failedWithStatus(err) {
		t.Errorf("got %v", err)
	}
}
