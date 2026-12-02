package main

import (
	"fmt"
	"image"
	"image/color"
	"sort"
	"strings"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
)

// ---------- 画像の描画 ----------

// 画像を、枠に収めて表示（scale は拡大率。1 で等倍）
func fitImage(gtx C, e *imgEntry, scale float32) D {
	if !e.ok {
		return D{}
	}
	maxW, maxH := gtx.Constraints.Max.X, gtx.Constraints.Max.Y
	s := float32(maxW) / float32(e.w)
	if sh := float32(maxH) / float32(e.h); sh < s {
		s = sh
	}
	if s > 1 {
		s = 1
	}
	s *= scale
	return widget.Image{Src: e.op, Fit: widget.Unscaled, Scale: s / gtx.Metric.PxPerDp}.Layout(gtx)
}

// ---------- 衣装・生成設定 ----------

func (a *App) pageOutfits(gtx C) []layout.Widget {
	if a.ws == nil {
		return a.needWS()
	}
	w := a.ws
	p := w.P
	var items []layout.Widget
	items = append(items, a.cardW("衣装プロンプト（色の強い衣装を、色相をばらけさせて 4 つ前後）",
		a.label("貼り付けた衣装プロンプトの全文が、そのまま生成に入ります。髪・瞳の色に引きずられやすい、色のはっきりした衣装を選んでください。"),
		a.label("同じ系統の色に偏らないようにしてください。露出の強い語は、肌を覆う服に置き換えてください（除外ルールでも外れますが、枚数が減ります）。"),
	))
	for i := range p.Outfits {
		i := i
		o := &p.Outfits[i]
		items = append(items, a.cardW("",
			a.row(a.check("使う", Tf("o.act.%d", i), &o.Active), a.btnW(Tf("o.del.%d", i), "削除", func() {
				want := *o
				a.later(func() { // 位置ではなく内容で探す（続けて押しても、別の衣装を消さない）
					for j := range p.Outfits {
						if p.Outfits[j] == want {
							p.Outfits = append(p.Outfits[:j], p.Outfits[j+1:]...)
							a.resetEditors()
							_ = w.Save()
							a.setStatus("衣装を削除しました: %s", want.Name)
							return
						}
					}
				})
			})),
			a.field("名前", Tf("o.name.%d", i), &o.Name, "例: チャイナドレス", 1),
			a.field("衣装プロンプト", Tf("o.prompt.%d", i), &o.Prompt, "貼り付け", 5),
		))
	}
	items = append(items, a.cardW("",
		a.row(a.btnW("o.add", "衣装を追加", func() {
			p.Outfits = append(p.Outfits, Outfit{Name: Tf("衣装%d", len(p.Outfits)+1), Active: true})
		}), a.btnW("o.save", "保存", func() { _ = w.Save(); a.setStatus("保存しました") })),
	))
	g := &p.Gen
	hs := strings.Join(g.HairStyles, "\n")
	items = append(items, a.cardW("髪型のバリエーション（髪色・瞳は固定のまま、髪型だけを変える）",
		a.label("髪型を変えた画像を混ぜると、髪型がトリガーに吸収されず、あとから髪型を変えやすくなります。1 行に 1 つ書きます。生成した画像は、その髪型のタグをキャプションに書きます。"),
		a.field("髪型の一覧", "g.hairstyles", &hs, "ponytail", 6),
		a.intField("元の髪型（バリエーションなし）の割合（%）", "g.basepct", &g.BaseStylePct),
	))
	g.HairStyles = nil
	for _, l := range strings.Split(hs, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			g.HairStyles = append(g.HairStyles, l)
		}
	}
	bg := strings.Join(g.Backgrounds, ", ")
	po := strings.Join(g.Poses, ", ")
	cks := ""
	items = append(items, a.targetGenModelCard("o", p))
	items = append(items, a.cardW("生成条件",
		a.field("チェックポイント", "g.ckpt", &g.Checkpoint, "Anima\\...safetensors", 1),
		a.colored(checkpointHelp, colGray),
		a.checkpointStatusLabel(),
		a.autoBlockMatchRow("g", p),
		a.check("対応づけのノード（Anima Remap など）を使うので、ブロック数の警告を出さない", "g.allowblk", &p.AllowBlockMismatch),
		a.intField("ステップ数", "g.steps", &g.Steps),
		a.floatField("cfg", "g.cfg", &g.CFG),
		a.intField("シードの基準", "g.seed", &g.SeedBase),
		a.field("背景（カンマ区切り）", "g.bg", &bg, "", 3),
		a.field("ポーズ・表情（カンマ区切り）", "g.pose", &po, "", 3),
		a.label("1つの衣装の上限（全体の %）。偏りを防ぎます。"),
		a.intField("上限 %", "g.pct", &p.MaxOutfitPct),
		a.intField("最低枚数（合格がこの数に届くまで繰り返す。超えてもよい）", "g.target", &p.Target),
		func(gtx C) D { _ = cks; return D{} },
	))
	g.Backgrounds = splitTags(bg)
	g.Poses = splitTags(po)
	// LoRA の組み合わせ
	var lr []layout.Widget
	lr = append(lr, a.label("画風 LoRA などの組み合わせと強さ。名前は LoraManager での表記です。"))
	for i := range g.Loras {
		i := i
		l := &g.Loras[i]
		lr = append(lr, a.row(a.field("名前", Tf("l.name.%d", i), &l.Name, "", 1), a.floatField("強さ", Tf("l.st.%d", i), &l.Strength),
			a.btnW(Tf("l.del.%d", i), "削除", func() {
				want := *l
				a.later(func() { // 位置ではなく内容で探す
					for j := range g.Loras {
						if g.Loras[j] == want {
							g.Loras = append(g.Loras[:j], g.Loras[j+1:]...)
							a.resetEditors()
							_ = w.Save()
							a.setStatus("LoRA を一覧から外しました")
							return
						}
					}
				})
			})))
	}
	lr = append(lr, a.btnW("l.add", "LoRA を追加", func() { g.Loras = append(g.Loras, LoraSel{Strength: 0.6}) }))
	items = append(items, a.cardW("LoRA の組み合わせ（生成用）", lr...))
	return items
}

// ---------- 生成と判定 ----------

// 実行中のタスク一覧を返す（サイドバー・一括一時停止用）
func (a *App) activeTasks() []*Task {
	all := []*Task{a.autoTask, a.mTask, a.s1Task, a.genTask, a.anaTask, a.vTask}
	var out []*Task
	for _, t := range all {
		if t == nil {
			continue
		}
		if _, _, _, _, _, r, _ := t.Snap(); r {
			out = append(out, t)
		}
	}
	return out
}

func (a *App) togglePauseTask(t *Task) {
	if t == nil {
		return
	}
	name, _, _, _, _, running, _ := t.Snap()
	if !running {
		a.setStatus("現在実行中の作業はありません")
		return
	}
	if t.TogglePause() {
		a.setStatus("一時停止しました（%s）: 現在の1件が終わった位置で待機します。「再開」で続きから進められます", name)
	} else {
		a.setStatus("作業を再開しました（%s）", name)
	}
	a.invalidate()
}

func (a *App) togglePauseTasks(tasks []*Task) {
	var running []*Task
	anyPaused := false
	for _, t := range tasks {
		if t == nil {
			continue
		}
		if _, _, _, _, _, r, _ := t.Snap(); r {
			running = append(running, t)
			if t.Paused() {
				anyPaused = true
			}
		}
	}
	if len(running) == 0 {
		a.setStatus("現在実行中の作業はありません")
		return
	}
	if anyPaused {
		for _, t := range running {
			t.Resume()
		}
		a.setStatus("作業を再開しました")
	} else {
		for _, t := range running {
			t.Pause()
		}
		a.setStatus("一時停止しました: 現在の1件が終わった位置で待機します。「再開」で続きから進められます")
	}
	a.invalidate()
}

func (a *App) pauseResumeBtn(key string, tasks ...*Task) layout.Widget {
	anyPaused := false
	anyRunning := false
	for _, t := range tasks {
		if t == nil {
			continue
		}
		if _, _, _, _, _, r, _ := t.Snap(); r {
			anyRunning = true
			if t.Paused() {
				anyPaused = true
			}
		}
	}
	if anyPaused {
		return a.btnColorW(key, "作業を再開", colOK, func() { a.togglePauseTasks(tasks) })
	}
	if anyRunning {
		return a.btnColorW(key, "一時停止", colWarn, func() { a.togglePauseTasks(tasks) })
	}
	return a.btnW(key, "一時停止", func() { a.togglePauseTasks(tasks) })
}

func (a *App) taskCard(title string, t *Task) layout.Widget {
	name, done, total, msg, errs, running, eta := t.Snap()
	paused := t.Paused()
	return a.cardW(title, func(gtx C) D {
		var kids []layout.FlexChild
		if name != "" {
			kids = append(kids, layout.Rigid(func(gtx C) D {
				if total > 0 {
					frac := float32(done) / float32(total)
					per, rest := "", ""
					if pi := t.PerItem(); pi > 0 {
						per = Tf("  1枚あたり %s", fmtDur(pi))
						rest = Tf("  残り %s", fmtDur(eta))
					}
					prefix := name
					if paused {
						prefix = Tf("【一時停止中】%s", name)
					}
					return a.progress(gtx, frac, Tf("%s: %d / %d%s%s", prefix, done, total, per, rest))
				}
				if paused {
					return a.colored(Tf("【一時停止中】%s: %s", name, msg), colWarn)(gtx)
				}
				return trBody2(a.th, name+": "+msg).Layout(gtx)
			}))
		}
		if paused {
			kids = append(kids, layout.Rigid(a.colored("一時停止中です。現在の1件が終わった位置で待機しています。「作業を再開」を押すと続きから再開します。", colWarn)))
		}
		if msg != "" && total > 0 {
			kids = append(kids, layout.Rigid(trCaption(a.th, msg).Layout))
		}
		if running {
			kids = append(kids, layout.Rigid(vgap(4)), layout.Rigid(a.row(
				a.pauseResumeBtn("tc.pause."+title, t),
				a.btnColorW("tc.stop."+title, "停止", colErr, func() {
					t.Cancel()
					a.setStatus("作業を停止しました（%s）。完了済みのデータはそのまま残っています", name)
				}),
			)))
		}
		if errs != "" {
			kids = append(kids, layout.Rigid(a.colored(errs, colErr)))
		}
		t.mu.Lock()
		th := append([]string(nil), t.Thumbs...)
		t.mu.Unlock()
		if len(th) > 0 {
			kids = append(kids, layout.Rigid(func(gtx C) D {
				var row []layout.FlexChild
				for _, p := range th {
					row = append(row, layout.Rigid(func(gtx C) D {
						return layout.Inset{Right: unit.Dp(6)}.Layout(gtx, a.thumbW(p, 180, 230))
					}))
				}
				return layout.Flex{}.Layout(gtx, row...)
			}))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, kids...)
	})
}

func (a *App) pageGen(gtx C) []layout.Widget {
	if a.ws == nil {
		return a.needWS()
	}
	w := a.ws
	p := w.P
	var items []layout.Widget
	acc, rej, auto, rev, pend := w.Counts()
	need := p.Target - acc
	genN := a.intVal("gen.n", maxInt(need, 10)+maxInt(need/2, 5))
	items = append(items, a.autoRunCard(), a.taskCard("自動の進み具合", a.autoTask))
	items = append(items, a.cardW("1段階目（土台）",
		a.colored("画像生成の実行先: ローカル PC（ComfyUI + LivePortrait の起動が必要）", colWarn),
		a.colored(Tf("タグ付け・判定の実行先（選択可）: %s [環境チェックで変更可]", a.taggerBackendInfo(p)), colAccent),
		vgap(2),
		a.label("工程内容: マスターから表情・角度・光の違いを約 26 枚つくり、タグ付け・判定を行います（学習自体は「学習」タブでローカル / Colab を選択可）。"),
		a.label("すでに使いたい LoRA がある場合は、「学習」画面で土台に指定すると、この段階を省けます。"),
		a.stage1ReviewOption(),
		a.stage1CountsLabel(),
		vgap(4),
		a.stage1Buttons(),
	))
	items = append(items, a.taskCard("土台の進み具合", a.s1Task))
	items = append(items, a.cardW("2段階目（衣装入りの生成）",
		a.colored("画像生成の実行先: ローカル PC（ComfyUI の起動が必要）", colWarn),
		a.colored(Tf("タグ付け・判定の実行先（選択可）: %s [環境チェックで変更可]", a.taggerBackendInfo(p)), colAccent),
		vgap(2),
		a.label("工程内容: 衣装・ポーズ・背景を変えた学習用画像を生成し、WD タガーでタグ付けと自動除外を行います。"),
		a.label(Tf("合格 %d 枚（最低 %d 枚）。最低枚数まで、あと %d 枚です。自動除外・目視の落選を見込んで、多めに生成します。", acc, p.Target, maxInt(need, 0))),
		a.field("生成する枚数", "gen.n.f", &a.genNStr, fmt.Sprint(genN), 1),
		a.label(Tf("使う LoRA: %s", loraSummary(a.stage2Loras()))),
		vgap(4),
		a.row(
			a.btnW("g.gen", "生成する", func() { a.startGenerate(atoiDef(a.genNStr, genN)) }),
			a.btnW("g.ana", "生成済みを判定する（タグ付け→自動除外）", func() { a.startAnalyze(a.anaTask) }),
		),
	))
	items = append(items, a.taskCard("生成の進み具合", a.genTask), a.taskCard("判定の進み具合", a.anaTask))
	items = append(items, a.cardW("枚数の内訳",
		a.label(Tf("採用 %d  /  目視で除外 %d  /  自動除外 %d  /  要確認 %d  /  未判定 %d", acc, rej, auto, rev, pend)),
	))
	// 自動除外の一覧（戻せる）
	var keys []string
	w.mu.Lock()
	for k, im := range w.S.Images {
		if im != nil && im.Status == StAutoRejected {
			keys = append(keys, k)
		}
	}
	w.mu.Unlock()
	sort.Strings(keys)
	if len(keys) > 0 {
		var rows []layout.Widget
		for _, k := range keys {
			k := k
			im, ok := w.Img(k)
			if !ok {
				continue
			}
			rule, rel := im.Rule, im.Rel
			rows = append(rows, a.row(a.thumbW(w.relPath(rel), 220, 280), a.label(k+"  "+rule),
				a.btnW("rs."+k, "戻す", func() { w.RestoreAuto(k) }),
				a.btnColorW("rd."+k, "削除", colErr, func() {
					if err := w.DeleteAutoRejected(k); err != nil {
						a.setStatus("エラー: %s", err)
						return
					}
					a.setStatus("自動除外の画像を削除しました: %s", k)
				})))
		}
		var head layout.Widget
		if a.autoDelConfirm {
			head = a.col(
				a.colored(Tf("自動除外された画像 %d 枚を、ファイルごと削除します。元に戻せません。よろしいですか？", len(keys)), colWarn),
				vgap(4),
				a.row(
					a.btnColorW("rd.all.yes", "削除する", colErr, func() {
						a.autoDelConfirm = false
						n, err := w.DeleteAllAutoRejected()
						if err != nil {
							a.setStatus("エラー: %s（%d 枚を削除したところで止まりました）", err, n)
							return
						}
						a.setStatus("自動除外の画像を %d 枚削除しました", n)
					}),
					a.btnW("rd.all.no", "キャンセル", func() { a.autoDelConfirm = false }),
				),
			)
		} else {
			head = a.btnColorW("rd.all", Tf("自動除外の画像をすべて削除（%d 枚）", len(keys)), colErr, func() { a.autoDelConfirm = true })
		}
		// 行は 1 つずつ、一覧の別の項目にする（見えている行だけを描く）。1 つのカードにまとめると、
		// 見えていない行のサムネイルまで毎回読み込み、枚数が多いと、画面が固まる
		items = append(items, a.cardW("自動除外された画像（1枚ずつ戻す・削除できます）", head))
		for _, r := range rows {
			r := r
			items = append(items, func(gtx C) D {
				return layout.Inset{Bottom: unit.Dp(6), Left: unit.Dp(10)}.Layout(gtx, r)
			})
		}
	}
	return items
}

func (a *App) intVal(key string, def int) int { return def }

func loraSummary(l []LoraSel) string {
	var s []string
	for _, x := range l {
		s = append(s, Tf("%s:%.2f", x.Name, x.Strength))
	}
	if len(s) == 0 {
		return T("（なし）")
	}
	return strings.Join(s, "  ")
}

// 2段階目の生成に使う LoRA = 画風 LoRA ＋ 土台の LoRA
func (a *App) stage2Loras() []LoraSel {
	w := a.ws
	out := append([]LoraSel(nil), w.P.Gen.Loras...)
	if w.P.BaseLora != "" {
		out = append(out, LoraSel{Name: w.P.BaseLora, Strength: 1.0})
	}
	return out
}

// stage1Buttons: 「新規に生成」「前回の続きから生成」「タグ付け・判定」。新規で前回の結果が残っていれば、破棄してよいか確認する
func (a *App) stage1Buttons() layout.Widget {
	w := a.ws
	_, _, _, _, _, running, _ := a.s1Task.Snap()
	done, total := w.Stage1Progress()
	if a.s1ConfirmReset && !running {
		msg := Tf("前回の土台の生成結果があります（%d / %d 枚）。リセットして新規に生成すると、生成済みの画像・キャプションと、その判定の結果をすべて削除します。よろしいですか？", done, total)
		if w.Stage1Unfinished() {
			msg = Tf("前回の土台の生成が、途中で止まっています（%d / %d 枚）。リセットして新規に生成すると、生成済みの画像・キャプションと、その判定の結果をすべて削除します。よろしいですか？", done, total)
		}
		return a.col(
			a.colored(msg, colWarn),
			vgap(4),
			a.row(
				a.btnColorW("g.s1.reset.yes", "削除して、新規に生成する", colErr, func() {
					a.s1ConfirmReset = false
					if err := w.DiscardStage1(); err != nil {
						a.setStatus("エラー: %s", err)
						return
					}
					a.startStage1(false)
				}),
				a.btnW("g.s1.reset.no", "キャンセル", func() { a.s1ConfirmReset = false }),
			),
		)
	}
	btns := []layout.Widget{
		a.btnW("g.s1", "土台の画像を新規に生成する", func() {
			if running || a.autoBusy() {
				a.setStatus("土台の生成は実行中です")
				return
			}
			if d, _ := w.Stage1Progress(); d > 0 {
				a.s1ConfirmReset = true // 前回の結果がある: 破棄してよいか確かめる
				return
			}
			a.startStage1(false)
		}),
	}
	if w.Stage1Unfinished() {
		btns = append(btns, a.btnColorW("g.s1.resume", Tf("前回の続きから生成する（%d / %d 枚 済み）", done, total), colOK, func() { a.startStage1(true) }))
	}
	btns = append(btns, a.btnW("g.s1ana", "土台の画像をタグ付け・判定する", func() { a.startAnalyze(a.s1Task) }))
	if acc, need, exc, _ := w.Stage1Counts(); exc > 0 && acc < need {
		btns = append(btns, a.btnColorW("g.s1.regen", Tf("除外した土台の画像を作り直す（%d 枚）", exc), colAccent, func() { a.startStage1Regen() }))
	}
	return a.row(btns...)
}

// stage1ReviewOption: 土台の画像を目視選別するか（既定: する）
func (a *App) stage1ReviewOption() layout.Widget {
	w := a.ws
	chk := a.check("土台の画像は目視選別しない（自動除外にかからなかったものを、そのまま採用する）", "g.s1.autoacc", &w.P.Stage1AutoAccept)
	return func(gtx C) D {
		old := w.P.Stage1AutoAccept
		d := chk(gtx)
		if w.P.Stage1AutoAccept != old {
			_ = w.Save()
		}
		return d
	}
}

// stage1CountsLabel: 土台の画像の 採用・最低枚数・除外・未選別
func (a *App) stage1CountsLabel() layout.Widget {
	w := a.ws
	acc, need, exc, pend := w.Stage1Counts()
	if acc+exc+pend == 0 {
		return func(gtx C) D { return D{} }
	}
	msg := Tf("土台の画像: 採用 %d / 最低 %d 枚　除外 %d　未選別 %d", acc, need, exc, pend)
	col := colOK
	switch {
	case pend > 0:
		msg += T("（「目視選別」で選別してください）")
		col = colWarn
	case acc < need && exc > 0:
		msg += T("（足りない分は「除外した土台の画像を作り直す」で作り直せます）")
		col = colWarn
	}
	return a.colored(msg, col)
}

// startStage1Regen: 除外した土台の画像を消して、その分だけ生成し直し、タグ付け・判定まで行う
func (a *App) startStage1Regen() {
	if a.autoBusy() {
		a.setStatus("自動の進行が実行中です。止めてから操作してください")
		return
	}
	w := a.ws
	t := a.s1Task
	if a.anyTaskRunning() {
		a.setStatus("ほかの作業が実行中です。終わってから、もう一度押してください")
		return
	}
	py := a.stage1Python()
	if py == "" {
		a.setStatus("エラー: Python が見つかりません")
		return
	}
	t.Start("土台の作り直し", 26)
	go func() {
		defer handlePanic()
		n, err := w.ResetRejectedStage1()
		if err == nil && n > 0 && !t.Cancelled() {
			err = w.GenerateStage1(t, py)
		}
		if err == nil && n > 0 && !t.Cancelled() {
			err = w.AnalyzeNew(a.tagger, t)
		}
		switch {
		case t.Cancelled():
			a.setStatus("土台の作り直しを停止しました。「前回の続きから生成する」で続けられます")
		case err != nil:
			a.setStatus("エラー: %s", err)
		case n == 0:
			a.setStatus("作り直す、除外した土台の画像はありません")
		default:
			beep()
			acc, need, exc, pend := w.Stage1Counts()
			a.setStatus("除外した土台の画像 %d 枚を作り直しました（採用 %d / 最低 %d、除外 %d、未選別 %d）。「目視選別」で選別してください", n, acc, need, exc, pend)
		}
		t.Finish(err)
		_ = w.Save()
		a.invalidate()
	}()
}

// startStage1: resume=true なら、前回の続き（生成済みは飛ばす）。false なら新規（呼ぶ前に、前回の結果を破棄しておく）
func (a *App) startStage1(resume bool) {
	if a.autoBusy() {
		a.setStatus("自動の進行が実行中です。止めてから操作してください")
		return
	}
	if a.anyTaskRunning() {
		a.setStatus("ほかの作業が実行中です。終わってから、もう一度押してください")
		return
	}
	w := a.ws
	if picked, b, ok := w.P.AutoSelectCompatibleCheckpoint(nil); ok {
		a.resetEditors()
		_ = w.Save()
		a.setStatus("ブロック数が一致するチェックポイントを自動選択しました: %s（%d ブロック）", picked, b)
	}
	if b, msg, good := w.CheckpointStatus(); b > 0 && !good {
		a.setStatus("警告: %s", msg) // 止めはしない（対応づけのノードを使う場合もある）
	}
	if w.P.SyncCharPrompt() {
		a.resetEditors()
	}
	t := a.s1Task
	if _, _, _, _, _, r, _ := t.Snap(); r {
		return
	}
	py := findSystemPython()
	if a.tagger.HasVenv() {
		py = a.tagger.Python()
	}
	if py == "" {
		a.setStatus("エラー: Python が見つかりません")
		return
	}
	if resume { // 生成スクリプトは、生成済みの画像を飛ばす（新規のときは、呼ぶ側で破棄してから呼ぶ）
		d, n := w.Stage1Progress()
		a.setStatus("前回の続きから、土台の生成を再開します（%d / %d 枚 済み）", d, n)
	}
	t.Start("土台の生成", 26)
	go func() {
		defer handlePanic()
		err := w.GenerateStage1(t, py)
		if t.Cancelled() {
			a.setStatus("土台の生成を停止しました。完了済みの画像は残っています")
		} else if err == nil {
			t.Set(26, 26, "完了")
			beep()
			a.setStatus("土台の画像の生成が終わりました。続けて、タグ付け・判定してください")
		} else {
			a.setStatus("エラー: %s", err)
		}
		t.Finish(err)
		_ = w.Save()
		a.invalidate()
	}()
}

func (a *App) startGenerate(n int) {
	if a.autoBusy() {
		a.setStatus("自動の進行が実行中です。止めてから操作してください")
		return
	}
	if a.anyTaskRunning() {
		a.setStatus("ほかの作業が実行中です。終わってから、もう一度押してください")
		return
	}
	w := a.ws
	if w.P.BaseLora == "" { // 画風の LoRA だけでは、顔は固定されない
		// キャラクターの LoRA なしで生成すると、顔立ちが毎回変わり、学習に使えない
		a.setStatus("土台の LoRA が設定されていません。このまま生成すると、顔立ちが毎回変わります。先に土台の学習を終えて「土台に設定」するか、「土台から衣装入りまで自動で進める」を使ってください")
		return
	}
	if picked, b, ok := w.P.AutoSelectCompatibleCheckpoint(nil); ok {
		a.resetEditors()
		_ = w.Save()
		a.setStatus("ブロック数が一致するチェックポイントを自動選択しました: %s（%d ブロック）", picked, b)
	}
	if b, msg, good := w.CheckpointStatus(); b > 0 && !good {
		a.setStatus("警告: %s", msg) // 止めはしない（対応づけのノードを使う場合もある）
	}
	w.P.Sanitize()
	if n > 5000 {
		n = 5000 // 巨大な数で、いつまでも終わらなくならないように
	}
	if w.P.SyncCharPrompt() {
		a.resetEditors()
	}
	t := a.genTask
	if _, _, _, _, _, r, _ := t.Snap(); r {
		return
	}
	if n <= 0 {
		n = 10
	}
	c := NewComfy(w.P.ComfyURL)
	loras := a.stage2Loras()
	t.Start("衣装入りの生成", n)
	go func() {
		defer handlePanic()
		err := w.GenerateOutfits(c, n, loras, 2, t)
		if t.Cancelled() {
			a.setStatus("生成を停止しました。生成済みの画像はそのまま残っています")
		} else if err != nil {
			a.setStatus("エラー: %s", err)
		} else {
			beep()
			a.setStatus("生成が終わりました。続けて「生成済みを判定する」を押してください")
		}
		t.Finish(err)
		_ = w.Save()
		a.invalidate()
	}()
}

func (a *App) startAnalyze(t *Task) {
	if a.autoBusy() {
		a.setStatus("自動の進行が実行中です。止めてから操作してください")
		return
	}
	if a.anyTaskRunning() {
		a.setStatus("ほかの作業が実行中です。終わってから、もう一度押してください")
		return
	}
	w := a.ws
	if _, _, _, _, _, r, _ := t.Snap(); r {
		return
	}
	t.Start("判定", 0)
	go func() {
		defer handlePanic()
		err := w.AnalyzeNew(a.tagger, t)
		if t.Cancelled() {
			a.setStatus("判定を停止しました。判定済みの分は保存されています")
		} else if err != nil {
			a.setStatus("エラー: %s", err)
		} else {
			beep()
			a.setStatus("判定が終わりました。目視選別に進めます")
		}
		t.Finish(err)
		a.invalidate()
	}()
}

// ---------- 目視選別 ----------

type reviewState struct {
	tag     bool
	zoom    float32
	offX    float32
	offY    float32
	fit     bool
	key     string
	inited  bool
	dragPos f32.Point
}

func (a *App) pageReview(gtx C) D {
	if a.ws == nil {
		return a.cardW("", a.colored("プロジェクトを開いてください", colWarn))(gtx)
	}
	w := a.ws
	r := &a.review
	if !r.inited {
		r.zoom, r.fit, r.inited = 1, false, true
	}
	// 判定待ちの一覧（要確認が先頭）。画面は、複製だけを見る（作業の側が、同時に書き換えても、落ちない）
	queue, total := w.ReviewQueue()
	acc, rej, _, rev, pend := w.Counts()
	cur, curOK := w.Img(r.key)
	if r.key == "" || !curOK || (cur.Status != StReview && cur.Status != StPending) {
		if len(queue) > 0 {
			r.key = queue[0]
		} else {
			r.key = ""
		}
	}
	// キー入力・ホイール
	tag := &r.tag
	// キー入力を受けるための登録は、大きさ 0 の範囲で行う。範囲を切らずに登録すると、ウィンドウ全体が
	// この画面のクリック・ドラッグの受け口になり、左のページ切り替えなどのボタンが、押しても効かなくなる
	ka := clip.Rect{}.Push(gtx.Ops)
	event.Op(gtx.Ops, tag)
	ka.Pop()
	if !gtx.Focused(tag) {
		gtx.Execute(key.FocusCmd{Tag: tag})
	}
	act := func(accept bool) {
		if r.key == "" {
			return
		}
		cur := r.key
		w.Decide(cur, accept)
		r.key = ""
		r.zoom, r.offX, r.offY, r.fit = 1, 0, 0, false
		_ = w.Save()
	}
	for {
		ev, ok := gtx.Event(
			key.Filter{Focus: tag, Name: key.NameRightArrow}, key.Filter{Focus: tag, Name: key.NameLeftArrow},
			key.Filter{Focus: tag, Name: "A"}, key.Filter{Focus: tag, Name: key.NameReturn},
			key.Filter{Focus: tag, Name: "D"}, key.Filter{Focus: tag, Name: key.NameDeleteForward},
			key.Filter{Focus: tag, Name: "Z", Required: key.ModCtrl},
			key.Filter{Focus: tag, Name: "F"},
			key.Filter{Focus: tag, Name: "+"}, key.Filter{Focus: tag, Name: "-"}, key.Filter{Focus: tag, Name: "="},
			pointer.Filter{Target: tag, Kinds: pointer.Scroll | pointer.Press | pointer.Drag, ScrollY: pointer.ScrollRange{Min: -50, Max: 50}},
		)
		if !ok {
			break
		}
		switch e := ev.(type) {
		case key.Event:
			if e.State != key.Press {
				continue
			}
			switch e.Name {
			case key.NameRightArrow:
				a.skip(queue, 1)
			case key.NameLeftArrow:
				a.skip(queue, -1)
			case "A", key.NameReturn:
				act(true)
			case "D", key.NameDeleteForward:
				act(false)
			case "Z":
				if e.Modifiers.Contain(key.ModCtrl) {
					if k := w.UndoLast(); k != "" {
						r.key = k
						_ = w.Save()
					}
				}
			case "F":
				r.fit = !r.fit
				r.offX, r.offY = 0, 0
			case "+", "=":
				r.zoom *= 1.25
				r.fit = false
			case "-":
				r.zoom /= 1.25
				r.fit = false
			}
		case pointer.Event:
			switch e.Kind {
			case pointer.Scroll:
				if e.Scroll.Y < 0 {
					r.zoom *= 1.1
				} else if e.Scroll.Y > 0 {
					r.zoom /= 1.1
				}
				r.fit = false
			case pointer.Press:
				r.dragPos = e.Position
			case pointer.Drag:
				r.offX += e.Position.X - r.dragPos.X
				r.offY += e.Position.Y - r.dragPos.Y
				r.dragPos = e.Position
			}
		}
	}
	if r.zoom < 0.1 {
		r.zoom = 0.1
	}
	if r.zoom > 8 {
		r.zoom = 8
	}
	pos := total - len(queue)
	pr := ""
	if r.key != "" {
		pr = Tf("%d / %d 枚目", minInt(pos+1, total), total)
	}
	head := func(gtx C) D {
		return a.card(gtx, "", func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(trH6(a.th, Tf("%s  採用 %d / 最低 %d  除外 %d", pr, acc, w.P.Target, rej)).Layout),
				layout.Rigid(func(gtx C) D {
					if im, ok := w.Img(r.key); ok && im.Stage == 1 {
						s1acc, s1need, _, _ := w.Stage1Counts()
						return layout.Inset{Left: unit.Dp(12)}.Layout(gtx, a.colored(Tf("土台の画像（土台の採用 %d / 最低 %d 枚）", s1acc, s1need), colAccent))
					}
					return D{}
				}),
				layout.Rigid(func(gtx C) D {
					if im, ok := w.Img(r.key); rev > 0 && ok && im.Status == StReview {
						return layout.Inset{Left: unit.Dp(12)}.Layout(gtx, a.colored("★ 要確認の画像です（髪の周辺・瞳など、怪しい点があります）", colWarn))
					}
					return D{}
				}),
			)
		})
	}
	body := func(gtx C) D {
		if r.key == "" {
			msg := "判定待ちの画像はありません。"
			s1acc, s1need, s1exc, _ := w.Stage1Counts()
			if w.P.BaseLora == "" && s1exc > 0 && s1acc < s1need {
				return a.cardW("",
					a.colored(Tf("土台の画像が最低枚数に足りません（採用 %d / 最低 %d 枚、除外 %d 枚）。除外した分を作り直してください。", s1acc, s1need, s1exc), colWarn),
					a.row(a.btnColorW("rv.s1regen", Tf("除外した土台の画像を作り直す（%d 枚）", s1exc), colAccent, func() { a.startStage1Regen() })),
				)(gtx)
			}
			if w.P.BaseLora == "" && s1acc > 0 {
				return a.cardW("",
					trH6(a.th, "判定待ちの画像はありません。").Layout,
					a.row(a.btnW("rv.s1requeue", Tf("採用済みの土台の画像を選別し直す（%d 枚）", s1acc), func() {
						if n := w.RequeueStage1(); n > 0 {
							a.setStatus("採用済みの土台の画像 %d 枚を、目視選別の待ちに戻しました", n)
						}
					})),
				)(gtx)
			}
			if acc >= w.P.Target {
				msg = "最低枚数に達しました。「学習」に進めます（さらに増やしても構いません）。"
			} else if pend == 0 {
				msg = Tf("最低枚数まであと %d 枚です。「生成と判定」で、追加の生成をしてください。", w.P.Target-acc)
			}
			return a.card(gtx, "", trH6(a.th, msg).Layout)
		}
		im, ok := w.Img(r.key)
		if !ok {
			return D{}
		}
		e := a.loadImage(w.ImgPathOf(im))
		if !e.ok && e.msg != "" {
			return a.card(gtx, "", a.colored(e.msg, colErr))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Flexed(1, func(gtx C) D {
				size := gtx.Constraints.Max
				defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
				fill(gtx, color.NRGBA{R: 0x22, G: 0x22, B: 0x22, A: 0xff}, size)
				pointer.CursorGrab.Add(gtx.Ops)
				if e.ok {
					var scale float32 = r.zoom
					if r.fit {
						s := float32(size.X) / float32(e.w)
						if sh := float32(size.Y) / float32(e.h); sh < s {
							s = sh
						}
						scale = s * r.zoom
					}
					iw, ih := float32(e.w)*scale, float32(e.h)*scale
					x := (float32(size.X)-iw)/2 + r.offX
					y := (float32(size.Y)-ih)/2 + r.offY
					st := op.Offset(image.Pt(int(x), int(y))).Push(gtx.Ops)
					widget.Image{Src: e.op, Fit: widget.Unscaled, Scale: scale / gtx.Metric.PxPerDp}.Layout(gtx)
					st.Pop()
				}
				paint.ColorOp{}.Add(gtx.Ops)
				// キー・ホイール・ドラッグを受ける範囲
				a2 := clip.Rect{Max: size}.Push(gtx.Ops)
				event.Op(gtx.Ops, tag)
				a2.Pop()
				return D{Size: size}
			}),
			layout.Rigid(func(gtx C) D {
				return layout.Inset{Top: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(a.btnW("rv.acc", "採用 (A / Enter)", func() { act(true) })), hgap(8),
						layout.Rigid(a.btnW("rv.rej", "除外 (D / Delete)", func() { act(false) })), hgap(8),
						layout.Rigid(a.btnW("rv.undo", "取り消し (Ctrl+Z)", func() {
							if k := w.UndoLast(); k != "" {
								r.key = k
								_ = w.Save()
							}
						})), hgap(8),
						layout.Rigid(a.label(Tf("拡大 %.0f%%   F: 全体表示/等倍  ←→: 前後  ホイール・+/-: 拡大縮小  ドラッグ: 移動", r.zoom*100))),
					)
				})
			}),
		)
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, layout.Rigid(head), layout.Flexed(1, body))
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func (a *App) skip(queue []string, d int) {
	if len(queue) == 0 {
		return
	}
	i := 0
	for j, k := range queue {
		if k == a.review.key {
			i = j
		}
	}
	i = (i + d + len(queue)) % len(queue)
	a.review.key = queue[i]
	a.review.zoom, a.review.offX, a.review.offY, a.review.fit = 1, 0, 0, false
}
