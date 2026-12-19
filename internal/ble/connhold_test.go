package ble

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestParseConnParams(t *testing.T) {
	for _, c := range []struct {
		interval string
		latency  int
		timeout  time.Duration
		want     ConnParams
	}{
		{"7.5ms", 0, 4 * time.Second, ConnParams{MinInterval: 6, MaxInterval: 6, Timeout: 400}},
		{" 7.5ms - 15ms ", 4, 4 * time.Second, ConnParams{MinInterval: 6, MaxInterval: 12, Latency: 4, Timeout: 400}},
		{"40ms", 0, 420 * time.Millisecond, ConnParams{MinInterval: 32, MaxInterval: 32, Timeout: 42}},
		{"4s", 0, 32 * time.Second, ConnParams{MinInterval: 3200, MaxInterval: 3200, Timeout: 3200}},
		{"1.25s", 0, 2510 * time.Millisecond, ConnParams{MinInterval: 1000, MaxInterval: 1000, Timeout: 251}},
		{"7.5ms", 499, 32 * time.Second, ConnParams{MinInterval: 6, MaxInterval: 6, Latency: 499, Timeout: 3200}},
	} {
		got, err := ParseConnParams(c.interval, c.latency, c.timeout)
		if err != nil {
			t.Errorf("%q %d %s: %v", c.interval, c.latency, c.timeout, err)
			continue
		}
		if *got != c.want {
			t.Errorf("%q %d %s: %+v, want %+v", c.interval, c.latency, c.timeout, *got, c.want)
		}
	}
	if p, err := ParseConnParams("", 0, 0); p != nil || err != nil {
		t.Errorf("empty interval: %+v, %v", p, err)
	}
	for _, c := range []struct {
		interval string
		latency  int
		timeout  time.Duration
		why      string
	}{
		{"8ms", 0, 4 * time.Second, "multiple of 1.25ms"},
		{"5ms", 0, 4 * time.Second, "outside 7.5ms to 4s"},
		{"5s", 0, 32 * time.Second, "outside 7.5ms to 4s"},
		{"15ms-7.5ms", 0, 4 * time.Second, "longer than the second"},
		{"7.5ms-", 0, 4 * time.Second, "not a duration"},
		{"-7.5ms", 0, 4 * time.Second, "not a duration"},
		{"fast", 0, 4 * time.Second, "not a duration"},
		{"7.5ms", 500, 32 * time.Second, "latency"},
		{"7.5ms", -1, 4 * time.Second, "latency"},
		{"7.5ms", 0, 4005 * time.Millisecond, "multiple of 10ms"},
		{"7.5ms", 0, 90 * time.Millisecond, "outside 100ms to 32s"},
		{"7.5ms", 0, 33 * time.Second, "outside 100ms to 32s"},
		// Twice the interval times 1 + latency: 2 * 1 * 2s = 4s, which the timeout must exceed.
		{"2s", 0, 4 * time.Second, "must be more than 4s"},
		{"100ms", 19, 4 * time.Second, "must be more than 4s"},
		{"7.5ms-2s", 0, 4 * time.Second, "must be more than 4s"},
	} {
		_, err := ParseConnParams(c.interval, c.latency, c.timeout)
		if err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%q %d %s: %v, want %q", c.interval, c.latency, c.timeout, err, c.why)
		}
	}
	if _, err := ParseConnParams("2s", 0, 4010*time.Millisecond); err != nil {
		t.Errorf("4.01s timeout at a 2s interval: %v", err)
	}
}

func TestConnParamsCheck(t *testing.T) {
	good := ConnParams{MinInterval: 6, MaxInterval: 6, Timeout: 400}
	if err := good.Check(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []ConnParams{
		{MinInterval: 5, MaxInterval: 6, Timeout: 400},
		{MinInterval: 6, MaxInterval: 3201, Timeout: 3200},
		{MinInterval: 12, MaxInterval: 6, Timeout: 400},
		{MinInterval: 6, MaxInterval: 6, Latency: 500, Timeout: 3200},
		{MinInterval: 6, MaxInterval: 6, Timeout: 9},
		{MinInterval: 6, MaxInterval: 6, Timeout: 3201},
		{MinInterval: 800, MaxInterval: 800, Timeout: 200}, // 1s interval, 2s timeout: not more than twice
	} {
		if err := p.Check(); err == nil {
			t.Errorf("%+v passed", p)
		}
	}
}

func TestConnParamsHolds(t *testing.T) {
	want := ConnParams{MinInterval: 6, MaxInterval: 12, Latency: 0, Timeout: 400}
	in := func(iv, lat, to uint16) ConnParams {
		return ConnParams{MinInterval: iv, MaxInterval: iv, Latency: lat, Timeout: to}
	}
	for _, c := range []struct {
		got  ConnParams
		want bool
	}{
		{in(6, 0, 400), true},
		{in(12, 0, 400), true},
		{in(9, 0, 400), true},
		{in(32, 0, 400), false}, // what the device asked for
		{in(5, 0, 400), false},
		{in(6, 1, 400), false},
		{in(6, 0, 42), false},
	} {
		if got := want.Holds(c.got); got != c.want {
			t.Errorf("%+v: %v, want %v", c.got, got, c.want)
		}
	}
}

func TestConnParamsText(t *testing.T) {
	if s := (ConnParams{MinInterval: 6, MaxInterval: 6, Timeout: 400}).String(); s != "interval 7.5ms, latency 0, supervision timeout 4s" {
		t.Errorf("%q", s)
	}
	if s := (ConnParams{MinInterval: 6, MaxInterval: 12}).IntervalText(); s != "7.5ms-15ms" {
		t.Errorf("%q", s)
	}
	var none *ConnParamsOverride
	if s := none.String(); s != "as the devices ask" {
		t.Errorf("nil override: %q", s)
	}
}

func TestAddrList(t *testing.T) {
	var all *AddrList
	if !all.Has(0x112233445566) || all.String() != "all" {
		t.Error("the nil list must have every address")
	}
	if l, err := ParseAddrList(" , "); l != nil || err != nil {
		t.Errorf("empty list: %v, %v", l, err)
	}
	l, err := ParseAddrList("AA:BB:CC:DD:EE:FF, 11:22:33, 44:55:66:77:*")
	if err != nil {
		t.Fatal(err)
	}
	for addr, want := range map[uint64]bool{
		0xAABBCCDDEEFF: true, 0xAABBCCDDEE00: false, 0x112233000001: true, 0x445566770000: true, 0x445566780000: false,
	} {
		if l.Has(addr) != want {
			t.Errorf("%s: %v", FormatMAC(addr), !want)
		}
	}
	if s := l.String(); s != "AA:BB:CC:DD:EE:FF,11:22:33:*,44:55:66:77:*" {
		t.Errorf("%q", s)
	}
	for _, bad := range []string{"uuid:fe95", "mfr:0x004c", "AA:BB", "nonsense"} {
		if _, err := ParseAddrList(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// connAdapter is an Adapter that records how HoldConnParams reached it.
type connAdapter struct {
	Adapter
	holds, sets int
	supported   bool
}

func (a *connAdapter) SetConnParams(uint64, ConnParams) error  { a.sets++; return nil }
func (a *connAdapter) HoldConnParams(uint64, ConnParams) error { a.holds++; return nil }
func (a *connAdapter) ConnParamsSupported() bool               { return a.supported }

// setOnly is an Adapter that can only set connection parameters.
type setOnly struct {
	Adapter
	sets int
}

func (a *setOnly) SetConnParams(uint64, ConnParams) error { a.sets++; return nil }

func TestHoldConnParams(t *testing.T) {
	p := ConnParams{MinInterval: 6, MaxInterval: 6, Timeout: 400}
	h := &connAdapter{supported: true}
	if held, err := HoldConnParams(h, 1, p); !held || err != nil || h.holds != 1 || h.sets != 0 {
		t.Errorf("holder: held %v, err %v, %+v", held, err, h)
	}
	s := &setOnly{}
	if held, err := HoldConnParams(s, 1, p); held || err != nil || s.sets != 1 {
		t.Errorf("setter: held %v, err %v, %+v", held, err, s)
	}
	off := &connAdapter{supported: false} // such as Windows 10
	if _, err := HoldConnParams(off, 1, p); !errors.Is(err, ErrNoConnParams) || off.holds+off.sets != 0 {
		t.Errorf("unsupported: err %v, %+v", err, off)
	}
	if _, err := HoldConnParams(struct{ Adapter }{}, 1, p); !errors.Is(err, ErrNoConnParams) {
		t.Errorf("plain adapter: %v", err)
	}
}
