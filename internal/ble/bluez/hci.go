//go:build linux

package bluez

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/yuzi-co/btproxy/internal/ble"
	"github.com/yuzi-co/btproxy/internal/ble/hci"
)

var (
	_ ble.ConnParamsSetter = (*Adapter)(nil)
	_ ble.ConnParamsHolder = (*Adapter)(nil)
)

// SetConnParams implements ble.ConnParamsSetter. BlueZ has no call for it, so it goes to the controller directly.
func (a *Adapter) SetConnParams(addr uint64, p ble.ConnParams) error {
	dev, err := a.hciIndex()
	if err != nil {
		return err
	}
	return hci.ConnUpdate(dev, addr, p, a.log)
}

// HoldConnParams implements ble.ConnParamsHolder, on the controller directly too.
func (a *Adapter) HoldConnParams(addr uint64, p ble.ConnParams) error {
	dev, err := a.hciIndex()
	if err != nil {
		return err
	}
	return hci.HoldConnParams(dev, addr, p, a.log)
}

// hciIndex is the adapter's HCI device number, 0 for hci0.
func (a *Adapter) hciIndex() (uint16, error) {
	dev, err := strconv.ParseUint(strings.TrimPrefix(string(a.path), "/org/bluez/hci"), 10, 16)
	if err != nil {
		return 0, fmt.Errorf("adapter %s has no HCI device number", a.path)
	}
	return uint16(dev), nil
}

// sendChannels sends the channel classification; BlueZ has no call for it either. A variable so the tests can
// watch it without a controller.
var sendChannels = hci.SetChannelClassification

func (a *Adapter) setChannels(m ble.ChannelMap) error {
	dev, err := a.hciIndex()
	if err != nil {
		return err
	}
	return sendChannels(dev, m)
}

// resetUSBDevice is a variable so the tests can watch the step without a USB device.
var resetUSBDevice = hci.ResetUSB
