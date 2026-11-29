package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func writeFakeSafetensors(t *testing.T, blocks int) string {
	t.Helper()
	h := map[string]any{"__metadata__": map[string]string{"format": "pt"}}
	for i := 0; i < blocks; i++ {
		h[fmt.Sprintf("model.diffusion_model.blocks.%d.self_attn.q_proj.weight", i)] = map[string]any{"dtype": "F16", "shape": []int{2, 2}, "data_offsets": []int{0, 8}}
		h[fmt.Sprintf("model.diffusion_model.blocks.%d.mlp.layer1.weight", i)] = map[string]any{"dtype": "F16", "shape": []int{2, 2}, "data_offsets": []int{0, 8}}
	}
	h["model.diffusion_model.final_layer.linear.weight"] = map[string]any{"dtype": "F16", "shape": []int{2, 2}, "data_offsets": []int{0, 8}}
	b, _ := json.Marshal(h)
	p := filepath.Join(t.TempDir(), "x.safetensors")
	f, _ := os.Create(p)
	binary.Write(f, binary.LittleEndian, uint64(len(b)))
	f.Write(b)
	f.Write(make([]byte, 8))
	f.Close()
	return p
}

func TestCheckpointBlocks(t *testing.T) {
	for _, n := range []int{28, 40, 52} {
		got, err := CheckpointBlocks(writeFakeSafetensors(t, n))
		if err != nil || got != n {
			t.Errorf("ブロック数 %d を、%d と数えた（%v）", n, got, err)
		}
	}
	// 不正なヘッダー（巨大・空・壊れ）で、落ちない
	for _, data := range [][]byte{{}, {1, 2, 3}, append(make([]byte, 7), 0xff, 0xff), append([]byte{5, 0, 0, 0, 0, 0, 0, 0}, []byte("xxxxx")...)} {
		p := filepath.Join(t.TempDir(), "bad.safetensors")
		os.WriteFile(p, data, 0o644)
		if _, err := CheckpointBlocks(p); err == nil {
			t.Errorf("不正なヘッダーを、受け入れた: %v", data)
		}
	}
	// 判定のメッセージ
	w := newTestWS(t)
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "models", "checkpoints", "Anima"), 0o755)
	w.P.ComfyDir = dir
	for n, good := range map[int]bool{28: true, 40: false} {
		src := writeFakeSafetensors(t, n)
		b, _ := os.ReadFile(src)
		os.WriteFile(filepath.Join(dir, "models", "checkpoints", "Anima", fmt.Sprintf("m%d.safetensors", n)), b, 0o644)
		w.P.Gen.Checkpoint = fmt.Sprintf(`Anima\m%d.safetensors`, n)
		blocks, msg, g := w.CheckpointStatus()
		if blocks != n || g != good || msg == "" {
			t.Errorf("%d ブロックの判定が違う: %d %v %q", n, blocks, g, msg)
		}
	}
	// 対応づけを使う設定なら、警告にしない
	w.P.Gen.Checkpoint = `Anima\m40.safetensors`
	w.P.AllowBlockMismatch = true
	if _, msg, good := w.CheckpointStatus(); !good || msg == "" {
		t.Errorf("許可しても、警告のまま: %q", msg)
	}
	w.P.AllowBlockMismatch = false
	// 名前に、フォルダの外へ出る指定があっても、調べない
	if w.P.BlocksOf(`..\..\x.safetensors`) != 0 || w.P.BlocksOf("") != 0 {
		t.Errorf("不正な名前を調べてしまう")
	}
	// 実際の 40 ブロックのチェックポイント（環境変数で渡したときだけ）
	if real := os.Getenv("LORASTUDIO_TEST_CKPT40"); real != "" {
		if b, err := CheckpointBlocks(real); err != nil || b != 40 {
			t.Errorf("実物のブロック数: %d %v", b, err)
		}
	}
}

func writeFakeLoRA(t *testing.T, blocks int) string {
	t.Helper()
	h := map[string]any{}
	for i := 0; i < blocks; i++ {
		h[fmt.Sprintf("diffusion_model.blocks.%d.self_attn.q_proj.lora_A.weight", i)] = map[string]any{"dtype": "F16", "shape": []int{2, 2}, "data_offsets": []int{0, 8}}
	}
	b, _ := json.Marshal(h)
	p := filepath.Join(t.TempDir(), "l.safetensors")
	f, _ := os.Create(p)
	binary.Write(f, binary.LittleEndian, uint64(len(b)))
	f.Write(b)
	f.Write(make([]byte, 8))
	f.Close()
	return p
}

// 警告は、LoRA が学習された土台と比べて出す（固定の 28 ではない）。拡張版のための LoRA を作る人を、混乱させない
func TestCheckpointComparesAgainstLoraBase(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "models", "checkpoints", "A"), 0o755)
	os.MkdirAll(filepath.Join(dir, "models", "loras", "A"), 0o755)
	cp := func(n int) string {
		b, _ := os.ReadFile(writeFakeSafetensors(t, n))
		name := fmt.Sprintf("m%d.safetensors", n)
		os.WriteFile(filepath.Join(dir, "models", "checkpoints", "A", name), b, 0o644)
		return `A\` + name
	}
	c28, c40 := cp(28), cp(40)
	p := NewProject("t", "tt")
	p.ComfyDir = dir
	// LoRA のブロック数
	for _, n := range []int{28, 40, 52} {
		if got := LoraBlocks(writeFakeLoRA(t, n)); got != n {
			t.Errorf("LoRA のブロック数 %d を %d と数えた", n, got)
		}
	}
	l40, _ := os.ReadFile(writeFakeLoRA(t, 40))
	os.WriteFile(filepath.Join(dir, "models", "loras", "A", "l40.safetensors"), l40, 0o644)
	if p.LoraBlocksByName("A/l40") != 40 || p.LoraBlocksByName("A/none") != 0 || p.LoraBlocksByName(`..\x`) != 0 {
		t.Errorf("名前から LoRA のブロック数を引けない")
	}
	cases := []struct {
		ckpt string
		ref  int
		want ckLevel
		what string
	}{
		{c28, 28, ckOK, "28 の LoRA に 28 のチェックポイント"},
		{c40, 28, ckWarn, "28 の LoRA に 40（今回の不具合）"},
		{c40, 40, ckOK, "40 の LoRA に 40（拡張版のための LoRA を作る場合。警告しない）"},
		{c28, 40, ckWarn, "40 の LoRA に 28"},
		{c40, 0, ckInfo, "LoRA の土台が不明なら、警告にしない"},
	}
	for _, c := range cases {
		_, msg, lv := p.StatusAgainst(c.ckpt, c.ref, "X")
		if lv != c.want || msg == "" {
			t.Errorf("%s: 判定 %v（期待 %v）%q", c.what, lv, c.want, msg)
		}
	}
	// 許可があれば、食い違いでも、警告にしない
	p.AllowBlockMismatch = true
	if _, _, lv := p.StatusAgainst(c40, 28, "X"); lv == ckWarn {
		t.Errorf("許可しても、警告のまま")
	}
	p.AllowBlockMismatch = false
	// 学習の土台のブロック数: 既定は 28、設定があればそれ、ローカルの土台は config.json から
	if p.TrainBlocks() != 28 {
		t.Errorf("既定の土台は 28 のはず: %d", p.TrainBlocks())
	}
	p.Train.Blocks = 40
	if p.TrainBlocks() != 40 {
		t.Errorf("設定の値を使わない")
	}
	p.Train.Blocks = 0
	local := filepath.Join(t.TempDir(), "mybase")
	os.MkdirAll(filepath.Join(local, "transformer"), 0o755)
	os.WriteFile(filepath.Join(local, "transformer", "config.json"), []byte(`{"num_layers": 40}`), 0o644)
	p.Train.BaseModel = local
	if p.TrainBlocks() != 40 {
		t.Errorf("ローカルの土台の config.json を読めない: %d", p.TrainBlocks())
	}
	p.Train.BaseModel = "someone/unknown-model"
	if p.TrainBlocks() != 0 {
		t.Errorf("分からない土台は 0 のはず: %d", p.TrainBlocks())
	}
}

func TestAutoSelectCompatibleCheckpoint(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "models", "checkpoints", "Anima"), 0o755)
	os.MkdirAll(filepath.Join(dir, "models", "checkpoints", "Other"), 0o755)
	os.MkdirAll(filepath.Join(dir, "models", "loras", "Anima"), 0o755)

	writeCkpt := func(sub, name string, blocks int) string {
		b, _ := os.ReadFile(writeFakeSafetensors(t, blocks))
		rel := filepath.Join(sub, name)
		os.WriteFile(filepath.Join(dir, "models", "checkpoints", rel), b, 0o644)
		return rel
	}
	c40 := writeCkpt("Anima", "anima_extended_40.safetensors", 40)
	c28Other := writeCkpt("Other", "other_28.safetensors", 28)
	c28Plain := writeCkpt("Anima", "anima_plain_28.safetensors", 28)
	c28Base := writeCkpt("Anima", "anima_base_28.safetensors", 28)
	_ = c28Other
	_ = c28Plain

	w := newTestWS(t)
	w.P.ComfyDir = dir
	w.P.Gen.Checkpoint = c40

	// 1. 40 ブロック選択中＋学習土台 28 ブロック → 同フォルダ内の base 付き 28 ブロックを自動選択し、警告が解消する
	picked, b, changed := w.P.AutoSelectCompatibleCheckpoint(nil)
	if !changed || b != 28 || picked != c28Base {
		t.Fatalf("28 ブロック自動選択の結果が違う: picked=%q blocks=%d changed=%v (want %q)", picked, b, changed, c28Base)
	}
	if w.P.Gen.Checkpoint != c28Base {
		t.Errorf("Gen.Checkpoint が更新されていない: %q", w.P.Gen.Checkpoint)
	}
	if blocks, msg, good := w.CheckpointStatus(); blocks != 28 || !good {
		t.Errorf("自動選択後も警告のまま: blocks=%d good=%v msg=%q", blocks, good, msg)
	}

	// 2. すでに 28 ブロックで一致していれば変更しない
	if _, _, ch := w.P.AutoSelectCompatibleCheckpoint(nil); ch {
		t.Errorf("一致済みなのに変更された")
	}

	// 3. DisableAutoBlockMatch / AllowBlockMismatch が有効なら変更しない
	w.P.Gen.Checkpoint = c40
	w.P.DisableAutoBlockMatch = true
	if _, _, ch := w.P.AutoSelectCompatibleCheckpoint(nil); ch || w.P.Gen.Checkpoint != c40 {
		t.Errorf("DisableAutoBlockMatch=true なのに自動変更された")
	}
	w.P.DisableAutoBlockMatch = false
	w.P.AllowBlockMismatch = true
	if _, _, ch := w.P.AutoSelectCompatibleCheckpoint(nil); ch || w.P.Gen.Checkpoint != c40 {
		t.Errorf("AllowBlockMismatch=true なのに自動変更された")
	}
	w.P.AllowBlockMismatch = false

	// 4. 学習土台を 40 ブロックにした場合は 40 ブロックを自動選択する
	w.P.Gen.Checkpoint = c28Base
	w.P.Train.Blocks = 40
	if picked, b, ch := w.P.AutoSelectCompatibleCheckpoint(nil); !ch || b != 40 || picked != c40 {
		t.Errorf("40 ブロック学習時の自動選択に失敗: picked=%q b=%d ch=%v", picked, b, ch)
	}

	// 5. 一致するブロック数（52）のファイルが存在しないときは既存選択を維持する
	w.P.Train.Blocks = 52
	if _, _, ch := w.P.AutoSelectCompatibleCheckpoint(nil); ch || w.P.Gen.Checkpoint != c40 {
		t.Errorf("一致候補が無いのにチェックポイントが変わった: %q", w.P.Gen.Checkpoint)
	}

	// 6. 検証用自動選択: 40 ブロック LoRA に対し 28 ブロック指定なら 40 ブロックを自動選択する
	w.P.Train.Blocks = 28
	w.P.Gen.Checkpoint = c28Base
	l40, _ := os.ReadFile(writeFakeLoRA(t, 40))
	os.WriteFile(filepath.Join(dir, "models", "loras", "Anima", "char40.safetensors"), l40, 0o644)
	if picked, b, ch := w.P.AutoSelectVerifyCheckpoint(c28Base, "Anima/char40", nil); !ch || b != 40 || picked != c40 {
		t.Errorf("検証用の 40 ブロック自動選択に失敗: picked=%q b=%d ch=%v", picked, b, ch)
	}
}

func TestSelectTargetGenModel(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "models", "checkpoints", "Anima"), 0o755)

	writeCkpt := func(name string, blocks int) string {
		b, _ := os.ReadFile(writeFakeSafetensors(t, blocks))
		rel := filepath.Join("Anima", name)
		os.WriteFile(filepath.Join(dir, "models", "checkpoints", rel), b, 0o644)
		return rel
	}
	c28 := writeCkpt("anima_base_28.safetensors", 28)
	c40 := writeCkpt("anima_deltamix_40.safetensors", 40)
	c52 := writeCkpt("anima_ext_52.safetensors", 52)

	w := newTestWS(t)
	w.P.ComfyDir = dir

	// 1. 40 ブロックモデルを利用予定の生成モデルに選択 → 構造ブロック数 40 を読み取り、28 学習→40 自動変換の計画に決まる
	b, pl := w.P.SelectTargetGenModel(c40)
	if b != 40 || w.P.TargetGenBlocks != 40 || w.P.Train.TargetBlocks != 40 {
		t.Fatalf("40 ブロック選択の反映が違う: b=%d targetGen=%d trainTarget=%d", b, w.P.TargetGenBlocks, w.P.Train.TargetBlocks)
	}
	if w.P.TargetGenCheckpoint != c40 || w.P.Gen.Checkpoint != c40 {
		t.Errorf("チェックポイント名が同期されていない: target=%q gen=%q", w.P.TargetGenCheckpoint, w.P.Gen.Checkpoint)
	}
	if !pl.Possible || !pl.NeedRemap || pl.Base != 28 || pl.Target != 40 {
		t.Errorf("40 ブロック選択時の BlockPlan が違う: %+v", pl)
	}
	// StatusOf も警告ではなく OK になる
	if sb, _, lv := w.P.StatusOf(c40); sb != 40 || lv != ckOK {
		t.Errorf("利用予定モデル選択済みなのに StatusOf が OK にならない: sb=%d lv=%v", sb, lv)
	}
	// AutoSelectCompatibleCheckpoint が利用予定モデルを勝手に上書きしない
	if _, _, ch := w.P.AutoSelectCompatibleCheckpoint(nil); ch || w.P.Gen.Checkpoint != c40 {
		t.Errorf("明示選択した利用予定モデルが勝手に書き換えられた: ch=%v ckpt=%q", ch, w.P.Gen.Checkpoint)
	}

	// 2. 52 ブロックモデルに切り替え → 目標 52 ブロックへ自動更新
	b52, pl52 := w.P.SelectTargetGenModel(c52)
	if b52 != 52 || w.P.Train.TargetBlocks != 52 || !pl52.NeedRemap || !pl52.Possible || pl52.Target != 52 {
		t.Errorf("52 ブロック切替が違う: b=%d pl=%+v", b52, pl52)
	}

	// 3. 28 ブロックモデルに切り替え → 28 ブロック一致・変換不要に自動更新
	b28, pl28 := w.P.SelectTargetGenModel(c28)
	if b28 != 28 || w.P.Train.TargetBlocks != 28 || w.P.Train.Blocks != 28 || pl28.NeedRemap || !pl28.Possible {
		t.Errorf("28 ブロック切替が違う: b=%d trainB=%d pl=%+v", b28, w.P.Train.Blocks, pl28)
	}

	// 4. ローカル 40 ブロック Diffusers ベースモデルがある場合は Train.Blocks も 40 に直接設定される
	local40 := filepath.Join(t.TempDir(), "anima40_base")
	os.MkdirAll(filepath.Join(local40, "transformer"), 0o755)
	os.WriteFile(filepath.Join(local40, "transformer", "config.json"), []byte(`{"num_layers": 40}`), 0o644)
	w.P.Train.BaseModel = local40
	b40Local, pl40Local := w.P.SelectTargetGenModel(c40)
	if b40Local != 40 || w.P.Train.Blocks != 40 || pl40Local.NeedRemap || !pl40Local.Possible {
		t.Errorf("ローカル 40 ブロック土台での直接設定が違う: b=%d trainB=%d pl=%+v", b40Local, w.P.Train.Blocks, pl40Local)
	}
}
