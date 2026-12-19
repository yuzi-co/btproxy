package api

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yuzi-co/btproxy/internal/ble"
)

// paramsAdapter is a testAdapter that can change connection parameters; it records what it was asked.
type paramsAdapter struct {
	testAdapter
	err error

	mu  sync.Mutex
	got []ble.ConnParams
}

func (a *paramsAdapter) SetConnParams(addr uint64, p ble.ConnParams) error {
	if addr != testAddr {
		return errors.New("wrong address")
	}
	a.mu.Lock()
	a.got = append(a.got, p)
	a.mu.Unlock()
	return a.err
}

func newParamsAdapter(err error) *paramsAdapter {
	return &paramsAdapter{err: err, testAdapter: testAdapter{
		connect: func(ble.Events) (ble.Conn, error) { return &testConn{}, nil }}}
}

func (tc *testClient) setConnParams(minIv, maxIv, latency, timeout uint64) []field {
	var e enc
	e.uint(1, testAddr)
	e.uint(2, minIv)
	e.uint(3, maxIv)
	e.uint(4, latency)
	e.uint(5, timeout)
	tc.send(msgBTSetConnParamsRequest, e.b)
	return tc.expect(msgBTSetConnParamsResponse)
}

func checkParamsResult(t *testing.T, fs []field, code int32) {
	t.Helper()
	if fieldValue(fs, 1) != testAddr || int32(fieldValue(fs, 2)) != code {
		t.Fatalf("got %+v, want error=%d", fs, code)
	}
}

// TestConnParamsFeature advertises the feature only for adapters that implement ble.ConnParamsSetter.
func TestConnParamsFeature(t *testing.T) {
	for _, tt := range []struct {
		a    ble.Adapter
		want bool
	}{{testAdapter{}, false}, {newParamsAdapter(nil), true}} {
		tc := startServer(t, tt.a)
		tc.send(msgDeviceInfoRequest, nil)
		if got := fieldValue(tc.expect(msgDeviceInfoResponse), 15)&featureConnParams != 0; got != tt.want {
			t.Errorf("%T: connection params advertised %v", tt.a, got)
		}
	}
}

func TestConnParams(t *testing.T) {
	a := newParamsAdapter(nil)
	tc := startServer(t, a)
	if r := tc.connect(); fieldValue(r, 2) != 1 {
		t.Fatalf("not connected: %+v", r)
	}
	checkParamsResult(t, tc.setConnParams(24, 40, 0, 500), 0)
	checkParamsResult(t, tc.setConnParams(0x10006, 0x1ffff, 1, 3200), 0) // clamped to 16 bits
	a.mu.Lock()
	defer a.mu.Unlock()
	want := []ble.ConnParams{{MinInterval: 24, MaxInterval: 40, Timeout: 500},
		{MinInterval: 0xffff, MaxInterval: 0xffff, Latency: 1, Timeout: 3200}}
	if len(a.got) != 2 || a.got[0] != want[0] || a.got[1] != want[1] {
		t.Errorf("backend got %+v, want %+v", a.got, want)
	}
}

func TestConnParamsNotConnected(t *testing.T) {
	a := newParamsAdapter(nil)
	tc := startServer(t, a)
	checkParamsResult(t, tc.setConnParams(24, 40, 0, 500), gattNotConnected)
	if len(a.got) != 0 {
		t.Errorf("backend called: %+v", a.got)
	}
}

func TestConnParamsFails(t *testing.T) {
	tc := startServer(t, newParamsAdapter(errors.New("HCI status 0x12")))
	if r := tc.connect(); fieldValue(r, 2) != 1 {
		t.Fatalf("not connected: %+v", r)
	}
	checkParamsResult(t, tc.setConnParams(24, 40, 0, 500), gattError)
}

// TestConnParamsUnsupported answers a client that ignores the feature flags with an error.
func TestConnParamsUnsupported(t *testing.T) {
	tc := startServer(t, testAdapter{connect: func(ble.Events) (ble.Conn, error) { return &testConn{}, nil }})
	if r := tc.connect(); fieldValue(r, 2) != 1 {
		t.Fatalf("not connected: %+v", r)
	}
	checkParamsResult(t, tc.setConnParams(24, 40, 0, 500), gattError)
}

// holdAdapter is a paramsAdapter that can also hold connection parameters; it records the holds.
type holdAdapter struct {
	*paramsAdapter
	held []ble.ConnParams // guarded by paramsAdapter.mu
	slow func()           // if set, called before the hold is recorded
}

func (a *holdAdapter) HoldConnParams(addr uint64, p ble.ConnParams) error {
	if addr != testAddr {
		return errors.New("wrong address")
	}
	if a.slow != nil {
		a.slow()
	}
	a.mu.Lock()
	a.held = append(a.held, p)
	a.mu.Unlock()
	return nil
}

func (a *holdAdapter) counts() (held, set int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.held), len(a.got)
}

var held75 = ble.ConnParams{MinInterval: 6, MaxInterval: 6, Timeout: 400}

// TestHoldConnParamsOnConnect sets the configured parameters on each new connection: held by a backend that can,
// asked for once by one that can only set them, and not at all for a device not listed or without the setting.
func TestHoldConnParamsOnConnect(t *testing.T) {
	cfg := Config{ConnParams: &ble.ConnParamsOverride{ConnParams: held75}}
	h := &holdAdapter{paramsAdapter: newParamsAdapter(nil)}
	tc := startServer(t, h, withConfig(cfg))
	if r := tc.connect(); fieldValue(r, 2) != 1 {
		t.Fatalf("not connected: %+v", r)
	}
	waitFor(t, "the hold", func() bool { n, _ := h.counts(); return n == 1 })
	if n, set := h.counts(); n != 1 || set != 0 || h.held[0] != held75 {
		t.Errorf("held %+v, set %d", h.held, set)
	}
	if d := tc.s.configDump(); !strings.Contains(d, "Connection parameters: interval 7.5ms, latency 0, supervision timeout 4s, devices all") {
		t.Errorf("configuration dump:\n%s", d)
	}

	s := newParamsAdapter(nil)
	tc = startServer(t, s, withConfig(cfg))
	tc.connect()
	waitFor(t, "the request", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return len(s.got) == 1 })
	if s.got[0] != held75 {
		t.Errorf("set %+v", s.got)
	}

	others, _ := ble.ParseAddrList("11:22:33")
	for _, c := range []Config{{}, {ConnParams: &ble.ConnParamsOverride{ConnParams: held75, Devices: others}}} {
		h := &holdAdapter{paramsAdapter: newParamsAdapter(nil)}
		tc := startServer(t, h, withConfig(c))
		tc.connect()
		time.Sleep(50 * time.Millisecond)
		if n, set := h.counts(); n+set != 0 {
			t.Errorf("%v: held %d, set %d", c.ConnParams, n, set)
		}
		if c.ConnParams == nil && !strings.Contains(tc.s.configDump(), "Connection parameters: as the devices ask") {
			t.Errorf("configuration dump:\n%s", tc.s.configDump())
		}
	}
}

// The hold is in place before the clients hear of the connection, so that a client asking for its own parameters
// at once finds the hold and ends it, rather than having them set over by it.
func TestHoldConnParamsBeforeConnectedResponse(t *testing.T) {
	cfg := Config{ConnParams: &ble.ConnParamsOverride{ConnParams: held75}}
	var connected, early atomic.Bool
	h := &holdAdapter{paramsAdapter: newParamsAdapter(nil), slow: func() {
		time.Sleep(50 * time.Millisecond) // time enough for the client to take a response sent already
		early.Store(connected.Load())
	}}
	tc := startServer(t, h, withConfig(cfg))
	r := tc.connect()
	connected.Store(true)
	if fieldValue(r, 2) != 1 {
		t.Fatalf("not connected: %+v", r)
	}
	if n, _ := h.counts(); n != 1 || early.Load() {
		t.Errorf("held %d, response before the hold %v", n, early.Load())
	}
}
