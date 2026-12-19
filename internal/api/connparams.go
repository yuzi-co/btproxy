package api

import (
	"errors"

	"github.com/yuzi-co/btproxy/internal/ble"
	"github.com/yuzi-co/btproxy/internal/logx"
)

// holdConnParams sets the configured connection parameters on the new connection to addr, if they are for it. A
// backend that can (ble.ConnParamsHolder) holds them until the link ends, setting them again whenever the device
// asks for others; the others get one request, as from a client. A client's own request later takes over. connect
// calls it before telling the clients of the connection, so that such a request finds the hold; a hold returns
// once it is set up, and does not wait for the controller.
func (s *Server) holdConnParams(addr uint64, log *logx.Logger) {
	o := s.cfg.ConnParams
	if o == nil || !o.Devices.Has(addr) {
		return
	}
	log = log.With("interval", o.IntervalText(), "latency", o.Latency, "timeout", ble.SupervisionTimeout(o.Timeout))
	held, err := ble.HoldConnParams(s.adapter, addr, o.ConnParams)
	switch {
	case errors.Is(err, ble.ErrNoConnParams): // warned about at the start
		log.Debug("connection parameters not set", "err", err)
	case err != nil:
		log.Warn("connection parameters not set", "err", err)
	case held:
		log.Info("holding connection parameters")
	default:
		log.Info("connection parameters requested")
	}
}

// setConnParams handles BluetoothSetConnectionParamsRequest. As in ESPHome, the device must be connected
// through the proxy, and the reply comes once the controller has taken the request, not when the new
// parameters apply.
func (s *Server) setConnParams(c *client, addr uint64, p ble.ConnParams) {
	_, conn := s.attempt(addr)
	log := c.log.With("addr", ble.FormatMAC(addr), "min", p.MinInterval, "max", p.MaxInterval,
		"latency", p.Latency, "timeout", p.Timeout)
	cs, ok := ble.CanSetConnParams(s.adapter)
	code := int32(0)
	switch {
	case conn == nil:
		log.Warn("connection parameters requested while not connected")
		code = gattNotConnected
	case !ok: // not advertised, so only a client that ignores the feature flags gets here
		log.Warn("connection parameters requested, but the backend cannot change them")
		code = gattError
	default:
		if err := cs.SetConnParams(addr, p); err != nil {
			log.Warn("setting connection parameters failed", "err", err)
			code = gattError
		} else {
			log.Info("connection parameters requested")
		}
	}
	c.send(msgBTSetConnParamsResponse, encConnParamsResult(addr, code))
}
