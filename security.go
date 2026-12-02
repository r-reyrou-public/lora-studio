package main

import (
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 信頼できない入力（他人から受け取ったマスター画像の PNG、プロジェクトのフォルダ、ComfyUI の応答）への備え。
// 方針: 「読んだ値は、データとしてだけ使う」「外のものを実行させない」「範囲を決める」。

// ---------- マスター画像のワークフロー ----------

// 許可するノードの種類（実際のマスター画像で使われているもの）。これ以外は、取り込まない。
// PNG に埋め込まれたワークフローは、そのまま ComfyUI に投入されるため、未知のノード（カスタムノード）が混ざっていると、
// その中のコードが、ComfyUI の上で動く恐れがある。
var allowedNodeClasses = map[string]bool{
	"CheckpointLoaderSimple": true, "UNETLoader": true, "CLIPLoader": true, "VAELoader": true,
	"Lora Loader (LoraManager)": true, "TriggerWord Toggle (LoraManager)": true,
	"PrimitiveStringMultiline": true, "StringConcatenate": true, "CLIPTextEncode": true,
	"ConditioningCombine": true, "ImpactWildcardEncode": true, "PreviewAny": true, "CLIPTextEncodeLumina2": true, "PrimitiveInt": true, "PrimitiveFloat": true, "PrimitiveString": true, "PrimitiveBoolean": true, // ComfyUI 本体のノード
	"ResolutionSelector": true, "EmptySD3LatentImage": true, "KSampler": true, "VAEDecode": true, "SaveImage": true,
}

// 利用者が、自分の責任で足す許可（settings.ini の [security] allow_node_classes）
var extraAllowedClasses = map[string]bool{}

func SetExtraAllowedClasses(list []string) {
	extraAllowedClasses = map[string]bool{}
	for _, c := range list {
		if c = strings.TrimSpace(c); c != "" {
			extraAllowedClasses[c] = true
		}
	}
}

// UnknownNodesError: 許可していない種類のノードが含まれている（利用者が確かめて、許可できるようにするため、種類を持つ）
type UnknownNodesError struct{ Classes []string }

func (e *UnknownNodesError) Error() string {
	return Tf("このマスター画像のワークフローには、許可していないノードが含まれています: %s。他人から受け取った画像のワークフローは、ComfyUI のカスタムノードのコードを動かす恐れがあるため、取り込みません。信頼できる場合は、settings.ini の [security] allow_node_classes に、ノードの種類を書いてください", strings.Join(e.Classes, ", "))
}

// StructureError: 標準の構成（このツールが書き換えるノードの並び）と違う
type StructureError struct{ ID, Label string }

func (e *StructureError) Error() string {
	return Tf("このワークフローは、標準の構成と違います（ノード %s: %s が見つかりません）。ComfyUI で作った、標準のワークフローの画像（または、このツールの「マスター画像を生成する」で作った画像）を使ってください", e.ID, e.Label)
}

const (
	maxGraphNodes    = 200
	maxPromptJSON    = 32 << 20 // 埋め込みプロンプトの最大（32MB）
	maxInputStringKB = 1024     // 1 つの入力の文字列の最大（1MB）
)

func asFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	}
	return 0, false
}

// ValidateMasterGraph: 取り込む前に、ワークフローが安全で、標準の構成か確かめる
func ValidateMasterGraph(cp ComfyPrompt, n NodeMap) error {
	if len(cp) == 0 {
		return Te("ワークフローが空です")
	}
	if len(cp) > maxGraphNodes {
		return Te("ワークフローのノードが多すぎます（%d 個。上限 %d）", len(cp), maxGraphNodes)
	}
	var unknown []string
	for id, nd := range cp {
		cls, _ := nd["class_type"].(string)
		in, okIn := nd["inputs"].(map[string]any)
		if cls == "" || !okIn {
			return Te("ノード %s の形が不正です", id)
		}
		if !allowedNodeClasses[cls] && !extraAllowedClasses[cls] {
			unknown = append(unknown, cls)
		}
		for k, v := range in {
			if s, ok := v.(string); ok && len(s) > maxInputStringKB<<10 {
				return Te("ノード %s の入力 %s が長すぎます", id, k)
			}
		}
		// 数値の範囲（巨大な画像・ステップで、ComfyUI を止めないため）
		check := func(key string, lo, hi float64) error {
			if v, ok := in[key]; ok {
				if f, isNum := asFloat(v); isNum && (f < lo || f > hi) {
					return Te("ノード %s（%s）の %s が範囲外です（%v）", id, cls, key, v)
				}
			}
			return nil
		}
		var err error
		switch cls {
		case "EmptySD3LatentImage":
			for _, c := range []struct {
				k      string
				lo, hi float64
			}{{"width", 16, 4096}, {"height", 16, 4096}, {"batch_size", 1, 4}} {
				if err = check(c.k, c.lo, c.hi); err != nil {
					return err
				}
			}
		case "ResolutionSelector":
			err = check("megapixels", 0.1, 4)
		case "KSampler":
			for _, c := range []struct {
				k      string
				lo, hi float64
			}{{"steps", 1, 200}, {"cfg", 0, 30}, {"denoise", 0, 1}} {
				if err = check(c.k, c.lo, c.hi); err != nil {
					return err
				}
			}
		}
		if err != nil {
			return err
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return &UnknownNodesError{Classes: dedupe(unknown)}
	}
	// 標準の構成に必要なノード
	need := []struct {
		id, label string
		classes   []string
	}{
		{n.Features, "特徴", []string{"PrimitiveStringMultiline"}}, {n.Style, "画風", []string{"PrimitiveStringMultiline"}},
		{n.Rules, "固定語", []string{"PrimitiveStringMultiline"}}, {n.Negative, "ネガティブ", []string{"CLIPTextEncode"}},
		{n.Sampler, "サンプラー", []string{"KSampler"}}, {n.Save, "保存", []string{"SaveImage"}},
		{n.LoraLoad, "LoRA ローダー", []string{"Lora Loader (LoraManager)"}},
	}
	for _, r := range need {
		nd, ok := cp[r.id]
		cls, _ := nd["class_type"].(string)
		if !ok || !contains2(r.classes, cls) {
			return &StructureError{ID: r.id, Label: r.label}
		}
	}
	if nd, ok := cp[n.Ckpt]; ok { // モデルの読み込みは、省略されることがある（UNETLoader など）
		if cls, _ := nd["class_type"].(string); cls != "CheckpointLoaderSimple" && cls != "UNETLoader" {
			return Te("ノード %s は、チェックポイントの読み込みではありません（%s）", n.Ckpt, cls)
		}
	}
	return nil
}

func contains2(a []string, s string) bool {
	for _, x := range a {
		if x == s {
			return true
		}
	}
	return false
}

// ---------- プロジェクトのフォルダ（信頼できない project.json / state.json） ----------

// safeJoin: プロジェクトの中の相対パスを、安全に絶対パスにする（.. や絶対パスで、外に出るものは、断る）
func (w *Workspace) safeJoin(rel string) (string, bool) {
	if rel == "" || strings.ContainsRune(rel, 0) {
		return "", false
	}
	r := filepath.FromSlash(rel)
	if filepath.IsAbs(r) || filepath.VolumeName(r) != "" || strings.HasPrefix(r, `\`) {
		return "", false
	}
	c := filepath.Clean(r)
	if c == ".." || c == "." || strings.HasPrefix(c, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.Join(w.Dir, c), true
}

func plainFileName(s string) bool {
	return s != "" && s == filepath.Base(s) && !strings.ContainsAny(s, `/\:`) && s != "." && s != ".." && !strings.ContainsRune(s, 0)
}

const maxStateImages = 200000

// sanitizeState: 開いたときに、state.json の中の、危険な・壊れた項目を取り除く。除いた数を返す
func (w *Workspace) sanitizeState() int {
	bad := 0
	for k, im := range w.S.Images {
		ok := im != nil && plainFileName(k) && plainFileName(im.File)
		if ok && im.Rel != "" {
			_, ok2 := w.safeJoin(im.Rel)
			// 「stage1/../project.json」のように、先頭だけ合わせて、設定ファイルを指す形も除く（整えてから見る）
			c := filepath.ToSlash(filepath.Clean(filepath.FromSlash(im.Rel)))
			ok = ok2 && c == im.Rel && !strings.Contains(c, ":") && (strings.HasPrefix(c, "stage1/") || strings.HasPrefix(c, "stage2/"))
		}
		if !ok {
			delete(w.S.Images, k)
			bad++
		}
	}
	if len(w.S.Log) > 400 {
		w.S.Log = w.S.Log[len(w.S.Log)-400:]
	}
	if len(w.S.Undo) > 5000 {
		w.S.Undo = w.S.Undo[len(w.S.Undo)-5000:]
	}
	w.S.Order = nil
	return bad
}

var baseModelRe = regexp.MustCompile(`^[A-Za-z0-9][\w.\-]{0,95}/[A-Za-z0-9][\w.\-]{0,95}$`)

const defaultBaseModel = "circlestone-labs/Anima-Base-v1.0-Diffusers"

// harden: プロジェクトの設定の、危険な値を、安全な値にする。警告の一覧を返す。開けない設定は、エラー
func (w *Workspace) harden() ([]string, error) {
	var warn []string
	p := w.P
	if err := ValidateTrigger(p.Trigger); err != nil {
		return nil, Te("project.json のトリガーワードが不正です（%s）。設定ファイルが書き換えられた可能性があります", p.Trigger)
	}
	if ValidateProjectName(p.Name) != nil {
		p.Name = filepath.Base(w.Dir)
		if ValidateProjectName(p.Name) != nil {
			p.Name = "project"
		}
		warn = append(warn, Tf("プロジェクト名が不正だったため、フォルダ名に直しました"))
	}
	if p.Master != "" && !plainFileName(p.Master) {
		p.Master = ""
		warn = append(warn, Tf("マスター画像の指定が不正だったため、外しました"))
	}
	// 学習のベースモデル: 既定、または「所有者/名前」の形、または存在する自分のフォルダだけ
	bm := strings.TrimSpace(p.Train.BaseModel)
	switch {
	case bm == "":
		p.Train.BaseModel = defaultBaseModel
	case baseModelRe.MatchString(bm):
		if bm != defaultBaseModel {
			warn = append(warn, Tf("学習のベースモデルが、既定と違います（%s）。信頼できるものだけを使ってください（学習のときに、そこからモデルを読み込みます）", bm))
		}
	default:
		if st, err := os.Stat(bm); err == nil && st.IsDir() && filepath.IsAbs(bm) {
			warn = append(warn, Tf("学習のベースモデルが、ローカルのフォルダです（%s）", bm))
		} else {
			p.Train.BaseModel = defaultBaseModel
			warn = append(warn, Tf("学習のベースモデルの指定が不正だったため、既定に戻しました"))
		}
	}
	switch p.Train.Backend {
	case "", "local", "colab":
	default:
		p.Train.Backend = "local"
		warn = append(warn, Tf("学習の実行先の指定が不正だったため、ローカルに戻しました"))
	}
	if !AllowedModelArch(p.Train.ModelArch) {
		p.Train.ModelArch = "anima"
		warn = append(warn, Tf("学習モデルのアーキテクチャ指定が不正だったため、anima に戻しました"))
	}
	if p.Train.ModelPreset != "" {
		if _, ok := FindTrainModelPreset(p.Train.ModelPreset); !ok {
			p.Train.ModelPreset = "custom"
		}
	}
	switch p.Train.ColabGPU {
	case "", "T4", "L4", "A100", "H100", "CPU":
	default:
		p.Train.ColabGPU = "L4"
	}
	switch p.Train.ColabShape {
	case "", "SHAPE_STANDARD", "SHAPE_HIGHMEM":
	default:
		p.Train.ColabShape = "SHAPE_STANDARD"
	}
	// 実行するプログラムの場所（ai-toolkit の python）と、通信先は、プロジェクトのファイルからは受け取らない。
	// 設定（settings.ini）にあれば、そちらを使う。受け取ったプロジェクトに、別のプログラムを指定されても、動かさないため
	g := pathDefaults
	replace := func(cur *string, glob, label string) {
		if glob != "" && *cur != glob {
			if *cur != "" {
				warn = append(warn, Tf("%s は、プロジェクトの値ではなく、設定の値を使います", label))
			}
			*cur = glob
		}
	}
	replace(&p.AiToolkit, g.AiToolkit, "ai-toolkit の場所")
	replace(&p.ComfyDir, g.ComfyDir, "ComfyUI のフォルダ")
	if g.ComfyURL != "" && p.ComfyURL != g.ComfyURL {
		if p.ComfyURL != "" {
			warn = append(warn, Tf("ComfyUI の URL は、プロジェクトの値ではなく、設定の値を使います"))
		}
		p.ComfyURL = g.ComfyURL
	}
	if u, err := url.Parse(p.ComfyURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		p.ComfyURL = "http://127.0.0.1:8188"
		warn = append(warn, Tf("ComfyUI の URL が不正だったため、既定に戻しました"))
	}
	// 数と長さの上限（巨大な一覧で、画面が固まらないように）
	capList := func(n *int, max int, what string) {
		if *n > max {
			warn = append(warn, Tf("%s が多すぎるため、先頭の %d 件だけを使います", what, max))
			*n = max
		}
	}
	n := len(p.Outfits)
	capList(&n, 200, "衣装")
	p.Outfits = p.Outfits[:n]
	n = len(p.Rules)
	capList(&n, 500, "除外ルール")
	p.Rules = p.Rules[:n]
	n = len(p.Gen.Loras)
	capList(&n, 50, "LoRA")
	p.Gen.Loras = p.Gen.Loras[:n]
	n = len(p.Gen.HairStyles)
	capList(&n, 200, "髪型")
	p.Gen.HairStyles = p.Gen.HairStyles[:n]
	n = len(p.Gen.Backgrounds)
	capList(&n, 500, "背景")
	p.Gen.Backgrounds = p.Gen.Backgrounds[:n]
	n = len(p.Gen.Poses)
	capList(&n, 500, "ポーズ")
	p.Gen.Poses = p.Gen.Poses[:n]
	cut := func(s *string, max int) {
		if len(*s) > max {
			*s = (*s)[:max]
		}
	}
	for i := range p.Outfits {
		cut(&p.Outfits[i].Prompt, 100_000)
		cut(&p.Outfits[i].Name, 200)
	}
	for _, s := range []*string{&p.Style, &p.Negative, &p.CharPrompt, &p.Features.HairColor, &p.Features.HairStyle, &p.Features.Eyes, &p.Features.Body, &p.Features.Face, &p.Features.Skin, &p.Features.Free} {
		cut(s, 100_000)
	}
	// ノードの対応表: 数字の文字列だけ
	for _, id := range []*string{&p.Nodes.Features, &p.Nodes.Style, &p.Nodes.Rules, &p.Nodes.Negative, &p.Nodes.Sampler, &p.Nodes.Save, &p.Nodes.LoraLoad, &p.Nodes.Ckpt} {
		if _, err := strconv.Atoi(*id); err != nil {
			*id = ""
		}
	}
	if p.Nodes == (NodeMap{}) || p.Nodes.Features == "" {
		p.Nodes = DefaultNodes()
	}
	return warn, nil
}

// ---------- 学習の前の点検（途中で止まる原因を、前もって取り除く） ----------

// ValidateDataset: 学習に使う画像とキャプションを、学習の前に点検する（壊れた画像が 1 枚あるだけで、学習が途中で止まることがある）
func (w *Workspace) ValidateDataset(files []string) error {
	if len(files) < 5 {
		return Te("学習に使う画像が少なすぎます（%d 枚）。5 枚以上にしてください", len(files))
	}
	for _, f := range files {
		base := filepath.Base(f)
		st, err := os.Stat(f)
		if err != nil || st.Size() == 0 {
			return Te("画像を読めません・空です: %s", base)
		}
		if err := checkImageSize(f); err != nil {
			return Te("画像に問題があります（%s）: %s", base, err.Error())
		}
		if err := fullDecodeCheck(f); err != nil { // 途中で切れた画像などは、学習の途中で止まる原因になる
			return Te("画像に問題があります（%s）: %s", base, err.Error())
		}
		w.mu.Lock()
		im := w.S.Images[base]
		cap := ""
		if im != nil {
			cap = im.Caption
		}
		w.mu.Unlock()
		if strings.TrimSpace(cap) == "" || len(cap) > 4000 || strings.ContainsRune(cap, 0) {
			return Te("キャプションが空、または長すぎます: %s", base)
		}
	}
	return nil
}

// 空きディスク・空き VRAM
func trainingResourceCheck(dir string) error {
	if gb := freeDiskGB(dir); gb >= 0 && gb < 15 {
		return Te("空きディスクが足りません（%.0f GB）。学習には、15 GB 以上が要ります", gb)
	}
	c := exec.Command("nvidia-smi", "--query-gpu=memory.free", "--format=csv,noheader,nounits")
	hideWindow(c)
	if out, err := c.Output(); err == nil {
		if mb, err := strconv.Atoi(strings.TrimSpace(strings.Split(string(out), "\n")[0])); err == nil && mb < 7000 {
			return Te("GPU の空きメモリが足りません（%d MB）。ComfyUI や、ほかの GPU を使うものを閉じてください", mb)
		}
	}
	return nil
}

// ArchiveOldOutput: 同じ名前の学習の出力が残っていると、ai-toolkit が、その続きとして扱って、すぐ終わってしまう。
// 古い出力は、別の名前に移してから始める
func (w *Workspace) ArchiveOldOutput(name string) (string, error) {
	dir := filepath.Join(w.path("loras", "_train"), name)
	ents, err := os.ReadDir(dir)
	if err != nil || len(ents) == 0 {
		return "", nil
	}
	dst := dir + "_old_" + time.Now().Format("20060102_150405")
	if err := os.Rename(dir, dst); err != nil {
		return "", Te("以前の学習の出力を、退避できません: %s", err.Error())
	}
	return dst, nil
}

// TrainLogStale: ログが、最後に更新されてからの時間（動いているのに、長く更新がなければ、止まっている可能性）
func TrainLogStale(logPath string) time.Duration {
	st, err := os.Stat(logPath)
	if err != nil {
		return 0
	}
	return time.Since(st.ModTime())
}

// fullDecodeCheck: 画像を最後まで読めるか（切れた・壊れた画像を、前もって見つける）
func fullDecodeCheck(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, _, err = image.Decode(f)
	return err
}
