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
	p := w.P
	res := p.Train.Resolution
	if len(res) != 2 {
		res = []int{896, 1024}
	}
	save := p.Train.SaveEvery
	if save <= 0 || save > steps {
		save = steps // 最終のみ
	}
	esc := func(s string) string { return strings.ReplaceAll(s, `\`, `\\`) }
	return Tf(`---
job: extension
config:
  name: "%s"
  process:
    - type: 'sd_trainer'
      training_folder: "%s"
      device: cuda:0
      trigger_word: "%s"
      network:
        type: "lora"
        linear: %d
        linear_alpha: %d
      save:
        dtype: bf16
        save_every: %d
        max_step_saves_to_keep: 20
        push_to_hub: false
      datasets:
        - folder_path: "%s"
          caption_ext: "txt"
          caption_dropout_rate: 0.05
          shuffle_tokens: false
          cache_latents_to_disk: true
          resolution: [ %d, %d ]
      train:
        batch_size: 1
        steps: %d
        gradient_accumulation_steps: 1
        train_unet: true
        train_text_encoder: false
        gradient_checkpointing: true
        noise_scheduler: "flowmatch"
        timestep_type: "weighted"
        optimizer: "adamw8bit"
        lr: %g
        ema_config:
          use_ema: false
        dtype: bf16
      model:
        arch: "anima"
        name_or_path: "%s"
        quantize: true
        qtype: "qfloat8"
        quantize_te: true
        qtype_te: "qfloat8"
        low_vram: true
      sample:
        sampler: "flowmatch"
        sample_every: %d
        width: 896
        height: 1152
        prompts:
          - "masterpiece, best quality, newest, score_7, safe, [trigger], 1girl, solo, front view, straight-on, looking at viewer, gentle smile, waist up, white t-shirt, simple background, grey background"
          - "masterpiece, best quality, newest, score_7, safe, [trigger], 1girl, solo, three-quarter view, looking at viewer, happy smile, school uniform, classroom background"
        neg: "worst quality, low quality, score_1, score_2, score_3, blurry, jpeg artifacts, signature, watermark, bad anatomy, deformed face"
        seed: 42
        walk_seed: true
        guidance_scale: 4.0
        sample_steps: 30
meta:
  name: "[name]"
  version: '1.0'
`, name, esc(w.path("loras", "_train")), p.Trigger, p.Train.Rank, p.Train.Alpha, save, esc(datasetDir),
		res[0], res[1], steps, p.Train.LR, p.Train.BaseModel, steps+1)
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
		return "", err
	}
	pid := cmd.Process.Pid
	_ = os.WriteFile(w.path("logs", name+".pid"), []byte(strconv.Itoa(pid)), 0o644)
	go func() { cmd.Wait(); lf.Close() }()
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

func ReadTrainProgress(logPath string) TrainProgress {
	var tp TrainProgress
	b, err := os.ReadFile(logPath)
	if err != nil {
		return tp
	}
	s := strings.ReplaceAll(string(b), "\r", "\n")
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0 && i > len(lines)-60; i-- {
		if m := progRe.FindStringSubmatch(lines[i]); m != nil {
			tp.Step, _ = strconv.Atoi(m[1])
			tp.Total, _ = strconv.Atoi(m[2])
			tp.Elapsed, tp.Remain = m[3], m[4]
			v, _ := strconv.ParseFloat(m[5], 64)
			if m[6] == "it/s" && v > 0 {
				v = 1 / v
			}
			tp.SecPerIt = v
			tp.LR, _ = strconv.ParseFloat(m[7], 64)
			tp.Loss, _ = strconv.ParseFloat(m[8], 64)
			break
		}
	}
	if strings.Contains(s, "Traceback (most recent call last)") && tp.Step < tp.Total {
		tp.Err = "学習がエラーで止まりました。ログを確認してください"
	}
	if tp.Total > 0 && tp.Step >= tp.Total {
		tp.Done = true
	}
	return tp
}

// 損失の履歴（グラフ用）。ログ全体から拾って間引く
func ReadLossSeries(logPath string, maxPts int) []float64 {
	b, err := os.ReadFile(logPath)
	if err != nil {
		return nil
	}
	s := strings.ReplaceAll(string(b), "\r", "\n")
	var out []float64
	last := -1
	for _, ln := range strings.Split(s, "\n") {
		if m := progRe.FindStringSubmatch(ln); m != nil && m[8] != "" {
			st, _ := strconv.Atoi(m[1])
			if st == last {
				continue
			}
			last = st
			v, _ := strconv.ParseFloat(m[8], 64)
			out = append(out, v)
		}
	}
	if len(out) > maxPts {
		// 移動平均で間引く
		k := len(out) / maxPts
		var o2 []float64
		for i := 0; i+k <= len(out); i += k {
			sum := 0.0
			for _, v := range out[i : i+k] {
				sum += v
			}
			o2 = append(o2, sum/float64(k))
		}
		out = o2
	}
	return out
}

// 学習が動いているか（pid ファイル）
func (w *Workspace) TrainingAlive(name string) bool {
	b, err := os.ReadFile(w.path("logs", name+".pid"))
	if err != nil {
		return false
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if pid <= 0 {
		return false
	}
	out, err := hidden(exec.Command("tasklist", "/FI", Tf("PID eq %d", pid), "/NH")).Output()
	return err == nil && strings.Contains(string(out), strconv.Itoa(pid))
}

func (w *Workspace) StopTraining(name string) {
	b, err := os.ReadFile(w.path("logs", name+".pid"))
	if err != nil {
		return
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if pid > 0 {
		c := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
		hideWindow(c)
		c.Run()
	}
}

// 保存済みのチェックポイント（出力フォルダにあるもの）
func (w *Workspace) SavedLoras(name string) []string {
	dir := filepath.Join(w.path("loras", "_train"), name)
	ents, _ := os.ReadDir(dir)
	var out []string
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".safetensors") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}
