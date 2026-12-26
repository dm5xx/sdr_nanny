//go:build !windows

package airspyhf

import "errors"

func openAPI() (api, error) { return nil, errors.New("Airspy-Geräte gehen nur unter Windows") }
