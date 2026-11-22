package main

import (
	"image"
	"math"
	"os"
	"regexp"
	"strings"
)

// ---------- トリガーワードの検査 ----------

var genericFragments = map[string]bool{"char": true, "chara": true, "character": true, "girl": true, "boy": true, "woman": true, "man": true, "anime": true, "lora": true, "test": true, "sample": true, "my": true}

var commonWords = map[string]bool{
	"girl": true, "boy": true, "red": true, "blue": true, "green": true, "black": true, "white": true, "pink": true, "hair": true,
	"eyes": true, "solo": true, "woman": true, "man": true, "dress": true, "smile": true, "long": true, "short": true, "face": true,
	"anime": true, "style": true, "person": true, "character": true, "lora": true, "test": true, "sample": true, "name": true,
}

// CheckTrigger: 警告の一覧を返す（致命的なものは ValidateTrigger で別に止める）。
// danbooru は、WD タガーの語彙（selected_tags.csv）を使う。
func CheckTrigger(trigger string, vocab map[string]bool, others []string) []string {
	var w []string
	l := strings.ToLower(trigger)
	if commonWords[l] {
		w = append(w, Tf("「%s」は一般的な英単語です。別の名前にしてください", trigger))
	}
	if vocab != nil && (vocab[l] || vocab[strings.ReplaceAll(l, "_", " ")]) {
		w = append(w, Tf("「%s」は Danbooru のタグと一致します。モデルがすでに意味を知っているため、別の名前にしてください", trigger))
	}
	for _, o := range others {
		if strings.EqualFold(o, trigger) {
			w = append(w, Tf("他のプロジェクトで「%s」が使われています", trigger))
			break
		}
	}
	for _, piece := range strings.FieldsFunc(l, func(r rune) bool { return r == '_' || r == '-' || (r >= '0' && r <= '9') }) {
		if genericFragments[piece] {
			w = append(w, Tf("「%s」は、一般的な語の断片（%s）を含みます。モデルがすでに意味を知っているため、結びつきが弱くなることがあります（以前の学習では、弱かった）。学習して、比べて確かめてください", trigger, piece))
			break
		}
	}
	if len(trigger) < 4 {
		w = append(w, "短すぎます。4文字以上を勧めます")
	}
	return w
}

func LoadVocab(csvPath string) map[string]bool {
	b, err := os.ReadFile(csvPath)
	if err != nil {
		return nil
	}
	v := map[string]bool{}
	for i, line := range strings.Split(string(b), "\n") {
		if i == 0 {
			continue
		}
		f := strings.Split(strings.TrimSpace(line), ",")
		if len(f) >= 2 {
			v[strings.ToLower(f[1])] = true
		}
	}
	return v
}

// ---------- キャプション ----------

var (
	hairEyeRe = regexp.MustCompile(`(?i)^(black|brown|blonde|blue|pink|red|green|purple|white|grey|silver|orange|aqua|multicolored|two-tone|streaked|gradient|colored)[ _]hair$|^(very |long |short |medium |absurdly )?(long|short|medium)[ _]hair$|^(very|absurdly)[ _]long[ _]hair$|[ _]eyes$|^heterochromia$|^hair[ _]|[ _]hair$|^bangs$|^blunt[ _]bangs$|^sidelocks$|^ahoge$`)
	dropTags  = map[string]bool{
		"1girl": true, "solo": true, "1boy": true, "multiple_girls": true, "2girls": true, "simple_background": true,
		"white_background": true, "grey_background": true, "gradient_background": true, "looking_at_viewer": false,
		"watermark": true, "signature": true, "artist_name": true, "web_address": true, "english_text": true, "commentary": true,
		"highres": true, "absurdres": true, "lowres": true, "realistic": true, "photorealistic": true, "2d": true,
		"solo_focus": true, "colored_skin": true, "shiny_skin": true, "shiny_hair": true, "shiny": true, "lips": true, "nose": true,
		"eyelashes": true, "parted_lips": false, "teeth": false, "blush": false, "mole": false,
	}
)

// 背景の色を、画像の四隅付近の色から名付ける
func BackgroundName(path string) string {
	img, err := loadHSV(path, 256)
	if err != nil {
		return ""
	}
	w, h := img.w, img.h
	var hs, ss, vs []float64
	sw := int(float64(w) * 0.04)
	if sw < 2 {
		sw = 2
	}
	for y := 0; y < h/2; y++ {
		for x := 0; x < w; x++ {
			if x < sw || x >= w-sw {
				i := y*w + x
				hs = append(hs, float64(img.H[i]))
				ss = append(ss, float64(img.S[i]))
				vs = append(vs, float64(img.V[i]))
			}
		}
	}
	if len(hs) == 0 {
		return ""
	}
	// 色相は円周なので平均ベクトルで
	var sx, sy float64
	for _, a := range hs {
		sx += math.Cos(a * math.Pi / 180)
		sy += math.Sin(a * math.Pi / 180)
	}
	hd := math.Atan2(sy, sx) * 180 / math.Pi
	if hd < 0 {
		hd += 360
	}
	s, v := median(ss), median(vs)
	switch {
	case v > 0.92 && s < 0.08:
		return "white background"
	case s < 0.12:
		return "grey background"
	case hd < 20 || hd >= 340:
		if s < 0.5 && v > 0.7 {
			return "pink background"
		}
		return "red background"
	case hd < 48:
		if s < 0.45 {
			return "beige background"
		}
		return "orange background"
	case hd < 70:
		if s < 0.45 {
			return "cream background"
		}
		return "yellow background"
	case hd < 170:
		return "green background"
	case hd < 250:
		if s < 0.5 && v > 0.7 {
			return "light blue background"
		}
		if hd < 200 {
			return "light blue background"
		}
		return "blue background"
	case hd < 300:
		return "purple background"
	}
	return "pink background"
}

func median(a []float64) float64 {
	b := append([]float64(nil), a...)
	// 簡易: 部分選択ではなく整列
	for i := 1; i < len(b); i++ {
		for j := i; j > 0 && b[j] < b[j-1]; j-- {
			b[j], b[j-1] = b[j-1], b[j]
		}
		if i > 4000 {
			break
		}
	}
	return b[len(b)/2]
}

// BuildCaption: <トリガー>, 1girl, solo, <キャラのタグ>, <画像の見た目のタグ>, <背景>
// 画像の見た目のタグは WD タグから作る（服・ポーズ・表情・視点）。
// 髪・瞳に関するタグは、グループのスイッチで決めるため、WD 側からは入れない。
func BuildCaption(p *Project, tags map[string]float64, bg string, style ...string) string {
	f := p.Features
	closed := tags["closed_eyes"] > 0.5 || tags["closed eyes"] > 0.5
	parts := []string{p.Trigger, "1girl", "solo"}
	add := func(use bool, s string) {
		if use && strings.TrimSpace(s) != "" {
			parts = append(parts, plainTags(s))
		}
	}
	add(f.UseHairColor, f.HairColor)
	if len(style) > 0 && style[0] != "" {
		add(true, style[0]) // 髪型のバリエーションの画像は、その髪型を書く（元の髪型の語は、入れない）
	} else {
		add(f.UseHairStyle, f.HairStyle)
	}
	add(f.UseEyes && !closed, f.Eyes) // 目を閉じた画像では、瞳のグループを外す
	add(f.UseBody, f.Body)
	add(f.UseFace, f.Face)
	add(f.UseSkin, f.Skin)
	add(f.UseFree, f.Free)
	thr := p.TaggerThreshold
	if thr <= 0 {
		thr = 0.35
	}
	for _, k := range sortedKeys(tags) {
		v := tags[k]
		if v < thr || strings.Contains(k, ":") || strings.HasPrefix(k, "error") {
			continue
		}
		name := strings.ReplaceAll(k, "_", " ")
		key := strings.ReplaceAll(k, " ", "_")
		if dropTags[key] || hairEyeRe.MatchString(name) || strings.HasSuffix(name, "background") {
			continue
		}
		// 除外ルールで対象になる語は、キャプションに入れない（残っていれば目視で外れているため）
		if isRuleTag(p, name) {
			continue
		}
		parts = append(parts, name)
		if len(parts) > 40 {
			break
		}
	}
	if bg != "" {
		parts = append(parts, bg)
	}
	return strings.Join(dedupe(parts), ", ")
}

func isRuleTag(p *Project, name string) bool {
	for _, r := range p.Rules {
		if !r.Enabled {
			continue
		}
		for _, t := range r.Tags {
			if strings.EqualFold(t, name) {
				return true
			}
		}
	}
	return false
}

// "(sapphire blue eyes:1.3)" のような強調記法を、学習用に外す
var emphRe = regexp.MustCompile(`\(([^():]+):[0-9.]+\)`)

func plainTags(s string) string {
	s = emphRe.ReplaceAllString(s, "$1")
	s = strings.NewReplacer("\n", " ").Replace(s)
	var out []string
	for _, t := range strings.Split(s, ",") {
		t = strings.TrimSpace(t)
		if t != "" && !strings.HasPrefix(strings.ToLower(t), "both eyes the same") {
			out = append(out, t)
		}
	}
	return strings.Join(out, ", ")
}

func dedupe(a []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range a {
		for _, t := range strings.Split(x, ",") {
			t = strings.TrimSpace(t)
			k := strings.ToLower(t)
			if t != "" && !seen[k] {
				seen[k] = true
				out = append(out, t)
			}
		}
	}
	return out
}

// 完了画面に出す、コピー用プロンプトの先頭。LoraManager に登録する語（トリガー、または トリガー＋髪色・瞳）に、
// 髪型など、キャプションに入れたグループを足す。
func (p *Project) CopyPrompt() string {
	f := p.Features
	parts := append([]string{}, p.LMTriggerWords()...)
	parts = append(parts, "1girl, solo")
	add := func(use bool, s string) {
		if use && strings.TrimSpace(s) != "" {
			parts = append(parts, plainTags(s))
		}
	}
	add(f.UseHairColor, f.HairColor)
	add(f.UseHairStyle, f.HairStyle)
	add(f.UseEyes, f.Eyes)
	add(f.UseBody, f.Body)
	add(f.UseFace, f.Face)
	add(f.UseSkin, f.Skin)
	add(f.UseFree, f.Free)
	return strings.Join(dedupe(parts), ", ") + ","
}

var _ image.Image
