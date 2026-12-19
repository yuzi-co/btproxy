package ble

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Limits of the Bluetooth Core spec on LE connection parameters (Vol 4, Part E, 7.8.18 LE Connection Update), in
// the units of ConnParams.
const (
	MinConnInterval       = 6    // 7.5 ms
	MaxConnInterval       = 3200 // 4 s
	MaxConnLatency        = 499
	MinSupervisionTimeout = 10   // 100 ms
	MaxSupervisionTimeout = 3200 // 32 s

	intervalUnit = 1250 * time.Microsecond
	timeoutUnit  = 10 * time.Millisecond
)

// Interval is a connection interval in ConnParams units as a duration.
func Interval(units uint16) time.Duration { return time.Duration(units) * intervalUnit }

// SupervisionTimeout is a supervision timeout in ConnParams units as a duration.
func SupervisionTimeout(units uint16) time.Duration { return time.Duration(units) * timeoutUnit }

// IntervalText is p's interval range for a person to read: "7.5ms", or "7.5ms-15ms" for a range.
func (p ConnParams) IntervalText() string {
	if p.MinInterval == p.MaxInterval {
		return Interval(p.MinInterval).String()
	}
	return Interval(p.MinInterval).String() + "-" + Interval(p.MaxInterval).String()
}

func (p ConnParams) String() string {
	return fmt.Sprintf("interval %s, latency %d, supervision timeout %s", p.IntervalText(), p.Latency,
		SupervisionTimeout(p.Timeout))
}

// Check checks p against the Core spec: an interval range within 7.5 ms to 4 s, a latency of at most 499, and a
// supervision timeout within 100 ms to 32 s that is more than twice the longest interval times 1 + latency, so
// that the link survives the events a peripheral may skip.
func (p ConnParams) Check() error {
	switch {
	case p.MinInterval < MinConnInterval || p.MaxInterval > MaxConnInterval:
		return fmt.Errorf("connection interval %s is outside 7.5ms to 4s", p.IntervalText())
	case p.MinInterval > p.MaxInterval:
		return fmt.Errorf("connection interval %s: the first is longer than the second", p.IntervalText())
	case p.Latency > MaxConnLatency:
		return fmt.Errorf("peripheral latency %d is more than %d", p.Latency, MaxConnLatency)
	case p.Timeout < MinSupervisionTimeout || p.Timeout > MaxSupervisionTimeout:
		return fmt.Errorf("supervision timeout %s is outside 100ms to 32s", SupervisionTimeout(p.Timeout))
	case uint32(p.Timeout)*4 <= (1+uint32(p.Latency))*uint32(p.MaxInterval):
		return fmt.Errorf("supervision timeout %s must be more than %s, twice the interval times 1 + latency",
			SupervisionTimeout(p.Timeout), 2*time.Duration(1+uint32(p.Latency))*Interval(p.MaxInterval))
	}
	return nil
}

// Holds tells whether a connection running with got has the parameters p asks for. got is as LE Connection Update
// Complete reports it, with the interval in MinInterval and MaxInterval.
func (p ConnParams) Holds(got ConnParams) bool {
	return got.MinInterval >= p.MinInterval && got.MinInterval <= p.MaxInterval && got.Latency == p.Latency &&
		got.Timeout == p.Timeout
}

// ParseConnParams reads connection parameters as the flags give them: the interval as a duration such as "7.5ms",
// or a range such as "7.5ms-15ms", in steps of 1.25 ms; the peripheral latency in connection events; and the
// supervision timeout, in steps of 10 ms. An empty interval is no parameters: nil.
func ParseConnParams(interval string, latency int, timeout time.Duration) (*ConnParams, error) {
	interval = strings.TrimSpace(interval)
	if interval == "" {
		return nil, nil
	}
	lo, hi, isRange := strings.Cut(interval, "-")
	var p ConnParams
	var err error
	if p.MinInterval, err = parseInterval(lo); err != nil {
		return nil, err
	}
	p.MaxInterval = p.MinInterval
	if isRange {
		if p.MaxInterval, err = parseInterval(hi); err != nil {
			return nil, err
		}
	}
	if latency < 0 || latency > MaxConnLatency {
		return nil, fmt.Errorf("peripheral latency %d is outside 0 to %d", latency, MaxConnLatency)
	}
	p.Latency = uint16(latency)
	if timeout%timeoutUnit != 0 {
		return nil, fmt.Errorf("supervision timeout %s is not a multiple of 10ms", timeout)
	}
	if timeout < SupervisionTimeout(MinSupervisionTimeout) || timeout > SupervisionTimeout(MaxSupervisionTimeout) {
		return nil, fmt.Errorf("supervision timeout %s is outside 100ms to 32s", timeout)
	}
	p.Timeout = uint16(timeout / timeoutUnit)
	if err := p.Check(); err != nil {
		return nil, err
	}
	return &p, nil
}

// parseInterval reads one connection interval, such as "7.5ms", into 1.25 ms units.
func parseInterval(s string) (uint16, error) {
	d, err := time.ParseDuration(strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("connection interval %q: not a duration such as 7.5ms", s)
	}
	if d%intervalUnit != 0 {
		return 0, fmt.Errorf("connection interval %s is not a multiple of 1.25ms", d)
	}
	if d < Interval(MinConnInterval) || d > Interval(MaxConnInterval) {
		return 0, fmt.Errorf("connection interval %s is outside 7.5ms to 4s", d)
	}
	return uint16(d / intervalUnit), nil
}

// AddrList is a set of device addresses written as for the advertisement filter: comma-separated addresses
// (AA:BB:CC:DD:EE:FF), OUIs (AA:BB:CC) or prefixes (AA:BB:CC:DD:*). The nil list has every address.
type AddrList struct{ m matcher }

// ParseAddrList reads a list; an empty one is nil, every address.
func ParseAddrList(list string) (*AddrList, error) {
	var l AddrList
	for _, e := range strings.Split(list, ",") {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		var one matcher
		if err := one.add(strings.ToLower(e)); err != nil {
			return nil, fmt.Errorf("device %q: %w", e, err)
		}
		if len(one.addrs) != 1 {
			return nil, fmt.Errorf("device %q: not an address or address prefix", e)
		}
		l.m.addrs = append(l.m.addrs, one.addrs...)
	}
	if len(l.m.addrs) == 0 {
		return nil, nil
	}
	return &l, nil
}

// Has tells whether addr is in the list.
func (l *AddrList) Has(addr uint64) bool {
	if l == nil {
		return true
	}
	for _, p := range l.m.addrs {
		if addr&p.mask == p.v {
			return true
		}
	}
	return false
}

func (l *AddrList) String() string {
	if l == nil {
		return "all"
	}
	return l.m.String()
}

// ConnParamsOverride is connection parameters the proxy sets on the connections it makes, instead of keeping
// those the device asks for.
type ConnParamsOverride struct {
	ConnParams
	Devices *AddrList // the devices it is for; nil for all
}

func (o *ConnParamsOverride) String() string {
	if o == nil {
		return "as the devices ask"
	}
	return o.ConnParams.String() + ", devices " + o.Devices.String()
}

// ConnParamsHolder is implemented by adapters that can hold a connection to parameters: they set them, log what
// the controller reports in effect, and set them again whenever the device or the stack changes them, until the
// link ends. A client's request (ConnParamsSetter) on the connection ends the hold: the client's parameters
// then stand, as on a proxy without one.
type ConnParamsHolder interface {
	HoldConnParams(addr uint64, p ConnParams) error
}

// ErrNoConnParams is returned for an adapter that can neither hold nor set connection parameters.
var ErrNoConnParams = errors.New("the backend cannot change connection parameters")

// HoldConnParams holds the connection to addr to p on an adapter that can (ConnParamsHolder), and asks for p once
// on one that can only set them (ConnParamsSetter). held tells which.
func HoldConnParams(a Adapter, addr uint64, p ConnParams) (held bool, err error) {
	if h, ok := a.(ConnParamsHolder); ok {
		if s, has := a.(ConnParamsSupport); !has || s.ConnParamsSupported() {
			return true, h.HoldConnParams(addr, p)
		}
	}
	if cs, ok := CanSetConnParams(a); ok {
		return false, cs.SetConnParams(addr, p)
	}
	return false, ErrNoConnParams
}
