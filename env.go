package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

type CheckLevel int

const (
	OK CheckLevel = iota
	Warn
	Missing
)

type CheckItem struct {
	Group  string
	Name   string
	Level  CheckLevel
	Detail string // 何が・なぜ・どうすれば（1行）
	Action string // "install_tagger" など。空なら案内のみ
	Needed bool   // 先の段階に必須か
}

func RunChecks(p *Project, workRoot string, tg *TaggerEnv) []CheckItem {
	var out []CheckItem
	add := func(g, n string, l CheckLevel, d, a string, need bool) {
		out = append(out, CheckItem{T(g), T(n), l, T(d), a, need})
	}
	// パソコン
	if o, err := hidden(exec.Command("nvidia-smi", "--query-gpu=name,memory.total", "--format=csv,noheader,nounits")).Output(); err == nil {
		f := strings.Split(strings.TrimSpace(strings.Split(string(o), "\n")[0]), ",")
		if len(f) == 2 {
			mem, _ := strconv.Atoi(strings.TrimSpace(f[1]))
			if mem < 11000 {
				add("パソコン", "GPU", Warn, Tf("%s（VRAM %d MB）。12GB 想定です。学習が失敗する可能性があります", strings.TrimSpace(f[0]), mem), "", false)
			} else {
				add("パソコン", "GPU", OK, Tf("%s（VRAM %d MB）", strings.TrimSpace(f[0]), mem), "", false)
			}
		}
	} else {
		add("パソコン", "GPU", Missing, "nvidia-smi が動きません。NVIDIA ドライバーを入れてください", "", true)
	}
	if gb := freeDiskGB(workRoot); gb >= 0 {
		if gb < 30 {
			add("パソコン", "空きディスク", Warn, Tf("%.0f GB。画像と LoRA で、数十 GB 要ります", gb), "", false)
		} else {
			add("パソコン", "空きディスク", OK, Tf("%.0f GB", gb), "", false)
		}
	}
	// ComfyUI
	c := NewComfy(p.ComfyURL)
	if c.Alive() {
		add("ComfyUI", "API に接続", OK, p.ComfyURL, "", true)
		for _, n := range [][2]string{{"Lora Loader (LoraManager)", "ComfyUI-Lora-Manager"}, {"ExpressionEditor", "comfyui-advancedliveportrait（土台の生成に必要）"}} {
			if c.HasNode(n[0]) {
				add("ComfyUI", Tf("ノード %s", n[0]), OK, n[1], "", false)
			} else {
				add("ComfyUI", Tf("ノード %s", n[0]), Missing, Tf("%s を ComfyUI-Manager から入れてください", n[1]), "", n[0] != "ExpressionEditor")
			}
		}
		cks := c.Checkpoints()
		if len(cks) == 0 {
			add("生成用モデル", "チェックポイント", Missing, "checkpoints フォルダに Anima 系のモデルを置いてください（入手先とライセンスは、各自で確認）", "", true)
		} else {
			add("生成用モデル", "チェックポイント", OK, Tf("%d 個（例: %s）", len(cks), cks[0]), "", true)
			if picked, b, ok := p.AutoSelectCompatibleCheckpoint(cks); ok {
				add("生成用モデル", "チェックポイントの構造", OK, Tf("ブロック数が一致するチェックポイントを自動選択しました: %s（%d ブロック。LoRA が正しく効きます）", picked, b), "", false)
			} else if p.Gen.Checkpoint != "" {
				if b, msg, st := p.StatusOf(p.Gen.Checkpoint); b > 0 {
					lv := OK
					if st == ckWarn {
						lv = Warn
					}
					add("生成用モデル", "チェックポイントの構造", lv, msg, "", false)
				}
			}
		}
	} else {
		add("ComfyUI", "API に接続", Missing, Tf("ComfyUI が起動していません（%s）。起動してから「再確認」を押してください", p.ComfyURL), "", true)
	}
	if st, err := os.Stat(p.ComfyDir); err != nil || !st.IsDir() {
		add("ComfyUI", "フォルダ", Missing, Tf("ComfyUI のフォルダが見つかりません: %s（設定で場所を指定）", p.ComfyDir), "", true)
	} else {
		add("ComfyUI", "フォルダ", OK, p.ComfyDir, "", true)
		if !c.Alive() {
			if picked, b, ok := p.AutoSelectCompatibleCheckpoint(nil); ok {
				add("生成用モデル", "チェックポイントの構造", OK, Tf("ブロック数が一致するチェックポイントを自動選択しました: %s（%d ブロック。LoRA が正しく効きます）", picked, b), "", false)
			} else if p.Gen.Checkpoint != "" {
				if b, msg, st := p.StatusOf(p.Gen.Checkpoint); b > 0 {
					lv := OK
					if st == ckWarn {
						lv = Warn
					}
					add("生成用モデル", "チェックポイントの構造", lv, msg, "", false)
				}
			}
		}
	}
	// 学習用
	py := filepath.Join(p.AiToolkit, "venv", "Scripts", "python.exe")
	if fileOK(py) {
		if o, err := hidden(exec.Command(py, "-c", "import torch;print(torch.__version__, torch.cuda.is_available())")).Output(); err == nil {
			s := strings.TrimSpace(string(o))
			if strings.HasSuffix(s, "True") {
				add("学習用", "ai-toolkit と PyTorch/CUDA", OK, s, "", true)
			} else {
				add("学習用", "ai-toolkit と PyTorch/CUDA", Missing, Tf("PyTorch が CUDA を使えません（%s）。ai-toolkit の環境を作り直してください", s), "", true)
			}
		} else {
			add("学習用", "ai-toolkit と PyTorch/CUDA", Missing, "ai-toolkit の Python で torch を読めません", "", true)
		}
	} else {
		add("学習用", "ai-toolkit", Missing, Tf("ai-toolkit が見つかりません: %s（Ostris の ai-toolkit を導入して、場所を設定で指定）", p.AiToolkit), "", true)
	}
	// タグ付け用
	switch {
	case tg.Ready():
		add("タグ付け用", "WD タガー", OK, Tf("専用環境 %s", tg.Dir), "", true)
	default:
		add("タグ付け用", "WD タガー", Missing, "専用の Python 環境・onnxruntime・WD モデル（約 450MB）を導入します。ワンクリックで導入できます", "install_tagger", true)
	}
	// ツール側
	if err := os.MkdirAll(workRoot, 0o755); err == nil {
		f := filepath.Join(workRoot, ".write_test")
		if os.WriteFile(f, []byte("x"), 0o644) == nil {
			os.Remove(f)
			add("ツール", "プロジェクトの置き場所", OK, workRoot, "", true)
		} else {
			add("ツール", "プロジェクトの置き場所", Missing, Tf("書き込めません: %s", workRoot), "", true)
		}
	} else {
		add("ツール", "プロジェクトの置き場所", Missing, Tf("作れません: %s", workRoot), "", true)
	}
	return out
}

func AllNeededOK(items []CheckItem) bool {
	for _, i := range items {
		if i.Needed && i.Level != OK {
			return false
		}
	}
	return true
}

// ---------- LoRA の配置と LoraManager への登録 ----------

func (w *Workspace) DeployLoras(files []string, c *Comfy) ([]string, error) {
	dstDir := filepath.Join(w.P.ComfyDir, "models", "loras", "Anima")
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return nil, err
	}
	var out []string
	for _, f := range files {
		d := filepath.Join(dstDir, filepath.Base(f))
		if err := copyFile(f, d); err != nil {
			return out, err
		}
		out = append(out, d)
	}
	w.ScrubDeployed(out) // 配置したコピーから、個人に結びつきうるメタデータを取り除く
	return out, nil
}

func hidden(c *exec.Cmd) *exec.Cmd { hideWindow(c); return c }
