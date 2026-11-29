package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"gioui.org/layout"
)

// 完了画面の「検証」: トリガーだけで、髪色・瞳が保たれるかを、色の強い衣装で調べる
func (a *App) verifyItems(saved []string) []layout.Widget {
	w := a.ws
	if !a.verifyLoaded {
		a.verifyRows = w.LoadVerify()
		a.verifyLoaded = true
	}
	if a.verifyLoras == "" && len(saved) > 0 {
		var names []string
		suffix := ""
		if pl := a.ws.P.BlockPlan(); pl.NeedRemap && pl.Possible {
			suffix = fmt.Sprintf("_blk%d", pl.Target) // 変換したものを、検証する
		}
		for _, f := range saved {
			names = append(names, "Anima/"+strings.TrimSuffix(filepath.Base(f), ".safetensors")+suffix)
		}
		a.verifyLoras = strings.Join(names, "\n")
	}
	var items []layout.Widget
	items = append(items, a.cardW("検証（トリガーだけで、髪色・瞳が保たれるか）",
		a.label("色の強い衣装のプロンプトで、「トリガーのみ」と「トリガー＋髪色・瞳」を、同じシードで生成して、タグで判定します（髪色・瞳が保たれ、猫耳が出ていないものを合格とします）。"),
		a.label("検証には、LoRA が ComfyUI（LoraManager）に配置・登録されていることと、「衣装・生成設定」の有効な衣装プロンプト（最大 4 つ）が要ります。"),
		vgap(4),
		a.field("検証する LoRA", "v.loras", &a.verifyLoras, "Anima/名前（1 行に 1 つ）", 3),
		a.field("検証に使うチェックポイント（空ならプロジェクトのもの）", "v.ckpt", &w.VerifyCkpt, "Anima\\...safetensors", 1),
		a.verifyCkptLabel(),
		a.row(a.btnW("v.autoselect", "検証用に一致するチェックポイントを自動選択", func() {
			firstLora := ""
			for _, ln := range strings.Split(a.verifyLoras, "\n") {
				if ln = strings.TrimSpace(ln); ln != "" {
					firstLora = ln
					break
				}
			}
			prevDisable := w.P.DisableAutoBlockMatch
			prevAllow := w.P.AllowBlockMismatch
			w.P.DisableAutoBlockMatch = false
			w.P.AllowBlockMismatch = false
			picked, b, ok := w.P.AutoSelectVerifyCheckpoint(w.VerifyCkpt, firstLora, nil)
			w.P.DisableAutoBlockMatch = prevDisable
			w.P.AllowBlockMismatch = prevAllow
			if ok {
				w.VerifyCkpt = picked
				a.setEditor("v.ckpt", picked)
				a.resetEditors()
				a.setStatus("検証用にブロック数が一致するチェックポイントを自動選択しました: %s（%d ブロック）", picked, b)
				return
			}
			ref := w.P.LoraBlocksByName(firstLora)
			if ref == 0 {
				ref = w.P.TrainBlocks()
			}
			cur := strings.TrimSpace(w.VerifyCkpt)
			if cur == "" {
				cur = strings.TrimSpace(w.P.Gen.Checkpoint)
			}
			if ref > 0 && w.P.BlocksOf(cur) == ref {
				a.setStatus("現在のチェックポイントはすでに %d ブロックで一致しています", ref)
			} else if ref > 0 {
				a.setStatus("一致する %d ブロックのチェックポイントが checkpoints フォルダに見つかりませんでした", ref)
			} else {
				a.setStatus("学習の土台のブロック数が不明なため、自動選択できません")
			}
		})),
		vgap(4),
		a.row(
			a.btnW("v.run", "検証生成を実行", func() { a.startVerify() }),
			a.pauseResumeBtn("v.pause", a.vTask),
			a.btnColorW("v.stop", "停止", colErr, func() {
				a.vTask.Cancel()
				a.setStatus("検証を停止しました")
			}),
		),
	))
	items = append(items, a.taskCard("検証の進み具合", a.vTask))
	sum := SummarizeVerify(a.verifyRows)
	if len(sum) > 0 {
		var rows []layout.Widget
		for _, s := range sum {
			mode := T("トリガーのみ")
			if s.Mode == "chip" {
				mode = T("トリガー＋髪色・瞳")
			}
			rows = append(rows, a.label(Tf("%s / %s: 合格 %d / %d（髪色 %d、瞳 %d、猫耳 %d）", s.LoRA, mode, s.Pass, s.N, s.HairOK, s.EyesOK, s.Ears)))
		}
		mode, msg := RecommendRegister(sum)
		rows = append(rows, vgap(4), a.colored(msg, colOK))
		if mode != "" && mode != a.ws.P.TriggerRegister {
			rows = append(rows, a.btnW("v.apply", Tf("推奨を適用する（登録する語: %s）", map[string]string{"trigger": T("トリガーのみ"), "with_fixed": T("トリガー＋髪色・瞳")}[mode]), func() {
				a.ws.P.TriggerRegister = mode
				_ = a.ws.Save()
				a.setStatus("登録する語を切り替えました")
			}))
		}
		if len(a.verifyRows) > 0 && a.verifyRows[0].Ckpt != "" {
			b := a.ws.P.BlocksOf(a.verifyRows[0].Ckpt)
			rows = append(rows, a.label(Tf("検証に使ったチェックポイント: %s（%d ブロック）", a.verifyRows[0].Ckpt, b)))
			if ref := a.ws.P.LoraBlocksByName(a.verifyRows[0].LoRA); b > 0 && ref > 0 && b != ref && !a.ws.P.AllowBlockMismatch {
				rows = append(rows, a.colored(Tf("注意: この LoRA は %d ブロックの土台向けです。構造が違うと、LoRA が正しく効かず、結果が弱く見えます。%d ブロックのチェックポイントでも、検証してください", ref, ref), colWarn))
			}
		}
		rows = append(rows, a.label(Tf("画像: %s", w.verifyDir())))
		items = append(items, a.cardW("検証の結果", rows...))
	}
	return items
}

func (a *App) startVerify() {
	w := a.ws
	t := a.vTask
	if _, _, _, _, _, r, _ := t.Snap(); r {
		return
	}
	var loras []string
	for _, l := range strings.Split(a.verifyLoras, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			loras = append(loras, l)
		}
	}
	if len(loras) == 0 {
		a.setStatus("エラー: 検証する LoRA がありません")
		return
	}
	if picked, b, ok := w.P.AutoSelectVerifyCheckpoint(w.VerifyCkpt, loras[0], nil); ok {
		w.VerifyCkpt = picked
		a.setEditor("v.ckpt", picked)
		a.resetEditors()
		a.setStatus("検証用にブロック数が一致するチェックポイントを自動選択しました: %s（%d ブロック）", picked, b)
	}
	_ = w.Save()
	c := NewComfy(w.P.ComfyURL)
	t.Start("検証", len(loras)*2*4)
	go func() {
		defer handlePanic()
		err := w.RunVerify(c, a.tagger, loras, t)
		if t.Cancelled() {
			a.setStatus("検証を停止しました")
		} else if err != nil {
			a.setStatus("エラー: %s", err)
		} else {
			a.verifyRows = w.LoadVerify()
			beep()
			a.setStatus(fmt.Sprintf(T("検証が終わりました（%d 枚）"), len(a.verifyRows)))
		}
		t.Finish(err)
		a.invalidate()
	}()
}

// 検証に使うチェックポイントの構造の表示。検証する LoRA のブロック数と比べる（固定の 28 ではない）
func (a *App) verifyCkptLabel() layout.Widget {
	return func(gtx C) D {
		if a.ws == nil {
			return D{}
		}
		p := a.ws.P
		name := a.ws.VerifyCkpt
		if name == "" {
			name = p.Gen.Checkpoint
		}
		var lines []layout.FlexChild
		for _, ln := range strings.Split(a.verifyLoras, "\n") {
			ln = strings.TrimSpace(ln)
			if ln == "" {
				continue
			}
			ref := p.LoraBlocksByName(ln)
			what := Tf("LoRA（%s）", ln)
			if ref == 0 {
				ref, what = p.TrainBlocks(), T("LoRA の学習の土台")
			}
			b, msg, lv := p.StatusAgainst(name, ref, what)
			if b == 0 {
				continue
			}
			lines = append(lines, layout.Rigid(a.colored(msg, levelColor(lv))))
			if len(lines) >= 3 { // 多いときは、先頭の 3 件だけ
				break
			}
		}
		if len(lines) == 0 {
			if b, msg, lv := p.StatusOf(name); b > 0 {
				lines = append(lines, layout.Rigid(a.colored(msg, levelColor(lv))))
			}
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, lines...)
	}
}
