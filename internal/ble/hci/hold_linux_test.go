//go:build linux

package hci

import (
	"bytes"
	"encoding/binary"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/yuzi-co/btproxy/internal/ble"
	"github.com/yuzi-co/btproxy/internal/logx"
)

// updateComplete is an LE Connection Update Complete event as a hold's socket reads it, packet type first.
func updateComplete(status byte, handle uint16, p ble.ConnParams) []byte {
	b := []byte{hciEventPkt, evtLEMeta, 10, leConnUpdateComplete, status}
	for _, v := range []uint16{handle, p.MinInterval, p.Latency, p.Timeout} {
		b = binary.LittleEndian.AppendUint16(b, v)
	}
	return b
}

func disconnComplete(handle uint16) []byte {
	return []byte{hciEventPkt, evDisconnComplete, 4, 0, byte(handle), byte(handle >> 8), 0x13}
}

func TestHoldEvent(t *testing.T) {
	if gone, _, _, ok := holdEvent(disconnComplete(0x40), 0x40); !gone || ok {
		t.Error("disconnection of the handle not seen")
	}
	if gone, _, _, _ := holdEvent(disconnComplete(0x41), 0x40); gone {
		t.Error("disconnection of another handle taken")
	}
	failed := disconnComplete(0x40)
	failed[3] = 0x0c // a Disconnect that failed leaves the link up
	if gone, _, _, _ := holdEvent(failed, 0x40); gone {
		t.Error("failed disconnection taken as the end")
	}
	gone, st, got, ok := holdEvent(updateComplete(0, 0x2040, asked), 0x40) // with flag bits in the handle
	if gone || !ok || st != 0 || got != asked {
		t.Errorf("update: gone %v ok %v status %d %+v", gone, ok, st, got)
	}
	if _, _, _, ok := holdEvent(updateComplete(0, 0x41, asked), 0x40); ok {
		t.Error("update of another handle taken")
	}
}

// The socket filter passes only what holdEvent reads, so a hold does not wake for advertisements.
func TestHoldFilter(t *testing.T) {
	for _, c := range []struct {
		name string
		pkt  []byte
		pass bool
	}{
		{"update complete", updateComplete(0, 0x40, asked), true},
		{"disconnection complete", disconnComplete(0x40), true},
		{"advertising report", unhex(t, "04 3e 0c 02 01 00 00 554433221100 00 c0"), false},
		{"connection complete", unhex(t, "04 3e 13 01 00 4000 00 00 554433221100 2800 0000 f401 00"), false},
		{"command status", unhex(t, "04 0f 04 00 01 13 20"), false},
		{"ACL data", unhex(t, "02 40 00 05 00"), false},
		{"short", []byte{hciEventPkt}, false},
	} {
		if got := runFilter(holdFilterProg(), c.pkt) != 0; got != c.pass {
			t.Errorf("%s: passed %v, want %v", c.name, got, c.pass)
		}
	}
}

// fakeController answers a hold's sends on the other end of a socket pair, as the controller's events would
// reach the hold's raw socket.
type fakeController struct {
	t      *testing.T
	fd     int
	handle uint16

	mu    sync.Mutex
	sends []ble.ConnParams
	slow  func() // if set, called by send before it records and answers, as a controller slow to answer
}

func (c *fakeController) write(b []byte) {
	if _, err := unix.Write(c.fd, b); err != nil {
		c.t.Error(err)
	}
}

func (c *fakeController) send(p ble.ConnParams) error {
	c.mu.Lock()
	slow := c.slow
	c.mu.Unlock()
	if slow != nil {
		slow()
	}
	c.mu.Lock()
	c.sends = append(c.sends, p)
	c.mu.Unlock()
	c.write(updateComplete(0, c.handle, ble.ConnParams{MinInterval: p.MaxInterval, MaxInterval: p.MaxInterval,
		Latency: p.Latency, Timeout: p.Timeout}))
	return nil
}

func (c *fakeController) sent() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.sends)
}

// startHold runs a hold on one end of a socket pair and returns the controller on the other, the log and the
// channel closed when run returns.
func startHold(t *testing.T) (*hold, *fakeController, *bytes.Buffer, chan struct{}) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(fds[0]); unix.Close(fds[1]) })
	var mu sync.Mutex
	var b bytes.Buffer
	log := logx.New(lockedWriter{&mu, &b}, logx.LevelDebug, nil)
	c := &fakeController{t: t, fd: fds[1], handle: 0x40}
	h := &hold{stop: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.run(fds[0], 0x40, newKeeper(held75, log, time.Now()), c.send, func() bool { return true }, log)
	}()
	return h, c, &b, done
}

type lockedWriter struct {
	mu *sync.Mutex
	b  *bytes.Buffer
}

func (w lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !cond(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// The hold sets its parameters at once after the device's update, holds them through events of other connections,
// sets them again when the device changes them later, and ends with the link.
func TestHoldRun(t *testing.T) {
	_, c, _, done := startHold(t)
	c.write(updateComplete(0, 0x40, asked)) // the device's request, granted by the kernel
	waitFor(t, "the first send", func() bool { return c.sent() == 1 })
	c.write(updateComplete(0, 0x41, asked)) // another connection
	c.write(disconnComplete(0x41))
	time.Sleep(50 * time.Millisecond)
	if n := c.sent(); n != 1 {
		t.Fatalf("%d sends after another connection's events", n)
	}
	c.write(updateComplete(0, 0x40, asked)) // the device again
	waitFor(t, "the second send", func() bool { return c.sent() == 2 })
	c.write(disconnComplete(0x40))
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("hold did not end with the link")
	}
	if c.sends[0] != held75 || c.sends[1] != held75 {
		t.Errorf("sent %+v", c.sends)
	}
}

// Ending a hold, as a client's own request does, stops it within holdPoll.
func TestHoldEnd(t *testing.T) {
	h, c, _, done := startHold(t)
	h.end()
	select {
	case <-done:
	case <-time.After(holdPoll + 5*time.Second):
		t.Fatal("hold did not end")
	}
	if c.sent() != 0 {
		t.Errorf("sent %d", c.sent())
	}
}

// Ending a hold while it sends waits for the send, and the hold sends nothing after, so that a client's update that
// follows stands.
func TestHoldEndWaitsForSend(t *testing.T) {
	h, c, _, done := startHold(t)
	sending, answer := make(chan struct{}), make(chan struct{})
	c.mu.Lock()
	c.slow = func() { close(sending); <-answer }
	c.mu.Unlock()
	c.write(updateComplete(0, 0x40, asked)) // the device's request: the hold sends at once
	select {
	case <-sending:
	case <-time.After(5 * time.Second):
		t.Fatal("hold did not send")
	}
	ended := make(chan struct{})
	go func() { h.end(); close(ended) }()
	select {
	case <-ended:
		t.Fatal("end returned while the hold was sending")
	case <-time.After(50 * time.Millisecond):
	}
	close(answer)
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("end did not return once the send was answered")
	}
	c.mu.Lock()
	c.slow = nil
	c.mu.Unlock()
	c.write(updateComplete(0, 0x40, asked)) // the client's parameters, which a live hold would set over
	select {
	case <-done:
	case <-time.After(holdPoll + 5*time.Second):
		t.Fatal("hold did not end")
	}
	if n := c.sent(); n != 1 {
		t.Errorf("%d sends, want the one under way only", n)
	}
}

// A client's request on a held connection ends the hold, whatever becomes of the request.
func TestConnUpdateReleasesHold(t *testing.T) {
	h := &hold{stop: make(chan struct{})}
	key := holdKey{0, 0xAABBCCDDEEFF}
	holdsMu.Lock()
	holds[key] = h
	holdsMu.Unlock()
	var b bytes.Buffer
	ConnUpdate(0, key.addr, held75, logx.New(&b, logx.LevelInfo, nil)) // no controller here: fails
	select {
	case <-h.stop:
	default:
		t.Error("hold not ended")
	}
	holdsMu.Lock()
	_, still := holds[key]
	holdsMu.Unlock()
	if still || !strings.Contains(b.String(), "no longer held") {
		t.Errorf("still registered %v, log:\n%s", still, b.String())
	}
	if releaseHold(0, key.addr) {
		t.Error("released twice")
	}
}

// HoldConnParams fails, without a hang, where there is no controller or no connection to hold.
func TestHoldConnParamsNoConnection(t *testing.T) {
	err := HoldConnParams(0, 0xAABBCCDDEEFF, held75, logx.Discard())
	if err == nil {
		t.Fatal("no error")
	}
	t.Log(err)
	if err := HoldConnParams(0, 0xAABBCCDDEEFF, ble.ConnParams{}, logx.Discard()); err == nil {
		t.Error("invalid parameters accepted")
	}
}
