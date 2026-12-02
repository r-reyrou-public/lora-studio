package main

import (
	"path/filepath"
	"time"

	"gioui.org/layout"
)

// 開いているプロジェクトの、作成の途中の成果を、全部破棄する（マスター画像と設定は残す）

func (a *App) comfyLoraDir() string {
	if a.ws == nil || a.ws.P.ComfyDir == "" {
		return ""
	}
	return filepath.Join(a.ws.P.ComfyDir, "models", "loras", "Anima")
}

// discardBlocker: 破棄できない理由（作業の実行中など）。破棄できるなら ""
func (a *App) discardBlocker() string {
	w := a.ws
	if a.anyTaskRunning() {
		return T("生成・判定・自動の進行などの作業が実行中です。停止してから、もう一度押してください")
	}
	if snap := a.colab.Snapshot(); snap.Running || snap.Terminating {
		return T("Colab の学習が実行中です。停止してから、もう一度押してください")
	}
	for _, n := range []string{w.S.TrainName1, w.S.TrainName2} {
		if n != "" && w.TrainingAliveNow(n) {
			return T("学習が実行中です。停止してから、もう一度押してください")
		}
	}
	return ""
}

func (a *App) discardCard() layout.Widget {
	w := a.ws
	if a.discardConfirm && a.discardFor != w.Dir { // 別のプロジェクトで押した確認が、残らないように
		a.discardConfirm = false
	}
	title := Tf("このプロジェクトの作成を全部破棄（%s）", w.P.Name)
	desc := a.label("マスター画像と設定（特徴・衣装プロンプト・除外ルール・生成と学習の設定）だけを残し、生成した画像・判定の結果・学習済みの LoRA・ログを、すべて削除します。ComfyUI に配置した、このプロジェクトの LoRA も削除します。最初から作り直すときに使います。")
	if a.discardBusy.Load() {
		return a.cardW(title, desc, vgap(4), a.colored("削除しています…", colWarn))
	}
	if !a.discardConfirm {
		return a.cardW(title, desc, vgap(4), a.btnColorW("discard.ask", "全部破棄する…", colErr, func() {
			if msg := a.discardBlocker(); msg != "" {
				a.setStatus("%s", msg)
				return
			}
			a.discardInfo = w.DiscardPreview(a.comfyLoraDir())
			a.discardFor = w.Dir
			a.discardConfirm = true
		}))
	}
	info := a.discardInfo
	return a.cardW(title, desc, vgap(4),
		a.colored(Tf("プロジェクト内のファイル %d 個（%.1f MB）と、ComfyUI に配置した LoRA などのファイル %d 個を、完全に削除します。元に戻せません。よろしいですか？",
			info.Files, float64(info.Bytes)/(1<<20), info.ComfyFiles), colErr),
		vgap(4),
		a.row(
			a.btnColorW("discard.yes", "完全に削除する", colErr, func() {
				a.discardConfirm = false
				if msg := a.discardBlocker(); msg != "" {
					a.setStatus("%s", msg)
					return
				}
				a.startDiscard()
			}),
			a.btnW("discard.no", "キャンセル", func() { a.discardConfirm = false }),
		),
	)
}

func (a *App) startDiscard() {
	w := a.ws
	dir := a.comfyLoraDir()
	if !a.discardBusy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer handlePanic()
		defer func() { a.discardBusy.Store(false); a.invalidate() }()
		sum, err := w.DiscardProgress(dir)
		// 画面に残った、消した画像のキャッシュを捨てる（同じ名前の画像を作り直したとき、古い絵が出ないように）
		a.later(func() {
			a.thumbs, a.images, a.popup = nil, nil, ""
			a.review = reviewState{}
			a.resetEditors()
		})
		if err != nil {
			a.setStatus("破棄の途中で止まりました: %s", err)
			return
		}
		// LoraManager の一覧から、消した LoRA を外す
		if sum.ComfyFiles > 0 {
			if c := NewComfy(w.P.ComfyURL); c.Alive() {
				if r, gerr := c.Client.Get(c.Base + "/api/lm/loras/scan?full_rebuild=true"); gerr == nil {
					r.Body.Close()
					time.Sleep(2 * time.Second)
				}
			}
		}
		w.Logf("作成の途中の成果を、全部破棄しました（プロジェクト内 %d 個 / ComfyUI %d 個）", sum.Files, sum.ComfyFiles)
		a.setStatus("全部破棄しました（プロジェクト内のファイル %d 個・ComfyUI のファイル %d 個）。マスターと設定は残っています", sum.Files, sum.ComfyFiles)
	}()
}
