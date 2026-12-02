package cmdrun

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"testing"
)

func TestReason(t *testing.T) {
	tests := []struct {
		name string
		r    Result
		want string
	}{
		{"clean", Result{}, "ok"},
		{"exec not found", Result{Code: -1, StartErr: fmt.Errorf("start: %w", exec.ErrNotFound)}, "not_found"},
		{"absolute path missing", Result{Code: -1, StartErr: &fs.PathError{Op: "fork/exec", Path: "/no/such", Err: fs.ErrNotExist}}, "not_found"},
		{"bad dir", Result{Code: -1, StartErr: errors.New("chdir: bad")}, "start_failed"},
		{"start with done ctx", Result{Code: -1, StartErr: errors.New("x"), CtxErr: context.Canceled}, "cancelled"},
		{"timed out", Result{Code: -1, Signal: "killed", CtxErr: context.DeadlineExceeded, TimedOut: true}, "timeout"},
		{"caller deadline", Result{Code: -1, CtxErr: context.DeadlineExceeded}, "timeout"},
		{"cancelled", Result{Code: -1, Signal: "killed", CtxErr: context.Canceled}, "cancelled"},
		{"signal", Result{Code: -1, Signal: "killed"}, "signal"},
		{"exit nonzero", Result{Code: 3}, "exit_nonzero"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Reason(tc.r); got != tc.want {
				t.Errorf("Reason = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReasonOf(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, "ok"},
		{"exec not found", fmt.Errorf("w: %w", exec.ErrNotFound), "not_found"},
		{"absolute path missing", &fs.PathError{Op: "fork/exec", Path: "/no/such", Err: fs.ErrNotExist}, "not_found"},
		{"deadline", fmt.Errorf("w: %w", context.DeadlineExceeded), "timeout"},
		{"cancelled", fmt.Errorf("w: %w", context.Canceled), "cancelled"},
		{"other", errors.New("boom"), "start_failed"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ReasonOf(tc.err); got != tc.want {
				t.Errorf("ReasonOf = %q, want %q", got, tc.want)
			}
		})
	}
}
