package main

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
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
	mt time.Time
	sz int64
	b  int
}

// BlocksCached: ヘッダーを読んだ結果を、ファイルが変わるまで使い回す
func BlocksCached(path string) int {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	ckptCache.Lock()
	defer ckptCache.Unlock()
	if e, ok := ckptCache.m[path]; ok && e.mt.Equal(st.ModTime()) && e.sz == st.Size() {
		return e.b
	}
	b, err := CheckpointBlocks(path)
	if err != nil {
		b = 0
	}
	if ckptCache.m == nil {
		ckptCache.m = map[string]ckptEntry{}
	}
	ckptCache.m[path] = ckptEntry{st.ModTime(), st.Size(), b}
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
		if m := blockIdxRe.FindStringSubmatch(k); m != nil {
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
	ckptCache.m[key] = ckptEntry{st.ModTime(), st.Size(), b}
	return b
}

// TrainBlocks: LoRA の学習の土台の、ブロック数。設定があればそれ。なければ、ベースモデルから決める
// （既定の Anima-Base = 28。ローカルのフォルダなら、transformer/config.json の num_layers）。分からなければ 0
func (p *Project) TrainBlocks() int {
	if p.Train.Blocks > 0 {
		return p.Train.Blocks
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
	return p.StatusAgainst(name, p.TrainBlocks(), T("LoRA の学習の土台"))
}

// CheckpointStatus: 生成に使うチェックポイントの判定
func (w *Workspace) CheckpointStatus() (blocks int, msg string, good bool) {
	b, m, lv := w.P.StatusOf(w.P.Gen.Checkpoint)
	return b, m, lv != ckWarn
}
