package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// ---------- INI の読み書き（[節] と key=value。; と # で始まる行はコメント） ----------

type iniData map[string]map[string]string

func parseINI(text string) iniData {
	d := iniData{}
	sec := ""
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(line, string([]byte{0xEF, 0xBB, 0xBF})))
		if line == "" || line[0] == ';' || line[0] == '#' {
			continue
		}
		if line[0] == '[' && strings.HasSuffix(line, "]") {
			sec = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}
		if i := strings.Index(line, "="); i > 0 {
			if d[sec] == nil {
				d[sec] = map[string]string{}
			}
			d[sec][strings.ToLower(strings.TrimSpace(line[:i]))] = cleanValue(strings.TrimSpace(line[i+1:]))
		}
	}
	return d
}

func (d iniData) str(sec, key, def string) string {
	if v, ok := d[sec][key]; ok {
		return v
	}
	return def
}

func (d iniData) boolean(sec, key string, def bool) bool {
	switch strings.ToLower(d.str(sec, key, "")) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	return def
}

func (d iniData) integer(sec, key string, def int) int {
	if v, err := strconv.Atoi(d.str(sec, key, "")); err == nil {
		return v
	}
	return def
}

func b2s(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func (s Settings) toINI() string {
	var sb strings.Builder
	sb.WriteString("; LoRA Studio settings / LoRA Studio の設定\r\n")
	sb.WriteString("; lang = ja | en      theme = system | light | dark\r\n\r\n")
	sb.WriteString("[general]\r\n")
	fmt.Fprintf(&sb, "lang=%s\r\ntheme=%s\r\ntext_size=%g\r\nroot=%s\r\nlast_project=%s\r\nopen_last=%s\r\nremember_window=%s\r\n\r\n",
		s.Lang, s.Theme, s.TextSize, s.Root, s.LastProject, b2s(s.OpenLast), b2s(s.RememberWin))
	sb.WriteString("[security]\r\n")
	fmt.Fprintf(&sb, "; 他人から受け取ったマスター画像のワークフローに含まれてよい、追加のノードの種類（カンマ区切り）。信頼できるものだけ\r\nallow_node_classes=%s\r\n\r\n", s.AllowNodes)
	sb.WriteString("[paths]\r\n")
	fmt.Fprintf(&sb, "comfy_url=%s\r\ncomfy_dir=%s\r\nai_toolkit=%s\r\n\r\n", s.ComfyURL, s.ComfyDir, s.AiToolkit)
	sb.WriteString("[colab]\r\n")
	fmt.Fprintf(&sb, "auth_mode=%s\r\nproject_id=%s\r\ndefault_gpu=%s\r\ndefault_shape=%s\r\n",
		s.ColabAuthMode, s.ColabProjectID, s.ColabDefaultGPU, s.ColabDefaultShape)
	fmt.Fprintf(&sb, "; GPU に空きが無いとき、やり直す回数（0 = やり直さない）と、その間隔（分）\r\nbusy_retries=%d\r\nbusy_wait_min=%d\r\n\r\n",
		s.ColabBusyRetries, s.ColabBusyWaitMin)
	sb.WriteString("[window]\r\n")
	fmt.Fprintf(&sb, "x=%d\r\ny=%d\r\nwidth=%d\r\nheight=%d\r\nmaximized=%s\r\nvalid=%s\r\n",
		s.Win.X, s.Win.Y, s.Win.W, s.Win.H, b2s(s.Win.Max), b2s(s.Win.Valid))
	return sb.String()
}

func LoadSettings() Settings {
	s := DefaultSettings()
	if b, err := os.ReadFile(settingsPath()); err == nil {
		d := parseINI(string(b))
		s.Lang = d.str("general", "lang", s.Lang)
		s.Theme = d.str("general", "theme", s.Theme)
		if v, err := strconv.ParseFloat(d.str("general", "text_size", ""), 32); err == nil {
			s.TextSize = float32(v)
		}
		s.Root = d.str("general", "root", s.Root)
		s.LastProject = d.str("general", "last_project", "")
		s.OpenLast = d.boolean("general", "open_last", s.OpenLast)
		s.RememberWin = d.boolean("general", "remember_window", s.RememberWin)
		s.AllowNodes = d.str("security", "allow_node_classes", "")
		s.ComfyURL = d.str("paths", "comfy_url", s.ComfyURL)
		s.ComfyDir = d.str("paths", "comfy_dir", "")
		s.AiToolkit = d.str("paths", "ai_toolkit", "")
		s.ColabAuthMode = d.str("colab", "auth_mode", s.ColabAuthMode)
		s.ColabProjectID = d.str("colab", "project_id", "")
		s.ColabDefaultGPU = d.str("colab", "default_gpu", s.ColabDefaultGPU)
		s.ColabDefaultShape = d.str("colab", "default_shape", s.ColabDefaultShape)
		s.ColabBusyRetries = d.integer("colab", "busy_retries", s.ColabBusyRetries)
		s.ColabBusyWaitMin = d.integer("colab", "busy_wait_min", s.ColabBusyWaitMin)
		s.Win = WinPlace{X: d.integer("window", "x", 0), Y: d.integer("window", "y", 0), W: d.integer("window", "width", 0),
			H: d.integer("window", "height", 0), Max: d.boolean("window", "maximized", false), Valid: d.boolean("window", "valid", false)}
	}
	if s.ColabAuthMode != "adc" {
		s.ColabAuthMode = "oauth"
	}
	switch s.ColabDefaultGPU {
	case "T4", "L4", "A100", "H100", "CPU":
	default:
		s.ColabDefaultGPU = "L4"
	}
	clampInt(&s.ColabBusyRetries, 0, 50)
	clampInt(&s.ColabBusyWaitMin, 1, 60)
	if s.ColabDefaultShape != "SHAPE_HIGHMEM" {
		s.ColabDefaultShape = "SHAPE_STANDARD"
	}
	if s.Lang != "en" {
		s.Lang = "ja"
	}
	if s.Theme != "light" && s.Theme != "dark" {
		s.Theme = "system"
	}
	if !(s.TextSize >= 10 && s.TextSize <= 24) { // NaN も、ここで既定に戻す
		s.TextSize = 14
	}
	if s.Root == "" {
		s.Root = defaultRoot
	}
	if s.ComfyURL == "" {
		s.ComfyURL = pathDefaults.ComfyURL
	}
	return s
}

func (s Settings) Save() error {
	p := settingsPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	settingsFileMu.Lock() // 閉じるときの保存が重なっても、同じ一時ファイルを同時に使わない
	defer settingsFileMu.Unlock()
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(s.toINI()), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// 値に混ざった制御文字（BEL など、手で書いたときの誤りで入りうる）を除く
func cleanValue(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

var settingsFileMu sync.Mutex
