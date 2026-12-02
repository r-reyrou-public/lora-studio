package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ---------- PNG に埋め込まれた ComfyUI プロンプトの取り出し ----------

type ComfyPrompt map[string]map[string]any // node id → {class_type, inputs}

func ExtractPrompt(path string) (ComfyPrompt, error) {
	t, err := ReadPNGText(path)
	if err != nil {
		return nil, err
	}
	raw, ok := t["prompt"]
	if !ok {
		return nil, Te("この画像には ComfyUI のプロンプトが埋め込まれていません。ComfyUI で再現生成した画像を、マスターに指定してください")
	}
	if len(raw) > maxPromptJSON {
		return nil, Te("埋め込みのプロンプトが大きすぎます（%d MB）", len(raw)>>20)
	}
	var p ComfyPrompt
	if err := json.Unmarshal([]byte(fixPythonJSON(raw)), &p); err != nil {
		return nil, err
	}
	return p, nil
}

func (p ComfyPrompt) Clone() ComfyPrompt {
	b, _ := json.Marshal(p)
	var o ComfyPrompt
	_ = json.Unmarshal(b, &o)
	return o
}

func (p ComfyPrompt) inputs(id string) map[string]any {
	if n, ok := p[id]; ok {
		if in, ok := n["inputs"].(map[string]any); ok {
			return in
		}
	}
	return nil
}

func (p ComfyPrompt) GetString(id, key string) string {
	if in := p.inputs(id); in != nil {
		if s, ok := in[key].(string); ok {
			return s
		}
	}
	return ""
}

func (p ComfyPrompt) Set(id, key string, v any) {
	if in := p.inputs(id); in != nil {
		in[key] = v
	}
}

// マスターから、特徴・画風・ネガティブ・LoRA・生成条件を拾う
type MasterInfo struct {
	Features, Style, Negative string
	Checkpoint                string
	Steps                     int
	CFG                       float64
	Loras                     []LoraSel
}

func ReadMasterInfo(cp ComfyPrompt, n NodeMap) MasterInfo {
	mi := MasterInfo{
		Features:   cp.GetString(n.Features, "value"),
		Style:      cp.GetString(n.Style, "value"),
		Negative:   cp.GetString(n.Negative, "text"),
		Checkpoint: cp.GetString(n.Ckpt, "ckpt_name"),
	}
	if in := cp.inputs(n.Sampler); in != nil {
		if f, ok := in["steps"].(float64); ok {
			mi.Steps = int(f)
		}
		if f, ok := in["cfg"].(float64); ok {
			mi.CFG = f
		}
	}
	if in := cp.inputs(n.LoraLoad); in != nil {
		var arr []any
		switch v := in["loras"].(type) {
		case []any:
			arr = v
		case map[string]any:
			arr, _ = v["__value__"].([]any)
		}
		for _, a := range arr {
			if m, ok := a.(map[string]any); ok {
				name, _ := m["name"].(string)
				st := anyToFloat(m["strength"]) // 数値でも、文字列（"0.50"）でも読む
				act, _ := m["active"].(bool)
				if name != "" && act {
					mi.Loras = append(mi.Loras, LoraSel{Name: name, Strength: st})
				}
			}
		}
	}
	return mi
}

// ---------- API ----------

type Comfy struct {
	Base   string
	Client *http.Client
}

func NewComfy(base string) *Comfy {
	return &Comfy{Base: strings.TrimRight(base, "/"), Client: &http.Client{Timeout: 30 * time.Second}}
}

func (c *Comfy) getJSON(path string, v any) error {
	r, err := c.Client.Get(c.Base + path)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
		return Te("%s: %d %s", path, r.StatusCode, string(b))
	}
	return json.NewDecoder(io.LimitReader(r.Body, maxAPIResponse)).Decode(v)
}

func (c *Comfy) postJSON(path string, body any, v any) error {
	b, _ := json.Marshal(body)
	r, err := c.Client.Post(c.Base+path, "application/json", bytes.NewReader(b))
	if err != nil {
		return err
	}
	defer r.Body.Close()
	rb, _ := io.ReadAll(io.LimitReader(r.Body, maxAPIResponse))
	if r.StatusCode != 200 {
		return Te("%s: %d %s", path, r.StatusCode, string(rb))
	}
	if v != nil {
		return json.Unmarshal(rb, v)
	}
	return nil
}

func (c *Comfy) Alive() bool {
	var v map[string]any
	return c.getJSON("/system_stats", &v) == nil
}

func (c *Comfy) Submit(p ComfyPrompt) (string, error) {
	var resp struct {
		PromptID   string         `json:"prompt_id"`
		NodeErrors map[string]any `json:"node_errors"`
	}
	if err := c.postJSON("/prompt", map[string]any{"prompt": p}, &resp); err != nil {
		return "", err
	}
	if len(resp.NodeErrors) > 0 {
		return "", Te("node_errors: %v", resp.NodeErrors)
	}
	if resp.PromptID == "" { // 空のまま進むと、履歴の全件を取りに行き、いつまでも待つ
		return "", Te("ComfyUI がジョブの番号を返しませんでした")
	}
	return resp.PromptID, nil
}

type QueueInfo struct{ Running, Pending int }

func (c *Comfy) Queue() (QueueInfo, error) {
	var q struct {
		R []any `json:"queue_running"`
		P []any `json:"queue_pending"`
	}
	if err := c.getJSON("/queue", &q); err != nil {
		return QueueInfo{}, err
	}
	return QueueInfo{len(q.R), len(q.P)}, nil
}

type OutImage struct{ Filename, Subfolder, Type string }

// History: 完了していれば画像の一覧を返す
func (c *Comfy) History(id string) (done bool, imgs []OutImage, err error) {
	var h map[string]struct {
		Outputs map[string]struct {
			Images []struct {
				Filename  string `json:"filename"`
				Subfolder string `json:"subfolder"`
				Type      string `json:"type"`
			} `json:"images"`
		} `json:"outputs"`
		Status struct {
			Completed bool   `json:"completed"`
			StatusStr string `json:"status_str"`
		} `json:"status"`
	}
	if err = c.getJSON("/history/"+id, &h); err != nil {
		return
	}
	e, ok := h[id]
	if !ok {
		return false, nil, nil
	}
	if e.Status.StatusStr == "error" {
		return true, nil, Te("ComfyUI がエラーを返しました")
	}
	// 保存された画像（type=output）を先に。プレビュー用の一時画像（temp）は、保存の画像が無いときだけ
	ids := make([]string, 0, len(e.Outputs))
	for id := range e.Outputs {
		ids = append(ids, id)
	}
	sort.Strings(ids) // map の順番は、毎回違う
	var temps []OutImage
	for _, id := range ids {
		for _, im := range e.Outputs[id].Images {
			if im.Type == "temp" {
				temps = append(temps, OutImage{im.Filename, im.Subfolder, im.Type})
			} else {
				imgs = append(imgs, OutImage{im.Filename, im.Subfolder, im.Type})
			}
		}
	}
	if len(imgs) == 0 {
		imgs = temps
	}
	return e.Status.Completed || len(imgs) > 0, imgs, nil
}

// Cancel: 投入したジョブを取り消す（待ちなら、キューから消す。自分のジョブが実行中なら、中断する。
// 別のジョブが実行中のときは、中断しない）
func (c *Comfy) Cancel(id string) {
	if id == "" {
		return
	}
	var q struct {
		R [][]any `json:"queue_running"`
	}
	running := false
	if c.getJSON("/queue", &q) == nil {
		for _, it := range q.R {
			if len(it) > 1 {
				if s, _ := it[1].(string); s == id {
					running = true
				}
			}
		}
	}
	_ = c.postJSON("/queue", map[string]any{"delete": []string{id}}, nil)
	if running {
		_ = c.postJSON("/interrupt", map[string]any{}, nil)
	}
}

func (c *Comfy) Free() error {
	return c.postJSON("/free", map[string]any{"unload_models": true, "free_memory": true}, nil)
}

// 利用できるファイル名の一覧（チェックポイント・LoRA）と、ノードの有無
func (c *Comfy) ObjectInfo(class string) (map[string]any, error) {
	var v map[string]any
	err := c.getJSON("/object_info/"+url.PathEscape(class), &v)
	return v, err
}

func (c *Comfy) HasNode(class string) bool {
	v, err := c.ObjectInfo(class)
	if err != nil {
		return false
	}
	_, ok := v[class]
	return ok
}

func (c *Comfy) Checkpoints() []string {
	v, err := c.ObjectInfo("CheckpointLoaderSimple")
	if err != nil {
		return nil
	}
	return firstEnum(v, "CheckpointLoaderSimple", "ckpt_name")
}

func firstEnum(v map[string]any, class, key string) []string {
	n, _ := v[class].(map[string]any)
	in, _ := n["input"].(map[string]any)
	req, _ := in["required"].(map[string]any)
	f, _ := req[key].([]any)
	if len(f) == 0 {
		return nil
	}
	arr, _ := f[0].([]any)
	var out []string
	for _, a := range arr {
		if s, ok := a.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// ---------- 生成リクエストの組み立て ----------

type GenJob struct {
	Outfit      string // 衣装の名前
	OutfitText  string // 衣装プロンプト全文
	Pose        string
	Background  string
	Seed        int
	Prefix      string // 出力のファイル名の接頭語
	Loras       []LoraSel
	HairStyle   string // 髪型のバリエーション（空なら、プロジェクトの髪型）
	RawPositive string // 指定があれば、ポジティブをこの文だけにする（検証用）
}

func loraEntry(l LoraSel) map[string]any {
	return map[string]any{"name": l.Name, "strength": l.Strength, "active": true, "expanded": false,
		"clipStrength": l.Strength, "selected": false, "locked": false}
}

// BuildPrompt: マスターのワークフローに、差し込み口①〜⑥を入れる
func BuildPrompt(master ComfyPrompt, p *Project, j GenJob) ComfyPrompt {
	q := master.Clone()
	n := p.Nodes
	feat := p.Features.PromptTagsWithStyle(j.HairStyle)
	parts := []string{p.Trigger, "1girl, solo"}
	if feat != "" {
		parts = append(parts, feat)
	}
	if p.Style != "" {
		parts = append(parts, p.Style)
	}
	if j.OutfitText != "" {
		parts = append(parts, j.OutfitText)
	}
	if j.Pose != "" {
		parts = append(parts, j.Pose)
	}
	if j.Background != "" {
		parts = append(parts, j.Background)
	}
	if rp := p.RulePositive(); rp != "" {
		parts = append(parts, rp)
	}
	positive := strings.Join(parts, ", ")
	if j.RawPositive != "" {
		positive = j.RawPositive
	}
	q.Set(n.Features, "value", positive)
	q.Set(n.Style, "value", "")
	q.Set(n.Rules, "value", "")
	neg := p.BuildNegative()
	if j.RawPositive != "" {
		// 検証では、LoraManager のトリガーワード（登録した語）の自動挿入も止める。止めないと、登録した髪色・瞳のタグが、
		// 自動で入って、LoRA 自身の力を測れない（実際の使い方では、これが効く）
		neutralizeTriggerWords(q)
		// 検証: LoRA 自身が、髪色・瞳を保てるかを見るため、除外ルールのネガティブ（髪色や耳を抑える語）は入れない。
		// 実際の使い方（マスターのネガティブだけ）に合わせ、露出の語だけを足す
		neg = "(nude:1.8), (nipples:1.8), (topless:1.8), (bottomless:1.6)"
	}
	old := master.GetString(n.Negative, "text")
	if neg != "" {
		// プロジェクトのネガティブが、マスターのネガティブと同じものなら、二重に入れない（重みが倍になる）
		if old != "" && !strings.Contains(neg, strings.TrimSpace(old)) {
			neg += ",\n" + old
		}
		q.Set(n.Negative, "text", neg)
	}
	loras := j.Loras
	if loras == nil {
		loras = p.Gen.Loras
	}
	var arr []any
	var txt []string
	for _, l := range loras {
		arr = append(arr, loraEntry(l))
		txt = append(txt, Tf("<lora:%s:%.2f>", l.Name, l.Strength))
	}
	q.Set(n.LoraLoad, "loras", map[string]any{"__value__": arr})
	q.Set(n.LoraLoad, "text", strings.Join(txt, " "))
	q.Set(n.Sampler, "seed", j.Seed)
	if p.Gen.Steps > 0 {
		q.Set(n.Sampler, "steps", p.Gen.Steps)
	}
	if p.Gen.CFG > 0 {
		q.Set(n.Sampler, "cfg", p.Gen.CFG)
	}
	if p.Gen.Checkpoint != "" {
		q.Set(n.Ckpt, "ckpt_name", p.Gen.Checkpoint)
	}
	q.Set(n.Save, "filename_prefix", j.Prefix)
	return q
}

// 特徴（グループのスイッチに従う）。生成プロンプト用は強調付き。
func (f Features) PromptTags() string { return f.PromptTagsWithStyle("") }

// PromptTagsWithStyle: 髪型を、指定のものに入れ替えた特徴（空なら、そのまま）
func (f Features) PromptTagsWithStyle(style string) string {
	if style != "" {
		f.HairStyle = style
	}
	var a []string
	if f.HairColor != "" {
		a = append(a, f.HairColor)
	}
	if f.HairStyle != "" {
		a = append(a, f.HairStyle)
	}
	if f.Eyes != "" {
		a = append(a, f.Eyes)
	}
	if f.Body != "" {
		a = append(a, f.Body)
	}
	if f.Face != "" {
		a = append(a, f.Face)
	}
	if f.Skin != "" {
		a = append(a, f.Skin)
	}
	if f.Free != "" {
		a = append(a, f.Free)
	}
	return strings.Join(a, ", ")
}

func anyToFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f
	}
	return 0
}

// fixPythonJSON: ComfyUI（Python）が書く JSON には、NaN / Infinity / -Infinity が入っていることがある。
// これは正式な JSON ではなく、Go では「invalid character 'N' looking for beginning of value」になる。
// 文字列の外にあるこれらの語だけを、null に置き換える。
func fixPythonJSON(s string) string {
	if !strings.Contains(s, "NaN") && !strings.Contains(s, "Infinity") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	inStr, esc := false, false
	for i := 0; i < len(s); {
		c := s[i]
		if inStr {
			b.WriteByte(c)
			if esc {
				esc = false
			} else if c == 92 { // バックスラッシュ
				esc = true
			} else if c == '"' {
				inStr = false
			}
			i++
			continue
		}
		switch {
		case c == '"':
			inStr = true
			b.WriteByte(c)
			i++
		case strings.HasPrefix(s[i:], "NaN"):
			b.WriteString("null")
			i += 3
		case strings.HasPrefix(s[i:], "-Infinity"):
			b.WriteString("null")
			i += 9
		case strings.HasPrefix(s[i:], "Infinity"):
			b.WriteString("null")
			i += 8
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}

// neutralizeTriggerWords: TriggerWord Toggle（LoraManager）の出力を文字列として読むエンコーダーの入力を、空にする
func neutralizeTriggerWords(q ComfyPrompt) {
	for id, nd := range q {
		if nd["class_type"] != "CLIPTextEncode" {
			continue
		}
		in, _ := nd["inputs"].(map[string]any)
		link, ok := in["text"].([]any)
		if !ok || len(link) < 1 {
			continue
		}
		src, _ := link[0].(string)
		if sn, ok := q[src]; ok && sn["class_type"] == "TriggerWord Toggle (LoraManager)" {
			q[id]["inputs"].(map[string]any)["text"] = ""
		}
	}
}
