package main

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"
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

// ---------- 起動時のちらつき対策 ----------
// Gio は、ウィンドウを作って（まだ非表示）から、大きさを決めて表示する。作られた時点の位置は、システムの既定の位置になる。
// 表示される前に、保存した位置へ動かしておけば、最初から正しい位置に出る（Gio は、表示のとき、いまの位置を保つ）。
// そのため、ウィンドウができるのを短い間隔で待ち、できた瞬間に動かす。

var (
	pGetDpiForSystem       = user32.NewProc("GetDpiForSystem")
	pAdjustRectExForDpi    = user32.NewProc("AdjustWindowRectExForDpi")
	pEnumWindows           = user32.NewProc("EnumWindows")
	pGetWindowPID          = user32.NewProc("GetWindowThreadProcessId")
	pGetWindowLongPtr      = user32.NewProc("GetWindowLongPtrW")
	pDwmSetWindowAttribute = syscall.NewLazyDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute")
)

const wsOverlappedWin = 0x00CF0000

func systemDPI() int {
	r, _, _ := pGetDpiForSystem.Call()
	if r == 0 {
		return 96
	}
	return int(r)
}

// 枠（タイトルバー・境界）の大きさ（ピクセル）
func windowFrame(dpi int) (w, h int) {
	var rc winRect
	r, _, _ := pAdjustRectExForDpi.Call(uintptr(unsafe.Pointer(&rc)), wsOverlappedWin, 0, 0, uintptr(dpi))
	if r == 0 {
		return 16, 39
	}
	return int(rc.Right - rc.Left), int(rc.Bottom - rc.Top)
}

// 保存した外形の大きさ（px）から、Gio の Size（クライアント領域、dp）を求める
func clientSizeDp(p WinPlace) (float32, float32) {
	dpi := systemDPI()
	fw, fh := windowFrame(dpi)
	scale := float32(dpi) / 96
	return float32(p.W-fw) / scale, float32(p.H-fh) / scale
}

func hasCaptionStyle(h uintptr) bool {
	const gwlStyle, wsCaption = ^uintptr(15), 0x00C00000 // GWL_STYLE = -16
	r, _, _ := pGetWindowLongPtr.Call(h, gwlStyle)
	return uint32(r)&wsCaption == wsCaption
}

// このプロセスのトップレベルウィンドウ（非表示のものも含む）
func ownWindow() uintptr {
	pid := uint32(os.Getpid())
	var found uintptr
	cb := syscall.NewCallback(func(h uintptr, _ uintptr) uintptr {
		var wp uint32
		pGetWindowPID.Call(h, uintptr(unsafe.Pointer(&wp)))
		if wp == pid && hasCaptionStyle(h) { // Gio の補助ウィンドウ（タイトルバーなし）は除く
			found = h
			return 0
		}
		return 1
	})
	pEnumWindows.Call(cb, 0)
	return found
}

// ウィンドウを「見えない状態」にする（DWM の cloak）。表示されても、画面には描かれない
func cloak(h uintptr, on bool) {
	const dwmwaCloak = 13
	v := uint32(0)
	if on {
		v = 1
	}
	pDwmSetWindowAttribute.Call(h, dwmwaCloak, uintptr(unsafe.Pointer(&v)), 4)
}

// earlyPlace: ウィンドウが作られたら、すぐに見えない状態にして、保存した位置に落ち着くまで待ち、それから見せる。
// 作られた直後の位置（システムの既定の位置）が、画面に一瞬でも出ないようにする。
func earlyPlace(p WinPlace) {
	if !p.Valid || !onScreen(p) {
		return
	}
	go func() {
		start := time.Now()
		var h uintptr
		for time.Since(start) < 5*time.Second { // 作られるまで、待つ（待ち時間を入れず、すぐに捕まえる）
			if h = ownWindow(); h != 0 {
				break
			}
			runtime.Gosched()
		}
		if h == 0 {
			return
		}
		cloak(h, true)
		defer cloak(h, false) // どんな場合でも、最後は必ず見える状態に戻す
		moveWindow(h, p.X, p.Y)
		stable := 0
		for time.Since(start) < 4*time.Second {
			time.Sleep(2 * time.Millisecond)
			if x, y, _, _ := windowRect(h); x != p.X || y != p.Y {
				moveWindow(h, p.X, p.Y) // Gio が位置を戻したら、もう一度動かす
				stable = 0
				continue
			}
			if isVisible(h) {
				stable++
				if stable >= 8 { // 表示されたあと、位置が約 16ms 変わらなければ、見せる
					return
				}
			}
		}
	}()
}

var (
	pIsWindowVisible = user32.NewProc("IsWindowVisible")
	pGetWindowRect   = user32.NewProc("GetWindowRect")
	pSetWindowPos    = user32.NewProc("SetWindowPos")
	pShowWindow      = user32.NewProc("ShowWindow")
)

func isVisible(hwnd uintptr) bool { r, _, _ := pIsWindowVisible.Call(hwnd); return r != 0 }

func windowRect(hwnd uintptr) (x, y, w, h int) {
	var rc winRect
	pGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	return int(rc.Left), int(rc.Top), int(rc.Right - rc.Left), int(rc.Bottom - rc.Top)
}

func moveWindow(hwnd uintptr, x, y int) {
	const swpNoSize, swpNoZOrder, swpNoActivate = 0x1, 0x4, 0x10
	pSetWindowPos.Call(hwnd, 0, uintptr(x), uintptr(y), 0, 0, swpNoSize|swpNoZOrder|swpNoActivate)
}

var pShellExecuteW = syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteW")

// openURLInBrowser: ShellExecuteW を直接呼び出して既定ブラウザを開く（hideWindow を使わない）
func openURLInBrowser(u string) error {
	if !strings.HasPrefix(u, "https://") {
		return Te("不正な URL スキームです（https のみ許可）")
	}
	for _, r := range u {
		if r <= 0x20 || r == 0x7f || r == '"' || r == '\'' || r == '<' || r == '>' {
			return Te("URL に不正な文字が含まれています")
		}
	}
	verb, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	target, err := syscall.UTF16PtrFromString(u)
	if err != nil {
		return err
	}
	r, _, callErr := pShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(target)),
		0,
		0,
		swNormal,
	)
	if r > 32 {
		return nil
	}
	// フォールバック: hideWindow を付けずに explorer.exe で開く
	cmd := exec.Command("explorer.exe", u)
	if ferr := cmd.Start(); ferr == nil {
		return nil
	} else {
		return Te("ブラウザを開けませんでした (ShellExecute=%d: %v / explorer: %v)", r, callErr, ferr)
	}
}
