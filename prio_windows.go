package main

import (
	"os/exec"
	"syscall"
)

func raisePriority() {
	k := syscall.NewLazyDLL("kernel32.dll")
	const aboveNormal = 0x8000
	k.NewProc("SetPriorityClass").Call(^uintptr(0), aboveNormal)
}

func openBrowser(url string) {
	_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
}
