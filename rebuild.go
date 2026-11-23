package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// 標準の構成と違うワークフロー（LLM でプロンプトを作る、ワイルドカードを使う、など）の画像でも、
// 画像のワークフローは「動かさず」、中の設定値（モデル・LoRA・サンプラーの設定・ネガティブ・大きさ）だけを読み取り、
// このツールの標準のワークフローを組み直す。他人のカスタムノードは、実行されない。

type rebuilt struct {
	Checkpoint         string
	Steps              int
	CFG                float64
	Sampler, Scheduler string
	Negative           string
	Clip, Vae          string
	W, H               int
	Loras              []LoraSel
}

func strIn(nd map[string]any, key string) string {
	in, _ := nd["inputs"].(map[string]any)
	s, _ := in[key].(string)
	s = strings.TrimSpace(s)
	if len(s) > 300 {
		return ""
	}
	return s
}

func numIn(nd map[string]any, key string) (float64, bool) {
	in, _ := nd["inputs"].(map[string]any)
	if v, ok := in[key]; ok {
		return asFloat(v)
	}
	return 0, false
}

// ReadSettingsOnly: 動かさずに、設定値だけを読む。サンプラーが 1 つに決まらなければ、ok=false
func ReadSettingsOnly(cp ComfyPrompt) (r rebuilt, ok bool) {
	if len(cp) == 0 || len(cp) > maxGraphNodes {
		return r, false
	}
	for _, nd := range cp { // 形が不正なノードがあれば、受け付けない
		if c, _ := nd["class_type"].(string); c == "" {
			return r, false
		}
		if _, okIn := nd["inputs"].(map[string]any); !okIn {
			return r, false
		}
	}
	var samp string
	for id, nd := range cp {
		if c, _ := nd["class_type"].(string); c == "KSampler" {
			if samp != "" {
				return r, false
			}
			samp = id
		}
	}
	if samp == "" {
		return r, false
	}
	s := cp[samp]
	if v, ok := numIn(s, "steps"); ok && v >= 1 && v <= 200 {
		r.Steps = int(v)
	}
	if v, ok := numIn(s, "cfg"); ok && v > 0 && v <= 30 {
		r.CFG = v
	}
	r.Sampler, r.Scheduler = strIn(s, "sampler_name"), strIn(s, "scheduler")
	// モデルのつながりをさかのぼって、チェックポイントと LoRA を探す
	id := samp
	for depth := 0; depth < 10; depth++ {
		nx, ok := gLink(cp[id], "model")
		if !ok || cp[nx] == nil {
			break
		}
		id = nx
		switch gClass(cp, id) {
		case "CheckpointLoaderSimple":
			r.Checkpoint = strIn(cp[id], "ckpt_name")
		case "UNETLoader":
			r.Checkpoint = strIn(cp[id], "unet_name")
		case "Lora Loader (LoraManager)":
			if len(r.Loras) == 0 {
				r.Loras = ReadMasterInfo(cp, NodeMap{LoraLoad: id}).Loras
			}
		}
		if r.Checkpoint != "" {
			break
		}
	}
	if neg, ok := gLink(s, "negative"); ok && gClass(cp, neg) == "CLIPTextEncode" {
		r.Negative = strIn(cp[neg], "text")
	}
	for _, nd := range cp {
		switch c, _ := nd["class_type"].(string); c {
		case "CLIPLoader":
			if r.Clip == "" {
				r.Clip = strIn(nd, "clip_name")
			}
		case "VAELoader":
			if r.Vae == "" {
				r.Vae = strIn(nd, "vae_name")
			}
		case "EmptySD3LatentImage", "EmptyLatentImage":
			w, ok1 := numIn(nd, "width")
			h, ok2 := numIn(nd, "height")
			if ok1 && ok2 && w >= 64 && w <= 4096 && h >= 64 && h <= 4096 {
				r.W, r.H = int(w), int(h)
			}
		}
	}
	return r, r.Checkpoint != ""
}

// RebuildStandard: 読み取った設定を、プロジェクトに入れて、標準のワークフローを組み直す
func (w *Workspace) RebuildStandard(r rebuilt) ComfyPrompt {
	p := w.P
	p.Nodes = DefaultNodes()
	p.Gen.Checkpoint = r.Checkpoint
	if r.Steps > 0 {
		p.Gen.Steps = r.Steps
	}
	if r.CFG > 0 {
		p.Gen.CFG = r.CFG
	}
	p.Gen.Loras = r.Loras
	p.Negative = r.Negative
	g := p.masterGenOrDefault()
	if r.Sampler != "" {
		g.Sampler = r.Sampler
	}
	if r.Scheduler != "" {
		g.Scheduler = r.Scheduler
	}
	if r.Clip != "" {
		g.ClipName = r.Clip
	}
	if r.Vae != "" {
		g.VaeName = r.Vae
	}
	if r.W > 0 && r.H > 0 {
		g.Width, g.Height = r.W, r.H
	}
	p.MasterGen = g
	return BuildMasterPrompt(p, 0, "master")
}

// setMasterRebuilt: 標準の構成ではない画像から、設定値だけを取り込む（元のワークフローは、保存も実行もしない）
func (w *Workspace) setMasterRebuilt(src string, r rebuilt) (MasterInfo, error) {
	q := w.RebuildStandard(r)
	if err := ValidateMasterGraph(q, w.P.Nodes); err != nil {
		return MasterInfo{}, err
	}
	dst := w.path("master", filepath.Base(src))
	if err := copyFile(src, dst); err != nil {
		return MasterInfo{}, err
	}
	b, _ := json.MarshalIndent(q, "", " ")
	if err := os.WriteFile(w.path("master", "workflow.json"), b, 0o644); err != nil {
		return MasterInfo{}, err
	}
	w.P.Master = filepath.Base(src)
	w.Logf("マスター画像のワークフローは標準の構成ではないため、設定値（モデル・LoRA・サンプラー・ネガティブ・大きさ）だけを取り込み、標準のワークフローを組み直しました")
	return ReadMasterInfo(q, w.P.Nodes), nil
}
