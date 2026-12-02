package main

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Anima には、DiT のブロック数が違う系統がある（Base = 28、拡張版 = 40、3.8B = 52）。
// 拡張版は、元のブロックの間に新しいブロックを挿入しているため、ブロックの番号がずれる。
// 学習した土台と、重ねる先で、ブロック数が違うと、別のブロックに当たって、正しく効かない（Base（28）の LoRA を、拡張版に重ねる場合など。逆も同じ）
// （あるキャラの検証で、28 ブロックでは、トリガーのみが 4/4、40 ブロックでは 0/4 だった）。
const animaBaseBlocks = 28

var blockIdxRe = regexp.MustCompile(`\.blocks\.(\d+)\.`)

// ditBlockMatch: DiT のブロックのキーなら、ブロック番号を含む一致を返す。別の系統（llm_adapter など）の
// 「blocks.N」は、付け替えの対象にしない
func ditBlockMatch(k string) []string {
	if strings.Contains(k, "llm_adapter") {
		return nil
	}
	return blockIdxRe.FindStringSubmatch(k)
}

// CheckpointBlocks: safetensors のヘッダーだけを読んで、DiT のブロック数を数える（重みは、読み込まない）
func CheckpointBlocks(path string) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var n uint64
	if err := binary.Read(f, binary.LittleEndian, &n); err != nil {
		return 0, err
	}
	if n == 0 || n > 64<<20 { // ヘッダーの上限（64MB）
		return 0, Te("safetensors のヘッダーが不正です")
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(f, buf); err != nil {
		return 0, err
	}
	var h map[string]json.RawMessage
	if err := json.Unmarshal(buf, &h); err != nil {
		return 0, err
	}
	seen := map[string]bool{}
	for k := range h {
		if m := blockIdxRe.FindStringSubmatch(k); m != nil && strings.Contains(k, "diffusion_model") {
			seen[m[1]] = true
		}
	}
	return len(seen), nil
}

var ckptCache struct {
	sync.Mutex
	m map[string]ckptEntry
}

type ckptEntry struct {
	mt  time.Time
	sz  int64
	b   int
	chk time.Time // 最後にファイルを調べた時刻
}

// BlocksCached: ヘッダーを読んだ結果を、ファイルが変わるまで使い回す
func BlocksCached(path string) int {
	ckptCache.Lock()
	if e, ok := ckptCache.m[path]; ok && time.Since(e.chk) < 3*time.Second { // 画面の描画のたびに、ファイルを調べない
		ckptCache.Unlock()
		return e.b
	}
	ckptCache.Unlock()
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	ckptCache.Lock()
	defer ckptCache.Unlock()
	if e, ok := ckptCache.m[path]; ok && e.mt.Equal(st.ModTime()) && e.sz == st.Size() {
		e.chk = time.Now()
		ckptCache.m[path] = e
		return e.b
	}
	b, err := CheckpointBlocks(path)
	if err != nil {
		b = 0
	}
	if ckptCache.m == nil {
		ckptCache.m = map[string]ckptEntry{}
	}
	ckptCache.m[path] = ckptEntry{st.ModTime(), st.Size(), b, time.Now()}
	return b
}

// checkpointPath: ComfyUI の checkpoints フォルダの中の、ファイルの場所（名前に、区切りがあってもよい）
func (p *Project) checkpointPath(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || p.ComfyDir == "" || strings.Contains(name, "..") {
		return ""
	}
	return filepath.Join(p.ComfyDir, "models", "checkpoints", filepath.FromSlash(strings.ReplaceAll(name, `\`, "/")))
}

// BlocksOf: チェックポイントの名前から、ブロック数（調べられなければ 0）
func (p *Project) BlocksOf(name string) int {
	if path := p.checkpointPath(name); path != "" {
		return BlocksCached(path)
	}
	return 0
}

// 判定の段階（OK = 一致、Info = 比べる相手が分からない、Warn = 食い違い）
type ckLevel int

const (
	ckOK ckLevel = iota
	ckInfo
	ckWarn
)

// LoraBlocks: LoRA のファイルが、何ブロックの土台向けか（キーの最大のブロック番号 + 1。調べられなければ 0）
func LoraBlocks(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	var n uint64
	if binary.Read(f, binary.LittleEndian, &n) != nil || n == 0 || n > 64<<20 {
		return 0
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(f, buf); err != nil {
		return 0
	}
	var h map[string]json.RawMessage
	if json.Unmarshal(buf, &h) != nil {
		return 0
	}
	max := -1
	for k := range h {
		if m := ditBlockMatch(k); m != nil {
			if i, err := strconv.Atoi(m[1]); err == nil && i > max {
				max = i
			}
		}
	}
	return max + 1
}

// LoraBlocksByName: LoraManager での名前（例: Anima/xxx）から、ComfyUI の loras フォルダのファイルを探して、ブロック数を調べる
func (p *Project) LoraBlocksByName(name string) int {
	name = strings.TrimSpace(name)
	if name == "" || p.ComfyDir == "" || strings.Contains(name, "..") {
		return 0
	}
	path := filepath.Join(p.ComfyDir, "models", "loras", filepath.FromSlash(strings.ReplaceAll(name, `\`, "/")))
	if !strings.HasSuffix(strings.ToLower(path), ".safetensors") {
		path += ".safetensors"
	}
	return BlocksCachedWith(path, LoraBlocks)
}

// BlocksCachedWith: ブロック数の調べ方を指定できる、キャッシュつきの読み込み
func BlocksCachedWith(path string, fn func(string) int) int {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	key := "lora|" + path
	ckptCache.Lock()
	defer ckptCache.Unlock()
	if e, ok := ckptCache.m[key]; ok && e.mt.Equal(st.ModTime()) && e.sz == st.Size() {
		return e.b
	}
	b := fn(path)
	if ckptCache.m == nil {
		ckptCache.m = map[string]ckptEntry{}
	}
	ckptCache.m[key] = ckptEntry{st.ModTime(), st.Size(), b, time.Now()}
	return b
}

// TrainBlocks: LoRA の学習の土台の、ブロック数。設定があればそれ。なければ、ベースモデルから決める
// （既定の Anima-Base = 28。ローカルのフォルダなら、transformer/config.json の num_layers）。分からなければ 0
func (p *Project) TrainBlocks() int {
	if p.Train.Blocks > 0 {
		return p.Train.Blocks
	}
	if p.Train.ModelArch != "" && p.Train.ModelArch != "anima" {
		return 0
	}
	bm := strings.TrimSpace(p.Train.BaseModel)
	if bm == "" || bm == defaultBaseModel {
		return animaBaseBlocks
	}
	if st, err := os.Stat(bm); err == nil && st.IsDir() {
		if b, err := os.ReadFile(filepath.Join(bm, "transformer", "config.json")); err == nil {
			var c struct {
				N int `json:"num_layers"`
			}
			if json.Unmarshal(b, &c) == nil && c.N > 0 {
				return c.N
			}
		}
	}
	return 0
}

// StatusAgainst: チェックポイントのブロック数を、比べる相手（LoRA の土台のブロック数 ref）と比べて、判定する。
// 相手が分からないときは、警告にせず、ブロック数だけを知らせる（警告を出すと、拡張版のための LoRA を作る人を、混乱させる）
func (p *Project) StatusAgainst(name string, ref int, refWhat string) (blocks int, msg string, level ckLevel) {
	b := p.BlocksOf(name)
	if b == 0 {
		return 0, "", ckInfo
	}
	switch {
	case ref == 0:
		return b, Tf("このチェックポイントは %d ブロックです（LoRA の学習の土台のブロック数が分からないため、一致の判定はしません）", b), ckInfo
	case b == ref:
		return b, Tf("このチェックポイントは %d ブロックです（%s と同じ構造。LoRA が正しく効きます）", b, refWhat), ckOK
	case p.AllowBlockMismatch:
		return b, Tf("このチェックポイントは %d ブロックで、%s は %d ブロックです。対応づけを使う設定のため、警告しません", b, refWhat, ref), ckInfo
	}
	fix := Tf("%d ブロックのチェックポイントを使うか、ComfyUI の Anima の対応づけノード（Anima Remap など）を使ってください", ref)
	if ref != animaBaseBlocks {
		fix = Tf("%d ブロックの土台で学習した LoRA を使うか、LoRA を %d ブロックの土台で学習し直してください（または、対応づけノードを使います）", b, b)
	}
	return b, Tf("このチェックポイントは %d ブロックですが、%s は %d ブロックです。ブロックの番号がずれて、LoRA が正しく効きません。%s", b, refWhat, ref, fix), ckWarn
}

// StatusOf: プロジェクトの、LoRA の学習の土台と比べた判定
func (p *Project) StatusOf(name string) (blocks int, msg string, level ckLevel) {
	if p != nil && strings.TrimSpace(p.TargetGenCheckpoint) != "" && strings.TrimSpace(name) == strings.TrimSpace(p.TargetGenCheckpoint) {
		pl := p.BlockPlan()
		if pl.Target > 0 && pl.Possible {
			if pl.NeedRemap {
				return pl.Target, Tf("利用予定の生成モデルは %d ブロックです。LoRA は %d ブロックの土台で学習し、完了後に自動で %d ブロック構造へ合わせて作成します", pl.Target, pl.Base, pl.Target), ckOK
			}
			return pl.Target, Tf("利用予定の生成モデルは %d ブロックです（LoRA 作成時の構造ブロック %d と一致。そのまま機能します）", pl.Target, pl.Base), ckOK
		}
	}
	return p.StatusAgainst(name, p.TrainBlocks(), T("LoRA の学習の土台"))
}

// EffectiveTargetCheckpoint: 利用予定の生成モデル（未指定なら Gen.Checkpoint）
func (p *Project) EffectiveTargetCheckpoint() string {
	if p == nil {
		return ""
	}
	if s := strings.TrimSpace(p.TargetGenCheckpoint); s != "" {
		return s
	}
	return strings.TrimSpace(p.Gen.Checkpoint)
}

// SelectTargetGenModel:
// 利用予定の生成モデルを設定し、そのファイルの DiT 構造ブロック数を読み取って、
// LoRA 作成時の構造ブロック設定（TargetGenBlocks / Train.TargetBlocks / Train.Blocks）を自動で決定する。
func (p *Project) SelectTargetGenModel(ckpt string) (blocks int, plan BlockPlan) {
	if p == nil {
		return 0, BlockPlan{}
	}
	ckpt = strings.TrimSpace(ckpt)
	p.TargetGenCheckpoint = ckpt
	if ckpt != "" {
		p.Gen.Checkpoint = ckpt
	}
	b := p.BlocksOf(ckpt)
	p.TargetGenBlocks = b
	p.Train.TargetBlocks = b

	if b > 0 {
		// 構造ブロックが読み取れた生成モデル（Anima DiT 系）に合わせて LoRA 作成側の構造を決定
		if p.Train.ModelArch == "" {
			p.Train.ModelArch = "anima"
		}
		if p.Train.ModelArch == "anima" {
			switch {
			case b == animaBaseBlocks:
				// 標準 28 ブロック生成モデル → 28 ブロック土台で直接作成（変換不要）
				p.Train.Blocks = animaBaseBlocks
			case b > animaBaseBlocks:
				// 拡張版（40 / 52 ブロック等）→ ローカル土台自体が同ブロック数なら直接学習、
				// それ以外（標準 28 ブロックの Anima-Base 学習）は 28 ブロック土台で学習し出力を自動変換して b ブロック化
				if localBaseBlocks := p.detectLocalBaseModelBlocks(); localBaseBlocks == b {
					p.Train.Blocks = b
				} else if p.Train.Blocks == 0 || p.Train.Blocks > b {
					p.Train.Blocks = animaBaseBlocks
				}
			default:
				// 28 未満の特殊モデル
				p.Train.Blocks = b
			}
		}
	}
	return b, p.BlockPlan()
}

// detectLocalBaseModelBlocks: ローカルの Diffusers ベースモデルの transformer/config.json から num_layers を読む
func (p *Project) detectLocalBaseModelBlocks() int {
	bm := strings.TrimSpace(p.Train.BaseModel)
	if bm == "" {
		return 0
	}
	if st, err := os.Stat(bm); err == nil && st.IsDir() {
		if b, err := os.ReadFile(filepath.Join(bm, "transformer", "config.json")); err == nil {
			var c struct {
				N int `json:"num_layers"`
			}
			if json.Unmarshal(b, &c) == nil && c.N > 0 {
				return c.N
			}
		}
	}
	return 0
}

// SyncTargetGenModel: 利用予定の生成モデルの構造ブロック数を再読み取りして同期する
func (p *Project) SyncTargetGenModel() (blocks int, changed bool) {
	if p == nil {
		return 0, false
	}
	ckpt := strings.TrimSpace(p.TargetGenCheckpoint)
	if ckpt == "" {
		return 0, false
	}
	prevTB, prevGB, prevCkpt := p.Train.TargetBlocks, p.TargetGenBlocks, p.Gen.Checkpoint
	b, _ := p.SelectTargetGenModel(ckpt)
	return b, p.Train.TargetBlocks != prevTB || p.TargetGenBlocks != prevGB || p.Gen.Checkpoint != prevCkpt
}

// CheckpointStatus: 生成に使うチェックポイントの判定
func (w *Workspace) CheckpointStatus() (blocks int, msg string, good bool) {
	b, m, lv := w.P.StatusOf(w.P.Gen.Checkpoint)
	return b, m, lv != ckWarn
}

// LocalCheckpoints: ComfyUI の checkpoints フォルダから .safetensors 一覧を取得する（ComfyUI 未起動時でも利用可）
func (p *Project) LocalCheckpoints() []string {
	if p == nil || strings.TrimSpace(p.ComfyDir) == "" {
		return nil
	}
	root := filepath.Join(p.ComfyDir, "models", "checkpoints")
	st, err := os.Stat(root)
	if err != nil || !st.IsDir() {
		return nil
	}
	var out []string
	const maxScan = 500
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".safetensors") {
			return nil
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil || strings.HasPrefix(rel, "..") {
			return nil
		}
		out = append(out, rel)
		if len(out) >= maxScan {
			return fs.SkipAll
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// FindMatchingCheckpoint: 候補一覧（空ならローカルフォルダ）から、指定ブロック数 wantBlocks と一致する最適なチェックポイントを返す
func (p *Project) FindMatchingCheckpoint(candidates []string, wantBlocks int) string {
	if p == nil || wantBlocks <= 0 {
		return ""
	}
	list := candidates
	if len(list) == 0 {
		list = p.LocalCheckpoints()
	}
	if len(list) == 0 {
		return ""
	}
	curDir := strings.ToLower(filepath.ToSlash(filepath.Dir(strings.ReplaceAll(strings.TrimSpace(p.Gen.Checkpoint), `\`, "/"))))
	if curDir == "." {
		curDir = ""
	}
	var matched []string
	seen := map[string]bool{}
	for _, c := range list {
		c = strings.TrimSpace(c)
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		if p.BlocksOf(c) == wantBlocks {
			matched = append(matched, c)
		}
	}
	if len(matched) == 0 {
		return ""
	}
	score := func(name string) int {
		s := 0
		norm := strings.ToLower(filepath.ToSlash(strings.ReplaceAll(name, `\`, "/")))
		dir := filepath.Dir(norm)
		if dir == "." {
			dir = ""
		}
		if curDir != "" && dir == curDir {
			s += 100
		}
		base := filepath.Base(norm)
		if strings.Contains(base, "base") {
			s += 20
		}
		if strings.Contains(norm, "anima") {
			s += 10
		}
		return s
	}
	sort.SliceStable(matched, func(i, j int) bool {
		si, sj := score(matched[i]), score(matched[j])
		if si != sj {
			return si > sj
		}
		return matched[i] < matched[j]
	})
	return matched[0]
}

// AutoSelectCompatibleCheckpoint:
// 現在の生成用チェックポイントが未設定、または LoRA 学習の土台とブロック数が食い違っている場合、
// 正常に LoRA が機能する同一ブロック数のチェックポイントを自動で選択する。
// ただし利用予定の生成モデル（TargetGenCheckpoint）が明示選択されている場合はそれを尊重し、勝手に書き換えない。
func (p *Project) AutoSelectCompatibleCheckpoint(candidates []string) (picked string, blocks int, changed bool) {
	if p == nil || p.AllowBlockMismatch || p.DisableAutoBlockMatch {
		return "", 0, false
	}
	if strings.TrimSpace(p.TargetGenCheckpoint) != "" {
		b, _ := p.SelectTargetGenModel(p.TargetGenCheckpoint)
		return p.TargetGenCheckpoint, b, false
	}
	ref := p.TrainBlocks()
	if ref <= 0 {
		return "", 0, false
	}
	cur := strings.TrimSpace(p.Gen.Checkpoint)
	curB := p.BlocksOf(cur)
	if cur != "" && curB == ref {
		return cur, ref, false
	}
	if cur != "" && curB == 0 {
		// 現在のファイルのブロック数を判別できない場合（別フォルダ・未確認など）は、一覧が空でないときのみ確認
		if len(candidates) == 0 && len(p.LocalCheckpoints()) == 0 {
			return "", 0, false
		}
	}
	best := p.FindMatchingCheckpoint(candidates, ref)
	if best == "" || best == cur {
		return "", 0, false
	}
	p.Gen.Checkpoint = best
	return best, ref, true
}

// AutoSelectVerifyCheckpoint: 検証対象 LoRA のブロック数に一致するチェックポイントを返す
func (p *Project) AutoSelectVerifyCheckpoint(curCkpt, loraName string, candidates []string) (picked string, blocks int, changed bool) {
	if p == nil || p.AllowBlockMismatch || p.DisableAutoBlockMatch {
		return "", 0, false
	}
	ref := p.LoraBlocksByName(loraName)
	if ref == 0 {
		ref = p.TrainBlocks()
	}
	if ref <= 0 {
		return "", 0, false
	}
	cur := strings.TrimSpace(curCkpt)
	if cur == "" {
		cur = strings.TrimSpace(p.Gen.Checkpoint)
	}
	if cur != "" && p.BlocksOf(cur) == ref {
		return cur, ref, false
	}
	best := p.FindMatchingCheckpoint(candidates, ref)
	if best == "" || best == cur {
		return "", 0, false
	}
	return best, ref, true
}
