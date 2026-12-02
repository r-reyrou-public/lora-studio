package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCustomModelWarning(t *testing.T) {
	dir := t.TempDir()
	if customModelWarning("", "local") == "" {
		t.Fatal("空なのに注意が出ない")
	}
	if customModelWarning("owner/model", "colab") != "" {
		t.Fatal("正しい Hugging Face 名なのに注意が出た")
	}
	if customModelWarning("model.safetensors", "local") == "" || customModelWarning("a/b/c", "local") == "" {
		t.Fatal("名前の形の誤りに注意が出ない")
	}
	if customModelWarning(dir, "colab") == "" {
		t.Fatal("Colab でローカルのフォルダなのに注意が出ない")
	}
	if customModelWarning(dir, "local") == "" {
		t.Fatal("model_index.json が無いのに注意が出ない")
	}
	_ = os.WriteFile(filepath.Join(dir, "model_index.json"), []byte("{}"), 0o644)
	if customModelWarning(dir, "local") != "" {
		t.Fatal("正しい Diffusers フォルダなのに注意が出た")
	}
}
