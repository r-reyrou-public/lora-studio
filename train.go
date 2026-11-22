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
	esc := yamlEsc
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
`, esc(name), esc(w.path("loras", "_train")), esc(p.Trigger), p.Train.Rank, p.Train.Alpha, save, esc(datasetDir),
		res[0], res[1], steps, p.Train.LR, esc(p.Train.BaseModel), steps+1)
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
