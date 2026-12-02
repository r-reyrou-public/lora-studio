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

// stage1SkipsReview: 目視選別を通さず採用する土台の画像か（マスター原本、または目視選別をしない設定）。
// w.mu を持ったまま呼んでよい
func (w *Workspace) stage1SkipsReview(im *ImgState) bool {
	return im != nil && (im.File == masterOrigFile || w.P.Stage1AutoAccept)
}

// stage1Excluded: 作り直しの対象になる、除外された土台の画像の状態か
func stage1Excluded(st string) bool {
	return st == StRejected || st == StAutoRejected || st == StDeleted
}

// Stage1Counts: 土台の画像（マスター原本を除く）の 採用・最低枚数（生成パターンの数）・除外（作り直せる）・未選別 の数
func (w *Workspace) Stage1Counts() (acc, need, excluded, pending int) {
	_, need = w.Stage1Progress()
	if need <= 0 {
		need = 25
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, im := range w.S.Images {
		if im == nil || im.Stage != 1 || im.File == masterOrigFile {
			continue
		}
		switch {
		case im.Status == StAccepted:
			acc++
		case stage1Excluded(im.Status):
			excluded++
		case im.Status == StPending || im.Status == StReview:
			pending++ // 目視選別の待ち（タグ付けがまだのものは、数えない）
		}
	}
	return
}

// ResetRejectedStage1: 除外した（目視・自動・削除済みの）土台の画像を、作り直すために消す。
// 生成スクリプトは、無い画像だけを生成するので、このあと土台の生成を続きから行えば、消した分だけが新しく生成される
// （シードは毎回ランダム）。消した数を返す
func (w *Workspace) ResetRejectedStage1() (int, error) {
	type target struct{ key, rel, preset string }
	var ts []target
	w.mu.Lock()
	for k, im := range w.S.Images {
		if im == nil || im.Stage != 1 || im.File == masterOrigFile || !stage1Excluded(im.Status) {
			continue
		}
		preset := strings.TrimPrefix(im.File, "s1_")
		if !plainFileName(preset) || !strings.HasSuffix(strings.ToLower(preset), ".png") {
			continue
		}
		ts = append(ts, target{k, im.Rel, preset})
	}
	w.mu.Unlock()
	if len(ts) == 0 {
		return 0, nil
	}
	defer w.invalidateCache("s1prog")
	want := map[string]bool{}
	for _, t := range ts {
		want[strings.ToLower(t.preset)] = true
	}
	var errs []string
	rmPair := func(p string) { // 画像と、同じ名前のキャプション
		for _, f := range []string{p, strings.TrimSuffix(p, filepath.Ext(p)) + ".txt"} {
			if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
				errs = append(errs, err.Error())
			}
		}
	}
	// 生成スクリプトの出力（stage1/gen）と、ツール側の控え（helpers/dataset/<名前>_anima）
	roots := []string{w.path("stage1", "gen")}
	if name := w.P.Name; plainFileName(name + "_anima") {
		roots = append(roots, filepath.Join(toolDir(), "helpers", "dataset", name+"_anima"))
	}
	for _, root := range roots {
		var hits []string
		filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() && want[strings.ToLower(info.Name())] {
				hits = append(hits, p)
			}
			return nil
		})
		for _, p := range hits {
			rmPair(p)
		}
	}
	for _, t := range ts {
		if t.rel != "" {
			if p := w.relPath(t.rel); p != "" {
				rmPair(p)
			}
		}
		if p := w.path("stage1", "images", "s1_"+t.preset); p != "" {
			rmPair(p)
		}
	}
	if len(errs) > 0 {
		return 0, Te("一部のファイルを削除できませんでした: %s", strings.Join(errs, " / "))
	}
	w.mu.Lock()
	gone := map[string]bool{}
	for _, t := range ts {
		delete(w.S.Images, t.key) // 記録も消す（取り込み直したとき、新しい画像として判定する）
		gone[t.key] = true
	}
	// 取り消しの履歴にも、消した画像が残る。作り直した同じ名前の画像を、古い状態に戻してしまわないよう除く
	undo := w.S.Undo[:0]
	for _, u := range w.S.Undo {
		if k, _, _ := strings.Cut(u, "|"); !gone[k] {
			undo = append(undo, u)
		}
	}
	w.S.Undo = undo
	w.mu.Unlock()
	w.rebuildOrder()
	if err := w.Save(); err != nil {
		return len(ts), err
	}
	w.Logf("除外した土台の画像 %d 枚を、作り直すために削除しました", len(ts))
	return len(ts), nil
}

// RequeueStage1: 採用済みの土台の画像（マスター原本を除く）を、目視選別の待ちに戻す。戻した数を返す
func (w *Workspace) RequeueStage1() int {
	w.mu.Lock()
	n := 0
	for _, im := range w.S.Images {
		if im != nil && im.Stage == 1 && im.File != masterOrigFile && im.Status == StAccepted {
			im.Status = StPending
			n++
		}
	}
	w.mu.Unlock()
	if n > 0 {
		w.rebuildOrder()
		_ = w.Save()
		w.Logf("採用済みの土台の画像 %d 枚を、目視選別の待ちに戻しました", n)
	}
	return n
}
