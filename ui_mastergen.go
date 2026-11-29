package main

import (
	"fmt"
	"image"
	"image/color"
	"path/filepath"
	"sort"
	"strings"
	"time"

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
		a.colored("工程内容: 特徴・画風・LoRA を使ってマスター候補画像を生成します。 / 実行先: ローカル PC（ComfyUI の起動が必要）", colWarn),
		a.label("「マスター」タブの「キャラクターのタグ」「画風とネガティブ」と、LoRA の組み合わせを使って、ComfyUI でマスター画像の候補を作ります。気に入ったものを、マスターに採用できます。"),
		a.label("髪・瞳の色など、キャラの特徴を先に入力してください。ComfyUI を起動しておく必要があります。"),
		vgap(6),
		a.pathlessField("チェックポイント", "mg.ckpt", &p.Gen.Checkpoint, "Anima\\...safetensors"),
		a.colored(checkpointHelp, colGray),
		a.checkpointStatusLabel(),
		a.autoBlockMatchRow("mg", p),
		a.check("対応づけのノード（Anima Remap など）を使うので、ブロック数の警告を出さない", "mg.allowblk", &p.AllowBlockMismatch),
		a.row(a.btnW("mg.listck", "ComfyUI から一覧を取得", func() { a.fetchCheckpoints() })),
		a.checkpointList(),
		vgap(4),
		a.field("構図・服・背景", "mg.comp", &g.Composition, "waist up, front view, ...", 3),
		a.btnW("mg.tr.comp", a.translateBtnLabel(), func() {
			a.translatePromptFields(w, []trField{{ptr: &g.Composition}}, nil)
		}),
		vgap(4),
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
			a.pauseResumeBtn("mg.pause", a.mTask),
			a.btnColorW("mg.stop", "停止", colErr, func() {
				a.mTask.Cancel()
				a.setStatus("マスター候補の生成を停止しました")
			}),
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
			a.applyTargetGenModel(name)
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
		} else if a.ws != nil {
			if picked, b, ok := a.ws.P.AutoSelectCompatibleCheckpoint(cks); ok {
				a.resetEditors()
				_ = a.ws.Save()
				a.setStatus("ブロック数が一致するチェックポイントを自動選択しました: %s（%d ブロック）", picked, b)
			}
		}
		a.invalidate()
	}()
}

func (a *App) startMasterGen() {
	w := a.ws
	if picked, b, ok := w.P.AutoSelectCompatibleCheckpoint(nil); ok {
		a.resetEditors()
		_ = w.Save()
		a.setStatus("ブロック数が一致するチェックポイントを自動選択しました: %s（%d ブロック）", picked, b)
	}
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
		if t.Cancelled() {
			a.setStatus("マスター候補の生成を停止しました。生成済みの候補は下から選べます")
		} else if err != nil {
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
	a.masterTab = "master" // 採用したマスターを、すぐ確かめられるように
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

// checkpointCandidates: 利用予定の生成モデル候補一覧（ComfyUI API 取得分＋ローカル checkpoints フォルダ）を返す
func (a *App) checkpointCandidates(p *Project, force bool) []string {
	a.mu.Lock()
	apiList := append([]string(nil), a.ckpts...)
	localList := append([]string(nil), a.localCkpts...)
	needScan := force || a.localCkptsDir != p.ComfyDir || time.Since(a.localCkptsAt) > 5*time.Second
	a.mu.Unlock()

	if needScan {
		localList = p.LocalCheckpoints()
		a.mu.Lock()
		a.localCkpts = localList
		a.localCkptsDir = p.ComfyDir
		a.localCkptsAt = time.Now()
		a.mu.Unlock()
	}

	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		key := strings.ToLower(strings.ReplaceAll(s, "/", `\`))
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, s)
	}
	for _, s := range apiList {
		add(s)
	}
	for _, s := range localList {
		add(s)
	}
	return out
}

// applyTargetGenModel: 利用予定の生成モデルを設定し、構造ブロック数を読み取って LoRA 作成時の構造ブロックを自動決定する
func (a *App) applyTargetGenModel(ckpt string) {
	if a.ws == nil {
		return
	}
	p := a.ws.P
	b, pl := p.SelectTargetGenModel(ckpt)
	a.setEditor("mg.ckpt", p.Gen.Checkpoint)
	a.setEditor("g.ckpt", p.Gen.Checkpoint)
	a.resetEditors()
	_ = a.ws.Save()
	switch {
	case b > 0 && pl.NeedRemap && pl.Possible:
		a.setStatus("利用予定の生成モデルを設定しました: %s（%d ブロック）→ LoRA は %d ブロック土台で学習し、自動で %d ブロック構造へ合わせて作成します", ckpt, b, pl.Base, pl.Target)
	case b > 0 && pl.Possible:
		a.setStatus("利用予定の生成モデルを設定しました: %s（%d ブロック）→ LoRA 作成時の構造ブロックを %d ブロックに設定しました", ckpt, b, b)
	case b > 0:
		a.setStatus("利用予定の生成モデルを設定しました: %s（%d ブロック）— %s", ckpt, b, pl.Msg)
	default:
		a.setStatus("利用予定の生成モデルを設定しました: %s（構造ブロック数は自動検出できませんでした）", ckpt)
	}
	a.invalidate()
}

// pickTargetGenModelFile: エクスプローラーから .safetensors を直接選んで利用予定の生成モデルに設定する
func (a *App) pickTargetGenModelFile(p *Project) {
	go func() {
		defer handlePanic()
		f := pickFile("利用予定の生成モデル（.safetensors）", "Safetensors (*.safetensors)|*.safetensors")
		if f == "" {
			return
		}
		root := filepath.Join(p.ComfyDir, "models", "checkpoints")
		rel, err := filepath.Rel(root, f)
		if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			a.setStatus("エラー: ComfyUI の models\\checkpoints フォルダ内の .safetensors を選んでください（%s）", root)
			return
		}
		a.applyTargetGenModel(rel)
	}()
}

// targetGenModelCard: 利用予定の生成モデルを選び、構造ブロック数を自動読み取りして LoRA 作成時の構造ブロックを決めるカード
func (a *App) targetGenModelCard(keyPrefix string, p *Project) layout.Widget {
	cur := p.EffectiveTargetCheckpoint()
	curB := p.BlocksOf(cur)
	pl := p.BlockPlan()
	cands := a.checkpointCandidates(p, false)

	var ws []layout.Widget
	ws = append(ws,
		a.label("完成した LoRA を使う予定の生成モデル（チェックポイント）を選びます。選んだモデルの構造ブロック数を自動で読み取り、それに合わせて LoRA 作成時の構造ブロックを決めます。"),
		vgap(4),
	)

	if cur != "" {
		if curB > 0 {
			ws = append(ws, a.colored(Tf("選択中の利用予定生成モデル: %s（読み取った構造ブロック数: %d ブロック）", cur, curB), colAccent))
		} else {
			ws = append(ws, a.colored(Tf("選択中の利用予定生成モデル: %s（構造ブロック数: 未検出／Anima DiT 以外）", cur), colGray))
		}
	} else {
		ws = append(ws, a.colored("選択中の利用予定生成モデル: （未選択 — 下の一覧またはファイル選択から選んでください）", colWarn))
	}

	// LoRA 作成時の構造ブロック決定内容を表示
	switch {
	case curB > 0 && pl.Possible && !pl.NeedRemap:
		ws = append(ws, a.colored(Tf("LoRA 作成時の構造ブロック（自動決定）: %d ブロック（学習土台 %d ブロックと一致・そのまま正常に機能します）", curB, pl.Base), colOK))
	case curB > 0 && pl.Possible && pl.NeedRemap:
		ws = append(ws, a.colored(Tf("LoRA 作成時の構造ブロック（自動決定）: 目標 %d ブロック（%d ブロックの土台で学習し、完了後に自動で %d ブロック構造へ変換して出力します）", pl.Target, pl.Base, pl.Target), colOK))
	case curB > 0 && pl.Msg != "":
		ws = append(ws, a.colored(pl.Msg, levelColor(pl.Level)))
	}

	ws = append(ws,
		vgap(6),
		a.field("モデル名で絞り込み", keyPrefix+".tg.filter", &a.ckptFilter, "例: anima / base / v70", 1),
		a.row(
			a.btnW(keyPrefix+".tg.refresh", "一覧を更新（ローカル / ComfyUI）", func() {
				_ = a.checkpointCandidates(p, true)
				a.fetchCheckpoints()
				a.setStatus("チェックポイント一覧を更新しました")
			}),
			a.btnW(keyPrefix+".tg.pickfile", "ファイルから直接選ぶ (.safetensors)", func() {
				a.pickTargetGenModelFile(p)
			}),
		),
	)

	if len(cands) == 0 {
		ws = append(ws, vgap(4), a.colored(Tf("チェックポイントが見つかりません（%s に .safetensors を置くか、環境チェックで ComfyUI のフォルダを指定してください）", filepath.Join(p.ComfyDir, "models", "checkpoints")), colWarn))
		return a.cardW("利用予定の生成モデル（構造ブロックを自動判定）", ws...)
	}

	filter := strings.ToLower(strings.TrimSpace(a.ckptFilter))
	type ckItem struct {
		name string
		b    int
	}
	var items []ckItem
	for _, c := range cands {
		if filter != "" && !strings.Contains(strings.ToLower(c), filter) {
			continue
		}
		items = append(items, ckItem{c, p.BlocksOf(c)})
	}
	// 現在選択中を先頭、次にブロック数が読めたもの（Anima 系）、名前順
	curNorm := strings.ToLower(strings.ReplaceAll(cur, "/", `\`))
	sort.SliceStable(items, func(i, j int) bool {
		si := strings.ToLower(strings.ReplaceAll(items[i].name, "/", `\`)) == curNorm
		sj := strings.ToLower(strings.ReplaceAll(items[j].name, "/", `\`)) == curNorm
		if si != sj {
			return si
		}
		bi, bj := items[i].b > 0, items[j].b > 0
		if bi != bj {
			return bi
		}
		return items[i].name < items[j].name
	})

	ws = append(ws, vgap(4), a.label(Tf("選べる生成モデル: %d 件（押すと即座に構造ブロック数を読み取り、LoRA 作成設定へ反映します）", len(items))))
	maxShow := len(items)
	if maxShow > 12 {
		maxShow = 12
	}
	for i := 0; i < maxShow; i++ {
		it := items[i]
		name := it.name
		isSel := strings.ToLower(strings.ReplaceAll(name, "/", `\`)) == curNorm
		var lbl string
		switch {
		case isSel && it.b > 0:
			lbl = fmt.Sprintf("✓ [%d ブロック] %s", it.b, name)
		case isSel:
			lbl = fmt.Sprintf("✓ %s", name)
		case it.b > 0:
			lbl = fmt.Sprintf("[%d ブロック] %s", it.b, name)
		default:
			lbl = name
		}
		bg := colGray
		if isSel {
			bg = colAccent
		}
		ws = append(ws, a.btnColorW(fmt.Sprintf("%s.tg.pick.%d", keyPrefix, i), lbl, bg, func() {
			a.applyTargetGenModel(name)
		}), vgap(2))
	}
	if len(items) > maxShow {
		ws = append(ws, a.colored(Tf("ほか %d 件あります（上の「モデル名で絞り込み」か「ファイルから直接選ぶ」で探せます）", len(items)-maxShow), colGray))
	}
	return a.cardW("利用予定の生成モデル（構造ブロックを自動判定）", ws...)
}

// autoBlockMatchRow: 正常に LoRA が機能する同一ブロック数のチェックポイントを自動選択する設定とボタン
func (a *App) autoBlockMatchRow(keyPrefix string, p *Project) layout.Widget {
	return a.col(
		func(gtx C) D {
			autoMatch := !p.DisableAutoBlockMatch
			d := a.check("ブロック数が一致するチェックポイントを自動で選択する（LoRA が正しく効く構造に自動切替）", keyPrefix+".automatch", &autoMatch)(gtx)
			if !autoMatch != p.DisableAutoBlockMatch {
				p.DisableAutoBlockMatch = !autoMatch
				if autoMatch && !p.AllowBlockMismatch {
					a.mu.Lock()
					cks := append([]string(nil), a.ckpts...)
					a.mu.Unlock()
					if picked, b, ok := p.AutoSelectCompatibleCheckpoint(cks); ok {
						a.setEditor("mg.ckpt", picked)
						a.setEditor("g.ckpt", picked)
						a.resetEditors()
						a.setStatus("ブロック数が一致するチェックポイントを自動選択しました: %s（%d ブロック）", picked, b)
					}
				}
				if a.ws != nil {
					_ = a.ws.Save()
				}
			}
			return d
		},
		a.row(a.btnW(keyPrefix+".autoselect", "一致するチェックポイントを自動選択", func() {
			p.DisableAutoBlockMatch = false
			p.AllowBlockMismatch = false
			a.mu.Lock()
			cks := append([]string(nil), a.ckpts...)
			a.mu.Unlock()
			ref := p.TrainBlocks()
			if ref <= 0 {
				a.setStatus("学習の土台のブロック数が不明なため、自動選択できません")
				return
			}
			if picked, b, ok := p.AutoSelectCompatibleCheckpoint(cks); ok {
				a.setEditor("mg.ckpt", picked)
				a.setEditor("g.ckpt", picked)
				a.resetEditors()
				if a.ws != nil {
					_ = a.ws.Save()
				}
				a.setStatus("ブロック数が一致するチェックポイントを自動選択しました: %s（%d ブロック）", picked, b)
				return
			}
			if p.BlocksOf(p.Gen.Checkpoint) == ref {
				a.setStatus("現在のチェックポイントはすでに %d ブロックで一致しています", ref)
				return
			}
			a.setStatus("一致する %d ブロックのチェックポイントが checkpoints フォルダに見つかりませんでした", ref)
		})),
	)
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
