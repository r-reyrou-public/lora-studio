package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// ---------- 設定（project.json） ----------

type LoraSel struct {
	Name     string  `json:"name"` // 例: MyStyleLora / Anima/my_char_anima_000002500
	Strength float64 `json:"strength"`
}

type NodeMap struct {
	Features string `json:"features"` // 特徴＋衣装を入れるテキストノード
	Style    string `json:"style"`    // 画風
	Rules    string `json:"rules"`    // 体型などの固定語（空にする）
	Negative string `json:"negative"`
	Sampler  string `json:"sampler"`
	Save     string `json:"save"`
	LoraLoad string `json:"lora_loader"`
	Ckpt     string `json:"checkpoint"`
}

type Outfit struct {
	Name   string `json:"name"`
	Prompt string `json:"prompt"` // 貼り付けた衣装プロンプトの全文
	Weight int    `json:"weight"` // 生成の回数の目安（派生の数）
	Active bool   `json:"active"`
}

type GenSettings struct {
	Checkpoint   string    `json:"checkpoint"`
	Steps        int       `json:"steps"`
	CFG          float64   `json:"cfg"`
	Loras        []LoraSel `json:"loras"`
	SeedBase     int       `json:"seed_base"`
	HairStyles   []string  `json:"hair_styles"`    // 髪型のバリエーション（衣装入りの生成で、ランダムに使う）
	BaseStylePct int       `json:"base_style_pct"` // 元の髪型（バリエーションなし）の割合（%）
	Backgrounds  []string  `json:"backgrounds"`
	Poses        []string  `json:"poses"`
	Expressions  []string  `json:"expressions"`
}

type TrainSettings struct {
	Stage1Steps  int     `json:"stage1_steps"`
	Stage2Steps  int     `json:"stage2_steps"`
	SaveEvery    int     `json:"save_every"` // 0=最終のみ
	LR           float64 `json:"lr"`
	Rank         int     `json:"rank"`
	Alpha        int     `json:"alpha"`
	Resolution   []int   `json:"resolution"`
	Repeats      int     `json:"repeats"`
	BaseModel    string  `json:"base_model"`
	Blocks       int     `json:"blocks"`                  // 学習の土台の、DiT のブロック数（0 なら、ベースモデルから決める。Anima-Base = 28）
	TargetBlocks int     `json:"target_blocks,omitempty"` // 利用予定の生成モデルに合わせて自動決定した LoRA 出力の目標ブロック数
	Backend      string  `json:"backend,omitempty"`       // local / colab
	ModelPreset  string  `json:"model_preset,omitempty"`  // 選択した学習モデルプリセット ID
	ModelArch    string  `json:"model_arch,omitempty"`    // anima / flux / sdxl / qwen_image
	ColabGPU     string  `json:"colab_gpu,omitempty"`     // T4 / L4 / A100 / H100 / CPU
	ColabShape   string  `json:"colab_shape,omitempty"`   // SHAPE_STANDARD / SHAPE_HIGHMEM
}

type Features struct {
	HairColor string `json:"hair_color"`     // 髪の色（固定したい特徴。キャプションには書かず、トリガーに吸収させる）
	HairStyle string `json:"hair_style"`     // 髪型（変えたい特徴。キャプションに書く）
	Hair      string `json:"hair,omitempty"` // 旧形式（読み込み時に、髪色と髪型へ分ける）
	Eyes      string `json:"eyes"`
	Body      string `json:"body"`
	Face      string `json:"face"`
	Skin      string `json:"skin"`
	Free      string `json:"free"`
	// 特徴ごとに、キャプションへ入れるか
	UseHairColor bool `json:"use_hair_color"`
	UseHairStyle bool `json:"use_hair_style"`
	UseHair      bool `json:"use_hair,omitempty"` // 旧形式
	UseEyes      bool `json:"use_eyes"`
	UseBody      bool `json:"use_body"`
	UseFace      bool `json:"use_face"`
	UseSkin      bool `json:"use_skin"`
	UseFree      bool `json:"use_free"`
}

type Project struct {
	Name     string   `json:"name"`
	Trigger  string   `json:"trigger"`
	Features Features `json:"features"`
	Style    string   `json:"style"`
	Negative string   `json:"negative"` // マスター由来のネガティブ
	// 髪色（インナーカラー判定の基準）と瞳の色相(度)
	HairHue               string        `json:"hair_color"`              // black / brown ... （判定は明るさ中心）
	MasterTraits          []string      `json:"master_traits,omitempty"` // マスター画像そのものにある、除外ルールのタグ（キャラの特徴として、除外しない）
	EyeHue                float64       `json:"eye_hue"`                 // 0〜360
	Rules                 []Rule        `json:"rules"`
	Outfits               []Outfit      `json:"outfits"`
	Gen                   GenSettings   `json:"gen"`
	Train                 TrainSettings `json:"train"`
	Nodes                 NodeMap       `json:"nodes"`
	Target                int           `json:"target"`                       // 最低枚数
	MaxOutfitPct          int           `json:"max_outfit_pct"`               // 1つの衣装の上限（%）
	BaseLora              string        `json:"base_lora"`                    // 既存の土台 LoRA（空なら1段階目で作る）
	Stage1AutoAccept      bool          `json:"stage1_auto_accept,omitempty"` // 土台の画像を、目視選別を通さず採用する（既定 false = 目視選別する）
	Master                string        `json:"master"`                       // master\ 内のファイル名
	ComfyURL              string        `json:"comfy_url"`
	ComfyDir              string        `json:"comfy_dir"`
	AiToolkit             string        `json:"ai_toolkit"`
	TaggerThreshold       float64       `json:"tagger_threshold"`
	TaggerGPU             bool          `json:"tagger_gpu"`
	Thresholds            Thresholds    `json:"thresholds"`
	MasterGen             MasterGen     `json:"master_gen"`
	TriggerRegister       string        `json:"trigger_register"`                   // LoraManager に登録する語: trigger（トリガーのみ）/ with_fixed（トリガー＋髪色・瞳を、1 つの項目で）
	AllowBlockMismatch    bool          `json:"allow_block_mismatch"`               // 対応づけのノードを使うため、ブロック数の警告を出さない
	DisableAutoBlockMatch bool          `json:"disable_auto_block_match,omitempty"` // ブロック数が一致するチェックポイントの自動選択を無効にする（既定 false = 自動選択 ON）
	TargetGenCheckpoint   string        `json:"target_gen_checkpoint,omitempty"`    // 利用予定の生成モデル（チェックポイント相対パス）
	TargetGenBlocks       int           `json:"target_gen_blocks,omitempty"`        // 利用予定の生成モデルから読み取った構造ブロック数
	CharPrompt            string        `json:"char_prompt"`                        // キャラクターのプロンプト（まとめて入力）
	CharPromptSplit       string        `json:"char_prompt_split"`                  // 最後にグループへ振り分けた時点の内容
}

// 実績のあるしきい値（設計書 5.1）
type Thresholds struct {
	EyeHueDiff   float64 `json:"eye_hue_diff"`
	EyeSatDiff   float64 `json:"eye_sat_diff"`
	EyeValDiff   float64 `json:"eye_val_diff"`
	EyeDarkOne   float64 `json:"eye_dark_one"`
	EyeDarkAvg   float64 `json:"eye_dark_avg"`
	EyeSizeRatio float64 `json:"eye_size_ratio"`
	InnerFrac    float64 `json:"inner_frac"` // 髪の周辺の高彩度画素の割合
}

func DefaultThresholds() Thresholds {
	// 瞳の暗さは、この測定方法では指標にならなかったため 0（無効）。タグ判定で補う
	return Thresholds{EyeHueDiff: 10, EyeSatDiff: 0.25, EyeValDiff: 0.35, EyeDarkOne: 0, EyeDarkAvg: 0, EyeSizeRatio: 3.0, InnerFrac: 0.009}
}

func DefaultNodes() NodeMap {
	return NodeMap{Features: "7", Style: "41", Rules: "42", Negative: "40", Sampler: "13", Save: "2", LoraLoad: "25", Ckpt: "3"}
}

func NewProject(name, trigger string) *Project {
	p := &Project{
		Name: name, Trigger: trigger,
		Style: "anime illustration, polished digital painting, highly detailed, crisp thin lineart, soft cel shading, glossy skin",
		// 既定: 固定したい特徴（髪色・瞳）は、キャプションに書かず、トリガーに吸収させる。変えたい特徴（髪型）は、書く
		Features:        Features{UseHairStyle: true},
		TriggerRegister: "with_fixed",
		Rules:           DefaultRules(), Nodes: DefaultNodes(), Thresholds: DefaultThresholds(),
		Target: 50, MaxOutfitPct: 30,
		ComfyURL: pathDefaults.ComfyURL, ComfyDir: pathDefaults.ComfyDir,
		AiToolkit: pathDefaults.AiToolkit, TaggerThreshold: 0.35,
		Gen: GenSettings{Steps: 30, CFG: 4.8, SeedBase: 9100,
			HairStyles:   []string{"ponytail", "twintails", "short hair, bob cut", "side braid", "hair bun", "half updo"},
			BaseStylePct: 40,
			Backgrounds:  []string{"simple white background", "simple pale pink background", "simple light blue background", "simple beige background", "simple cream background", "simple grey background", "simple light purple background"},
			Poses:        []string{"standing, smiling", "standing, hand on hip, smiling", "sitting, smiling", "upper body, smiling, looking at viewer", "standing, hands together, smiling", "leaning forward, smiling"},
		},
		Train: TrainSettings{
			Stage1Steps: 1000, Stage2Steps: 2500, SaveEvery: 1000, LR: 2e-4, Rank: 16, Alpha: 8,
			Resolution: []int{896, 1024}, Repeats: 10, BaseModel: "circlestone-labs/Anima-Base-v1.0-Diffusers",
			Backend: "local", ModelPreset: "anima_base", ModelArch: "anima", ColabGPU: "L4", ColabShape: "SHAPE_STANDARD",
		},
	}
	return p
}

// ---------- 進捗（state.json） ----------

const (
	StAccepted     = "accepted"
	StRejected     = "rejected"      // 目視で除外
	StAutoRejected = "auto_rejected" // 自動除外（戻せる）
	StReview       = "review"        // 要確認（優先表示）
	StPending      = "pending"       // 未判定
	StDeleted      = "deleted"       // 削除済み（画像は消した。同じ画像を取り込み直さないよう、記録だけ残す）
)

type ImgState struct {
	File      string             `json:"file"`
	Outfit    string             `json:"outfit"`
	Status    string             `json:"status"`
	Rule      string             `json:"rule,omitempty"` // 自動除外・要確認の理由（除外一覧のみで使う）
	Tags      map[string]float64 `json:"tags,omitempty"`
	Caption   string             `json:"caption,omitempty"`
	Stage     int                `json:"stage"` // 1=土台 2=本学習
	Rel       string             `json:"rel"`   // プロジェクトからの相対パス（フォルダ間を移動する）
	Measure   string             `json:"measure,omitempty"`
	Seed      int                `json:"seed"`
	HairStyle string             `json:"hair_style,omitempty"` // 生成のときに使った髪型のバリエーション（キャプションに使う）
}

type State struct {
	Stage      string               `json:"stage"` // master / gen1 / train1 / gen2 / filter / review / train2 / done
	Images     map[string]*ImgState `json:"images"`
	Order      []string             `json:"order"`
	Cursor     int                  `json:"cursor"`
	Undo       []string             `json:"undo"`
	Saved      []string             `json:"saved"`
	Gen2Count  int                  `json:"gen2_count"`
	TrainName1 string               `json:"train_name1"`
	TrainName2 string               `json:"train_name2"`
	Log        []string             `json:"-"`
}

type Workspace struct {
	VerifyCkpt string // 検証に使うチェックポイント（保存しない。空ならプロジェクトの）
	lastBak    time.Time
	LoadWarn   string // 開くときに起きた、注意すべきこと（壊れたファイルの退避など）
	cache      map[string]cacheItem
	mu         sync.Mutex
	Dir        string
	P          *Project
	S          *State
}

var nameRe = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

func ValidateTrigger(t string) error {
	if t == "" {
		return Te("トリガーワードが空です")
	}
	if !nameRe.MatchString(t) {
		return Te("トリガーワードは英数字とアンダースコアだけです（スペース・カンマ・記号は使えません）")
	}
	return nil
}

func (w *Workspace) path(parts ...string) string {
	return filepath.Join(append([]string{w.Dir}, parts...)...)
}

func (w *Workspace) Ensure() error {
	for _, d := range []string{"master", "stage1", "stage2/generated", "stage2/accepted", "stage2/rejected_auto", "stage2/rejected_manual", "loras", "logs"} {
		if err := os.MkdirAll(w.path(filepath.FromSlash(d)), 0o755); err != nil {
			return err
		}
	}
	return nil
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil { // 停電・強制終了で、0 バイトのファイルが残らないように、ディスクへ書き切ってから置き換える
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

func (w *Workspace) Save() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.P.sanitizeFloats() // NaN・無限大は JSON にできず、保存が毎回失敗してしまう
	// 5 分に 1 回、直前の state.json を state.json.bak に控える（壊れたときの復元用）
	if time.Since(w.lastBak) > 5*time.Minute {
		if fileOK(w.path("state.json")) {
			_ = copyFile(w.path("state.json"), w.path("state.json.bak"))
		}
		if fileOK(w.path("project.json")) {
			_ = copyFile(w.path("project.json"), w.path("project.json.bak"))
		}
		w.lastBak = time.Now()
	}
	if err := writeJSON(w.path("project.json"), w.P); err != nil {
		return err
	}
	return writeJSON(w.path("state.json"), w.S)
}

func CreateWorkspace(root, name, trigger string) (*Workspace, error) {
	name = strings.TrimSpace(name)
	if err := ValidateProjectName(name); err != nil {
		return nil, err
	}
	if err := ValidateTrigger(trigger); err != nil {
		return nil, err
	}
	dir := filepath.Join(root, name)
	if _, err := os.Stat(filepath.Join(dir, "project.json")); err == nil {
		return nil, Te("同名のプロジェクトがあります: %s", dir)
	}
	w := &Workspace{Dir: dir, P: NewProject(name, trigger), S: &State{Stage: "master", Images: map[string]*ImgState{}}}
	if err := w.Ensure(); err != nil {
		return nil, err
	}
	return w, w.Save()
}

func OpenWorkspace(dir string) (*Workspace, error) {
	w := &Workspace{Dir: dir, P: &Project{}, S: &State{Images: map[string]*ImgState{}}}
	if err := readJSONFile(w.path("project.json"), w.P); err != nil {
		bak := w.path("project.json.bak")
		w.P = &Project{}
		if !fileOK(bak) || readJSONFile(bak, w.P) != nil {
			return nil, Te("project.json を読めません: %s", err.Error())
		}
		w.LoadWarn = T("project.json が壊れていたため、直前のバックアップ（project.json.bak）から開きました")
	}
	if _, err := os.Stat(w.path("state.json")); err == nil {
		if err := readJSONFile(w.path("state.json"), w.S); err != nil {
			// 壊れた state.json は、黙って捨てず、退避する（進捗を、あとから取り戻せるように）
			keep := w.path(fmt.Sprintf("state.json.corrupt-%d", time.Now().Unix()))
			_ = os.Rename(w.path("state.json"), keep)
			w.S = &State{Images: map[string]*ImgState{}}
			if bak := w.path("state.json.bak"); fileOK(bak) {
				if readJSONFile(bak, w.S) == nil {
					w.LoadWarn = Tf("state.json が壊れていたため、直前のバックアップ（state.json.bak）から復元しました。壊れたものは %s に退避しました", filepath.Base(keep))
				}
			}
			if w.LoadWarn == "" {
				w.S = &State{Images: map[string]*ImgState{}}
				w.LoadWarn = Tf("state.json が壊れていたため、退避して、新しく始めました（退避先: %s）", filepath.Base(keep))
			}
		}
	}
	if w.S.Images == nil {
		w.S.Images = map[string]*ImgState{}
	}
	// 生成の途中でアプリが終わると、結果のない「待ち」だけが残る。掃除する
	for k, im := range w.S.Images {
		if im == nil || (im.Status == "queued" && im.Rel == "") {
			delete(w.S.Images, k)
		}
	}
	if len(w.S.Images) > maxStateImages {
		return nil, Te("state.json の画像の数が多すぎます（%d）。壊れているか、書き換えられた可能性があります", len(w.S.Images))
	}
	if n := w.sanitizeState(); n > 0 {
		w.LoadWarn = Tf("state.json の中に、不正な項目が %d 件あったため、取り除きました（プロジェクトの外を指す場所など）", n)
	}
	hw, err := w.harden()
	if err != nil {
		return nil, err
	}
	if len(hw) > 0 {
		if w.LoadWarn != "" {
			w.LoadWarn += " / "
		}
		w.LoadWarn += strings.Join(hw, " / ")
	}
	w.P.Features.migrate()
	if w.P.TriggerRegister == "" {
		w.P.TriggerRegister = "with_fixed"
	}
	if w.P.Thresholds == (Thresholds{}) {
		w.P.Thresholds = DefaultThresholds()
	}
	// 古い・手書きの project.json で、空の項目が 0 のままにならないよう、既定値で埋める
	def := NewProject(w.P.Name, w.P.Trigger)
	if w.P.Gen.Steps <= 0 {
		w.P.Gen.Steps = def.Gen.Steps
	}
	if w.P.Gen.CFG <= 0 {
		w.P.Gen.CFG = def.Gen.CFG
	}
	if len(w.P.Gen.HairStyles) == 0 && w.P.Gen.BaseStylePct == 0 {
		w.P.Gen.HairStyles, w.P.Gen.BaseStylePct = def.Gen.HairStyles, def.Gen.BaseStylePct
	}
	if w.P.Target <= 0 {
		w.P.Target = def.Target
	}
	if w.P.MaxOutfitPct <= 0 {
		w.P.MaxOutfitPct = def.MaxOutfitPct
	}
	if w.P.TaggerThreshold <= 0 {
		w.P.TaggerThreshold = def.TaggerThreshold
	}
	if w.P.Style == "" {
		w.P.Style = def.Style
	}
	if len(w.P.Rules) == 0 {
		w.P.Rules = DefaultRules()
	}
	if w.P.Nodes == (NodeMap{}) {
		w.P.Nodes = DefaultNodes()
	}
	if w.P.Train.Stage1Steps <= 0 {
		w.P.Train = def.Train
	}
	if w.P.Train.Backend == "" {
		w.P.Train.Backend = def.Train.Backend
	}
	if w.P.Train.ModelArch == "" {
		w.P.Train.ModelArch = def.Train.ModelArch
	}
	if w.P.Train.ModelPreset == "" {
		w.P.Train.ModelPreset = MatchTrainModelPreset(w.P.Train.BaseModel, w.P.Train.ModelArch)
	}
	if w.P.Train.ColabGPU == "" {
		w.P.Train.ColabGPU = def.Train.ColabGPU
	}
	if w.P.Train.ColabShape == "" {
		w.P.Train.ColabShape = def.Train.ColabShape
	}
	w.P.Sanitize()
	return w, w.Ensure()
}

// ListProjects: root 直下で project.json を持つフォルダ
func ListProjects(root string) []string {
	var out []string
	ents, _ := os.ReadDir(root)
	for _, e := range ents {
		if e.IsDir() {
			if _, err := os.Stat(filepath.Join(root, e.Name(), "project.json")); err == nil {
				out = append(out, e.Name())
			}
		}
	}
	return out
}

func (w *Workspace) Logf(format string, a ...any) {
	line := time.Now().Format("15:04:05 ") + Tf(format, a...)
	w.mu.Lock()
	w.S.Log = append(w.S.Log, line)
	if len(w.S.Log) > 400 {
		w.S.Log = w.S.Log[len(w.S.Log)-400:]
	}
	w.mu.Unlock()
	lp := w.path("logs", "tool.log")
	if st, err := os.Stat(lp); err == nil && st.Size() > 4<<20 { // 際限なく増えないように
		_ = os.Rename(lp, lp+".old")
	}
	if f, err := os.OpenFile(lp, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		f.WriteString(line + "\n")
		f.Close()
	}
}

func (w *Workspace) Counts() (acc, rej, auto, rev, pend int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, im := range w.S.Images {
		switch im.Status {
		case StAccepted:
			acc++
		case StRejected:
			rej++
		case StAutoRejected:
			auto++
		case StReview:
			rev++
		case StDeleted:
		default:
			pend++
		}
	}
	return
}

var (
	hairColorWord = regexp.MustCompile(`(?i)\b(black|brown|blonde|blond|blue|pink|red|green|purple|white|grey|gray|silver|orange|aqua|multicolored|two-tone|streaked|gradient|colored)\b`)
	hairStyleWord = regexp.MustCompile(`(?i)\b(long|short|medium|very|absurdly|straight|wavy|curly|ponytail|twintails?|braid|bun|ahoge|bangs|sidelocks|bob|hime|drill|updo)\b`)
)

// 髪のタグが「色」か（色の語を含み、長さ・髪型の語を含まない）
func isHairColorTag(t string) bool {
	t = strings.ToLower(strings.TrimSpace(t))
	return strings.HasSuffix(t, "hair") && hairColorWord.MatchString(t) && !hairStyleWord.MatchString(t)
}

// SplitHair: 髪のタグの並びを、色と髪型に分ける
func SplitHair(text string) (color, style string) {
	var c, s []string
	for _, t := range strings.Split(strings.ReplaceAll(text, "\n", ","), ",") {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		if isHairColorTag(plainTags(t)) {
			c = append(c, t)
		} else {
			s = append(s, t)
		}
	}
	return strings.Join(c, ", "), strings.Join(s, ", ")
}

// migrate: 旧形式（髪が 1 つ）の設定を、髪色と髪型に分ける
func (f *Features) migrate() {
	if f.HairColor == "" && f.HairStyle == "" && f.Hair != "" {
		f.HairColor, f.HairStyle = SplitHair(f.Hair)
		f.UseHairColor, f.UseHairStyle = f.UseHair, f.UseHair
	}
	f.Hair, f.UseHair = "", false
}

// LMTriggerWords: LoraManager に登録する語。
//
//	trigger    … トリガーワードだけ
//	with_fixed … トリガー ＋ 髪色・瞳を、**1 つの項目**にする（チップが 1 つ。髪型の語は入れないので、髪型を変えても衝突しない）
func (p *Project) LMTriggerWords() []string {
	if p.TriggerRegister != "with_fixed" {
		return []string{p.Trigger}
	}
	parts := []string{p.Trigger}
	for _, s := range []string{p.Features.HairColor, p.Features.Eyes} {
		if t := plainTags(s); t != "" {
			parts = append(parts, t)
		}
	}
	return []string{strings.Join(dedupe(parts), ", ")}
}
