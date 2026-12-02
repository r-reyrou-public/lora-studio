package main

import (
	"fmt"
	"path/filepath"
	"strings"
)

// TrainModelPreset: LoRA 学習で選択できるベースモデルのプリセット定義
type TrainModelPreset struct {
	ID                  string
	Label               string
	Arch                string
	BaseModel           string
	AssistantLoraPath   string
	Blocks              int
	Resolution          []int
	NoiseScheduler      string
	Sampler             string
	DType               string
	IsXL                bool
	Quantize            bool
	QuantizeTE          bool
	LowVRAM             bool
	CacheTextEmbeddings bool
	NeedHFToken         bool
	RecommendGPU        string
	Note                string
}

var trainModelPresets = []TrainModelPreset{
	{
		ID:             "anima_base",
		Label:          "Anima Base v1.0 (標準 28ブロック)",
		Arch:           "anima",
		BaseModel:      "circlestone-labs/Anima-Base-v1.0-Diffusers",
		Blocks:         animaBaseBlocks,
		Resolution:     []int{896, 1024},
		NoiseScheduler: "flowmatch",
		Sampler:        "flowmatch",
		DType:          "bf16",
		Quantize:       true,
		QuantizeTE:     true,
		LowVRAM:        true,
		RecommendGPU:   "L4 / A100",
		Note:           "既定の Anima 28 ブロック構成（bf16 使用のため Colab は L4 以上推奨。HF トークン不要）。",
	},
	{
		ID:             "flux_dev",
		Label:          "FLUX.1-dev",
		Arch:           "flux",
		BaseModel:      "black-forest-labs/FLUX.1-dev",
		Blocks:         0,
		Resolution:     []int{1024, 1024},
		NoiseScheduler: "flowmatch",
		Sampler:        "flowmatch",
		DType:          "bf16",
		Quantize:       true,
		QuantizeTE:     true,
		LowVRAM:        true,
		NeedHFToken:    true,
		RecommendGPU:   "L4 / A100",
		Note:           "高品質な Flux 学習向け。Hugging Face の利用規約同意と HF トークン設定が必要です（L4/A100 推奨）。",
	},
	{
		ID:                "flux_schnell",
		Label:             "FLUX.1-schnell",
		Arch:              "flux",
		BaseModel:         "black-forest-labs/FLUX.1-schnell",
		AssistantLoraPath: "ostris/FLUX.1-schnell-training-adapter",
		Blocks:            0,
		Resolution:        []int{1024, 1024},
		NoiseScheduler:    "flowmatch",
		Sampler:           "flowmatch",
		DType:             "bf16",
		Quantize:          true,
		QuantizeTE:        true,
		LowVRAM:           true,
		NeedHFToken:       true,
		RecommendGPU:      "L4 / A100",
		Note:              "Flux 高速版（学習用アダプタ自動指定）。Hugging Face の利用規約同意と HF トークン設定が必要です（L4/A100 推奨）。",
	},
	{
		ID:             "sdxl_base",
		Label:          "SDXL Base 1.0",
		Arch:           "sdxl",
		BaseModel:      "stabilityai/stable-diffusion-xl-base-1.0",
		Blocks:         0,
		Resolution:     []int{1024, 1024},
		NoiseScheduler: "ddpm",
		Sampler:        "euler",
		DType:          "fp16",
		IsXL:           true,
		Quantize:       false,
		QuantizeTE:     false,
		LowVRAM:        false,
		RecommendGPU:   "T4 / L4",
		Note:           "標準 SDXL 1.0 構成。無料枠の T4 GPU でも安定して学習しやすいモデルです。",
	},
	{
		ID:             "illustrious_xl",
		Label:          "Illustrious XL 0.1",
		Arch:           "sdxl",
		BaseModel:      "OnomaAIResearch/Illustrious-xl-early-release-v0",
		Blocks:         0,
		Resolution:     []int{1024, 1024},
		NoiseScheduler: "ddpm",
		Sampler:        "euler",
		DType:          "fp16",
		IsXL:           true,
		Quantize:       false,
		QuantizeTE:     false,
		LowVRAM:        false,
		RecommendGPU:   "T4 / L4",
		Note:           "アニメ調向け SDXL 系モデル。Danbooru タグベースのキャプションと相性が良好です。",
	},
	{
		ID:                  "qwen_image",
		Label:               "Qwen-Image",
		Arch:                "qwen_image",
		BaseModel:           "Qwen/Qwen-Image",
		Blocks:              0,
		Resolution:          []int{1024, 1024},
		NoiseScheduler:      "flowmatch",
		Sampler:             "flowmatch",
		DType:               "bf16",
		Quantize:            true,
		QuantizeTE:          true,
		LowVRAM:             true,
		CacheTextEmbeddings: true,
		RecommendGPU:        "A100 / H100",
		Note:                "大容量モデルのため A100 / H100 およびハイメモリ構成を推奨します。",
	},
	{
		ID:           "custom",
		Label:        "カスタム指定（任意モデル）",
		Arch:         "",
		BaseModel:    "",
		Blocks:       0,
		RecommendGPU: "L4 / A100",
		Note:         "Hugging Face の「所有者/モデル名」またはローカルの Diffusers フォルダを自由に指定できます。",
	},
}

func TrainModelPresets() []TrainModelPreset {
	out := make([]TrainModelPreset, len(trainModelPresets))
	copy(out, trainModelPresets)
	return out
}

func FindTrainModelPreset(id string) (TrainModelPreset, bool) {
	for _, m := range trainModelPresets {
		if m.ID == id {
			return m, true
		}
	}
	return TrainModelPreset{}, false
}

func MatchTrainModelPreset(baseModel, arch string) string {
	bm := strings.TrimSpace(baseModel)
	for _, m := range trainModelPresets {
		if m.ID == "custom" {
			continue
		}
		if bm == m.BaseModel && (arch == "" || arch == m.Arch) {
			return m.ID
		}
	}
	if bm == "" && (arch == "" || arch == "anima") {
		return "anima_base"
	}
	return "custom"
}

func AllowedModelArch(arch string) bool {
	switch arch {
	case "", "anima", "flux", "sdxl", "qwen_image":
		return true
	}
	return false
}

func effectiveTrainSpec(p *Project) TrainModelPreset {
	arch := strings.TrimSpace(p.Train.ModelArch)
	if arch == "" {
		arch = "anima"
	}
	if pr, ok := FindTrainModelPreset(p.Train.ModelPreset); ok && pr.ID != "custom" {
		if pr.Arch == arch || p.Train.ModelArch == "" {
			return pr
		}
	}
	// カスタムや不一致時は arch から安全設定を導出
	switch arch {
	case "flux":
		return TrainModelPreset{
			ID:             "custom",
			Arch:           "flux",
			NoiseScheduler: "flowmatch",
			Sampler:        "flowmatch",
			DType:          "bf16",
			Quantize:       true,
			QuantizeTE:     true,
			LowVRAM:        true,
		}
	case "sdxl":
		return TrainModelPreset{
			ID:             "custom",
			Arch:           "sdxl",
			NoiseScheduler: "ddpm",
			Sampler:        "euler",
			DType:          "fp16",
			IsXL:           true,
			Quantize:       false,
			QuantizeTE:     false,
			LowVRAM:        false,
		}
	case "qwen_image":
		return TrainModelPreset{
			ID:                  "custom",
			Arch:                "qwen_image",
			NoiseScheduler:      "flowmatch",
			Sampler:             "flowmatch",
			DType:               "bf16",
			Quantize:            true,
			QuantizeTE:          true,
			LowVRAM:             true,
			CacheTextEmbeddings: true,
		}
	default:
		return trainModelPresets[0]
	}
}

// TrainYAMLFor: 実行環境（ローカル / Colab）・選択モデルに応じた ai-toolkit 用 YAML を作る
func (w *Workspace) TrainYAMLFor(name, datasetDir, outputDir string, steps int, forColab bool, gpu string) string {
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
	spec := effectiveTrainSpec(p)
	baseModel := strings.TrimSpace(p.Train.BaseModel)
	if baseModel == "" {
		baseModel = defaultBaseModel
	}

	// Anima はローカル実行時は既存形式と完全互換を維持。Colab 時のみ事前サンプリングを抑止して OOM を防ぐ
	if spec.Arch == "" || spec.Arch == "anima" {
		colabSkip := ""
		if forColab {
			colabSkip = "        skip_first_sample: true\n        disable_sampling: true\n"
		}
		return fmt.Sprintf(`---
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
%s        ema_config:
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
`, esc(name), esc(outputDir), esc(p.Trigger), p.Train.Rank, p.Train.Alpha, save, esc(datasetDir),
			res[0], res[1], steps, p.Train.LR, colabSkip, esc(baseModel), steps+1)
	}

	dtype := spec.DType
	if dtype == "" {
		dtype = "bf16"
	}
	quantize := spec.Quantize
	quantizeTE := spec.QuantizeTE
	lowVRAM := spec.LowVRAM
	qtype := "qfloat8"
	if forColab {
		if gpu == "T4" && spec.Arch == "sdxl" && dtype == "bf16" {
			dtype = "fp16"
		}
		if spec.Arch != "sdxl" {
			quantize = true
			lowVRAM = true
		}
		if spec.Arch == "qwen_image" && (gpu == "L4" || gpu == "T4") {
			// 公式 24GB 構成の 3bit ARA 量子化を適用
			qtype = "uint3|ostris/accuracy_recovery_adapters/qwen_image_torchao_uint3.safetensors"
		}
	}

	var extraTrainLines string
	if spec.CacheTextEmbeddings {
		extraTrainLines = "        cache_text_embeddings: true\n"
	}
	if spec.NoiseScheduler == "flowmatch" {
		extraTrainLines += "        timestep_type: \"weighted\"\n"
	}
	if forColab {
		extraTrainLines += "        skip_first_sample: true\n        disable_sampling: true\n"
	}
	var extraModelLines string
	if spec.IsXL {
		extraModelLines += "        is_xl: true\n"
	}
	if spec.AssistantLoraPath != "" {
		extraModelLines += fmt.Sprintf("        assistant_lora_path: \"%s\"\n", esc(spec.AssistantLoraPath))
	}
	if quantize {
		extraModelLines += fmt.Sprintf("        qtype: \"%s\"\n", esc(qtype))
	}
	if quantizeTE {
		extraModelLines += "        quantize_te: true\n        qtype_te: \"qfloat8\"\n"
	}

	sampleW, sampleH := 1024, 1024
	if len(res) == 2 && res[0] >= 512 && res[1] >= 512 {
		sampleW, sampleH = res[0], res[1]
	}

	return fmt.Sprintf(`---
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
        dtype: %s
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
        noise_scheduler: "%s"
%s        optimizer: "adamw8bit"
        lr: %g
        ema_config:
          use_ema: false
        dtype: %s
      model:
        arch: "%s"
        name_or_path: "%s"
        quantize: %t
%s        low_vram: %t
      sample:
        sampler: "%s"
        sample_every: %d
        width: %d
        height: %d
        prompts:
          - "masterpiece, best quality, newest, safe, [trigger], 1girl, solo, front view, straight-on, looking at viewer, gentle smile, waist up, white t-shirt, simple background, grey background"
          - "masterpiece, best quality, newest, score_7, safe, [trigger], 1girl, solo, three-quarter view, looking at viewer, happy smile, school uniform, classroom background"
        neg: "worst quality, low quality, blurry, jpeg artifacts, signature, watermark, bad anatomy, deformed face"
        seed: 42
        walk_seed: true
        guidance_scale: 4.0
        sample_steps: 25
meta:
  name: "[name]"
  version: '1.0'
`, esc(name), esc(outputDir), esc(p.Trigger), p.Train.Rank, p.Train.Alpha, dtype, save, esc(datasetDir),
		res[0], res[1], steps, esc(spec.NoiseScheduler), extraTrainLines, p.Train.LR, dtype,
		esc(spec.Arch), esc(baseModel), quantize, extraModelLines, lowVRAM,
		esc(spec.Sampler), steps+1, sampleW, sampleH)
}

// customModelWarning: カスタムモデルの指定の誤りを知らせる（問題がなければ ""）
func customModelWarning(model, backend string) string {
	m := strings.TrimSpace(model)
	if m == "" {
		return T("まだ、学習に使うモデルが指定されていません")
	}
	local := filepath.IsAbs(m) || strings.HasPrefix(m, `\`) || strings.Contains(m, `:\`)
	if !local {
		if strings.Count(m, "/") != 1 || strings.HasSuffix(strings.ToLower(m), ".safetensors") {
			return T("Hugging Face のモデル名は「所有者/モデル名」の形です（例: circlestone-labs/Anima-Base-v1.0-Diffusers）")
		}
		return ""
	}
	if backend == "colab" {
		return T("Colab では、この PC のフォルダは読めません。Hugging Face のモデル名を入力するか、学習の実行先を「ローカル」にしてください")
	}
	if !fileOK(filepath.Join(m, "model_index.json")) {
		return T("このフォルダには model_index.json がありません。Diffusers 形式のモデルのフォルダを選んでください")
	}
	return ""
}
