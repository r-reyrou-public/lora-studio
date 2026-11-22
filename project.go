package main

import (
	"encoding/json"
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
	Checkpoint  string    `json:"checkpoint"`
	Steps       int       `json:"steps"`
	CFG         float64   `json:"cfg"`
	Loras       []LoraSel `json:"loras"`
	SeedBase    int       `json:"seed_base"`
	Backgrounds []string  `json:"backgrounds"`
	Poses       []string  `json:"poses"`
	Expressions []string  `json:"expressions"`
}

type TrainSettings struct {
	Stage1Steps int     `json:"stage1_steps"`
	Stage2Steps int     `json:"stage2_steps"`
	SaveEvery   int     `json:"save_every"` // 0=最終のみ
	LR          float64 `json:"lr"`
	Rank        int     `json:"rank"`
	Alpha       int     `json:"alpha"`
	Resolution  []int   `json:"resolution"`
	Repeats     int     `json:"repeats"`
	BaseModel   string  `json:"base_model"`
}

type Features struct {
	Hair string `json:"hair"`
	Eyes string `json:"eyes"`
	Body string `json:"body"`
	Face string `json:"face"`
	Skin string `json:"skin"`
	Free string `json:"free"`
	// 特徴ごとに、キャプションへ入れるか
	UseHair bool `json:"use_hair"`
	UseEyes bool `json:"use_eyes"`
	UseBody bool `json:"use_body"`
	UseFace bool `json:"use_face"`
	UseSkin bool `json:"use_skin"`
	UseFree bool `json:"use_free"`
}

type Project struct {
	Name     string   `json:"name"`
	Trigger  string   `json:"trigger"`
	Features Features `json:"features"`
	Style    string   `json:"style"`
	Negative string   `json:"negative"` // マスター由来のネガティブ
	// 髪色（インナーカラー判定の基準）と瞳の色相(度)
	HairHue         string        `json:"hair_color"` // black / brown ... （判定は明るさ中心）
	EyeHue          float64       `json:"eye_hue"`    // 0〜360
	Rules           []Rule        `json:"rules"`
	Outfits         []Outfit      `json:"outfits"`
	Gen             GenSettings   `json:"gen"`
	Train           TrainSettings `json:"train"`
	Nodes           NodeMap       `json:"nodes"`
	Target          int           `json:"target"`         // 規定枚数
	MaxOutfitPct    int           `json:"max_outfit_pct"` // 1つの衣装の上限（%）
	BaseLora        string        `json:"base_lora"`      // 既存の土台 LoRA（空なら1段階目で作る）
	Master          string        `json:"master"`         // master\ 内のファイル名
	ComfyURL        string        `json:"comfy_url"`
	ComfyDir        string        `json:"comfy_dir"`
	AiToolkit       string        `json:"ai_toolkit"`
	TaggerThreshold float64       `json:"tagger_threshold"`
	TaggerGPU       bool          `json:"tagger_gpu"`
	Thresholds      Thresholds    `json:"thresholds"`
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
		Style:    "anime illustration, polished digital painting, highly detailed, crisp thin lineart, soft cel shading, glossy skin",
		Features: Features{UseHair: true, UseEyes: true},
		Rules:    DefaultRules(), Nodes: DefaultNodes(), Thresholds: DefaultThresholds(),
		Target: 50, MaxOutfitPct: 30,
		ComfyURL: pathDefaults.ComfyURL, ComfyDir: pathDefaults.ComfyDir,
		AiToolkit: pathDefaults.AiToolkit, TaggerThreshold: 0.35,
		Gen: GenSettings{Steps: 30, CFG: 4.8, SeedBase: 9100,
			Backgrounds: []string{"simple white background", "simple pale pink background", "simple light blue background", "simple beige background", "simple cream background", "simple grey background", "simple light purple background"},
			Poses:       []string{"standing, smiling", "standing, hand on hip, smiling", "sitting, smiling", "upper body, smiling, looking at viewer", "standing, hands together, smiling", "leaning forward, smiling"},
		},
		Train: TrainSettings{Stage1Steps: 1000, Stage2Steps: 2500, SaveEvery: 1000, LR: 2e-4, Rank: 16, Alpha: 8, Resolution: []int{896, 1024}, Repeats: 10, BaseModel: "circlestone-labs/Anima-Base-v1.0-Diffusers"},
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
)

type ImgState struct {
	File    string             `json:"file"`
	Outfit  string             `json:"outfit"`
	Status  string             `json:"status"`
	Rule    string             `json:"rule,omitempty"` // 自動除外・要確認の理由（除外一覧のみで使う）
	Tags    map[string]float64 `json:"tags,omitempty"`
	Caption string             `json:"caption,omitempty"`
	Stage   int                `json:"stage"` // 1=土台 2=本学習
	Rel     string             `json:"rel"`   // プロジェクトからの相対パス（フォルダ間を移動する）
	Measure string             `json:"measure,omitempty"`
	Seed    int                `json:"seed"`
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
	mu  sync.Mutex
	Dir string
	P   *Project
	S   *State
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
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (w *Workspace) Save() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := writeJSON(w.path("project.json"), w.P); err != nil {
		return err
	}
	return writeJSON(w.path("state.json"), w.S)
}

func CreateWorkspace(root, name, trigger string) (*Workspace, error) {
	if strings.TrimSpace(name) == "" {
		return nil, Te("プロジェクト名が空です")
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
	b, err := os.ReadFile(w.path("project.json"))
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, w.P); err != nil {
		return nil, err
	}
	if b, err := os.ReadFile(w.path("state.json")); err == nil {
		_ = json.Unmarshal(b, w.S)
	}
	if w.S.Images == nil {
		w.S.Images = map[string]*ImgState{}
	}
	if w.P.Thresholds == (Thresholds{}) {
		w.P.Thresholds = DefaultThresholds()
	}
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
	if f, err := os.OpenFile(w.path("logs", "tool.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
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
		default:
			pend++
		}
	}
	return
}
