package hci

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yuzi-co/btproxy/internal/ble"
	"github.com/yuzi-co/btproxy/internal/logx"
)

var (
	held75 = ble.ConnParams{MinInterval: 6, MaxInterval: 6, Timeout: 400} // 7.5 ms, latency 0, 4 s
	asked  = ble.ConnParams{MinInterval: 32, MaxInterval: 32, Timeout: 400}
	t0     = time.Unix(1_000_000, 0)
)

func at(d time.Duration) time.Time { return t0.Add(d) }

func testKeeper(t *testing.T) (*keeper, *bytes.Buffer) {
	t.Helper()
	var b bytes.Buffer
	return newKeeper(held75, logx.New(&b, logx.LevelDebug, nil), t0), &b
}

// sends runs k from..to in steps of 10 ms, as the socket loop would, with send answering each send, and returns
// the times it sent.
func sends(k *keeper, from, to time.Duration, send func(now time.Time) error) []time.Duration {
	var out []time.Duration
	for d := from; d <= to; d += 10 * time.Millisecond {
		if k.sendDue(at(d)) {
			out = append(out, d)
			k.sent(send(at(d)), at(d))
		}
	}
	return out
}

func ok(time.Time) error { return nil }

// The case the hold is for: the device asks for 40 ms right after connecting, the kernel grants it, and the hold
// sets its own at once, before the settle time is up.
func TestKeeperAfterDeviceRequest(t *testing.T) {
	k, log := testKeeper(t)
	if got := sends(k, 0, 290*time.Millisecond, ok); len(got) != 0 {
		t.Fatalf("sent while settling: %v", got)
	}
	k.updated(0, asked, at(300*time.Millisecond))
	if got := sends(k, 300*time.Millisecond, 300*time.Millisecond, ok); len(got) != 1 {
		t.Fatalf("not sent at once after the device's update: %v", got)
	}
	k.updated(0, held75, at(400*time.Millisecond))
	if !k.held || !k.next().IsZero() {
		t.Errorf("held %v, next %v", k.held, k.next())
	}
	if got := sends(k, 400*time.Millisecond, 10*time.Second, ok); len(got) != 0 {
		t.Errorf("sent again once held: %v", got)
	}
	for _, want := range []string{"connection parameters changed, setting them again", "interval=40ms",
		"connection parameters in effect", "interval=7.5ms", "timeout=4s"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log has no %q:\n%s", want, log)
		}
	}
}

// A device that asks for nothing gets the parameters once the settle time is up.
func TestKeeperNoDeviceRequest(t *testing.T) {
	k, _ := testKeeper(t)
	got := sends(k, 0, 5*time.Second, ok)
	if len(got) != 1 || got[0] != holdSettle {
		t.Errorf("sent at %v, want once at %v", got, holdSettle)
	}
}

// A device that asks for what the hold wants needs no send at all.
func TestKeeperDeviceAsksTheSame(t *testing.T) {
	k, _ := testKeeper(t)
	k.updated(0, held75, at(time.Second))
	if got := sends(k, 0, 10*time.Second, ok); len(got) != 0 {
		t.Errorf("sent %v", got)
	}
}

// The device changes the parameters back later: the hold sets them again, and a range is held by any interval
// within it.
func TestKeeperLaterChange(t *testing.T) {
	var b bytes.Buffer
	k := newKeeper(ble.ConnParams{MinInterval: 6, MaxInterval: 12, Timeout: 400}, logx.New(&b, logx.LevelDebug, nil), t0)
	sends(k, 0, 3*time.Second, ok)
	k.updated(0, ble.ConnParams{MinInterval: 9, MaxInterval: 9, Timeout: 400}, at(3*time.Second))
	if !k.held {
		t.Fatal("11.25 ms not taken as within 7.5ms-15ms")
	}
	k.updated(0, asked, at(10*time.Minute))
	if got := sends(k, 10*time.Minute, 10*time.Minute+time.Second, ok); len(got) != 1 {
		t.Errorf("sent %v after the later change, want once", got)
	}
}

// A send the controller refuses, such as with Command Disallowed while another update runs, is tried again after
// holdRetry, and so is an update the controller reports failed.
func TestKeeperRetries(t *testing.T) {
	k, _ := testKeeper(t)
	refuse := true
	got := sends(k, 0, 10*time.Second, func(time.Time) error {
		if refuse {
			refuse = false
			return errors.New("controller refused LE Connection Update: HCI status 0xc")
		}
		return nil
	})
	if len(got) != 2 || got[1]-got[0] != holdRetry {
		t.Fatalf("sent at %v, want a retry %v after the first", got, holdRetry)
	}
	k.updated(0x3b, ble.ConnParams{}, at(11*time.Second)) // Unacceptable Connection Parameters
	got = sends(k, 11*time.Second, 20*time.Second, ok)
	if len(got) != 1 || got[0] != 11*time.Second+holdRetry {
		t.Errorf("after a failed update: sent at %v", got)
	}
}

// A send that finds the connection gone ends the hold.
func TestKeeperConnectionGone(t *testing.T) {
	k, _ := testKeeper(t)
	if !k.sendDue(at(holdSettle)) {
		t.Fatal("not due")
	}
	err := errors.Join(errors.New("context"), ble.ErrNotConnected)
	if k.sent(err, at(holdSettle)) {
		t.Error("hold goes on without a connection")
	}
}

// A device that takes its parameters back each time ends the hold after holdLimit sends within holdWindow, with a
// warning, instead of a fight for the rest of the connection.
func TestKeeperGivesUp(t *testing.T) {
	k, log := testKeeper(t)
	k.updated(0, asked, at(0))
	var n int
	for d := time.Duration(0); d < 30*time.Second; d += 100 * time.Millisecond {
		if k.sendDue(at(d)) {
			n++
			k.sent(nil, at(d))
			k.updated(0, held75, at(d+20*time.Millisecond))
			k.updated(0, asked, at(d+50*time.Millisecond)) // the device again
		}
	}
	if n != holdLimit || !k.done || !k.next().IsZero() {
		t.Errorf("%d sends, done %v, want %d and done", n, k.done, holdLimit)
	}
	if !strings.Contains(log.String(), "the device keeps changing the connection parameters") {
		t.Errorf("no warning:\n%s", log)
	}
	k.updated(0, asked, at(time.Hour))
	if k.sendDue(at(time.Hour)) {
		t.Error("sent after giving up")
	}
}

// Changes further apart than holdWindow are each answered, however many there are.
func TestKeeperSlowChanges(t *testing.T) {
	k, _ := testKeeper(t)
	var n int
	for i := range 3 * holdLimit {
		d := time.Duration(i) * 20 * time.Second
		k.updated(0, asked, at(d))
		if k.sendDue(at(d)) {
			n++
			k.sent(nil, at(d))
		}
	}
	if n != 3*holdLimit || k.done {
		t.Errorf("%d sends, done %v", n, k.done)
	}
}

// A controller that keeps refusing gives up with the error, not with the device blamed.
func TestKeeperGivesUpOnErrors(t *testing.T) {
	k, log := testKeeper(t)
	sends(k, 0, time.Minute, func(time.Time) error { return errors.New("HCI status 0x12") })
	if !k.done || !strings.Contains(log.String(), "connection parameters not set, giving up") ||
		!strings.Contains(log.String(), "0x12") {
		t.Errorf("done %v:\n%s", k.done, log)
	}
}
