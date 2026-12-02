package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// 学習の設定ファイル（ai-toolkit の yaml）を作る
func (w *Workspace) TrainYAML(name, datasetDir string, steps int) string {
	return w.TrainYAMLFor(name, datasetDir, w.path("loras", "_train"), steps, false, "")
}

// データセット（画像＋キャプション）を ai-toolkit が読める形で置く
func (w *Workspace) BuildDataset(stage int, files []string) (string, int, error) {
	dir := w.path(Tf("stage%d", stage), "dataset", Tf("%d_%s", w.P.Train.Repeats, w.P.Trigger))
	_ = os.RemoveAll(filepath.Dir(dir))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", 0, err
	}
	n := 0
	for _, f := range files {
		base := filepath.Base(f)
		cap := ""
		w.mu.Lock()
		if im := w.S.Images[base]; im != nil {
			cap = im.Caption
		}
		w.mu.Unlock()
		if cap == "" {
			continue
		}
		if err := copyFile(f, filepath.Join(dir, base)); err != nil {
			return "", 0, err
		}
		txt := strings.TrimSuffix(base, filepath.Ext(base)) + ".txt"
		if err := os.WriteFile(filepath.Join(dir, txt), []byte(cap), 0o644); err != nil {
			return "", 0, err
		}
		n++
	}
	return dir, n, nil
}

func copyFile(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o644)
}

// 学習を別プロセスで起動する（ツールを閉じても続く）。ログは logs\train_<name>.log
func (w *Workspace) StartTraining(name, yamlText string, comfyModels string) (string, error) {
	if w.TrainingAliveNow(name) {
		return "", Te("この名前の学習が、すでに動いています（%s）。止めてから、始めてください", name)
	}
	w.invalidateCache("alive:" + name)
	if old, err := w.ArchiveOldOutput(name); err != nil {
		return "", err
	} else if old != "" {
		w.Logf("以前の学習の出力を、別の名前に移しました: %s", filepath.Base(old))
	}
	cfg := w.path("logs", name+".yaml")
	if err := os.WriteFile(cfg, []byte(yamlText), 0o644); err != nil {
		return "", err
	}
	py := filepath.Join(w.P.AiToolkit, "venv", "Scripts", "python.exe")
	if !fileOK(py) {
		return "", Te("ai-toolkit の Python が見つかりません: %s", py)
	}
	logp := w.path("logs", "train_"+name+".log")
	lf, err := os.Create(logp)
	if err != nil {
		return "", err
	}
	cmd := exec.Command(py, "-u", "run.py", cfg)
	cmd.Dir = w.P.AiToolkit
	cmd.Env = append(os.Environ(), "MODELS_PATH="+comfyModels, "HF_HUB_ENABLE_HF_TRANSFER=1", "PYTHONUTF8=1")
	cmd.Stdout, cmd.Stderr = lf, lf
	detach(cmd)
	if err := cmd.Start(); err != nil {
		lf.Close()
		return "", err
	}
	pid := cmd.Process.Pid
	_ = os.WriteFile(w.path("logs", name+".pid"), []byte(strconv.Itoa(pid)), 0o644)
	go func() {
		cmd.Wait()
		lf.Close()
		// 終わった PID を残さない（PID は使い回され、別のプロセスを「学習中」と見誤る）
		if b, err := os.ReadFile(w.path("logs", name+".pid")); err == nil && strings.TrimSpace(string(b)) == strconv.Itoa(pid) {
			_ = os.Remove(w.path("logs", name+".pid"))
		}
	}()
	return logp, nil
}

// ---------- 進捗（ログの最後の行） ----------

type TrainProgress struct {
	Step, Total     int
	Elapsed, Remain string
	SecPerIt        float64
	Loss, LR        float64
	Running         bool
	Done            bool
	Err             string
}

var progRe = regexp.MustCompile(`(\d+)/(\d+) \[([\d:]+)<([\d:?]+), +([\d.]+)(s/it|it/s).*?(?:lr: ([0-9.e+-]+))? ?(?:loss: ([0-9.e+-]+))?\]`)

// yamlEsc: YAML の二重引用符の中に入れても、構造を壊さない文字列にする（改行・引用符・制御文字で、設定を書き換えられないように）
func yamlEsc(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case r == '"':
			b.WriteString(`\"`)
		case r < 0x20 || r == 0x7f || r == 0x2028 || r == 0x2029:
			// 制御文字は、捨てる
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
