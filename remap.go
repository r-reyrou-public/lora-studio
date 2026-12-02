package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// LoRA の「ブロック数の変換」。
// 28 ブロック（Anima-Base）で学習した LoRA を、40・52 ブロックの拡張版で使うには、LoRA のブロック番号を、
// 拡張版の中の「元のブロックの位置」に付け替える必要がある（拡張版は、元のブロックの間に、新しいブロックを挿入しているため）。
// 付け替えの表は、チェックポイントの重みの類似度から、自動で作る（元のブロックは、拡張版の中でも、ほぼ同じ重みで残っている）。

const sigElems = 1 << 20 // 類似度に使う重みの要素数（先頭の 100 万個）

type stTensor struct {
	Dtype   string   `json:"dtype"`
	Shape   []int    `json:"shape"`
	Offsets [2]int64 `json:"data_offsets"`
}

// safetensors のヘッダー（キーと並びを保つ）
type stFile struct {
	f         *os.File
	dataStart int64
	meta      map[string]string
	tensors   map[string]stTensor
	keys      []string
}

func openST(path string) (*stFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	var n uint64
	if err := binary.Read(f, binary.LittleEndian, &n); err != nil || n == 0 || n > 64<<20 {
		f.Close()
		return nil, Te("safetensors のヘッダーが不正です")
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(f, buf); err != nil {
		f.Close()
		return nil, err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(buf, &raw); err != nil {
		f.Close()
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	s := &stFile{f: f, dataStart: 8 + int64(n), tensors: map[string]stTensor{}}
	for k, v := range raw {
		if k == "__metadata__" {
			// 値が文字列でない項目も、読み落とさない（検査・除去の対象にするため、JSON の文字列にして持つ）
			var anyMeta map[string]json.RawMessage
			if json.Unmarshal(v, &anyMeta) == nil {
				s.meta = map[string]string{}
				for mk, mv := range anyMeta {
					var str string
					if json.Unmarshal(mv, &str) == nil {
						s.meta[mk] = str
					} else {
						s.meta[mk] = string(mv)
					}
				}
			}
			continue
		}
		var t stTensor
		if err := json.Unmarshal(v, &t); err != nil {
			f.Close()
			return nil, err
		}
		if t.Offsets[0] < 0 || t.Offsets[1] < t.Offsets[0] || t.Offsets[1] > st.Size()-s.dataStart {
			f.Close()
			return nil, Te("safetensors のテンソルの範囲が不正です: %s", k)
		}
		s.tensors[k] = t
		s.keys = append(s.keys, k)
	}
	sort.Strings(s.keys)
	return s, nil
}

func (s *stFile) Close() { s.f.Close() }

func half(b uint16) float32 {
	sign := uint32(b>>15) & 1
	exp := uint32(b>>10) & 0x1f
	man := uint32(b) & 0x3ff
	switch {
	case exp == 0:
		if man == 0 {
			return math.Float32frombits(sign << 31)
		}
		f := float32(man) / 1024 * float32(math.Pow(2, -14))
		if sign == 1 {
			return -f
		}
		return f
	case exp == 31:
		return float32(math.Inf(int(1 - 2*int(sign))))
	}
	return math.Float32frombits(sign<<31 | (exp+112)<<23 | man<<13)
}

// firstFloats: テンソルの先頭の n 個を、float32 で読む
func (s *stFile) firstFloats(key string, n int) ([]float32, error) {
	t, ok := s.tensors[key]
	if !ok {
		return nil, Te("テンソルがありません: %s", key)
	}
	var w int
	switch t.Dtype {
	case "F16", "BF16":
		w = 2
	case "F32":
		w = 4
	default:
		return nil, Te("未対応の型です: %s", t.Dtype)
	}
	total := int((t.Offsets[1] - t.Offsets[0]) / int64(w))
	if total < n {
		n = total
	}
	buf := make([]byte, n*w)
	if _, err := s.f.ReadAt(buf, s.dataStart+t.Offsets[0]); err != nil && err != io.EOF {
		return nil, err
	}
	out := make([]float32, n)
	for i := 0; i < n; i++ {
		switch t.Dtype {
		case "F16":
			out[i] = half(binary.LittleEndian.Uint16(buf[i*2:]))
		case "BF16":
			out[i] = math.Float32frombits(uint32(binary.LittleEndian.Uint16(buf[i*2:])) << 16)
		default:
			out[i] = math.Float32frombits(binary.LittleEndian.Uint32(buf[i*4:]))
		}
	}
	return out, nil
}

var qProjRe = regexp.MustCompile(`\.blocks\.(\d+)\.self_attn\.q_proj\.weight$`)

// blockSignatures: 各ブロックの self_attn.q_proj.weight の先頭を、長さ 1 に正規化したもの
func blockSignatures(path string) (map[int][]float32, error) {
	s, err := openST(path)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	sig := map[int][]float32{}
	for _, k := range s.keys {
		m := qProjRe.FindStringSubmatch(k)
		if m == nil {
			continue
		}
		i, _ := strconv.Atoi(m[1])
		v, err := s.firstFloats(k, sigElems)
		if err != nil {
			return nil, err
		}
		var norm float64
		for _, x := range v {
			norm += float64(x) * float64(x)
		}
		if norm == 0 {
			continue
		}
		inv := float32(1 / math.Sqrt(norm))
		for j := range v {
			v[j] *= inv
		}
		sig[i] = v
	}
	if len(sig) == 0 {
		return nil, Te("このチェックポイントから、ブロックの重みを読めません")
	}
	return sig, nil
}

func dot(a, b []float32) float64 {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	var s float64
	for i := 0; i < n; i++ {
		s += float64(a[i]) * float64(b[i])
	}
	return s
}

// BlockMap: 基準（元の）チェックポイントのブロック番号 → 対象のチェックポイントの中の、同じブロックの番号
type BlockMap struct {
	Map     map[int]int
	MinSim  float64
	MeanSim float64
}

// ComputeBlockMap: 重みの類似度から、元のブロックが、対象の中のどこに残っているかを求める
func ComputeBlockMap(refPath, targetPath string) (*BlockMap, error) {
	ref, err := blockSignatures(refPath)
	if err != nil {
		return nil, err
	}
	tgt, err := blockSignatures(targetPath)
	if err != nil {
		return nil, err
	}
	res := &BlockMap{Map: map[int]int{}, MinSim: 1}
	tgtOrder := make([]int, 0, len(tgt))
	for j := range tgt {
		tgtOrder = append(tgtOrder, j)
	}
	sort.Ints(tgtOrder)
	used := map[int]int{}
	var sum float64
	for i := 0; i < len(ref); i++ {
		r, ok := ref[i]
		if !ok {
			return nil, Te("基準のチェックポイントに、ブロック %d がありません", i)
		}
		best, bj := -2.0, -1
		for _, j := range tgtOrder { // 番号の小さい順（map の順番は毎回違い、同点のとき対応先が変わってしまう）
			if s := dot(r, tgt[j]); s > best {
				best, bj = s, j
			}
		}
		if best < 0.9 {
			return nil, Te("基準のブロック %d に、よく似たブロックが、対象の中に見つかりません（類似度 %.2f）。系統が違うチェックポイントの可能性があります", i, best)
		}
		if prev, dup := used[bj]; dup {
			return nil, Te("基準のブロック %d と %d が、対象の同じブロック（%d）に対応しました。対応づけを決められません", prev, i, bj)
		}
		used[bj] = i
		res.Map[i] = bj
		sum += best
		if best < res.MinSim {
			res.MinSim = best
		}
	}
	res.MeanSim = sum / float64(len(ref))
	return res, nil
}

// FindReference: ComfyUI の checkpoints フォルダから、基準にできる（ブロック数が refBlocks の）チェックポイントを探し、
// 対象と最もよく合うものを選ぶ
func (p *Project) FindReference(targetPath string, refBlocks int) (string, *BlockMap, error) {
	root := filepath.Join(p.ComfyDir, "models", "checkpoints")
	var cands []string
	filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && strings.HasSuffix(strings.ToLower(path), ".safetensors") && path != targetPath && len(cands) < 40 {
			if BlocksCached(path) == refBlocks {
				cands = append(cands, path)
			}
		}
		return nil
	})
	var bestP string
	var bestM *BlockMap
	var lastErr error
	for _, c := range cands {
		m, err := ComputeBlockMap(c, targetPath)
		if err != nil {
			lastErr = err
			continue
		}
		if bestM == nil || m.MeanSim > bestM.MeanSim {
			bestP, bestM = c, m
		}
		if m.MeanSim > 0.999 { // ほぼ完全に一致したら、そこで止める
			break
		}
	}
	if bestM == nil {
		if lastErr == nil {
			lastErr = Te("基準にできる %d ブロックのチェックポイントが、ComfyUI の checkpoints フォルダにありません", refBlocks)
		}
		return "", nil, lastErr
	}
	return bestP, bestM, nil
}

// RemapLoRA: LoRA のブロック番号を、表に従って付け替えて、新しいファイルに書く（重みは、そのまま。ヘッダーのキーだけ変える）
func RemapLoRA(src, dst string, m map[int]int) error {
	s, err := openST(src)
	if err != nil {
		return err
	}
	defer s.Close()
	newT := map[string]stTensor{}
	for _, k := range s.keys {
		nk := k
		if mm := ditBlockMatch(k); mm != nil {
			i, _ := strconv.Atoi(mm[1])
			j, ok := m[i]
			if !ok {
				return Te("LoRA のブロック %d が、対応づけの表にありません", i)
			}
			nk = strings.Replace(k, ".blocks."+mm[1]+".", ".blocks."+strconv.Itoa(j)+".", 1)
		}
		if _, dup := newT[nk]; dup {
			return Te("付け替えで、キーが重なりました: %s", nk)
		}
		newT[nk] = s.tensors[k]
	}
	meta := map[string]string{}
	for k, v := range s.meta {
		meta[k] = v
	}
	meta["lorastudio_remap"] = "block indices remapped to a larger layout"
	return writeSafetensors(s, dst, newT, meta)
}

// writeSafetensors: s のデータ部分はそのままに、ヘッダー（テンソルの表とメタデータ）だけを差し替えて、新しいファイルに書く
func writeSafetensors(s *stFile, dst string, newT map[string]stTensor, meta map[string]string) error {
	hdr := map[string]any{"__metadata__": meta}
	for k, t := range newT {
		hdr[k] = t
	}
	hb, err := json.Marshal(hdr)
	if err != nil {
		return err
	}
	for len(hb)%8 != 0 { // データの先頭を、8 バイトに揃える
		hb = append(hb, ' ')
	}
	tmp := dst + ".part"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	fail := func(err error) error {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := binary.Write(out, binary.LittleEndian, uint64(len(hb))); err != nil {
		return fail(err)
	}
	if _, err := out.Write(hb); err != nil {
		return fail(err)
	}
	// データ部分は、そのまま写す（オフセットは、データ部分の先頭からの値なので、変わらない）
	if _, err := s.f.Seek(s.dataStart, io.SeekStart); err != nil {
		return fail(err)
	}
	if _, err := io.Copy(out, s.f); err != nil {
		return fail(err)
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// ---------- 計画: 生成に使うチェックポイントに、LoRA のブロック数を合わせる ----------

type BlockPlan struct {
	Target, Base int // 生成に使うチェックポイントの、ブロック数 / 学習の土台の、ブロック数
	NeedRemap    bool
	Possible     bool
	Msg          string
	Level        ckLevel
}

// BlockPlan: 事前に、生成に使うチェックポイントと、学習の土台のブロック数を調べて、合わせ方を決める
//
//	同じ            → 学習も生成も、そのまま
//	土台 < 対象     → 土台で学習し、完了後に、対象のブロック数向けに自動で変換する
//	土台 > 対象     → 変換できない（警告）
func (p *Project) BlockPlan() BlockPlan {
	pl := BlockPlan{Target: p.BlocksOf(p.EffectiveTargetCheckpoint()), Base: p.TrainBlocks()}
	switch {
	case pl.Target == 0:
		pl.Msg, pl.Level = T("生成に使うチェックポイントのブロック数を調べられないため、合わせ方を決められません（チェックポイントを選んでください）"), ckInfo
	case pl.Base == 0:
		pl.Msg, pl.Level = Tf("生成用チェックポイントは %d ブロックです（学習の土台のブロック数が分からないため、変換の要否は決められません）", pl.Target), ckInfo
	case pl.Target == pl.Base:
		pl.Msg, pl.Level, pl.Possible = Tf("生成用チェックポイントも、学習の土台も、%d ブロックです。変換は要りません", pl.Target), ckOK, true
	case p.AllowBlockMismatch:
		pl.Msg, pl.Level = Tf("生成用チェックポイントは %d ブロック、学習の土台は %d ブロックです。対応づけを使う設定のため、自動の変換はしません", pl.Target, pl.Base), ckInfo
	case pl.Base < pl.Target:
		pl.NeedRemap, pl.Possible = true, true
		pl.Msg, pl.Level = Tf("生成用チェックポイントは %d ブロック、学習の土台は %d ブロックです。学習は %d ブロックの土台で行い、完了後に、%d ブロック用の LoRA に自動で変換します", pl.Target, pl.Base, pl.Base, pl.Target), ckInfo
	default:
		pl.NeedRemap = true
		pl.Msg, pl.Level = Tf("生成用チェックポイントは %d ブロック、学習の土台は %d ブロックで、土台のほうが大きいため、変換できません。%d ブロックの土台で学習するか、%d ブロック以上のチェックポイントを使ってください", pl.Target, pl.Base, pl.Target, pl.Base), ckWarn
	}
	return pl
}

// ConvertForTarget: LoRA を、生成に使うチェックポイントのブロック数向けに変換する。
// すでに同じ構造なら、元のファイルを返す。変換したファイルは、同じフォルダに「元の名前_blk<ブロック数>.safetensors」で作る
func (w *Workspace) ConvertForTarget(src string) (string, string, error) {
	p := w.P
	tp := p.checkpointPath(p.EffectiveTargetCheckpoint())
	if tp == "" {
		return "", "", Te("生成に使うチェックポイントが、見つかりません")
	}
	tb := BlocksCached(tp)
	B := LoraBlocks(src)
	if tb == 0 || B == 0 {
		return "", "", Te("ブロック数を調べられません（チェックポイント %d、LoRA %d）", tb, B)
	}
	if tb == B {
		return src, Tf("%s は、すでに %d ブロック向けです", filepath.Base(src), tb), nil
	}
	if B > tb {
		return "", "", Te("LoRA（%d ブロック向け）を、それより小さいチェックポイント（%d ブロック）向けには、変換できません", B, tb)
	}
	type refRes struct {
		path string
		bm   *BlockMap
		err  error
	}
	r := w.cached(fmt.Sprintf("refmap:%s:%d", tp, B), 10*time.Minute, func() any {
		pth, bm, err := p.FindReference(tp, B)
		return refRes{pth, bm, err}
	}).(refRes)
	if r.err != nil {
		return "", "", r.err
	}
	dst := strings.TrimSuffix(src, filepath.Ext(src)) + fmt.Sprintf("_blk%d.safetensors", tb)
	if err := RemapLoRA(src, dst, r.bm.Map); err != nil {
		return "", "", err
	}
	if got := LoraBlocks(dst); got != tb {
		os.Remove(dst)
		return "", "", Te("変換したファイルを読めません: %s", filepath.Base(dst))
	}
	return dst, Tf("%d ブロック → %d ブロックに変換しました（基準: %s、類似度 平均 %.3f / 最小 %.3f）: %s", B, tb, filepath.Base(r.path), r.bm.MeanSim, r.bm.MinSim, filepath.Base(dst)), nil
}
