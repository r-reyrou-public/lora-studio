package main

import (
	"syscall"
	"unsafe"
)

var (
	user32            = syscall.NewLazyDLL("user32.dll")
	pGetWindowPlace   = user32.NewProc("GetWindowPlacement")
	pSetWindowPlace   = user32.NewProc("SetWindowPlacement")
	pGetSystemMetrics = user32.NewProc("GetSystemMetrics")
)

type winRect struct{ Left, Top, Right, Bottom int32 }
type winPoint struct{ X, Y int32 }
type windowPlacement struct {
	Length      uint32
	Flags       uint32
	ShowCmd     uint32
	MinPosition winPoint
	MaxPosition winPoint
	Normal      winRect
}

const (
	swNormal    = 1
	swMinimized = 2
	swMaximized = 3
)

func getPlacement(hwnd uintptr) (WinPlace, bool) {
	var wp windowPlacement
	wp.Length = uint32(unsafe.Sizeof(wp))
	r, _, _ := pGetWindowPlace.Call(hwnd, uintptr(unsafe.Pointer(&wp)))
	if r == 0 || wp.ShowCmd == swMinimized {
		return WinPlace{}, false
	}
	w, h := int(wp.Normal.Right-wp.Normal.Left), int(wp.Normal.Bottom-wp.Normal.Top)
	if w < 200 || h < 150 {
		return WinPlace{}, false
	}
	return WinPlace{X: int(wp.Normal.Left), Y: int(wp.Normal.Top), W: w, H: h, Max: wp.ShowCmd == swMaximized, Valid: true}, true
}

// 保存した位置が、いまのモニターの範囲に入っているか（外れていたら使わない）
func onScreen(p WinPlace) bool {
	vx, _, _ := pGetSystemMetrics.Call(76) // SM_XVIRTUALSCREEN
	vy, _, _ := pGetSystemMetrics.Call(77)
	vw, _, _ := pGetSystemMetrics.Call(78)
	vh, _, _ := pGetSystemMetrics.Call(79)
	x0, y0 := int(int32(vx)), int(int32(vy))
	x1, y1 := x0+int(vw), y0+int(vh)
	// タイトルバーの一部が、画面内にあること
	return p.X+p.W > x0+80 && p.X < x1-80 && p.Y >= y0-10 && p.Y < y1-60
}

func setPlacement(hwnd uintptr, p WinPlace) {
	if !p.Valid || !onScreen(p) {
		return
	}
	var wp windowPlacement
	wp.Length = uint32(unsafe.Sizeof(wp))
	wp.ShowCmd = swNormal
	if p.Max {
		wp.ShowCmd = swMaximized
	}
	wp.Normal = winRect{int32(p.X), int32(p.Y), int32(p.X + p.W), int32(p.Y + p.H)}
	pSetWindowPlace.Call(hwnd, uintptr(unsafe.Pointer(&wp)))
}
