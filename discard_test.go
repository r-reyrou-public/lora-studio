package main

import (
	"os"
	"path/filepath"
	"testing"
)

// 破棄: マスターと設定は残し、生成物・学習済み LoRA・ログと、ComfyUI に配置した自分の LoRA だけを消す
func TestDiscardProgress(t *testing.T) {
	root := t.TempDir()
	w, err := CreateWorkspace(root, "dtest", "dtest")
	if err != nil {
		t.Fatal(err)
	}
	put := func(p string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put(w.path("master", "m.png"))
	put(w.path("stage1", "images", "s1_01.png"))
	put(w.path("stage2", "accepted", "s2_1_1.png"))
	put(w.path("loras", "_train", "dtest_base", "dtest_base.safetensors"))
	put(w.path("loras", "_train", "dtest_base", "dtest_base_blk40.safetensors"))
	put(w.path("logs", "tool.log"))
	comfy := t.TempDir()
	put(filepath.Join(comfy, "dtest_base_blk40.safetensors"))
	put(filepath.Join(comfy, "dtest_base_blk40.metadata.json"))
	put(filepath.Join(comfy, "dtest_base_blk40_other.safetensors")) // 名前が似ているだけの、別の LoRA
	put(filepath.Join(comfy, "someone_style.safetensors"))
	w.P.Master = "m.png"
	w.P.BaseLora = "Anima/dtest_base_blk40"
	w.P.Gen.Loras = []LoraSel{{Name: "Anima/dtest_base_blk40", Strength: 1}, {Name: "someone_style", Strength: 0.5}}
	w.P.Outfits = []Outfit{{Name: "o1", Prompt: "dress", Active: true}}
	w.S.Images["s2_1_1.png"] = &ImgState{File: "s2_1_1.png", Status: StAccepted}
	w.S.TrainName1 = "dtest_base"
	if err := w.Save(); err != nil {
		t.Fatal(err)
	}

	pre := w.DiscardPreview(comfy)
	if pre.Files != 5 || pre.ComfyFiles != 2 {
		t.Fatalf("確認の数が不正: %+v", pre)
	}
	sum, err := w.DiscardProgress(comfy)
	if err != nil {
		t.Fatal(err)
	}
	if sum.ComfyFiles != 2 {
		t.Fatalf("ComfyUI から消した数が不正: %+v", sum)
	}
	if !fileOK(w.path("master", "m.png")) {
		t.Fatal("マスターが消えた")
	}
	for _, p := range []string{w.path("stage1", "images", "s1_01.png"), w.path("stage2", "accepted", "s2_1_1.png"), w.path("loras", "_train", "dtest_base", "dtest_base.safetensors"), w.path("logs", "tool.log"), filepath.Join(comfy, "dtest_base_blk40.safetensors"), filepath.Join(comfy, "dtest_base_blk40.metadata.json")} {
		if _, err := os.Stat(p); err == nil {
			t.Fatalf("消えていない: %s", p)
		}
	}
	for _, p := range []string{filepath.Join(comfy, "dtest_base_blk40_other.safetensors"), filepath.Join(comfy, "someone_style.safetensors"), w.path("stage2", "accepted")} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("消してはいけないものが消えた（またはフォルダが作り直されていない）: %s", p)
		}
	}
	w2, err := OpenWorkspace(w.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(w2.S.Images) != 0 || w2.S.TrainName1 != "" || w2.P.BaseLora != "" {
		t.Fatalf("進み具合が戻っていない: %+v / base=%q", w2.S, w2.P.BaseLora)
	}
	if len(w2.P.Gen.Loras) != 1 || w2.P.Gen.Loras[0].Name != "someone_style" || len(w2.P.Outfits) != 1 || w2.P.Master != "m.png" {
		t.Fatalf("設定が残っていない: loras=%+v outfits=%+v master=%q", w2.P.Gen.Loras, w2.P.Outfits, w2.P.Master)
	}
}
