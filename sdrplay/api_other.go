//go:build !windows

package sdrplay

import "errors"

func openAPI() (api, error) { return nil, errors.New("SDRplay-Geräte gehen nur unter Windows") }
