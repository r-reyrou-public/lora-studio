package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// 検証: 学習した LoRA が、トリガーだけで（または トリガー＋髪色・瞳で）、固定したい特徴（髪色・瞳）を保てるかを、
// 色の強い衣装のプロンプトで調べる。画像は WD タガーのタグで判定する。
// （以前の学習で、トリガーのみは効かず、髪色・瞳のタグを足すと効いた、という知見から作った）

type VerifyRow struct {
	Ckpt   string  `json:"ckpt"`
	LoRA   string  `json:"lora"`
	Mode   string  `json:"mode"` // only = トリガーのみ / chip = トリガー＋髪色・瞳
	Outfit string  `json:"outfit"`
	File   string  `json:"file"`
	Hair   float64 `json:"hair"`
	Eyes   float64 `json:"eyes"`
	HairOK bool    `json:"hair_ok"`
	EyesOK bool    `json:"eyes_ok"`
	Ears   bool    `json:"ears"`
}

type VerifySummary struct {
	LoRA, Mode              string
	N, Pass, HairOK, EyesOK int
	Ears                    int
}

var eyeColorWords = []struct {
	words []string
	key   string
}{
	{[]string{"blue", "sapphire", "azure", "navy"}, "blue"},
	{[]string{"red", "ruby", "crimson", "scarlet"}, "red"},
	{[]string{"green", "emerald"}, "green"},
	{[]string{"purple", "violet", "amethyst"}, "purple"},
	{[]string{"yellow", "gold", "golden", "amber"}, "yellow"},
	{[]string{"pink"}, "pink"},
	{[]string{"brown", "hazel"}, "brown"},
	{[]string{"orange"}, "orange"},
	{[]string{"aqua", "cyan", "teal", "turquoise"}, "aqua"},
	{[]string{"grey", "gray", "silver"}, "grey"},
	{[]string{"black"}, "black"},
}

// 瞳の記述から、WD タガーのタグ名を求める（例: "sapphire blue eyes" → "blue_eyes"）
func eyeColorKey(eyes string) string {
	l := strings.ToLower(plainTags(eyes))
	for _, w := range strings.FieldsFunc(l, func(r rune) bool { return r == ' ' || r == ',' }) {
		for _, e := range eyeColorWords {
			for _, x := range e.words {
				if w == x {
					return e.key + "_eyes"
				}
			}
		}
	}
	return ""
}

// 髪色の記述から、WD タガーのタグ名を求める（例: "black hair" → "black_hair"）
func hairColorKey(hair string) string {
	for _, t := range strings.Split(plainTags(hair), ",") {
		t = strings.TrimSpace(strings.ToLower(t))
		if strings.HasSuffix(t, "hair") && !strings.HasPrefix(t, "jet") {
			return strings.ReplaceAll(t, " ", "_")
		}
	}
	return ""
}

// トリガー ＋ 髪色・瞳（LoraManager のチップと、同じ並び）
func (p *Project) fixedChip() string {
	parts := []string{p.Trigger}
	for _, s := range []string{p.Features.HairColor, p.Features.Eyes} {
		if t := plainTags(s); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(dedupe(parts), ", ")
}

func (w *Workspace) verifyDir() string { return w.path("logs", "verify") }

func (w *Workspace) LoadVerify() []VerifyRow {
	var rows []VerifyRow
	if b, err := os.ReadFile(w.path("logs", "verify.json")); err == nil {
		_ = json.Unmarshal(b, &rows)
	}
	return rows
}

// RunVerify: 指定の LoRA（LoraManager での名前）ごとに、衣装プロンプト × 2 モードを生成して、判定する。
func (w *Workspace) RunVerify(c *Comfy, tg *TaggerEnv, loras []string, t *Task) error {
	if !c.Alive() {
		return Te("ComfyUI に接続できません: %s", w.P.ComfyURL)
	}
	if !tg.Ready() {
		return Te("タグ付けの環境が未導入です（環境チェックの画面で導入してください）")
	}
	master, err := w.MasterPrompt()
	if err != nil {
		return err
	}
	var outfits []Outfit
	for _, o := range w.P.Outfits {
		if o.Active && strings.TrimSpace(o.Prompt) != "" && len(outfits) < 4 {
			outfits = append(outfits, o)
		}
	}
	if len(outfits) == 0 {
		return Te("検証には、有効な衣装プロンプトが要ります（「衣装・生成設定」で、色の強いものを入れてください）")
	}
	// 検証に使うチェックポイント（指定がなければ、プロジェクトの）
	pc := *w.P
	if w.VerifyCkpt != "" {
		pc.Gen.Checkpoint = w.VerifyCkpt
	}
	for _, ln := range loras { // LoRA ごとに、その LoRA の土台のブロック数と比べる
		ref := pc.LoraBlocksByName(ln)
		if ref == 0 {
			ref = pc.TrainBlocks()
		}
		if b, msg, lv := pc.StatusAgainst(pc.Gen.Checkpoint, ref, Tf("LoRA（%s）", ln)); b > 0 && lv == ckWarn {
			w.Logf("警告: %s", msg)
		}
	}
	hk, ek := hairColorKey(w.P.Features.HairColor), eyeColorKey(w.P.Features.Eyes)
	if hk == "" && ek == "" {
		return Te("髪色か瞳の色が未設定のため、判定できません（「マスター・特徴」で入れてください）")
	}
	if err := os.MkdirAll(w.verifyDir(), 0o755); err != nil {
		return err
	}
	type job struct {
		file, lora, mode, outfit string
		g                        GenJob
	}
	var jobs []job
	modes := []string{"only", "chip"}
	for _, lname := range loras { // LoRA ごとにまとめる（切り替えの待ちを減らす）
		short := strings.ReplaceAll(strings.TrimPrefix(lname, "Anima/"), "/", "_")
		for _, mode := range modes {
			for oi, o := range outfits {
				lead := w.P.Trigger
				if mode == "chip" {
					lead = w.P.fixedChip()
				}
				stack := append(append([]LoraSel{}, w.P.Gen.Loras...), LoraSel{Name: lname, Strength: 1.0})
				file := fmt.Sprintf("%s_%s_%d.png", short, mode, oi+1)
				g := GenJob{Outfit: o.Name, Seed: w.P.Gen.SeedBase + oi*7 + 1, Loras: stack,
					RawPositive: lead + ", " + strings.TrimSpace(o.Prompt),
					Prefix:      fmt.Sprintf("lorastudio/%s/verify/%s_%s_%d", w.P.Name, short, mode, oi+1)}
				jobs = append(jobs, job{file, lname, mode, o.Name, g})
			}
		}
	}
	total := len(jobs)
	all := total * 2 // 進み具合は「生成 ＋ タグ付け」で数える（タグ付けの間も、バーが進むように）
	done := 0
	t.Set(0, all, T("ComfyUI に投入中"))
	for _, j := range jobs {
		if t.WaitIfPaused() {
			return nil
		}
		t.Set(done, all, Tf("生成中 %d / %d", done+1, total))
		id, err := c.Submit(BuildPrompt(master, &pc, j.g))
		if err != nil {
			return Te("投入に失敗: %w", err)
		}
		sw := &stallWatch{}
		for !t.Cancelled() {
			time.Sleep(2 * time.Second)
			ok, imgs, err := c.History(id)
			if err != nil {
				return err
			}
			if !ok || len(imgs) == 0 {
				if sw.check(c, 1) {
					return Te("ComfyUI のキューが空になりましたが、%d 件の結果が届いていません（ComfyUI を再起動した、または取り消した可能性があります）", total-done)
				}
				continue
			}
			dst := filepath.Join(w.verifyDir(), j.file)
			if err := c.Download(imgs[0], dst); err != nil {
				return err
			}
			t.AddThumb(dst)
			done++
			t.Set(done, all, Tf("生成中 %d / %d", done, total))
			break
		}
	}
	if t.WaitIfPaused() {
		return nil
	}
	// 判定（WD タガーのタグ）
	t.Set(done, all, T("タグ付け中"))
	paths := make([]string, len(jobs))
	for i, j := range jobs {
		paths[i] = filepath.Join(w.verifyDir(), j.file)
	}
	res, err := tg.TagTask(paths, w.P.TaggerGPU, t, func(d, n int) { t.Set(total+d, all, Tf("タグ付け中 %d / %d", d, n)) })
	if err != nil {
		return err
	}
	if t.Cancelled() || res == nil {
		return nil
	}
	var rows []VerifyRow
	for i, j := range jobs {
		tags := res[paths[i]]
		r := VerifyRow{Ckpt: pc.Gen.Checkpoint, LoRA: j.lora, Mode: j.mode, Outfit: j.outfit, File: j.file}
		r.Hair, r.Eyes = tags[hk], tags[ek]
		r.HairOK = hk == "" || r.Hair >= 0.5
		r.EyesOK = ek == "" || r.Eyes >= 0.4
		for i := range w.P.Rules {
			if w.P.Rules[i].ID == "animal_ears" {
				if s, _ := ruleTagScore(&w.P.Rules[i], tags); s >= 0.35 {
					r.Ears = true
				}
			}
		}
		rows = append(rows, r)
	}
	return writeJSON(w.path("logs", "verify.json"), rows)
}

func SummarizeVerify(rows []VerifyRow) []VerifySummary {
	idx := map[string]*VerifySummary{}
	var order []string
	for _, r := range rows {
		k := r.LoRA + "|" + r.Mode
		s := idx[k]
		if s == nil {
			s = &VerifySummary{LoRA: r.LoRA, Mode: r.Mode}
			idx[k] = s
			order = append(order, k)
		}
		s.N++
		if r.HairOK {
			s.HairOK++
		}
		if r.EyesOK {
			s.EyesOK++
		}
		if r.Ears {
			s.Ears++
		}
		if r.HairOK && r.EyesOK && !r.Ears {
			s.Pass++
		}
	}
	sort.Strings(order)
	var out []VerifySummary
	for _, k := range order {
		out = append(out, *idx[k])
	}
	return out
}

// RecommendRegister: 合格率から、LoraManager に登録する語を勧める。
//
//	「トリガーのみ」が 80% 以上 → trigger（トリガーだけで足りる）
//	そうでなく、「トリガー＋髪色・瞳」が 80% 以上 → with_fixed
//	どちらも 80% 未満 → ""（学習の見直し）
func RecommendRegister(sum []VerifySummary) (mode, msg string) {
	best := map[string]float64{}
	for _, s := range sum {
		if s.N == 0 {
			continue
		}
		r := float64(s.Pass) / float64(s.N)
		if r > best[s.Mode] {
			best[s.Mode] = r
		}
	}
	switch {
	case best["only"] >= 0.8:
		return "trigger", Tf("トリガーだけで、髪色・瞳が保たれました（最良 %.0f%%）。「トリガーのみ」で登録できます。", best["only"]*100)
	case best["chip"] >= 0.8:
		return "with_fixed", Tf("トリガーだけでは弱い（最良 %.0f%%）ですが、髪色・瞳を足すと保たれました（%.0f%%）。「トリガー＋髪色・瞳」を勧めます。", best["only"]*100, best["chip"]*100)
	}
	return "", Tf("どちらも 80%% 未満です（トリガーのみ %.0f%%、トリガー＋髪色・瞳 %.0f%%）。キャプション・データ・トリガーワードの見直しが必要です。", best["only"]*100, best["chip"]*100)
}

var _ = regexp.MustCompile
