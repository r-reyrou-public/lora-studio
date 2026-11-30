package main

import (
	"sort"
	"strings"
)

// 除外ルール。設定データなので、画面で追加・変更・削除・ON/OFFできる。
// Kind: "tag"      … WDタガーのタグ確信度で判定
//
//	"eye_odd"  … 瞳の左右差（測定）。オッドアイ系のタグも併用
//	"eye_dark" … 瞳の暗さ・大きさ（測定）
//	"inner"    … 髪色以外のインナーカラー（タグ＋画素。怪しい場合は要確認）
type Rule struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Enabled   bool     `json:"enabled"`
	Kind      string   `json:"kind"`
	Tags      []string `json:"tags"`
	Threshold float64  `json:"threshold"` // この値以上で自動除外
	ReviewAt  float64  `json:"review_at"` // この値以上で要確認（0=使わない）
	Negative  string   `json:"negative"`  // 生成時に足すネガティブ
	Positive  string   `json:"positive"`  // 生成時に足すポジティブ
}

func DefaultRules() []Rule {
	return []Rule{
		{ID: "animal_ears", Name: "獣耳", Enabled: true, Kind: "tag", Threshold: 0.35,
			Tags:     []string{"animal ears", "cat ears", "fox ears", "wolf ears", "dog ears", "rabbit ears", "fake animal ears", "animal ear fluff", "kemonomimi mode", "horse ears", "bear ears", "mouse ears", "tail"},
			Negative: "(animal ears:1.8), (cat ears:1.8), (fox ears:1.8), (kemonomimi:1.5)"},
		{ID: "inner_color", Name: "インナーカラー（髪色以外）", Enabled: true, Kind: "inner", Threshold: 0.80, ReviewAt: 0.45,
			Tags:     []string{"multicolored hair", "two-tone hair", "colored inner hair", "streaked hair", "gradient hair", "split-color hair", "colored tips", "blue hair", "pink hair", "red hair", "green hair", "purple hair", "white hair", "blonde hair", "silver hair", "grey hair", "aqua hair", "orange hair", "brown hair"},
			Negative: "(multicolored hair:1.5), (two-tone hair:1.5), (streaked hair:1.5), (colored inner hair:1.5)"},
		{ID: "odd_eye", Name: "オッドアイ", Enabled: true, Kind: "eye_odd", Threshold: 0.35,
			Tags: []string{"heterochromia"}, Positive: "(both eyes the same color:1.4)"},
		{ID: "dark_eye", Name: "暗い瞳", Enabled: true, Kind: "eye_dark", Threshold: 0.35,
			Tags: []string{"empty eyes", "shaded face", "dark eyes", "blank eyes"}},
		{ID: "no_bangs", Name: "前髪なし", Enabled: true, Kind: "tag", Threshold: 0.5,
			Tags: []string{"forehead", "parted bangs", "hair slicked back", "hair pulled back", "swept bangs", "forehead mark"}},
		{ID: "big_bust", Name: "胸が大きい", Enabled: true, Kind: "tag", Threshold: 0.35,
			Tags:     []string{"large breasts", "huge breasts", "gigantic breasts", "breast focus"},
			Negative: "(large breasts:1.7), (huge breasts:1.7), (cleavage:1.4), (breast focus:1.5)"},
		{ID: "nsfw", Name: "裸・下着・水着", Enabled: true, Kind: "tag", Threshold: 0.35,
			Tags:     []string{"nude", "completely nude", "topless", "nipples", "bra", "panties", "underwear", "lingerie", "bikini", "swimsuit", "see-through", "naked", "pussy", "navel", "midriff", "sports bra", "microskirt", "thong"},
			Negative: "(nude:1.8), (nipples:1.8), (topless:1.8), (bikini:1.7), (underwear:1.7), (panties:1.6), (bra:1.6), (midriff:1.5), (navel:1.5), (see-through:1.4)"},
		{ID: "body_off", Name: "体型から外れる", Enabled: true, Kind: "tag", Threshold: 0.35,
			Tags: []string{"wide hips", "thick thighs", "plump", "muscular", "curvy", "fat", "thick eyebrows", "mature female", "old woman", "child", "loli"}},
	}
}

// タグ辞書から、ルールの代表タグの最大確信度を調べる
func ruleTagScore(r *Rule, tags map[string]float64) (float64, string) {
	best, bt := 0.0, ""
	for _, t := range r.Tags {
		key := strings.ReplaceAll(t, " ", "_")
		if v, ok := tags[key]; ok && v > best {
			best, bt = v, t
		}
		if v, ok := tags[t]; ok && v > best {
			best, bt = v, t
		}
	}
	return best, bt
}

// ownHairTags: キャラの髪色を表すタグ（「髪色」の欄と、インナー判定の基準の髪色から）。例: brown hair
func (p *Project) ownHairTags() map[string]bool {
	own := map[string]bool{}
	add := func(s string) {
		s = strings.ToLower(strings.TrimSpace(strings.ReplaceAll(s, "_", " ")))
		s = strings.Trim(s, "()")
		if i := strings.Index(s, ":"); i > 0 { // (brown hair:1.2) の重み
			s = s[:i]
		}
		if s == "" {
			return
		}
		if !strings.HasSuffix(s, " hair") {
			s += " hair"
		}
		own[s] = true
	}
	for _, t := range strings.Split(p.Features.HairColor, ",") {
		if strings.Contains(strings.ToLower(t), "hair") {
			add(t)
		}
	}
	if h := strings.TrimSpace(p.HairHue); h != "" && !strings.ContainsAny(h, " ,") {
		add(h)
	}
	return own
}

// ruleTagScoreExcept: 除くタグ（キャラの髪色）を除いて、最大の確信度を調べる
func ruleTagScoreExcept(r *Rule, tags map[string]float64, except map[string]bool) (float64, string) {
	best, bt := 0.0, ""
	for _, t := range r.Tags {
		if except[strings.ToLower(t)] {
			continue
		}
		for _, key := range []string{strings.ReplaceAll(t, " ", "_"), t} {
			if v, ok := tags[key]; ok && v > best {
				best, bt = v, t
			}
		}
	}
	return best, bt
}

// 判定結果。Rule は理由（除外一覧だけで見せる。目視選別の画面には出さない）
type Verdict struct {
	Status string
	Rule   string
}

// Evaluate: タグと測定結果から、自動除外／要確認／合格候補を決める。
// 自動除外が優先。要確認は、除外にならなかったもののうち怪しいもの。
func Evaluate(p *Project, tags map[string]float64, m *Measure) Verdict {
	review := ""
	for i := range p.Rules {
		r := &p.Rules[i]
		if !r.Enabled {
			continue
		}
		score, tag := ruleTagScore(r, tags)
		if traitRules[r.ID] && len(p.MasterTraits) > 0 { // マスターにある特徴（例: 胸の大きいキャラの large breasts）は、除外しない
			ex := map[string]bool{}
			for _, t := range p.MasterTraits {
				ex[strings.ToLower(t)] = true
			}
			score, tag = ruleTagScoreExcept(r, tags, ex)
		}
		// インナーカラーは、キャラの髪色のタグ自体は除外対象にしない（例: 茶髪のキャラの brown hair）
		if r.Kind == "inner" {
			score, tag = ruleTagScoreExcept(r, tags, p.ownHairTags())
		}
		switch r.Kind {
		case "tag", "eye_odd", "eye_dark":
			if score >= r.Threshold && r.Threshold > 0 {
				return Verdict{StAutoRejected, Tf("%s（タグ %s %.2f）", r.Name, tag, score)}
			}
			if r.ReviewAt > 0 && score >= r.ReviewAt && review == "" {
				review = Tf("%s（タグ %s %.2f）", r.Name, tag, score)
			}
		case "inner":
			if score >= r.Threshold && r.Threshold > 0 {
				return Verdict{StAutoRejected, Tf("%s（タグ %s %.2f）", r.Name, tag, score)}
			}
			if r.ReviewAt > 0 && score >= r.ReviewAt && review == "" {
				review = Tf("%s（タグ %s %.2f）", r.Name, tag, score)
			}
			if m != nil && m.InnerSuspect && review == "" {
				review = Tf("%s（髪の周辺に別の色 %.2f%%）", r.Name, m.InnerFrac*100)
			}
		}
		if m != nil {
			switch r.Kind {
			case "eye_odd":
				// 測定は、顔の枠の中で瞳らしい塊を比べるだけの簡易な方法。誤差があるため、除外せず「要確認」に回す
				if m.EyesFound && m.OddEye && review == "" {
					review = Tf("%s の疑い（%s）", T(r.Name), m.Note)
				}
			case "eye_dark":
				if m.EyesFound && m.DarkEye && review == "" {
					review = Tf("%s の疑い（%s）", T(r.Name), m.Note)
				}
			}
		}
	}
	if review != "" {
		return Verdict{StReview, review}
	}
	return Verdict{StPending, ""}
}

// 生成のネガティブ・ポジティブ
func (p *Project) BuildNegative() string {
	var parts []string
	for _, r := range p.Rules {
		if r.Enabled && r.Negative != "" && !p.ruleHasTrait(&r) { // キャラの特徴を、ネガティブで消さない
			parts = append(parts, r.Negative)
		}
	}
	if p.Negative != "" {
		parts = append(parts, p.Negative)
	}
	return strings.Join(parts, ", ")
}

func (p *Project) RulePositive() string {
	var parts []string
	for _, r := range p.Rules {
		if r.Enabled && r.Positive != "" {
			parts = append(parts, r.Positive)
		}
	}
	return strings.Join(parts, ", ")
}

func sortedKeys(m map[string]float64) []string {
	k := make([]string, 0, len(m))
	for a := range m {
		k = append(k, a)
	}
	sort.Slice(k, func(i, j int) bool { return m[k[i]] > m[k[j]] })
	return k
}

// キャラの特徴になりうるルール（マスターにあれば、除外しない）。裸・下着、瞳の異常は、マスターにあっても除外する
var traitRules = map[string]bool{"animal_ears": true, "no_bangs": true, "big_bust": true, "body_off": true}

// ruleHasTrait: このルールのタグが、マスターの特徴に含まれるか
func (p *Project) ruleHasTrait(r *Rule) bool {
	if !traitRules[r.ID] {
		return false
	}
	for _, t := range p.MasterTraits {
		for _, rt := range r.Tags {
			if strings.EqualFold(t, rt) {
				return true
			}
		}
	}
	return false
}

// MasterTraitsFromTags: マスター画像のタグから、除外ルールに当たるもの（キャラの特徴）を取り出す
func MasterTraitsFromTags(p *Project, tags map[string]float64) []string {
	var out []string
	for i := range p.Rules {
		r := &p.Rules[i]
		if !traitRules[r.ID] || r.Threshold <= 0 {
			continue
		}
		for _, t := range r.Tags {
			v := tags[strings.ReplaceAll(t, " ", "_")]
			if v2 := tags[t]; v2 > v {
				v = v2
			}
			if v >= r.Threshold {
				out = append(out, t)
			}
		}
	}
	sort.Strings(out)
	return out
}
