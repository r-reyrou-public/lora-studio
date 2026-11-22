package main

import (
	"fmt"
	"image"
	"image/color"
	"path/filepath"
	"sort"

	"gioui.org/layout"
	"gioui.org/unit"
)

// マスター画像を生成する欄。特徴・画風・ネガティブ・LoRA は、この画面の上の欄と「衣装・生成設定」の設定を使う。
func (a *App) masterGenItems() []layout.Widget {
	w := a.ws
	p := w.P
	if p.MasterGen.Count <= 0 {
		p.MasterGen = p.masterGenOrDefault()
	}
	g := &p.MasterGen
	var items []layout.Widget

	items = append(items, a.cardW("マスター画像を生成する",
		a.label("上の「キャラクターのタグ」「画風とネガティブ」と、LoRA の組み合わせを使って、ComfyUI でマスター画像の候補を作ります。気に入ったものを、マスターに採用できます。"),
		a.label("髪・瞳の色など、キャラの特徴を先に入力してください。ComfyUI を起動しておく必要があります。"),
		vgap(6),
		a.pathlessField("チェックポイント", "mg.ckpt", &p.Gen.Checkpoint, "Anima\\...safetensors"),
		a.colored(checkpointHelp, colGray),
		a.checkpointStatusLabel(),
		a.check("対応づけのノード（Anima Remap など）を使うので、ブロック数の警告を出さない", "mg.allowblk", &p.AllowBlockMismatch),
		a.row(a.btnW("mg.listck", "ComfyUI から一覧を取得", func() { a.fetchCheckpoints() })),
		a.checkpointList(),
		vgap(4),
		a.field("構図・服・背景", "mg.comp", &g.Composition, "waist up, front view, ...", 3),
		a.intField("候補の枚数", "mg.count", &g.Count),
		a.intField("幅（px）", "mg.w", &g.Width),
		a.intField("高さ（px）", "mg.h", &g.Height),
		a.intField("シード（0 なら、毎回ランダム）", "mg.seed", &g.Seed),
		a.intField("ステップ数", "mg.steps", &p.Gen.Steps),
		a.floatField("cfg", "mg.cfg", &p.Gen.CFG),
		a.field("CLIP の名前", "mg.clip", &g.ClipName, "", 1),
		a.field("VAE の名前", "mg.vae", &g.VaeName, "", 1),
		a.label(Tf("使う LoRA: %s", loraSummary(p.Gen.Loras))),
		a.label("LoRA の組み合わせは、「衣装・生成設定」の画面で変えられます。"),
		vgap(6),
		a.row(
			a.btnW("mg.go", "候補を生成する", func() { a.startMasterGen() }),
			a.btnW("mg.stop", "停止", func() { a.mTask.Cancel() }),
			a.btnW("mg.save", "保存", func() { _ = w.Save(); a.setStatus("保存しました") }),
		),
	))
	items = append(items, a.taskCard("マスター候補の生成", a.mTask))

	// 候補の一覧
	cands := w.Candidates()
	if len(cands) > 0 {
		items = append(items, func(gtx C) D {
			return a.card(gtx, T("マスターの候補"), func(gtx C) D {
				var rows []layout.FlexChild
				per := 3
				for i := 0; i < len(cands); i += per {
					end := i + per
					if end > len(cands) {
						end = len(cands)
					}
					chunk := cands[i:end]
					rows = append(rows, layout.Rigid(func(gtx C) D {
						var cols []layout.FlexChild
						for _, cp := range chunk {
							cp := cp
							cols = append(cols, layout.Flexed(1, func(gtx C) D {
								return layout.Inset{Right: unit.Dp(8), Bottom: unit.Dp(8)}.Layout(gtx, func(gtx C) D {
									e := a.loadImage(cp)
									return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
										layout.Rigid(func(gtx C) D {
											gtx.Constraints.Max.Y = gtx.Dp(unit.Dp(300))
											return fitImage(gtx, e, 1)
										}),
										layout.Rigid(func(gtx C) D {
											d, ok := a.btn(gtx, "mg.use."+cp, "これをマスターにする")
											if ok {
												a.useCandidate(cp)
											}
											return d
										}),
										layout.Rigid(func(gtx C) D {
											d, ok := a.btn(gtx, "mg.del."+cp, "候補から消す")
											if ok {
												a.deleteCandidate(cp)
											}
											return d
										}),
									)
								})
							}))
						}
						for len(cols) < per { // 最後の行の幅をそろえる
							cols = append(cols, layout.Flexed(1, func(gtx C) D { return D{Size: image.Pt(0, 0)} }))
						}
						return layout.Flex{}.Layout(gtx, cols...)
					}))
				}
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
			})
		})
	}
	return items
}

// pathlessField: ふつうの 1 行の入力欄（field と同じだが、名前を揃えるための薄い包み）
func (a *App) pathlessField(label, key string, val *string, hint string) layout.Widget {
	return a.field(label, key, val, hint, 1)
}

func (a *App) checkpointList() layout.Widget {
	a.mu.Lock()
	cks := append([]string(nil), a.ckpts...)
	a.mu.Unlock()
	if len(cks) == 0 || a.ws == nil {
		return func(gtx C) D { return D{} }
	}
	// 28 ブロック（Anima-Base と同じ構造）を先頭に。Base で学習した LoRA が、そのまま効く
	p := a.ws.P
	type item struct {
		name string
		b    int
	}
	var items []item
	for _, c := range cks {
		items = append(items, item{c, p.BlocksOf(c)})
	}
	ref := p.TrainBlocks() // LoRA の学習の土台と同じ構造のものを、先頭に
	sort.SliceStable(items, func(i, j int) bool {
		gi, gj := ref > 0 && items[i].b == ref, ref > 0 && items[j].b == ref
		return gi && !gj
	})
	var rows []layout.Widget
	rows = append(rows, a.label(Tf("見つかったチェックポイント: %d 個。押すと、上の欄に入ります。[数字] は DiT のブロック数で、✓ は LoRA の学習の土台と同じ構造です（%d ブロック）。", len(cks), ref)))
	max := len(items)
	if max > 14 {
		max = 14
	}
	for i := 0; i < max; i++ {
		it := items[i]
		label := it.name
		switch {
		case it.b > 0 && ref > 0 && it.b == ref:
			label = fmt.Sprintf("[%d ✓] %s", it.b, it.name)
		case it.b > 0 && ref > 0:
			label = fmt.Sprintf("[%d ⚠] %s", it.b, it.name)
		case it.b > 0:
			label = fmt.Sprintf("[%d] %s", it.b, it.name)
		}
		name := it.name
		rows = append(rows, a.btnW(fmt.Sprintf("mg.pick.%d", i), label, func() {
			a.ws.P.Gen.Checkpoint = name
			a.setEditor("mg.ckpt", name)
			a.setEditor("g.ckpt", name)
		}))
	}
	if len(items) > max {
		rows = append(rows, a.label(Tf("ほか %d 個（上の欄に、名前を書いてください）", len(items)-max)))
	}
	return a.col(rows...)
}

func (a *App) fetchCheckpoints() {
	url := a.ws.P.ComfyURL
	go func() {
		defer handlePanic()
		c := NewComfy(url)
		if !c.Alive() {
			a.setStatus("エラー: ComfyUI に接続できません: %s", url)
			return
		}
		cks := c.Checkpoints()
		a.mu.Lock()
		a.ckpts = cks
		a.mu.Unlock()
		if len(cks) == 0 {
			a.setStatus("エラー: チェックポイントが見つかりません")
		}
		a.invalidate()
	}()
}

func (a *App) startMasterGen() {
	w := a.ws
	if b, msg, good := w.CheckpointStatus(); b > 0 && !good {
		a.setStatus("警告: %s", msg) // 止めはしない（対応づけのノードを使う場合もある）
	}
	t := a.mTask
	if _, _, _, _, _, r, _ := t.Snap(); r {
		return
	}
	if w.P.SyncCharPrompt() {
		a.resetEditors()
	}
	w.P.Sanitize()
	_ = w.Save()
	c := NewComfy(w.P.ComfyURL)
	g := w.P.masterGenOrDefault()
	t.Start("マスター候補の生成", g.Count)
	go func() {
		defer handlePanic()
		err := w.GenerateMasterCandidates(c, t)
		if err != nil {
			a.setStatus("エラー: %s", err)
		} else {
			beep()
			a.setStatus("マスターの候補を生成しました。気に入ったものを選んでください")
		}
		t.Finish(err)
		a.invalidate()
	}()
}

func (a *App) useCandidate(path string) {
	if err := a.ws.UseCandidate(path); err != nil {
		a.setStatus("エラー: %s", err)
		return
	}
	a.setStatus("マスターに採用しました: %s", filepath.Base(path))
}

func (a *App) deleteCandidate(path string) {
	_ = removeFile(path)
	delete(a.images, path)
}

// チェックポイントの構造（ブロック数）が、LoRA の学習の土台と合っているかの表示
func (a *App) checkpointStatusLabel() layout.Widget {
	return func(gtx C) D {
		if a.ws == nil {
			return D{}
		}
		b, msg, lv := a.ws.P.StatusOf(a.ws.P.Gen.Checkpoint)
		if b == 0 {
			return D{}
		}
		return a.colored(msg, levelColor(lv))(gtx)
	}
}

func levelColor(lv ckLevel) color.NRGBA {
	switch lv {
	case ckOK:
		return colOK
	case ckWarn:
		return colWarn
	}
	return colGray
}
