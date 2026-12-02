package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 除外した土台の画像（目視・自動・削除済み）だけを消し、生成スクリプトが作り直せる状態にする
func TestResetRejectedStage1(t *testing.T) {
	w, err := CreateWorkspace(t.TempDir(), "s1regen_tmp", "trg")
	if err != nil {
		t.Fatal(err)
	}
	gen := w.path("stage1", "gen", "dataset_x_anima", "img", "10_trg")
	os.MkdirAll(gen, 0o755)
	names := []string{"00_master_original", "01_a", "02_b", "03_c", "04_d", "05_e"}
	for _, n := range names {
		os.WriteFile(filepath.Join(gen, n+".png"), []byte("x"), 0o644)
		os.WriteFile(filepath.Join(gen, n+".txt"), []byte("x"), 0o644)
	}
	if err := w.ImportStage1(); err != nil {
		t.Fatal(err)
	}
	w.S.Images["s1_00_master_original.png"].Status = StAccepted
	w.S.Images["s1_01_a.png"].Status = StAccepted
	w.S.Images["s1_02_b.png"].Status = StRejected
	w.S.Images["s1_03_c.png"].Status = StAutoRejected
	w.S.Images["s1_04_d.png"].Status = StAutoRejected
	w.S.Images["s1_05_e.png"].Status = StPending
	w.S.Images["s2_x.png"] = &ImgState{File: "s2_x.png", Stage: 2, Status: StRejected}
	if err := w.DeleteAutoRejected("s1_04_d.png"); err != nil {
		t.Fatal(err)
	}
	acc, _, exc, pend := w.Stage1Counts()
	if acc != 1 || exc != 3 || pend != 1 {
		t.Fatalf("土台の内訳: 採用 %d 除外 %d 未選別 %d", acc, exc, pend)
	}
	n, err := w.ResetRejectedStage1()
	if err != nil || n != 3 {
		t.Fatalf("作り直し: n=%d err=%v", n, err)
	}
	for _, k := range []string{"s1_02_b.png", "s1_03_c.png", "s1_04_d.png"} {
		if w.S.Images[k] != nil {
			t.Fatalf("記録が残っています: %s", k)
		}
		base := k[len("s1_"):]
		if _, err := os.Stat(filepath.Join(gen, base)); !os.IsNotExist(err) {
			t.Fatalf("生成済みの画像が残っています（作り直されません）: %s", base)
		}
		if _, err := os.Stat(w.path("stage1", "images", k)); !os.IsNotExist(err) {
			t.Fatalf("取り込んだ画像が残っています: %s", k)
		}
	}
	for _, k := range []string{"s1_00_master_original.png", "s1_01_a.png", "s1_05_e.png", "s2_x.png"} {
		if w.S.Images[k] == nil {
			t.Fatalf("除外していない画像の記録まで消えました: %s", k)
		}
	}
	if _, err := os.Stat(filepath.Join(gen, "01_a.png")); err != nil {
		t.Fatal("採用した画像まで消えました")
	}
	if d, _ := w.stage1ProgressNow(); d != 2 { // 01_a と 05_e（マスター原本は数えない）
		t.Fatalf("生成済みの数: %d", d)
	}
	// 取り込み直すと、新しい画像として判定の待ちに入る
	os.WriteFile(filepath.Join(gen, "02_b.png"), []byte("y"), 0o644)
	os.WriteFile(filepath.Join(gen, "02_b.txt"), []byte("y"), 0o644)
	if err := w.ImportStage1(); err != nil {
		t.Fatal(err)
	}
	if im := w.S.Images["s1_02_b.png"]; im == nil || im.Status != "new" {
		t.Fatal("作り直した画像が、新しい画像として取り込まれていません")
	}
}

// 土台の画像は、既定で目視選別する（マスター原本と、目視選別しない設定だけ、そのまま採用）
func TestStage1ReviewByDefault(t *testing.T) {
	w := &Workspace{P: NewProject("x", "trg")}
	if w.stage1SkipsReview(&ImgState{File: "s1_01_a.png", Stage: 1}) {
		t.Fatal("既定で、目視選別を飛ばしています")
	}
	if !w.stage1SkipsReview(&ImgState{File: masterOrigFile, Stage: 1}) {
		t.Fatal("マスター原本は、そのまま採用するはず")
	}
	w.P.Stage1AutoAccept = true
	if !w.stage1SkipsReview(&ImgState{File: "s1_01_a.png", Stage: 1}) {
		t.Fatal("目視選別しない設定が効いていません")
	}
}

// 作り直した画像の名前が、取り消しの履歴に残らない。付属ファイルの判定は、別の LoRA を巻き込まない
func TestRegenPurgesUndoAndSidecar(t *testing.T) {
	w, err := CreateWorkspace(t.TempDir(), "s1undo_tmp", "trg")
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
	w.S.Images["s1_01_a.png"].Status = StPending
	w.S.Images["s1_02_b.png"].Status = StRejected
	w.S.Undo = []string{"s1_01_a.png|pending", "s1_02_b.png|pending"}
	if _, err := w.ResetRejectedStage1(); err != nil {
		t.Fatal(err)
	}
	if len(w.S.Undo) != 1 || w.S.Undo[0] != "s1_01_a.png|pending" {
		t.Fatalf("取り消しの履歴: %v", w.S.Undo)
	}
	for rest, want := range map[string]bool{"safetensors": true, "metadata.json": true, "preview.png": true, "v2.safetensors": false, "x.safetensors": false} {
		if isLoraSidecar(rest) != want {
			t.Fatalf("isLoraSidecar(%q) = %v", rest, !want)
		}
	}
}

// 同じ名前で作り直された画像を、読み直す
func TestEntryFreshDetectsReplacedFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.png")
	os.WriteFile(p, []byte("one"), 0o644)
	e := &imgEntry{}
	stampEntry(e, p)
	e.chk = e.chk.Add(-time.Hour)
	if !entryFresh(e, p) {
		t.Fatal("変わっていないのに、古いと判定しました")
	}
	os.WriteFile(p, []byte("changed!"), 0o644)
	e.chk = e.chk.Add(-time.Hour)
	if entryFresh(e, p) {
		t.Fatal("作り直したファイルを検知できません")
	}
}
