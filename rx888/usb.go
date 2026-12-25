// Package rx888 drives the RX888 mk2 (Cypress FX3 + LTC2208) directly through
// the operating system's USB interface, with no libusb and no other SDR
// software in between.
package rx888

import "errors"

const (
	vid     = 0x04b4
	pidBoot = 0x00f3 // FX3 boot ROM, no firmware loaded
	pidApp  = 0x00f1 // firmware running
	epIn    = 0x81
)

var errNotFound = errors.New("RX888 nicht gefunden")

// usbDev is what the two operating systems have to provide.
type usbDev interface {
	// Control runs a vendor request on endpoint 0.
	Control(in bool, req uint8, val, idx uint16, data []byte) error
	// Stream keeps count bulk transfers of size bytes in flight and calls fn with
	// each result in order until stop closes or the device fails. started runs
	// once the transfers are queued.
	Stream(count, size int, started func() error, fn func([]byte), stop <-chan struct{}) error
	// Speed is the link speed in Mbit/s, 0 if unknown.
	Speed() int
	Describe() string
	Close()
}
