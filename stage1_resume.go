package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// 土台（1段階目）の生成の「前回の続き」と「新規（前回の破棄）」

// Stage1Progress: 前回までに生成した土台の画像の数と、全体の数（マスター原本は数えない）
func (w *Workspace) Stage1Progress() (done, total int) {
	v := w.cached("s1prog", 2*time.Second, func() any { // 画面の描画のたびに、フォルダを調べない
		d, n := w.stage1ProgressNow()
		return [2]int{d, n}
	}).([2]int)
	return v[0], v[1]
}

func (w *Workspace) stage1ProgressNow() (done, total int) {
	if b, err := os.ReadFile(filepath.Join(toolDir(), "helpers", "stage1_presets_template.json")); err == nil {
		var cfg struct {
			Presets []json.RawMessage `json:"presets"`
		}
		if json.Unmarshal(bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF}), &cfg) == nil {
			total = len(cfg.Presets)
		}
	}
	filepath.Walk(w.path("stage1", "gen"), func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(strings.ToLower(p), ".png") {
			return nil
		}
		if strings.HasPrefix(strings.ToLower(info.Name()), "00_master_original") {
			return nil
		}
		if _, e := os.Stat(strings.TrimSuffix(p, filepath.Ext(p)) + ".txt"); e == nil { // 画像とキャプションがそろったものだけ
			done++
		}
		return nil
	})
	return done, total
}

// Stage1Unfinished: 前回の生成が、途中で終わっているか
func (w *Workspace) Stage1Unfinished() bool {
	d, n := w.Stage1Progress()
	return d > 0 && (n == 0 || d < n)
}

// DiscardStage1: 前回の土台の生成結果（生成した画像・キャプション・取り込んだ画像・判定の記録）を破棄する
func (w *Workspace) DiscardStage1() error {
	var errs []string
	rm := func(p string) {
		if p == "" {
			return
		}
		if err := os.RemoveAll(p); err != nil {
			errs = append(errs, err.Error())
		}
	}
	defer w.invalidateCache("s1prog")
	rm(w.path("stage1", "gen"))
	rm(w.path("stage1", "images"))
	// 生成スクリプトが、ツールのフォルダにも控えを保存している（helpers/dataset/<名前>_anima）
	if name := w.P.Name; plainFileName(name + "_anima") {
		rm(filepath.Join(toolDir(), "helpers", "dataset", name+"_anima"))
	}
	w.mu.Lock()
	var moved []string
	for k, im := range w.S.Images {
		if im == nil || im.Stage != 1 {
			continue
		}
		if im.Rel != "" { // 自動除外などで、別のフォルダへ移した画像も消す
			moved = append(moved, w.relPath(im.Rel))
		}
		delete(w.S.Images, k)
	}
	w.mu.Unlock()
	for _, p := range moved {
		if p != "" {
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
				errs = append(errs, err.Error())
			}
		}
	}
	w.rebuildOrder()
	if err := w.Save(); err != nil {
		errs = append(errs, err.Error())
	}
	if len(errs) > 0 {
		return Te("一部のファイルを削除できませんでした: %s", strings.Join(errs, " / "))
	}
	w.Logf("前回の土台の生成結果を破棄しました")
	return nil
}
