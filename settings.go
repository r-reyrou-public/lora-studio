package main

import (
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// 画面の位置と大きさ（Windows の「通常時の位置」。最大化していても、戻したときの位置を覚える）
type WinPlace struct {
	X, Y, W, H int
	Max        bool
	Valid      bool
}

// ツール全体の設定（プロジェクトの設定とは別。%APPDATA%\LoRAStudio\settings.json）
type Settings struct {
	Lang              string   `json:"lang"`
	Theme             string   `json:"theme"` // system / light / dark
	TextSize          float32  `json:"text_size"`
	Root              string   `json:"root"`
	LastProject       string   `json:"last_project"`
	OpenLast          bool     `json:"open_last"`
	RememberWin       bool     `json:"remember_window"`
	ComfyURL          string   `json:"comfy_url"`
	ComfyDir          string   `json:"comfy_dir"`
	AiToolkit         string   `json:"ai_toolkit"`
	AllowNodes        string   `json:"allow_node_classes"` // 利用者が、自分の責任で許可する ComfyUI のノードの種類（カンマ区切り）
	ColabAuthMode     string   `json:"colab_auth_mode"`    // oauth / adc
	ColabProjectID    string   `json:"colab_project_id"`   // x-goog-user-project 用（非機密）
	ColabDefaultGPU   string   `json:"colab_default_gpu"`  // T4 / L4 / A100 / H100 / CPU
	ColabDefaultShape string   `json:"colab_default_shape"`
	ColabBusyRetries  int      `json:"colab_busy_retries"`  // GPU に空きが無いとき、やり直す回数（0 = やり直さない）
	ColabBusyWaitMin  int      `json:"colab_busy_wait_min"` // やり直すまでの間隔（分）
	Win               WinPlace `json:"window"`
}

func settingsPath() string {
	d := os.Getenv("APPDATA")
	if d == "" {
		d = toolDir()
	}
	return filepath.Join(d, "LoRAStudio", "settings.ini")
}

// 場所の既定値（ComfyUI・ai-toolkit は、各自の環境で設定画面か INI に書く）
type PathDefaults struct{ ComfyURL, ComfyDir, AiToolkit string }

var pathDefaults = PathDefaults{ComfyURL: "http://127.0.0.1:8188"}

func DefaultSettings() Settings {
	return Settings{
		Lang: "ja", Theme: "system", TextSize: 14, Root: defaultRoot, OpenLast: true, RememberWin: true,
		ComfyURL:          pathDefaults.ComfyURL,
		ColabAuthMode:     "oauth",
		ColabDefaultGPU:   "L4",
		ColabDefaultShape: "SHAPE_STANDARD",
		ColabBusyRetries:  6,
		ColabBusyWaitMin:  5,
	}
}

// ---------- 表示モード（ライト／ダーク） ----------

type Palette struct {
	BG, Card, Fg, Border color.NRGBA
	Dark                 bool
}

var (
	palLight = Palette{BG: color.NRGBA{0xf4, 0xf5, 0xf7, 0xff}, Card: color.NRGBA{0xff, 0xff, 0xff, 0xff}, Fg: color.NRGBA{0x20, 0x21, 0x24, 0xff}, Border: color.NRGBA{0, 0, 0, 0x40}}
	palDark  = Palette{BG: color.NRGBA{0x17, 0x18, 0x1b, 0xff}, Card: color.NRGBA{0x23, 0x24, 0x29, 0xff}, Fg: color.NRGBA{0xe8, 0xe8, 0xea, 0xff}, Border: color.NRGBA{0xff, 0xff, 0xff, 0x40}, Dark: true}
)

// システムがダークモードか（Windows の「アプリのモード」）
func systemIsDark() bool {
	cmd := exec.Command("reg", "query", `HKCU\Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, "/v", "AppsUseLightTheme")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	return strings.Contains(string(out), "0x0")
}

func resolvePalette(mode string) Palette {
	switch mode {
	case "dark":
		return palDark
	case "light":
		return palLight
	}
	if systemIsDark() {
		return palDark
	}
	return palLight
}
