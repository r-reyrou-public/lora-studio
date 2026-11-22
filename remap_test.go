package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
)

// writeST: F32 のテンソルを持つ safetensors を書く（キーの順に並べる）
func writeST(t *testing.T, path string, keys []string, data map[string][]float32) {
	t.Helper()
	hdr := map[string]any{}
	var off int64
	for _, k := range keys {
		n := int64(len(data[k]) * 4)
		hdr[k] = map[string]any{"dtype": "F32", "shape": []int{len(data[k])}, "data_offsets": []int64{off, off + n}}
		off += n
	}
	hb, _ := json.Marshal(hdr)
	for len(hb)%8 != 0 {
		hb = append(hb, ' ')
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	binary.Write(f, binary.LittleEndian, uint64(len(hb)))
	f.Write(hb)
	for _, k := range keys {
		binary.Write(f, binary.LittleEndian, data[k])
	}
}

func randVec(r *rand.Rand, n int) []float32 {
	v := make([]float32, n)
	for i := range v {
		v[i] = float32(r.NormFloat64())
	}
	return v
}

// 28 ブロックの基準と、そこへ 12 ブロックを挿入した 40 ブロックの対象を作る
func makeRefAndTarget(t *testing.T) (ref, tgt string, want map[int]int) {
	r := rand.New(rand.NewSource(1))
	dir := t.TempDir()
	want = map[int]int{}
	refD, tgtD := map[string][]float32{}, map[string][]float32{}
	var refK, tgtK []string
	key := func(i int) string { return fmt.Sprintf("model.diffusion_model.blocks.%d.self_attn.q_proj.weight", i) }
	for i := 0; i < 28; i++ {
		refD[key(i)] = randVec(r, 64)
		refK = append(refK, key(i))
	}
	j := 0
	for i := 0; i < 28; i++ {
		if i%2 == 0 && j-i < 12 { // 元のブロック 2 つに 1 つ、新しいブロックを前に挿入
			tgtD[key(j)] = randVec(r, 64)
			tgtK = append(tgtK, key(j))
			j++
		}
		// 元のブロックは、わずかな揺らぎだけ載せて残る
		v := append([]float32(nil), refD[key(i)]...)
		for k := range v {
			v[k] += float32(r.NormFloat64()) * 0.01
		}
		tgtD[key(j)] = v
		tgtK = append(tgtK, key(j))
		want[i] = j
		j++
	}
	ref = filepath.Join(dir, "ref.safetensors")
	tgt = filepath.Join(dir, "tgt.safetensors")
	writeST(t, ref, refK, refD)
	writeST(t, tgt, tgtK, tgtD)
	return
}

func TestComputeBlockMap(t *testing.T) {
	ref, tgt, want := makeRefAndTarget(t)
	m, err := ComputeBlockMap(ref, tgt)
	if err != nil {
		t.Fatal(err)
	}
	for i, j := range want {
		if m.Map[i] != j {
			t.Errorf("ブロック %d の対応先が違う: %d（期待 %d）", i, m.Map[i], j)
		}
	}
	if m.MinSim < 0.99 {
		t.Errorf("類似度が低すぎる: %f", m.MinSim)
	}
	// 系統が違うもの（無関係な重み）は、対応づけない
	r := rand.New(rand.NewSource(99))
	other := filepath.Join(t.TempDir(), "o.safetensors")
	d := map[string][]float32{}
	var ks []string
	for i := 0; i < 40; i++ {
		k := fmt.Sprintf("model.diffusion_model.blocks.%d.self_attn.q_proj.weight", i)
		d[k] = randVec(r, 64)
		ks = append(ks, k)
	}
	writeST(t, other, ks, d)
	if _, err := ComputeBlockMap(ref, other); err == nil {
		t.Errorf("無関係なチェックポイントを、対応づけてしまった")
	}
	// 壊れたファイルでも、落ちない
	bad := filepath.Join(t.TempDir(), "b.safetensors")
	os.WriteFile(bad, []byte{1, 2, 3}, 0o644)
	if _, err := ComputeBlockMap(ref, bad); err == nil {
		t.Errorf("壊れたファイルを受け入れた")
	}
}

func TestRemapLoRA(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	dir := t.TempDir()
	src := filepath.Join(dir, "l.safetensors")
	d := map[string][]float32{}
	var ks []string
	for i := 0; i < 3; i++ {
		k := fmt.Sprintf("diffusion_model.blocks.%d.self_attn.q_proj.lora_A.weight", i)
		d[k] = randVec(r, 8)
		ks = append(ks, k)
	}
	d["diffusion_model.final.lora_A.weight"] = randVec(r, 4)
	ks = append(ks, "diffusion_model.final.lora_A.weight")
	writeST(t, src, ks, d)
	dst := filepath.Join(dir, "out.safetensors")
	if err := RemapLoRA(src, dst, map[int]int{0: 0, 1: 2, 2: 5}); err != nil {
		t.Fatal(err)
	}
	if got := LoraBlocks(dst); got != 6 {
		t.Errorf("変換後のブロック数: %d（期待 6）", got)
	}
	// 重みは、そのまま
	s, err := openST(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for from, to := range map[int]int{0: 0, 1: 2, 2: 5} {
		got, err := s.firstFloats(fmt.Sprintf("diffusion_model.blocks.%d.self_attn.q_proj.lora_A.weight", to), 8)
		if err != nil {
			t.Fatal(err)
		}
		want := d[fmt.Sprintf("diffusion_model.blocks.%d.self_attn.q_proj.lora_A.weight", from)]
		for i := range want {
			if math.Abs(float64(got[i]-want[i])) > 1e-6 {
				t.Fatalf("重みが変わった: %d→%d [%d]", from, to, i)
			}
		}
	}
	if s.meta["lorastudio_remap"] == "" {
		t.Errorf("変換した印がない")
	}
	if _, err := os.Stat(dst + ".part"); err == nil {
		t.Errorf("一時ファイルが残った")
	}
	// 表にないブロックがあれば、失敗して、出力を作らない
	dst2 := filepath.Join(dir, "out2.safetensors")
	if err := RemapLoRA(src, dst2, map[int]int{0: 0, 1: 1}); err == nil {
		t.Errorf("表にないブロックを、見逃した")
	}
	if _, err := os.Stat(dst2); err == nil {
		t.Errorf("失敗したのに、出力が残った")
	}
	// 付け替えで、キーが重なる表は拒否
	if err := RemapLoRA(src, filepath.Join(dir, "out3.safetensors"), map[int]int{0: 1, 1: 1, 2: 2}); err == nil {
		t.Errorf("キーの重なりを、見逃した")
	}
}

func TestOpenSTRejectsBadOffsets(t *testing.T) {
	for _, off := range [][2]int64{{-8, 8}, {8, 0}, {0, 1 << 40}} {
		hdr, _ := json.Marshal(map[string]any{"a.blocks.0.self_attn.q_proj.weight": map[string]any{"dtype": "F32", "shape": []int{2}, "data_offsets": off}})
		p := filepath.Join(t.TempDir(), "m.safetensors")
		f, _ := os.Create(p)
		binary.Write(f, binary.LittleEndian, uint64(len(hdr)))
		f.Write(hdr)
		f.Write(make([]byte, 8))
		f.Close()
		if s, err := openST(p); err == nil {
			s.Close()
			t.Errorf("不正な範囲を、受け入れた: %v", off)
		}
	}
}

func TestConvertForTargetAndPlan(t *testing.T) {
	ref, tgt, _ := makeRefAndTarget(t)
	w := newTestWS(t)
	dir := t.TempDir()
	ck := filepath.Join(dir, "models", "checkpoints", "A")
	os.MkdirAll(ck, 0o755)
	cp := func(src, name string) {
		b, _ := os.ReadFile(src)
		os.WriteFile(filepath.Join(ck, name), b, 0o644)
	}
	cp(ref, "ref28.safetensors")
	cp(tgt, "tgt40.safetensors")
	w.P.ComfyDir = dir
	w.P.Gen.Checkpoint = `A\tgt40.safetensors`

	// 計画: 土台 28 → 対象 40 は、変換が要る
	pl := w.P.BlockPlan()
	if !pl.NeedRemap || !pl.Possible || pl.Level == ckWarn || pl.Target != 40 || pl.Base != 28 {
		t.Errorf("計画が違う: %+v", pl)
	}
	// 28 の LoRA を作る
	r := rand.New(rand.NewSource(3))
	src := filepath.Join(t.TempDir(), "l.safetensors")
	d := map[string][]float32{}
	var ks []string
	for i := 0; i < 28; i++ {
		k := fmt.Sprintf("diffusion_model.blocks.%d.self_attn.q_proj.lora_A.weight", i)
		d[k] = randVec(r, 4)
		ks = append(ks, k)
	}
	writeST(t, src, ks, d)
	out, info, err := w.ConvertForTarget(src)
	if err != nil || info == "" {
		t.Fatalf("変換に失敗: %v", err)
	}
	if filepath.Base(out) != "l_blk40.safetensors" || LoraBlocks(out) != 40 {
		t.Errorf("変換結果が違う: %s %d", out, LoraBlocks(out))
	}
	// すでに同じ構造なら、そのまま
	if again, _, err := w.ConvertForTarget(out); err != nil || again != out {
		t.Errorf("同じ構造のものを、変換し直した: %v %v", again, err)
	}
	// 基準が無ければ、失敗して、ファイルを残さない
	os.Remove(filepath.Join(ck, "ref28.safetensors"))
	os.Remove(out)
	w.mu.Lock()
	w.cache = map[string]cacheItem{}
	w.mu.Unlock()
	if _, _, err := w.ConvertForTarget(src); err == nil {
		t.Errorf("基準が無いのに、変換できてしまった")
	}
	if _, err := os.Stat(out); err == nil {
		t.Errorf("失敗したのに、出力が残った")
	}
	// 土台のほうが大きい場合は、変換不可（警告）
	w.P.Train.Blocks = 52
	if pl := w.P.BlockPlan(); pl.Possible || pl.Level != ckWarn {
		t.Errorf("土台が大きい場合の計画が違う: %+v", pl)
	}
}

func writeSTMeta(t *testing.T, path string, meta map[string]string) {
	t.Helper()
	data := []float32{1, 2, 3, 4}
	hdr, _ := json.Marshal(map[string]any{
		"__metadata__": meta,
		"diffusion_model.blocks.0.x.lora_A.weight": map[string]any{"dtype": "F32", "shape": []int{4}, "data_offsets": []int64{0, 16}},
	})
	for len(hdr)%8 != 0 {
		hdr = append(hdr, ' ')
	}
	f, _ := os.Create(path)
	binary.Write(f, binary.LittleEndian, uint64(len(hdr)))
	f.Write(hdr)
	binary.Write(f, binary.LittleEndian, data)
	f.Close()
}

func TestScrubLoRA(t *testing.T) {
	ids := ownIdentifiers()
	me := "someone"
	if len(ids) > 0 {
		me = ids[0]
	}
	p := filepath.Join(t.TempDir(), "l.safetensors")
	writeSTMeta(t, p, map[string]string{
		"format": "pt", "name": "chara", "software": `{"repo": "https://github.com/ostris/ai-toolkit"}`,
		"ss_tag_frequency":    `{"1_x": {"red hair": 3}}`,
		"ss_dataset_dirs":     `{"x": {"n_repeats": 1}}`,
		"ss_output_name":      `C:\Users\` + me + `\Documents\lora`,
		"modelspec.author":    "someone@example.com",
		"ss_training_comment": "made on " + me + "-PC",
		"version":             "1.0",
	})
	found, err := AuditLoRA(p)
	if err != nil || len(found) != 5 {
		t.Fatalf("点検の結果が違う: %v %v", found, err)
	}
	before, _ := os.ReadFile(p)
	removed, err := ScrubLoRA(p)
	if err != nil || len(removed) != 5 {
		t.Fatalf("除去の結果が違う: %v %v", removed, err)
	}
	s, err := openST(p)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, k := range []string{"format", "name", "software", "version"} {
		if s.meta[k] == "" {
			t.Errorf("残すべき項目が消えた: %s", k)
		}
	}
	if len(s.meta) != 4 {
		t.Errorf("残った項目: %v", s.meta)
	}
	got, err := s.firstFloats("diffusion_model.blocks.0.x.lora_A.weight", 4)
	if err != nil || got[0] != 1 || got[3] != 4 {
		t.Errorf("重みが変わった: %v %v", got, err)
	}
	_ = before
	if again, _ := ScrubLoRA(p); len(again) != 0 {
		t.Errorf("2 回目に、また取り除いた: %v", again)
	}
	if _, err := os.Stat(p + ".scrub"); err == nil {
		t.Errorf("一時ファイルが残った")
	}
}
