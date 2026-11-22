package main

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// マスター画像の生成設定（プロジェクトごと）
type MasterGen struct {
	Composition string `json:"composition"` // 構図・服・背景
	Count       int    `json:"count"`       // 候補の枚数
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	Seed        int    `json:"seed"` // 0 なら、毎回ランダム
	ClipName    string `json:"clip_name"`
	VaeName     string `json:"vae_name"`
	Sampler     string `json:"sampler"`
	Scheduler   string `json:"scheduler"`
}

func DefaultMasterGen() MasterGen {
	return MasterGen{
		Composition: "waist up, front view, looking at viewer, neutral expression, closed mouth, wearing a simple white t-shirt, simple background, solid grey background, flat studio lighting",
		Count:       4,
		Width:       896,
		Height:      1152, // 3:4 のウエストアップ
		ClipName:    "qwen_3_06b_base.safetensors",
		VaeName:     "qwen_image_vae.safetensors",
		Sampler:     "dpmpp_2m_sde_gpu",
		Scheduler:   "simple",
	}
}

func (p *Project) masterGenOrDefault() MasterGen {
	g := p.MasterGen
	d := DefaultMasterGen()
	if g.Composition == "" {
		g.Composition = d.Composition
	}
	if g.Count <= 0 {
		g.Count = d.Count
	}
	if g.Width <= 0 || g.Height <= 0 {
		g.Width, g.Height = d.Width, d.Height
	}
	if g.ClipName == "" {
		g.ClipName = d.ClipName
	}
	if g.VaeName == "" {
		g.VaeName = d.VaeName
	}
	if g.Sampler == "" {
		g.Sampler = d.Sampler
	}
	if g.Scheduler == "" {
		g.Scheduler = d.Scheduler
	}
	return g
}

func node(class string, inputs map[string]any) map[string]any {
	return map[string]any{"class_type": class, "inputs": inputs}
}

// BuildMasterPrompt: マスター画像を作るための ComfyUI のワークフロー（API 形式）。
// ノード番号は、除外・生成で使う標準の対応表（NodeMap）と同じにする。
// → 生成した PNG に埋め込まれるため、そのままマスターとして読み込める。
func BuildMasterPrompt(p *Project, seed int, prefix string) ComfyPrompt {
	g := p.masterGenOrDefault()
	n := p.Nodes
	steps, cfg := p.Gen.Steps, p.Gen.CFG
	if steps <= 0 {
		steps = 30
	}
	if cfg <= 0 {
		cfg = 4.5
	}
	feat := p.Features.PromptTags()
	pos := "1girl, solo"
	if feat != "" {
		pos += ", " + feat
	}
	pos += ", " + g.Composition
	var arr []any
	var txt []string
	for _, l := range p.Gen.Loras {
		arr = append(arr, loraEntry(l))
		txt = append(txt, fmt.Sprintf("<lora:%s:%.2f>", l.Name, l.Strength))
	}
	if arr == nil {
		arr = []any{}
	}
	neg := p.Negative
	if rn := p.BuildNegative(); rn != "" && !strings.Contains(neg, rn) {
		if neg != "" {
			neg = rn + ",\n" + neg
		} else {
			neg = rn
		}
	}
	q := ComfyPrompt{
		n.Ckpt: node("CheckpointLoaderSimple", map[string]any{"ckpt_name": p.Gen.Checkpoint}),
		"10":   node("CLIPLoader", map[string]any{"clip_name": g.ClipName, "type": "stable_diffusion", "device": "default"}),
		"12":   node("VAELoader", map[string]any{"vae_name": g.VaeName}),
		n.LoraLoad: node("Lora Loader (LoraManager)", map[string]any{
			"text": strings.Join(txt, " "), "loras": map[string]any{"__value__": arr},
			"model": []any{n.Ckpt, 0}, "clip": []any{"10", 0}}),
		n.Style:    node("PrimitiveStringMultiline", map[string]any{"value": p.Style}),
		n.Features: node("PrimitiveStringMultiline", map[string]any{"value": pos}),
		n.Rules:    node("PrimitiveStringMultiline", map[string]any{"value": ""}),
		"43":       node("StringConcatenate", map[string]any{"string_a": []any{n.Style, 0}, "string_b": []any{n.Features, 0}, "delimiter": ",\n"}),
		"44":       node("StringConcatenate", map[string]any{"string_a": []any{"43", 0}, "string_b": []any{n.Rules, 0}, "delimiter": ",\n"}),
		"8":        node("CLIPTextEncode", map[string]any{"text": []any{"44", 0}, "clip": []any{n.LoraLoad, 1}}),
		n.Negative: node("CLIPTextEncode", map[string]any{"text": neg, "clip": []any{n.LoraLoad, 1}}),
		"11":       node("EmptySD3LatentImage", map[string]any{"width": g.Width, "height": g.Height, "batch_size": 1}),
		n.Sampler: node("KSampler", map[string]any{"seed": seed, "steps": steps, "cfg": cfg, "sampler_name": g.Sampler, "scheduler": g.Scheduler,
			"denoise": 1.0, "model": []any{n.LoraLoad, 0}, "positive": []any{"8", 0}, "negative": []any{n.Negative, 0}, "latent_image": []any{"11", 0}}),
		"14":   node("VAEDecode", map[string]any{"samples": []any{n.Sampler, 0}, "vae": []any{"12", 0}}),
		n.Save: node("SaveImage", map[string]any{"filename_prefix": prefix, "images": []any{"14", 0}}),
	}
	return q
}

func (w *Workspace) candDir() string { return w.path("master", "candidates") }

// GenerateMasterCandidates: マスター画像の候補を n 枚つくる
func (w *Workspace) GenerateMasterCandidates(c *Comfy, t *Task) error {
	if !c.Alive() {
		return Te("ComfyUI に接続できません: %s", w.P.ComfyURL)
	}
	if strings.TrimSpace(w.P.Gen.Checkpoint) == "" {
		return Te("チェックポイントが未設定です（下の欄で選ぶか、書いてください）")
	}
	g := w.P.masterGenOrDefault()
	if err := os.MkdirAll(w.candDir(), 0o755); err != nil {
		return err
	}
	rnd := rand.New(rand.NewSource(time.Now().UnixNano()))
	type job struct{ id, file string }
	var jobs []job
	t.Set(0, g.Count, T("ComfyUI に投入中"))
	for i := 0; i < g.Count; i++ {
		if t.Cancelled() {
			break
		}
		seed := g.Seed + i
		if g.Seed == 0 {
			seed = rnd.Intn(1 << 30)
		}
		file := fmt.Sprintf("cand_%d_%d.png", time.Now().Unix(), seed)
		id, err := c.Submit(BuildMasterPrompt(w.P, seed, fmt.Sprintf("lorastudio/%s/master_%d", w.P.Name, seed)))
		if err != nil {
			return Te("投入に失敗: %w", err)
		}
		jobs = append(jobs, job{id, file})
	}
	done := 0
	pending := jobs
	sw := &stallWatch{}
	for len(pending) > 0 && !t.Cancelled() {
		time.Sleep(2 * time.Second)
		var rest []job
		for _, j := range pending {
			ok, imgs, err := c.History(j.id)
			if err != nil {
				return err
			}
			if !ok || len(imgs) == 0 {
				rest = append(rest, j)
				continue
			}
			dst := filepath.Join(w.candDir(), j.file)
			if err := c.Download(imgs[0], dst); err != nil {
				return err
			}
			t.AddThumb(dst)
			done++
		}
		pending = rest
		if len(rest) > 0 && sw.check(c, len(rest)) {
			return Te("ComfyUI のキューが空になりましたが、%d 件の結果が届いていません（ComfyUI を再起動した、または取り消した可能性があります）", len(rest))
		}
		t.Set(done, len(jobs), Tf("生成中 %d / %d", done, len(jobs)))
	}
	return nil
}

// 候補をマスターに採用する。生成に使った特徴・画風・ネガティブは、いまの設定のまま残す。
func (w *Workspace) UseCandidate(path string) error {
	f, st, neg, loras, ck := w.P.Features, w.P.Style, w.P.Negative, w.P.Gen.Loras, w.P.Gen.Checkpoint
	if _, err := w.SetMaster(path); err != nil {
		return err
	}
	w.P.Features, w.P.Style, w.P.Negative, w.P.Gen.Loras, w.P.Gen.Checkpoint = f, st, neg, loras, ck
	w.P.EyeHue = guessEyeHue(f.Eyes)
	return w.Save()
}
