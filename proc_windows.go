package main

import (
	"os/exec"
	"syscall"
	"unsafe"
)

const (
	createNoWindow     = 0x08000000
	detachedProcess    = 0x00000008
	createNewProcGroup = 0x00000200
)

// 黒いコンソール窓を出さない
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

// ツールを閉じても動き続ける（学習用）
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: detachedProcess | createNewProcGroup}
}

// 空きディスク（GB）
func freeDiskGB(path string) float64 {
	k := syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return -1
	}
	var free, total, tfree uint64
	r, _, _ := k.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&free)), uintptr(unsafe.Pointer(&total)), uintptr(unsafe.Pointer(&tfree)))
	if r == 0 {
		return -1
	}
	return float64(free) / (1 << 30)
}
