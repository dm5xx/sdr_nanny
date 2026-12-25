package main

import (
	"sort"
	"syscall"
	"unsafe"
)

// serialPorts lists the COM ports that exist right now.
func serialPorts() (l []string) {
	key, _ := syscall.UTF16PtrFromString(`HARDWARE\DEVICEMAP\SERIALCOMM`)
	var k syscall.Handle
	if syscall.RegOpenKeyEx(syscall.HKEY_LOCAL_MACHINE, key, 0, syscall.KEY_READ, &k) != nil {
		return
	}
	defer syscall.RegCloseKey(k)
	enum := syscall.NewLazyDLL("advapi32.dll").NewProc("RegEnumValueW")
	for i := uintptr(0); ; i++ {
		var name, data [256]uint16
		n, size := uint32(len(name)), uint32(2*len(data)-2)
		if r, _, _ := enum.Call(uintptr(k), i, uintptr(unsafe.Pointer(&name[0])), uintptr(unsafe.Pointer(&n)), 0, 0,
			uintptr(unsafe.Pointer(&data[0])), uintptr(unsafe.Pointer(&size))); r != 0 {
			break
		}
		l = append(l, syscall.UTF16ToString(data[:]))
	}
	sort.Slice(l, func(i, j int) bool { // COM9 before COM10
		if len(l[i]) != len(l[j]) {
			return len(l[i]) < len(l[j])
		}
		return l[i] < l[j]
	})
	return
}
