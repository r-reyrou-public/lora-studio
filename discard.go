package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// 作成の途中の成果を、すべて破棄する（マスター画像と、プロジェクトの設定だけ残す）

// discardDirs: 破棄するフォルダ（プロジェクトからの相対パス）。master は残す
var discardDirs = []string{"stage1", "stage2", "loras", "logs"}

type DiscardSummary struct {
	Files      int   // 消したファイルの数（プロジェクト内）
	Bytes      int64 // その大きさ
	ComfyFiles int   // ComfyUI から消したファイルの数（LoRA と LoraManager の付属ファイル）
}

// DiscardPreview: 消すものの数と大きさ（確認の表示用）
func (w *Workspace) DiscardPreview(comfyLoraDir string) DiscardSummary {
	var s DiscardSummary
	for _, d := range discardDirs {
		_ = filepath.WalkDir(w.path(d), func(p string, e fs.DirEntry, err error) error {
			if err == nil && !e.IsDir() {
				s.Files++
				if fi, ierr := e.Info(); ierr == nil {
					s.Bytes += fi.Size()
				}
			}
			return nil
		})
	}
	s.ComfyFiles = len(w.deployedCopies(comfyLoraDir))
	return s
}

// projectLoraStems: このプロジェクトで作った LoRA のファイル名（拡張子なし）
func (w *Workspace) projectLoraStems() map[string]bool {
	stems := map[string]bool{}
	_ = filepath.WalkDir(w.path("loras"), func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() && strings.EqualFold(filepath.Ext(p), ".safetensors") {
			stems[strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))] = true
		}
		return nil
	})
	return stems
}

// deployedCopies: ComfyUI の LoRA フォルダにある、このプロジェクトの LoRA と、その付属ファイル（.metadata.json・プレビューなど）。
// プロジェクトの loras フォルダにあるファイルと、同じ名前のものだけを対象にする（ほかの LoRA は消さない）
func (w *Workspace) deployedCopies(comfyLoraDir string) []string {
	if comfyLoraDir == "" {
		return nil
	}
	stems := w.projectLoraStems()
	if len(stems) == 0 {
		return nil
	}
	ents, err := os.ReadDir(comfyLoraDir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		n := e.Name()
		for st := range stems {
			// 名前が完全に同じ LoRA と、その付属ファイルだけ（例: x.safetensors、x.metadata.json、x.preview.png）。
			// 「x.v2.safetensors」のような、別の LoRA は消さない
			if rest, ok := strings.CutPrefix(n, st+"."); ok && isLoraSidecar(rest) {
				out = append(out, filepath.Join(comfyLoraDir, n))
				break
			}
		}
	}
	return out
}

// DiscardProgress: 生成した画像・判定・学習済みの LoRA・ログを削除し、マスターを設定した直後の状態に戻す。
// マスター画像・特徴・衣装プロンプト・除外ルール・生成と学習の設定は残す。
// comfyLoraDir が空でなければ、そこに配置した、このプロジェクトの LoRA も削除する
func (w *Workspace) DiscardProgress(comfyLoraDir string) (DiscardSummary, error) {
	if w.Dir == "" || !fileOK(w.path("project.json")) {
		return DiscardSummary{}, Te("プロジェクトのフォルダが見つかりません: %s", w.Dir)
	}
	sum := w.DiscardPreview(comfyLoraDir)
	stems := w.projectLoraStems()

	// 1. ComfyUI に配置したコピー（プロジェクトの LoRA の名前を、消す前に集める）
	sum.ComfyFiles = 0
	for _, f := range w.deployedCopies(comfyLoraDir) {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			return sum, Te("ComfyUI の LoRA を削除できません: %w", err)
		}
		sum.ComfyFiles++
	}

	// 2. プロジェクトの中
	for _, d := range discardDirs {
		if err := os.RemoveAll(w.path(d)); err != nil {
			return sum, Te("削除できません: %s: %w", d, err)
		}
	}
	_ = os.Remove(w.path("state.json.bak"))
	w.mu.Lock()
	w.lastBak = time.Now() // このあとの保存で、破棄前の state.json を、バックアップに残さない
	w.mu.Unlock()

	// 3. 進み具合と、消した LoRA を指す設定を戻す
	isOwn := func(name string) bool { // 例: Anima/my_char_base_blk40
		n := filepath.Base(filepath.FromSlash(name))
		return stems[strings.TrimSuffix(n, ".safetensors")]
	}
	w.mu.Lock()
	w.S = &State{Stage: "master", Images: map[string]*ImgState{}}
	if isOwn(w.P.BaseLora) {
		w.P.BaseLora = ""
	}
	var keep []LoraSel
	for _, l := range w.P.Gen.Loras {
		if !isOwn(l.Name) {
			keep = append(keep, l)
		}
	}
	w.P.Gen.Loras = keep
	w.cache = nil
	w.mu.Unlock()

	if err := w.Ensure(); err != nil {
		return sum, err
	}
	return sum, w.Save()
}

// isLoraSidecar: LoRA の名前（拡張子なし）に続く部分が、LoRA 本体か、その付属ファイルか
func isLoraSidecar(rest string) bool {
	rest = strings.ToLower(rest)
	switch rest {
	case "safetensors", "metadata.json", "civitai.info", "info", "json", "yaml", "txt",
		"png", "jpg", "jpeg", "webp", "mp4", "gif":
		return true
	}
	return strings.HasPrefix(rest, "preview.") || strings.HasPrefix(rest, "cover.")
}
