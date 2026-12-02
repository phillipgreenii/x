package scrapesnap

import (
	"fmt"
	"io"
	"strconv"
	"time"
)

// Freshness is a snapshot of a Poller's attempt history.
//
// Errors counts every failed attempt: a collect that returned an error, a
// collect that outlived its Timeout (an abandoned attempt), and a collect
// that returned an error after its context ended. It never decreases.
// ConsecutiveFailures resets to zero on a success.
type Freshness struct {
	LastAttempt         time.Time     // start of the latest attempt; zero before the first
	LastSuccess         time.Time     // end of the latest success; zero before the first
	LastDuration        time.Duration // wall time of the latest finished or abandoned attempt
	ConsecutiveFailures int
	Errors              uint64
}

func seconds(t time.Time) float64 { return float64(t.UnixNano()) / 1e9 }

// WriteFreshness writes f as Prometheus text exposition, using the metric
// name prefix ns:
//
//	<ns>_last_attempt_timestamp_seconds
//	<ns>_last_success_timestamp_seconds   (absent before the first success)
//	<ns>_collect_duration_seconds
//	<ns>_collect_errors_total
func WriteFreshness(w io.Writer, ns string, f Freshness) error {
	var err error
	emit := func(name, typ, help string, v float64) {
		if err != nil {
			return
		}
		_, err = fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n%s %s\n",
			name, help, name, typ, name, strconv.FormatFloat(v, 'f', -1, 64))
	}
	emit(ns+"_last_attempt_timestamp_seconds", "gauge",
		"Unix time of the latest collect attempt.", seconds(f.LastAttempt))
	if !f.LastSuccess.IsZero() {
		emit(ns+"_last_success_timestamp_seconds", "gauge",
			"Unix time of the latest successful collect.", seconds(f.LastSuccess))
	}
	emit(ns+"_collect_duration_seconds", "gauge",
		"Wall time of the latest collect attempt.", f.LastDuration.Seconds())
	emit(ns+"_collect_errors_total", "counter",
		"Failed collect attempts, including abandoned ones.", float64(f.Errors))
	return err
}
