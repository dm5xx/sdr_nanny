//go:build !windows

package rx888

import "errors"

// The program is made for Windows; elsewhere it only builds for the tests,
// which use the simulator.
func openUSB(uint16) (usbDev, error) {
	return nil, errors.New("der RX888 wird nur unter Windows unterstützt")
}
