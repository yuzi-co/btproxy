// Package pool serves several local adapters as one: advertisements from the adapter that hears each device
// best, connects through the adapter that hears the device best and has a free slot, and through another one
// when that fails. A bonded device stays on the adapter that holds its keys.
package pool

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/yuzi-co/btproxy/internal/ble"
	"github.com/yuzi-co/btproxy/internal/logx"
)

// Member is one adapter of the pool and the name it goes by in logs and sensors.
type Member struct {
	Name    string
	Adapter ble.Adapter
}

// Adapter is the pool, a ble.Adapter over its members.
type Adapter struct {
	members []Member
	slots   int // connections each member takes
	log     *logx.Logger
	now     func() time.Time // for the tests
	picked  func()           // for the tests: runs after the candidates are picked

	mu     sync.Mutex
	seen   map[uint64]*sighting
	swept  time.Time
	active []int            // connections per member, including those being made
	failed []time.Time      // per member, when a connect through it last failed
	conns  map[uint64]*conn // by device address
}

// New pools members, each taking at most slots connections. The first member's address is the pool's. It counts
// bluetoothd restarts (ble.RestartCounter) only when a member does, so a pool of kernel adapters gets no such
// sensor stuck at 0.
func New(members []Member, slots int, log *logx.Logger) ble.Adapter {
	p := newPool(members, slots, log)
	for _, m := range members {
		if _, ok := m.Adapter.(ble.RestartCounter); ok {
			return restartCounting{p}
		}
	}
	return p
}

func newPool(members []Member, slots int, log *logx.Logger) *Adapter {
	return &Adapter{members: members, slots: slots, log: log, now: time.Now,
		seen: map[uint64]*sighting{}, active: make([]int, len(members)), failed: make([]time.Time, len(members)), conns: map[uint64]*conn{}}
}

func (p *Adapter) MAC() uint64 { return p.members[0].Adapter.MAC() }

// Scan scans on every member and passes on each device's advertisements from the member that hears it best.
// A member that cannot scan is logged and left out; only every member failing is an error.
func (p *Adapter) Scan(fn func(ble.Advert)) (func(), error) {
	var stops []func()
	var errs []error
	for i, m := range p.members {
		stop, err := m.Adapter.Scan(func(a ble.Advert) {
			p.mu.Lock()
			pass := p.route(i, a, p.now())
			p.mu.Unlock()
			if pass {
				fn(a)
			}
		})
		if err != nil {
			p.log.Warn("scan", "adapter", m.Name, "err", err)
			errs = append(errs, fmt.Errorf("%s: %w", m.Name, err))
			continue
		}
		stops = append(stops, stop)
	}
	if len(stops) == 0 {
		return nil, errors.Join(errs...)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			for _, stop := range stops {
				stop()
			}
		})
	}, nil
}

// Connect connects through the first of the candidates and, unless the device is bonded or the connect is no
// longer wanted, through the next one if that fails.
func (p *Adapter) Connect(addr uint64, addrType uint32, ev ble.Events) (ble.Conn, error) {
	bondedTo := p.bondedTo(addr)
	p.mu.Lock()
	order, bonded := p.candidates(addr, bondedTo, p.now())
	p.mu.Unlock()
	if p.picked != nil {
		p.picked()
	}
	if len(order) == 0 && bonded {
		return nil, fmt.Errorf("device is bonded to %s, which has no free connection slot", p.members[bondedTo].Name)
	} else if len(order) == 0 {
		return nil, errors.New("no adapter has a free connection slot")
	}
	tries := 2 // a slot another connect took in the meantime does not count
	if bonded {
		tries = 1
	}
	var err error
	last := -1 // the member of the last real attempt
	for _, i := range order {
		if last >= 0 {
			if ev.Withdrawn != nil && ev.Withdrawn() {
				break
			}
			p.log.Info("connect failed, trying another adapter", "addr", ble.FormatMAC(addr),
				"failed", p.members[last].Name, "next", p.members[i].Name, "err", err)
		}
		var c ble.Conn
		if c, err = p.connect(i, addr, addrType, ev); err == nil {
			return c, nil
		}
		if errors.Is(err, errSlotTaken) {
			continue
		}
		last = i
		if tries--; tries == 0 {
			break
		}
	}
	return nil, err
}

// connect connects through member i, holding one of its slots until the connection is gone.
func (p *Adapter) connect(i int, addr uint64, addrType uint32, ev ble.Events) (ble.Conn, error) {
	p.mu.Lock()
	if p.active[i] >= p.slots { // taken since the candidates were picked
		p.mu.Unlock()
		return nil, fmt.Errorf("%s: %w", p.members[i].Name, errSlotTaken)
	}
	p.active[i]++
	p.mu.Unlock()
	c := &conn{p: p, member: i, addr: addr}
	inner := ev
	inner.Disconnected = func(reason error) {
		c.release()
		if ev.Disconnected != nil {
			ev.Disconnected(reason)
		}
	}
	mc, err := p.members[i].Adapter.Connect(addr, addrType, inner)
	if err != nil {
		c.release()
		p.mu.Lock()
		p.failed[i] = p.now()
		p.mu.Unlock()
		return nil, err
	}
	c.Conn = mc
	p.mu.Lock()
	if !c.released { // the link may have dropped already
		p.conns[addr] = c
	}
	p.mu.Unlock()
	return c, nil
}

// conn is a member's connection; the pool frees the member's slot once, whichever of Disconnect, the
// member's Disconnected or Unpair comes first.
type conn struct {
	ble.Conn
	p      *Adapter
	member int
	addr   uint64
	once   sync.Once

	released bool // guarded by p.mu
}

func (c *conn) release() {
	c.once.Do(func() {
		c.p.mu.Lock()
		defer c.p.mu.Unlock()
		c.p.active[c.member]--
		c.released = true
		if c.p.conns[c.addr] == c {
			delete(c.p.conns, c.addr)
		}
	})
}

func (c *conn) Disconnect() error {
	err := c.Conn.Disconnect()
	c.release()
	return err
}

// ClearCache clears the device on every member, since any of them may connect to it next.
func (p *Adapter) ClearCache(addr uint64) error {
	return p.each(func(m Member) error { return m.Adapter.ClearCache(addr) })
}

// Unpair removes the bond on every member: the pool does not know which one holds it.
func (p *Adapter) Unpair(addr uint64) error {
	err := p.each(func(m Member) error { return m.Adapter.Unpair(addr) })
	p.mu.Lock()
	c := p.conns[addr]
	p.mu.Unlock()
	if c != nil { // the member dropped it without Disconnected
		c.release()
	}
	return err
}

func (p *Adapter) each(fn func(Member) error) error {
	var errs []error
	for _, m := range p.members {
		if err := fn(m); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", m.Name, err))
		}
	}
	return errors.Join(errs...)
}

// SetConnParams implements ble.ConnParamsSetter through the member that holds the connection.
func (p *Adapter) SetConnParams(addr uint64, cp ble.ConnParams) error {
	p.mu.Lock()
	c := p.conns[addr]
	p.mu.Unlock()
	if c == nil {
		return ble.ErrNotConnected
	}
	cs, ok := ble.CanSetConnParams(p.members[c.member].Adapter)
	if !ok {
		return fmt.Errorf("%s cannot change connection parameters", p.members[c.member].Name)
	}
	return cs.SetConnParams(addr, cp)
}

// HoldConnParams implements ble.ConnParamsHolder through the member that holds the connection, which holds the
// parameters if it can and otherwise asks for them once.
func (p *Adapter) HoldConnParams(addr uint64, cp ble.ConnParams) error {
	p.mu.Lock()
	c := p.conns[addr]
	p.mu.Unlock()
	if c == nil {
		return ble.ErrNotConnected
	}
	m := p.members[c.member]
	_, err := ble.HoldConnParams(m.Adapter, addr, cp)
	if errors.Is(err, ble.ErrNoConnParams) {
		return fmt.Errorf("%s cannot change connection parameters", m.Name)
	}
	return err
}

// ConnParamsSupported implements ble.ConnParamsSupport: some member can change connection parameters.
func (p *Adapter) ConnParamsSupported() bool {
	for _, m := range p.members {
		if _, ok := ble.CanSetConnParams(m.Adapter); ok {
			return true
		}
	}
	return false
}

func (p *Adapter) SetScanMode(mode ble.ScanMode) {
	for _, m := range p.members {
		if ms, ok := m.Adapter.(ble.ModeScanner); ok {
			ms.SetScanMode(mode)
		}
	}
}

// ScanStatus is the status of the first member that scans, or else the first member's: the pool scans while
// any member does.
func (p *Adapter) ScanStatus() ble.ScanStatus {
	var first *ble.ScanStatus
	for _, m := range p.members {
		ms, ok := m.Adapter.(ble.ModeScanner)
		if !ok {
			continue
		}
		st := ms.ScanStatus()
		if st.State == ble.ScanRunning {
			return st
		}
		if first == nil {
			first = &st
		}
	}
	if first == nil {
		return ble.ScanStatus{State: ble.ScanIdle, Mode: ble.ScanActive}
	}
	return *first
}

func (p *Adapter) OnScanStatus(fn func(ble.ScanStatus)) {
	for _, m := range p.members {
		if ms, ok := m.Adapter.(ble.ModeScanner); ok {
			ms.OnScanStatus(func(ble.ScanStatus) { fn(p.ScanStatus()) })
		}
	}
}

// restartCounting is a pool with a member that counts bluetoothd restarts.
type restartCounting struct{ *Adapter }

// Restarts implements ble.RestartCounter, summed over the members.
func (r restartCounting) Restarts() uint64 {
	p := r.Adapter
	var n uint64
	for _, m := range p.members {
		if rc, ok := m.Adapter.(ble.RestartCounter); ok {
			n += rc.Restarts()
		}
	}
	return n
}

// Recoveries implements ble.RecoveryCounter, summed over the members.
func (p *Adapter) Recoveries() uint64 {
	var n uint64
	for _, m := range p.members {
		if rc, ok := m.Adapter.(ble.RecoveryCounter); ok {
			n += rc.Recoveries()
		}
	}
	return n
}

func (p *Adapter) restarter() ble.StackRestarter {
	for _, m := range p.members {
		if sr, ok := m.Adapter.(ble.StackRestarter); ok && sr.StackRestartable() {
			return sr
		}
	}
	return nil
}

// StackRestartable implements ble.StackRestarter: some member can restart its stack.
func (p *Adapter) StackRestartable() bool { return p.restarter() != nil }

// RestartStack restarts the stack of the first member that can. The members share it: bluetoothd restarts
// for every adapter at once.
func (p *Adapter) RestartStack() error {
	sr := p.restarter()
	if sr == nil {
		return errors.New("no adapter can restart its stack")
	}
	return sr.RestartStack()
}

// AdvertSource implements ble.AdvertSourcer, per member.
func (p *Adapter) AdvertSource() string {
	return p.describe(func(a ble.Adapter) (string, bool) {
		s, ok := a.(ble.AdvertSourcer)
		if !ok {
			return "", false
		}
		return s.AdvertSource(), true
	})
}

// ScanSetting implements ble.ScanSettinger, per member, marking a member whose scan failed: the pool runs on while
// another member scans, so this is where Home Assistant sees it.
func (p *Adapter) ScanSetting() string {
	return p.describe(func(a ble.Adapter) (string, bool) {
		s, ok := a.(ble.ScanSettinger)
		if !ok {
			return "", false
		}
		t := s.ScanSetting()
		if ms, ok := a.(ble.ModeScanner); ok && ms.ScanStatus().State == ble.ScanFailed {
			t += " (failed)"
		}
		return t, true
	})
}

func (p *Adapter) describe(text func(ble.Adapter) (string, bool)) string {
	var parts []string
	for _, m := range p.members {
		if t, ok := text(m.Adapter); ok {
			parts = append(parts, m.Name+": "+t)
		}
	}
	return strings.Join(parts, ", ")
}

// errSlotTaken is a member whose last free slot another connect took after the candidates were picked.
var errSlotTaken = errors.New("no free connection slot")
