// Package firmware carries the FX3 firmware image that is uploaded to the RX888
// at every power-up. See NOTICE.md for its origin and licence.
package firmware

import _ "embed"

//go:embed rx888.img
var Image []byte
