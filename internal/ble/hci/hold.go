package hci

// Holding a connection to parameters. A peripheral may ask for other parameters once connected, with an L2CAP
// Connection Parameter Update Request or the link layer's own procedure, and the kernel grants what is within the
// Core spec's limits without asking anyone. Some older controllers then lose data at the interval the device asked
// for. A hold sets the proxy's parameters instead, after the device has had its say, and again each time an LE
// Connection Update Complete reports others. keeper decides when to send; the socket side is in hold_linux.go.

import (
	"errors"
	"time"

	"github.com/yuzi-co/btproxy/internal/ble"
	"github.com/yuzi-co/btproxy/internal/logx"
)

const (
	// holdSettle is how long a new hold waits for the device's own request before it sends: devices that ask for
	// parameters do so right after connecting, and two updates on one connection at once can collide in the
	// controller, which refuses the second with Command Disallowed.
	holdSettle = 2 * time.Second
	// holdRetry is the wait before a send that failed, or an update the controller reports failed, is tried again.
	holdRetry = 2 * time.Second
	// holdLimit sends within holdWindow end the hold, as either the device takes its parameters back each time, or
	// the controller keeps refusing ours.
	holdLimit  = 5
	holdWindow = time.Minute
)

// keeper decides when a hold sends its parameters. Its methods take the time, so tests need no clock.
type keeper struct {
	want ble.ConnParams
	log  *logx.Logger

	settle, retry, window time.Duration
	limit                 int

	due     time.Time   // when to send next; zero: not due
	sends   []time.Time // the sends within window
	held    bool        // the controller reported want in effect, and nothing else since
	lastErr error       // of the latest send
	status  byte        // of the latest update completed, 0 for success
	got     ble.ConnParams
	done    bool // given up
}

func newKeeper(want ble.ConnParams, log *logx.Logger, now time.Time) *keeper {
	k := &keeper{want: want, log: log, settle: holdSettle, retry: holdRetry, window: holdWindow, limit: holdLimit}
	k.due = now.Add(k.settle)
	return k
}

// updated takes an LE Connection Update Complete for the connection: status, and the parameters in effect.
func (k *keeper) updated(status byte, got ble.ConnParams, now time.Time) {
	if k.done {
		return
	}
	k.status = status
	if status != 0 {
		// Ours, refused by the device or lost on the air, or one the kernel sent for the device. Either way, try
		// again later; if it was the device's, the parameters did not change.
		k.log.Debug("connection update failed, setting the parameters again", "status", status, "in", k.retry)
		k.due = now.Add(k.retry)
		return
	}
	k.got = got
	if k.want.Holds(got) {
		if !k.held {
			k.log.Info("connection parameters in effect", "interval", ble.Interval(got.MinInterval),
				"latency", got.Latency, "timeout", ble.SupervisionTimeout(got.Timeout))
		}
		k.held, k.due = true, time.Time{}
		return
	}
	// The device had its say, or changed them later: set ours at once.
	k.log.Info("connection parameters changed, setting them again", "interval", ble.Interval(got.MinInterval),
		"latency", got.Latency, "timeout", ble.SupervisionTimeout(got.Timeout))
	k.held, k.due = false, now
}

// next is when the next send is due; zero for none.
func (k *keeper) next() time.Time {
	if k.done {
		return time.Time{}
	}
	return k.due
}

// sendDue tells whether to send now. It counts the send, and gives the hold up when there were too many.
func (k *keeper) sendDue(now time.Time) bool {
	if k.done || k.due.IsZero() || now.Before(k.due) {
		return false
	}
	recent := k.sends[:0]
	for _, t := range k.sends {
		if now.Sub(t) < k.window {
			recent = append(recent, t)
		}
	}
	k.sends = recent
	if len(k.sends) >= k.limit {
		k.done = true
		switch {
		case k.lastErr != nil:
			k.log.Warn("connection parameters not set, giving up", "err", k.lastErr)
		case k.status != 0:
			k.log.Warn("connection update keeps failing, giving up", "status", k.status)
		default:
			k.log.Warn("the device keeps changing the connection parameters, leaving them as it sets them",
				"interval", ble.Interval(k.got.MinInterval), "latency", k.got.Latency,
				"timeout", ble.SupervisionTimeout(k.got.Timeout))
		}
		return false
	}
	k.sends = append(k.sends, now)
	k.due = time.Time{}
	return true
}

// sent takes the outcome of a send: nil once the controller took the command. It reports whether the hold goes
// on: not once the connection is gone.
func (k *keeper) sent(err error, now time.Time) bool {
	k.lastErr = err
	switch {
	case errors.Is(err, ble.ErrNotConnected):
		return false
	case err != nil:
		k.log.Debug("connection parameters not sent, trying again", "err", err, "in", k.retry)
		k.due = now.Add(k.retry)
	default:
		k.log.Debug("connection parameters sent")
	}
	return true
}
