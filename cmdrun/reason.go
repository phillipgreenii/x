package cmdrun

import (
	"context"
	"errors"
	"io/fs"
	"os/exec"
)

// The closed set of reasons Reason and ReasonOf return. A reporting tool MAY
// also report "refused" (the callee ran but its result was degraded or
// rejected) itself; neither function ever returns it.
const (
	ReasonOK          = "ok"
	ReasonNotFound    = "not_found"
	ReasonStartFailed = "start_failed"
	ReasonTimeout     = "timeout"
	ReasonCancelled   = "cancelled"
	ReasonSignal      = "signal"
	ReasonExitNonzero = "exit_nonzero"
)

// Reason classifies a Result into the closed set ok, not_found,
// start_failed, timeout, cancelled, signal, exit_nonzero. A clean Result
// (Result.OK) is "ok". When several conditions hold the first of this order
// wins: TimedOut (timeout); StartErr (not_found when it wraps
// exec.ErrNotFound or fs.ErrNotExist, cancelled when the context had ended,
// else start_failed); CtxErr (timeout for a deadline, else cancelled);
// Signal (signal); a non-zero Code (exit_nonzero).
func Reason(r Result) string {
	switch {
	case r.OK():
		return ReasonOK
	case r.TimedOut:
		return ReasonTimeout
	case r.StartErr != nil:
		if isNotFound(r.StartErr) {
			return ReasonNotFound
		}
		if r.CtxErr != nil {
			return ctxReason(r.CtxErr)
		}
		return ReasonStartFailed
	case r.CtxErr != nil:
		return ctxReason(r.CtxErr)
	case r.Signal != "":
		return ReasonSignal
	default:
		return ReasonExitNonzero
	}
}

// ReasonOf classifies an error into the same closed set. nil is "ok"; an
// error wrapping exec.ErrNotFound or fs.ErrNotExist is "not_found"; one
// wrapping context.DeadlineExceeded is "timeout"; one wrapping
// context.Canceled is "cancelled"; any other error is "start_failed".
func ReasonOf(err error) string {
	switch {
	case err == nil:
		return ReasonOK
	case isNotFound(err):
		return ReasonNotFound
	case errors.Is(err, context.DeadlineExceeded):
		return ReasonTimeout
	case errors.Is(err, context.Canceled):
		return ReasonCancelled
	default:
		return ReasonStartFailed
	}
}

func isNotFound(err error) bool {
	return errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist)
}

func ctxReason(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return ReasonTimeout
	}
	return ReasonCancelled
}
