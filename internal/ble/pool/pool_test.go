package pool

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yuzi-co/btproxy/internal/ble"
	"github.com/yuzi-co/btproxy/internal/ble/fake"
	"github.com/yuzi-co/btproxy/internal/logx"
)

const dev = uint64(0xAA_BB_CC_DD_EE_01)

// stub is a member adapter whose every answer the test sets.
type stub struct {
	mac uint64

	mu          sync.Mutex
	fn          func(ble.Advert)
	scanErr     error
	stops       int
	connectErr  error
	dropEarly   bool // Connect reports Disconnected before it returns
	connects    []uint64
	ev          map[uint64]ble.Events
	bonded      map[uint64]bool
	unpairs     []uint64
	clears      []uint64
	params      []uint64
	status      ble.ScanStatus
	onStatus    func(ble.ScanStatus)
	mode        ble.ScanMode
	restarts    uint64
	recoveries  uint64
	restartable bool
	restartN    int
	source      string
}

func newStub(mac uint64) *stub {
	return &stub{mac: mac, ev: map[uint64]ble.Events{}, bonded: map[uint64]bool{}}
}

func (s *stub) MAC() uint64 { return s.mac }

func (s *stub) Scan(fn func(ble.Advert)) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scanErr != nil {
		return nil, s.scanErr
	}
	s.fn = fn
	return func() { s.mu.Lock(); s.stops++; s.fn = nil; s.mu.Unlock() }, nil
}

func (s *stub) advert(addr uint64, rssi int8) {
	s.mu.Lock()
	fn := s.fn
	s.mu.Unlock()
	fn(ble.Advert{Addr: addr, RSSI: rssi})
}

func (s *stub) Connect(addr uint64, _ uint32, ev ble.Events) (ble.Conn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.connects = append(s.connects, addr)
	if s.connectErr != nil {
		return nil, s.connectErr
	}
	s.ev[addr] = ev
	if s.dropEarly {
		ev.Disconnected(ble.ErrLinkLost)
	}
	return &stubConn{}, nil
}

func (s *stub) connected() []uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.connects)
}

func (s *stub) ClearCache(addr uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clears = append(s.clears, addr)
	return nil
}

func (s *stub) Unpair(addr uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unpairs = append(s.unpairs, addr)
	return nil
}

func (s *stub) Bonded(addr uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bonded[addr]
}

func (s *stub) SetConnParams(addr uint64, _ ble.ConnParams) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.params = append(s.params, addr)
	return nil
}

func (s *stub) SetScanMode(m ble.ScanMode) { s.mu.Lock(); s.mode = m; s.mu.Unlock() }

func (s *stub) ScanStatus() ble.ScanStatus { s.mu.Lock(); defer s.mu.Unlock(); return s.status }

func (s *stub) OnScanStatus(fn func(ble.ScanStatus)) { s.mu.Lock(); s.onStatus = fn; s.mu.Unlock() }

func (s *stub) setStatus(st ble.ScanStatus) {
	s.mu.Lock()
	s.status = st
	fn := s.onStatus
	s.mu.Unlock()
	if fn != nil {
		fn(st)
	}
}

func (s *stub) Restarts() uint64   { return s.restarts }
func (s *stub) Recoveries() uint64 { return s.recoveries }

func (s *stub) StackRestartable() bool { return s.restartable }

func (s *stub) RestartStack() error { s.mu.Lock(); s.restartN++; s.mu.Unlock(); return nil }

func (s *stub) AdvertSource() string { return s.source }
func (s *stub) ScanSetting() string  { return s.source + " scan" }

type stubConn struct {
	ble.Conn
	disconnects int
}

func (c *stubConn) Disconnect() error { c.disconnects++; return nil }

// clock is a time the test moves.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }

func (c *clock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

// newTest pools two stubs, A (hci0) and B (hci1), with slots connections each.
func newTest(t *testing.T, slots int) (*Adapter, *stub, *stub, *clock) {
	t.Helper()
	a, b := newStub(0x1), newStub(0x2)
	p := newPool([]Member{{"hci0", a}, {"hci1", b}}, slots, logx.Discard())
	c := &clock{t: time.Unix(1_000_000, 0)}
	p.now = c.now
	return p, a, b, c
}

// scanning starts the pool's scan and returns the RSSI of every advertisement it forwards.
func scanning(t *testing.T, p *Adapter) func() []int8 {
	t.Helper()
	var mu sync.Mutex
	var got []int8
	stop, err := p.Scan(func(a ble.Advert) { mu.Lock(); got = append(got, a.RSSI); mu.Unlock() })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	return func() []int8 { mu.Lock(); defer mu.Unlock(); return slices.Clone(got) }
}

var _ interface {
	ble.Adapter
	ble.ModeScanner
	ble.ConnParamsSetter
	ble.ConnParamsSupport
	ble.ConnParamsHolder
	ble.RecoveryCounter
	ble.StackRestarter
	ble.AdvertSourcer
	ble.ScanSettinger
} = (*Adapter)(nil)

func TestMACIsFirstMember(t *testing.T) {
	p, _, _, _ := newTest(t, 3)
	if p.MAC() != 0x1 {
		t.Errorf("MAC %x", p.MAC())
	}
}

// Only the member that hears a device best passes its advertisements on, and another takes over once it is
// louder by the margin.
func TestAdvertFromOwnerOnly(t *testing.T) {
	p, a, b, _ := newTest(t, 3)
	got := scanning(t, p)
	a.advert(dev, -70) // first: A owns it
	b.advert(dev, -68) // not 5 dB louder
	b.advert(dev, -64) // 6 dB louder: B owns it
	a.advert(dev, -66) // not louder than B by 5
	b.advert(dev, -64)
	if want := []int8{-70, -64, -64}; !slices.Equal(got(), want) {
		t.Errorf("forwarded %v, want %v", got(), want)
	}
}

func TestOwnerSilentHandsOver(t *testing.T) {
	p, a, b, c := newTest(t, 3)
	got := scanning(t, p)
	a.advert(dev, -50)
	c.add(9 * time.Second)
	b.advert(dev, -90) // A heard it 9 s ago: still A's
	c.add(2 * time.Second)
	b.advert(dev, -90) // 11 s: B's
	b.advert(dev, -91)
	if want := []int8{-50, -90, -91}; !slices.Equal(got(), want) {
		t.Errorf("forwarded %v, want %v", got(), want)
	}
}

// An advertisement without an RSSI (0) cannot be compared: it does not take a device over, does not erase the
// member's last reading, and a reading takes over from an owner that has none.
func TestAdvertWithoutRSSI(t *testing.T) {
	p, a, b, c := newTest(t, 3)
	got := scanning(t, p)
	a.advert(dev, -60) // first: A owns it
	b.advert(dev, 0)   // no RSSI: still A's
	a.advert(dev, -61)
	a.advert(dev, 0)   // the owner's, without a reading
	b.advert(dev, -57) // not louder than A's last reading by 5
	c.add(11 * time.Second)
	b.advert(dev, 0) // A silent: B's
	b.advert(dev, -58)
	if want := []int8{-60, -61, 0, 0, -58}; !slices.Equal(got(), want) {
		t.Errorf("forwarded %v, want %v", got(), want)
	}

	const dev2 = dev + 1
	b.advert(dev2, 0)   // first, without a reading: B owns it
	a.advert(dev2, -90) // a reading beats none: A's
	b.advert(dev2, -88) // B now needs the margin
	if want := []int8{0, -90}; !slices.Equal(got()[5:], want) {
		t.Errorf("forwarded %v, want %v", got()[5:], want)
	}
}

func TestScanStartsEveryMember(t *testing.T) {
	p, a, b, _ := newTest(t, 3)
	stop, err := p.Scan(func(ble.Advert) {})
	if err != nil {
		t.Fatal(err)
	}
	if a.fn == nil || b.fn == nil {
		t.Fatal("a member not scanning")
	}
	stop()
	if a.stops != 1 || b.stops != 1 {
		t.Errorf("stops %d %d", a.stops, b.stops)
	}
}

func TestScanSurvivesOneMember(t *testing.T) {
	p, a, b, _ := newTest(t, 3)
	a.scanErr = errors.New("down")
	got := scanning(t, p)
	b.advert(dev, -60)
	if len(got()) != 1 {
		t.Errorf("forwarded %v", got())
	}
	b.scanErr = errors.New("down too")
	if _, err := p.Scan(func(ble.Advert) {}); err == nil {
		t.Error("no error with every member failing")
	}
}

func TestConnectBestRSSI(t *testing.T) {
	p, a, b, _ := newTest(t, 3)
	scanning(t, p)
	a.advert(dev, -80)
	b.advert(dev, -60)
	if _, err := p.Connect(dev, 0, ble.Events{}); err != nil {
		t.Fatal(err)
	}
	if len(a.connected()) != 0 || len(b.connected()) != 1 {
		t.Errorf("A %v, B %v", a.connected(), b.connected())
	}
}

// Heard more than 30 s ago counts as not heard: members then go in their order.
func TestConnectStaleRSSI(t *testing.T) {
	p, a, b, c := newTest(t, 3)
	scanning(t, p)
	b.advert(dev, -40)
	c.add(31 * time.Second)
	if _, err := p.Connect(dev, 0, ble.Events{}); err != nil {
		t.Fatal(err)
	}
	if len(a.connected()) != 1 {
		t.Errorf("A %v, B %v", a.connected(), b.connected())
	}
}

// A member that heard the device without an RSSI goes after one with a reading.
func TestConnectUnknownRSSI(t *testing.T) {
	p, a, b, _ := newTest(t, 3)
	scanning(t, p)
	b.advert(dev, -80)
	a.advert(dev, 0)
	if _, err := p.Connect(dev, 0, ble.Events{}); err != nil {
		t.Fatal(err)
	}
	if len(a.connected()) != 0 || len(b.connected()) != 1 {
		t.Errorf("A %v, B %v", a.connected(), b.connected())
	}
}

func TestConnectBondedStays(t *testing.T) {
	p, a, b, _ := newTest(t, 3)
	scanning(t, p)
	a.bonded[dev] = true
	b.advert(dev, -40)
	if _, err := p.Connect(dev, 0, ble.Events{}); err != nil {
		t.Fatal(err)
	}
	a.connectErr = errors.New("radio")
	if _, err := p.Connect(dev, 0, ble.Events{}); err == nil {
		t.Error("no error")
	}
	if len(a.connected()) != 2 || len(b.connected()) != 0 {
		t.Errorf("A %v, B %v", a.connected(), b.connected())
	}
}

func TestConnectFailover(t *testing.T) {
	p, a, b, _ := newTest(t, 3)
	scanning(t, p)
	b.advert(dev, -40)
	b.connectErr = errors.New("radio")
	if _, err := p.Connect(dev, 0, ble.Events{}); err != nil {
		t.Fatal(err)
	}
	if len(a.connected()) != 1 || len(b.connected()) != 1 {
		t.Errorf("A %v, B %v", a.connected(), b.connected())
	}
}

func TestConnectNoFailoverOnceWithdrawn(t *testing.T) {
	p, a, b, _ := newTest(t, 3)
	b.connectErr = errors.New("radio")
	a.connectErr = errors.New("radio")
	if _, err := p.Connect(dev, 0, ble.Events{Withdrawn: func() bool { return true }}); err == nil {
		t.Fatal("no error")
	}
	if n := len(a.connected()) + len(b.connected()); n != 1 {
		t.Errorf("%d connects", n)
	}
}

func TestConnectSlotsFull(t *testing.T) {
	p, a, b, _ := newTest(t, 1)
	scanning(t, p)
	b.advert(dev, -40)
	b.advert(dev+1, -40)
	if _, err := p.Connect(dev, 0, ble.Events{}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Connect(dev+1, 0, ble.Events{}); err != nil {
		t.Fatal(err)
	}
	if len(a.connected()) != 1 || len(b.connected()) != 1 {
		t.Errorf("A %v, B %v", a.connected(), b.connected())
	}
	if _, err := p.Connect(dev+2, 0, ble.Events{}); err == nil {
		t.Error("connected with every slot taken")
	}
}

// A slot freed by Disconnect is not freed again by the Disconnected that may follow, nor by Unpair.
func TestSlotFreedOnce(t *testing.T) {
	p, a, _, _ := newTest(t, 3)
	var got error
	c, err := p.Connect(dev, 0, ble.Events{Disconnected: func(err error) { got = err }})
	if err != nil {
		t.Fatal(err)
	}
	c.Disconnect()
	a.ev[dev].Disconnected(ble.ErrLinkLost)
	p.Unpair(dev)
	if p.active[0] != 0 || p.active[1] != 0 {
		t.Errorf("active %v", p.active)
	}
	if got != ble.ErrLinkLost {
		t.Errorf("Disconnected got %v", got)
	}
	a2, _ := p.Connect(dev, 0, ble.Events{})
	if a2 == nil {
		t.Fatal("no connection")
	}
	p.Unpair(dev)
	if p.active[0] != 0 || p.active[1] != 0 {
		t.Errorf("active after Unpair %v", p.active)
	}
}

func TestUnpairAndClearCacheAllMembers(t *testing.T) {
	p, a, b, _ := newTest(t, 3)
	p.Unpair(dev)
	p.ClearCache(dev)
	for _, s := range []*stub{a, b} {
		if !slices.Equal(s.unpairs, []uint64{dev}) || !slices.Equal(s.clears, []uint64{dev}) {
			t.Errorf("unpairs %v, clears %v", s.unpairs, s.clears)
		}
	}
}

func TestSetConnParamsRoutes(t *testing.T) {
	p, a, b, _ := newTest(t, 3)
	scanning(t, p)
	b.advert(dev, -40)
	p.Connect(dev, 0, ble.Events{})
	if err := p.SetConnParams(dev, ble.ConnParams{}); err != nil {
		t.Fatal(err)
	}
	if len(a.params) != 0 || len(b.params) != 1 {
		t.Errorf("A %v, B %v", a.params, b.params)
	}
	if err := p.SetConnParams(dev+1, ble.ConnParams{}); err == nil {
		t.Error("no error for a device not connected")
	}
	if !p.ConnParamsSupported() {
		t.Error("not supported")
	}
}

func TestScanStatusAny(t *testing.T) {
	p, a, b, _ := newTest(t, 3)
	var reported []ble.ScanStatus
	p.OnScanStatus(func(s ble.ScanStatus) { reported = append(reported, s) })
	p.SetScanMode(ble.ScanPassive)
	if a.mode != ble.ScanPassive || b.mode != ble.ScanPassive {
		t.Error("mode not passed on")
	}
	a.setStatus(ble.ScanStatus{State: ble.ScanFailed})
	b.setStatus(ble.ScanStatus{State: ble.ScanRunning, Mode: ble.ScanPassive})
	want := ble.ScanStatus{State: ble.ScanRunning, Mode: ble.ScanPassive}
	if p.ScanStatus() != want {
		t.Errorf("status %v", p.ScanStatus())
	}
	if len(reported) != 2 || reported[1] != want {
		t.Errorf("reported %v", reported)
	}
}

func TestCountersSummed(t *testing.T) {
	p, a, b, _ := newTest(t, 3)
	a.restarts, b.restarts, a.recoveries, b.recoveries = 1, 2, 3, 4
	rc := New(p.members, 3, logx.Discard()).(ble.RestartCounter)
	if rc.Restarts() != 3 || p.Recoveries() != 7 {
		t.Errorf("restarts %d, recoveries %d", rc.Restarts(), p.Recoveries())
	}
}

func TestRestartFirstOnly(t *testing.T) {
	p, a, b, _ := newTest(t, 3)
	if p.StackRestartable() {
		t.Error("restartable with no member restartable")
	}
	a.restartable, b.restartable = true, true
	if err := p.RestartStack(); err != nil {
		t.Fatal(err)
	}
	if a.restartN != 1 || b.restartN != 0 {
		t.Errorf("restarts %d %d", a.restartN, b.restartN)
	}
}

func TestSourcesJoined(t *testing.T) {
	p, a, b, _ := newTest(t, 3)
	a.source, b.source = "HCI monitor", "Rebuilt from BlueZ"
	if got := p.AdvertSource(); got != "hci0: HCI monitor, hci1: Rebuilt from BlueZ" {
		t.Errorf("source %q", got)
	}
	if got := p.ScanSetting(); got != "hci0: HCI monitor scan, hci1: Rebuilt from BlueZ scan" {
		t.Errorf("setting %q", got)
	}
}

func TestSweep(t *testing.T) {
	p, a, _, c := newTest(t, 3)
	scanning(t, p)
	a.advert(dev, -60)
	c.add(61 * time.Second)
	a.advert(dev+1, -60) // the sweep runs on an advertisement
	p.mu.Lock()
	_, kept := p.seen[dev]
	p.mu.Unlock()
	if kept {
		t.Error("address kept after 61 s")
	}
}

// A flood of random addresses within forgetAfter stays within maxSeen, and a device heard after it still routes.
func TestSeenCapped(t *testing.T) {
	p, a, b, _ := newTest(t, 3)
	got := scanning(t, p)
	for i := range 2 * maxSeen {
		a.advert(dev+1+uint64(i), -60)
	}
	p.mu.Lock()
	n := len(p.seen)
	p.mu.Unlock()
	if n > maxSeen {
		t.Errorf("%d devices", n)
	}
	a.advert(dev, -60)
	b.advert(dev, -62) // not louder: still A's
	if g := got(); len(g) != 2*maxSeen+1 {
		t.Errorf("forwarded %d", len(g))
	}
}

// BenchmarkRouteFlood routes advertisements from addresses that are all new, as BLE spam sends them.
func BenchmarkRouteFlood(b *testing.B) {
	p := newPool([]Member{{"hci0", newStub(0x1)}, {"hci1", newStub(0x2)}}, 3, logx.Discard())
	now := time.Unix(1_000_000, 0)
	p.mu.Lock()
	defer p.mu.Unlock()
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		p.route(i&1, ble.Advert{Addr: uint64(i), RSSI: -60}, now)
	}
}

// A link lost before Connect returned leaves no connection behind for SetConnParams to find.
func TestDroppedDuringConnect(t *testing.T) {
	p, a, _, _ := newTest(t, 3)
	a.dropEarly = true
	if _, err := p.Connect(dev, 0, ble.Events{}); err != nil {
		t.Fatal(err)
	}
	if err := p.SetConnParams(dev, ble.ConnParams{}); err == nil {
		t.Error("connection still known")
	}
	if p.active[0] != 0 {
		t.Errorf("active %v", p.active)
	}
}

// A member whose connect failed goes last for a minute, even when it hears the device best: a connect that
// timed out there, with the client gone before failover, still reaches another member on the next try.
func TestFailedMemberGoesLast(t *testing.T) {
	p, a, b, c := newTest(t, 3)
	scanning(t, p)
	b.advert(dev, -40)
	a.advert(dev, -80)
	b.connectErr = errors.New("timeout")
	gone := ble.Events{Withdrawn: func() bool { return true }}
	if _, err := p.Connect(dev, 0, gone); err == nil {
		t.Fatal("no error")
	}
	if _, err := p.Connect(dev, 0, ble.Events{}); err != nil {
		t.Fatal(err)
	}
	if len(a.connected()) != 1 || len(b.connected()) != 1 {
		t.Fatalf("A %v, B %v", a.connected(), b.connected())
	}
	b.connectErr = nil
	c.add(61 * time.Second)
	b.advert(dev+1, -40)
	a.advert(dev+1, -80)
	p.Connect(dev+1, 0, ble.Events{})
	if len(b.connected()) != 2 {
		t.Errorf("B not first again after a minute: A %v, B %v", a.connected(), b.connected())
	}
}

// Losing a slot to a connect that started at the same time is not a failed attempt: the connect still gets two
// real tries among the other members.
func TestSlotRaceNotAnAttempt(t *testing.T) {
	a, b, c := newStub(0x1), newStub(0x2), newStub(0x3)
	p := newPool([]Member{{"hci0", a}, {"hci1", b}, {"hci2", c}}, 1, logx.Discard())
	scanning(t, p)
	b.advert(dev, -40)
	c.advert(dev, -50)
	a.advert(dev, -60)
	c.connectErr = errors.New("radio")
	p.picked = func() { p.active[1] = 1 } // another connect takes B's slot in between
	if _, err := p.Connect(dev, 0, ble.Events{}); err != nil {
		t.Fatal(err)
	}
	if len(b.connected()) != 0 || len(c.connected()) != 1 || len(a.connected()) != 1 {
		t.Errorf("A %v, B %v, C %v", a.connected(), b.connected(), c.connected())
	}
}

func TestBondedFullSaysWhy(t *testing.T) {
	p, a, _, _ := newTest(t, 1)
	a.bonded[dev] = true
	p.active[0] = 1
	_, err := p.Connect(dev, 0, ble.Events{})
	if err == nil || !strings.Contains(err.Error(), "bonded to hci0") {
		t.Errorf("got %v", err)
	}
}

// Without a member that counts bluetoothd restarts (a kernel-only pool), the pool does not offer the counter,
// so Home Assistant gets no sensor stuck at 0.
func TestRestartCounterOnlyWithMembersThatCount(t *testing.T) {
	plain := New([]Member{{"hci0", &fake.Adapter{}}}, 3, logx.Discard())
	if _, ok := plain.(ble.RestartCounter); ok {
		t.Error("restart counter without a member that has one")
	}
	counting := New([]Member{{"hci0", newStub(1)}}, 3, logx.Discard())
	if _, ok := counting.(ble.RestartCounter); !ok {
		t.Error("no restart counter")
	}
}

// A member whose scan failed says so in the scan setting sensor, which is where a pool still running on the
// other members shows it.
func TestScanSettingShowsFailedMember(t *testing.T) {
	p, a, b, _ := newTest(t, 3)
	a.source, b.source = "x", "y"
	a.setStatus(ble.ScanStatus{State: ble.ScanFailed})
	b.setStatus(ble.ScanStatus{State: ble.ScanRunning})
	if got := p.ScanSetting(); got != "hci0: x scan (failed), hci1: y scan" {
		t.Errorf("setting %q", got)
	}
}

// holdStub is a stub that can also hold connection parameters.
type holdStub struct {
	*stub
	holds []uint64 // guarded by stub.mu
}

func (s *holdStub) HoldConnParams(addr uint64, _ ble.ConnParams) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.holds = append(s.holds, addr)
	return nil
}

// HoldConnParams goes to the member with the connection: a hold where it can, else one request.
func TestHoldConnParamsRoutes(t *testing.T) {
	a, b := newStub(0x1), &holdStub{stub: newStub(0x2)}
	p := newPool([]Member{{"hci0", a}, {"hci1", b}}, 3, logx.Discard())
	scanning(t, p)
	b.advert(dev, -40)
	a.advert(dev+1, -40)
	p.Connect(dev, 0, ble.Events{})
	p.Connect(dev+1, 0, ble.Events{})
	for _, d := range []uint64{dev, dev + 1} {
		if err := p.HoldConnParams(d, ble.ConnParams{}); err != nil {
			t.Fatal(err)
		}
	}
	if len(b.holds) != 1 || b.holds[0] != dev || len(b.params) != 0 || len(a.params) != 1 || a.params[0] != dev+1 {
		t.Errorf("A set %v; B held %v, set %v", a.params, b.holds, b.params)
	}
	if err := p.HoldConnParams(dev+2, ble.ConnParams{}); err == nil {
		t.Error("no error for a device not connected")
	}
}
