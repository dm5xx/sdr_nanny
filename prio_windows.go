package main

import "syscall"

func raisePriority() {
	k := syscall.NewLazyDLL("kernel32.dll")
	const aboveNormal = 0x8000
	k.NewProc("SetPriorityClass").Call(^uintptr(0), aboveNormal)
}
