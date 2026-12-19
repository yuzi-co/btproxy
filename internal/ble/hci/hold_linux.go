//go:build linux

package hci

// The socket side of a hold (see hold.go). Each held connection has a raw HCI socket of its own that sees only
// Disconnection Complete and LE Connection Update Complete events: the HCI filter passes the event codes, and a
// socket filter drops the advertising reports that share LE Meta with the update, so the hold does not wake for
// every advertisement. The sends go through sendConnUpdate, as a client's request does.

import (
	"encoding/binary"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/yuzi-co/btproxy/internal/ble"
	"github.com/yuzi-co/btproxy/internal/logx"
)

const (
	evDisconnComplete = 0x05

	holdPoll  = time.Second      // a hold wakes up at least this often, to see whether it was ended
	holdCheck = 30 * time.Second // and checks this often that the connection is still there, should it miss its end
)

type holdKey struct {
	index uint16
	addr  uint64
}

var (
	holdsMu sync.Mutex
	holds   = map[holdKey]*hold{}
)

// hold is one connection held to parameters.
type hold struct {
	// mu is held by run from its check of stop through a send, and by end, so that once end returns the hold
	// sends nothing more: an update sent after it, as a client's, is the last.
	mu   sync.Mutex
	stop chan struct{} // closed by end
}

// end ends the hold, waiting for a send under way.
func (h *hold) end() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.ended() {
		close(h.stop)
	}
}

func (h *hold) ended() bool {
	select {
	case <-h.stop:
		return true
	default:
		return false
	}
}

// HoldConnParams holds the LE connection to addr on the controller with the given index to p. After waiting a
// little for the device's own request, it sends LE Connection Update, and sends it again whenever an LE Connection
// Update Complete reports other parameters. It ends with the link, with a ConnUpdate for the connection, or when
// the device or the controller keeps undoing it (holdLimit). A hold already on the connection is replaced. It
// returns once the watch is set up; what follows is logged. It needs CAP_NET_RAW, like ConnUpdate.
func HoldConnParams(index uint16, addr uint64, p ble.ConnParams, log *logx.Logger) error {
	if err := p.Check(); err != nil {
		return err
	}
	fd, err := openRaw(index)
	if err != nil {
		return err
	}
	handle, err := connHandle(fd, addr)
	if err == nil {
		err = setHoldFilter(fd)
	}
	if err != nil {
		unix.Close(fd)
		return err
	}
	h := &hold{stop: make(chan struct{})}
	key := holdKey{index, addr}
	holdsMu.Lock()
	old := holds[key]
	holds[key] = h
	holdsMu.Unlock()
	if old != nil {
		old.end()
	}
	log = log.With("addr", ble.FormatMAC(addr))
	send := func(p ble.ConnParams) error {
		fd, _, err := sendConnUpdate(index, addr, p)
		if err == nil {
			unix.Close(fd) // the hold's own socket sees the completion
		}
		return err
	}
	alive := func() bool {
		h2, err := connHandle(fd, addr)
		return err == nil && h2 == handle
	}
	go func() {
		defer func() {
			unix.Close(fd)
			holdsMu.Lock()
			if holds[key] == h {
				delete(holds, key)
			}
			holdsMu.Unlock()
		}()
		h.run(fd, handle, newKeeper(p, log, time.Now()), send, alive, log)
	}()
	return nil
}

// releaseHold ends the hold on the connection to addr, if there is one, and reports whether there was. Once it
// returns, the hold sends nothing more.
func releaseHold(index uint16, addr uint64) bool {
	key := holdKey{index, addr}
	holdsMu.Lock()
	h := holds[key]
	delete(holds, key)
	holdsMu.Unlock()
	if h != nil {
		h.end()
	}
	return h != nil
}

// run reads the connection's events from fd and sends when k says, until the connection ends, the hold is ended,
// or k gives up. alive checks, every holdCheck, that the connection is still the one held.
func (h *hold) run(fd int, handle uint16, k *keeper, send func(ble.ConnParams) error, alive func() bool,
	log *logx.Logger) {
	buf := make([]byte, 260)
	checked := time.Now()
	for {
		h.mu.Lock()
		if h.ended() {
			h.mu.Unlock()
			return
		}
		gone := k.sendDue(time.Now()) && !k.sent(send(k.want), time.Now())
		h.mu.Unlock()
		if gone {
			log.Debug("connection gone, connection parameters no longer held")
			return
		}
		if k.done {
			return
		}
		wait := holdPoll
		if next := k.next(); !next.IsZero() {
			wait = min(wait, max(time.Until(next), time.Millisecond))
		}
		n, err := readUntil(fd, buf, time.Now().Add(wait))
		switch {
		case err == errTimedOut:
		case err != nil:
			log.Debug("connection parameters no longer held", "err", err)
			return
		default:
			gone, st, got, ok := holdEvent(buf[:n], handle)
			if gone {
				return
			}
			if ok {
				k.updated(st, got, time.Now())
			}
		}
		if time.Since(checked) >= holdCheck {
			checked = time.Now()
			if !alive() {
				log.Debug("connection gone, connection parameters no longer held")
				return
			}
		}
	}
}

// holdEvent parses an event packet from a hold's socket: gone for a Disconnection Complete of handle, ok with
// status and the parameters in effect for an LE Connection Update Complete of handle.
func holdEvent(b []byte, handle uint16) (gone bool, status byte, got ble.ConnParams, ok bool) {
	if len(b) >= 7 && b[0] == hciEventPkt && b[1] == evDisconnComplete && b[3] == 0 &&
		binary.LittleEndian.Uint16(b[4:])&0x0fff == handle {
		return true, 0, got, false
	}
	status, got, ok = connUpdateDone(b, handle)
	return false, status, got, ok
}

// setHoldFilter sets the HCI filter of a hold's socket, and the socket filter that narrows LE Meta to LE Connection
// Update Complete. The socket filter only saves work: without it, holdEvent skips the advertising reports.
func setHoldFilter(fd int) error {
	b := make([]byte, hciFilterLen)
	binary.NativeEndian.PutUint32(b[0:], 1<<hciEventPkt)
	binary.NativeEndian.PutUint32(b[4:], 1<<evDisconnComplete)
	binary.NativeEndian.PutUint32(b[8:], 1<<(evtLEMeta-32))
	if err := unix.SetsockoptString(fd, unix.SOL_HCI, hciFilterOpt, string(b)); err != nil {
		return err
	}
	prog := holdFilterProg()
	f := make([]unix.SockFilter, len(prog))
	for i, in := range prog {
		f[i] = unix.SockFilter{Code: in.code, Jt: in.jt, Jf: in.jf, K: in.k}
	}
	unix.SetsockoptSockFprog(fd, unix.SOL_SOCKET, unix.SO_ATTACH_FILTER,
		&unix.SockFprog{Len: uint16(len(f)), Filter: &f[0]})
	return nil
}

// holdFilterProg is the socket filter of a hold's socket, whose packets are the packet type, then the event:
// Disconnection Complete and LE Connection Update Complete pass.
func holdFilterProg() []insn {
	return []insn{
		{bpfLdAbsB, 0, 0, 0},                  // 0: packet type
		{bpfJeqK, 0, 6, hciEventPkt},          // 1: else reject
		{bpfLdAbsB, 0, 0, 1},                  // 2: event code
		{bpfJeqK, 3, 0, evDisconnComplete},    // 3: accept
		{bpfJeqK, 0, 3, evtLEMeta},            // 4: else reject
		{bpfLdAbsB, 0, 0, 3},                  // 5: LE Meta subevent
		{bpfJeqK, 0, 1, leConnUpdateComplete}, // 6: else reject
		{bpfRetK, 0, 0, 0xffff},               // 7: accept
		{bpfRetK, 0, 0, 0},                    // 8: reject
	}
}
