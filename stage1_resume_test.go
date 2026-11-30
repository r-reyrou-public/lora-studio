package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStage1ResumeAndDiscard(t *testing.T) {
	w, err := CreateWorkspace(t.TempDir(), "s1test_tmp", "trg")
	if err != nil {
		t.Fatal(err)
	}
	gen := w.path("stage1", "gen", "dataset_x_anima", "img", "10_trg")
	if err := os.MkdirAll(gen, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"00_master_original", "01_a", "02_b"} {
		os.WriteFile(filepath.Join(gen, n+".png"), []byte("x"), 0o644)
		os.WriteFile(filepath.Join(gen, n+".txt"), []byte("x"), 0o644)
	}
	os.WriteFile(filepath.Join(gen, "03_c.png"), []byte("x"), 0o644) // キャプションが無いものは、数えない
	if d, _ := w.Stage1Progress(); d != 2 {
		t.Fatalf("生成済みの数: %d（2 のはず）", d)
	}
	if err := w.ImportStage1(); err != nil {
		t.Fatal(err)
	}
	w.S.Images["s2_keep.png"] = &ImgState{File: "s2_keep.png", Stage: 2}
	if err := w.DiscardStage1(); err != nil {
		t.Fatal(err)
	}
	if d, _ := w.Stage1Progress(); d != 0 || w.Stage1Unfinished() {
		t.Fatal("破棄したのに、生成済みが残っています")
	}
	if _, err := os.Stat(w.path("stage1", "images")); !os.IsNotExist(err) {
		t.Fatal("取り込んだ土台の画像が残っています")
	}
	for k, im := range w.S.Images {
		if im.Stage == 1 {
			t.Fatalf("土台の記録が残っています: %s", k)
		}
	}
	if w.S.Images["s2_keep.png"] == nil {
		t.Fatal("2段階目の記録まで消えました")
	}
}

func TestFinalLora(t *testing.T) {
	d := `x`
	fs := []string{d + `/c_000000500.safetensors`, d + `/c_000001000.safetensors`, d + `/c_blk40.safetensors`}
	if got := filepath.Base(finalLora("c", fs)); got != "c_000001000.safetensors" {
		t.Fatalf("最後のステップを選ぶはず: %s", got)
	}
	if got := filepath.Base(finalLora("c", append(fs, d+`/c.safetensors`))); got != "c.safetensors" {
		t.Fatalf("最終の LoRA を選ぶはず: %s", got)
	}
	if finalLora("c", []string{d + `/c_blk40.safetensors`}) != "" {
		t.Fatal("変換版は選ばないはず")
	}
}

// 茶髪のキャラで、brown hair をインナーカラーとして除外しない（別の色は除外する）
func TestInnerColorIgnoresOwnHairColor(t *testing.T) {
	p := NewProject("x", "trg")
	p.Features.HairColor = "brown hair"
	if v := Evaluate(p, map[string]float64{"brown_hair": 0.95}, nil); v.Status == StAutoRejected {
		t.Fatalf("キャラの髪色で除外しました: %s", v.Rule)
	}
	if v := Evaluate(p, map[string]float64{"brown_hair": 0.95, "blonde_hair": 0.9}, nil); v.Status != StAutoRejected {
		t.Fatal("別の髪色を除外しませんでした")
	}
	p.Features.HairColor = "black hair"
	if v := Evaluate(p, map[string]float64{"brown_hair": 0.95}, nil); v.Status != StAutoRejected {
		t.Fatal("黒髪のキャラで、茶髪を除外しませんでした")
	}
}

// マスターにある特徴（large breasts）は除外せず、ネガティブにも入れない。裸・下着は、マスターにあっても除外する
func TestMasterTraitsNotRejected(t *testing.T) {
	p := NewProject("x", "trg")
	p.MasterTraits = MasterTraitsFromTags(p, map[string]float64{"large_breasts": 0.9, "nude": 0.9})
	if len(p.MasterTraits) != 1 || p.MasterTraits[0] != "large breasts" {
		t.Fatalf("特徴: %v", p.MasterTraits)
	}
	if v := Evaluate(p, map[string]float64{"large_breasts": 0.85}, nil); v.Status == StAutoRejected {
		t.Fatalf("マスターの特徴で除外しました: %s", v.Rule)
	}
	if v := Evaluate(p, map[string]float64{"huge_breasts": 0.85}, nil); v.Status != StAutoRejected {
		t.Fatal("マスターに無い、さらに大きい胸は除外するはず")
	}
	if v := Evaluate(p, map[string]float64{"nude": 0.9}, nil); v.Status != StAutoRejected {
		t.Fatal("裸は除外するはず")
	}
	if strings.Contains(p.BuildNegative(), "large breasts") {
		t.Fatal("キャラの特徴を、ネガティブに入れています")
	}
}

func TestDeleteAutoRejected(t *testing.T) {
	w, err := CreateWorkspace(t.TempDir(), "deltest_tmp", "trg")
	if err != nil {
		t.Fatal(err)
	}
	gen := w.path("stage1", "gen", "dataset_x_anima", "img", "10_trg")
	os.MkdirAll(gen, 0o755)
	for _, n := range []string{"01_a", "02_b"} {
		os.WriteFile(filepath.Join(gen, n+".png"), []byte("x"), 0o644)
		os.WriteFile(filepath.Join(gen, n+".txt"), []byte("x"), 0o644)
	}
	if err := w.ImportStage1(); err != nil {
		t.Fatal(err)
	}
	w.S.Images["s1_01_a.png"].Status = StAutoRejected
	img := w.relPath(w.S.Images["s1_01_a.png"].Rel)
	if n, err := w.DeleteAllAutoRejected(); err != nil || n != 1 {
		t.Fatalf("削除: n=%d err=%v", n, err)
	}
	if _, err := os.Stat(img); !os.IsNotExist(err) {
		t.Fatal("画像ファイルが残っています")
	}
	if w.S.Images["s1_01_a.png"].Status != StDeleted {
		t.Fatal("削除済みの記録がありません")
	}
	if acc, rej, auto, rev, pend := w.Counts(); auto != 0 || pend != 1 || acc+rej+rev != 0 {
		t.Fatalf("内訳: %d %d %d %d %d", acc, rej, auto, rev, pend)
	}
	if err := w.ImportStage1(); err != nil { // 取り込み直しても、削除した画像は戻らない
		t.Fatal(err)
	}
	if w.S.Images["s1_01_a.png"].Status != StDeleted {
		t.Fatal("削除した画像が取り込み直されました")
	}
}
