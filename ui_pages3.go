package main

import (
	"encoding/json"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget/material"
)

type trainState struct {
	confirm string // 確認待ちの学習名
	msg     string
}

func (w *Workspace) trainNames() (s1, s2 string) {
	return w.P.Name + "_base", w.P.Name + "_anima"
}

func (a *App) pageTrain(gtx C) []layout.Widget {
	if a.ws == nil {
		return a.needWS()
	}
	w := a.ws
	p := w.P
	tr := &p.Train
	if tr.Backend == "" {
		tr.Backend = "local"
	}
	if tr.ModelArch == "" {
		tr.ModelArch = "anima"
	}
	if tr.ModelPreset == "" {
		tr.ModelPreset = MatchTrainModelPreset(tr.BaseModel, tr.ModelArch)
	}
	if tr.ColabGPU == "" {
		tr.ColabGPU = firstNonEmpty(a.set.ColabDefaultGPU, "L4")
	}
	if tr.ColabShape == "" {
		tr.ColabShape = firstNonEmpty(a.set.ColabDefaultShape, "SHAPE_STANDARD")
	}

	presets := TrainModelPresets()
	modelOpts := make([][2]string, 0, len(presets))
	for _, mp := range presets {
		modelOpts = append(modelOpts, [2]string{mp.ID, mp.Label})
	}
	curPreset := tr.ModelPreset
	selPreset, _ := FindTrainModelPreset(curPreset)

	trainDst, trainCol := a.trainBackendInfo(p)
	var backendWidgets []layout.Widget
	backendWidgets = append(backendWidgets,
		a.colored(Tf("現在の学習の実行先（選択中）: %s", trainDst), trainCol),
		a.label("工程内容: 選別済みデータセットから LoRA を学習します（下のボタンでローカル PC / Google Colab を切り替えられます）。"),
		vgap(4),
		a.label("学習の実行先（選択可）:"),
		a.choice("t.backend", tr.Backend, [][2]string{{"local", "ローカル (ai-toolkit)"}, {"colab", "Google Colab"}}, func(v string) {
			tr.Backend = v
			_ = w.Save()
		}),
		vgap(6),
		a.label("呼び出す学習モデル (選択方式):"),
		a.wrapChoices("t.modelpreset", curPreset, modelOpts, 3, func(v string) {
			tr.ModelPreset = v
			if mp, ok := FindTrainModelPreset(v); ok && mp.ID != "custom" {
				tr.ModelArch = mp.Arch
				tr.BaseModel = mp.BaseModel
				tr.Blocks = mp.Blocks
				if len(mp.Resolution) == 2 {
					tr.Resolution = append([]int(nil), mp.Resolution...)
				}
				if strings.TrimSpace(p.TargetGenCheckpoint) != "" {
					p.SelectTargetGenModel(p.TargetGenCheckpoint)
				} else if picked, b, ok := p.AutoSelectCompatibleCheckpoint(nil); ok {
					a.setStatus("ブロック数が一致するチェックポイントを自動選択しました: %s（%d ブロック）", picked, b)
				}
				a.resetEditors()
			} else if v == "custom" && tr.ModelArch == "" {
				tr.ModelArch = "anima"
			}
			_ = w.Save()
		}),
	)
	if selPreset.Note != "" {
		backendWidgets = append(backendWidgets, a.colored(Tf("選択中モデル案内: %s (推奨 GPU: %s)", selPreset.Note, selPreset.RecommendGPU), colGray))
	}
	if selPreset.NeedHFToken {
		if !hfTokenSet() {
			backendWidgets = append(backendWidgets, a.colored("注意: このモデルは Hugging Face の利用規約同意と HF トークン設定が必要です（「Colab・ログ」画面で設定できます）。", colWarn))
		}
	}
	if curPreset == "custom" {
		// カスタムのときは、学習に使うモデルを入れる欄を、選んだすぐ下に出す（下の設定の中に埋もれて、見つけにくかった）
		backendWidgets = append(backendWidgets,
			vgap(6),
			a.colored("▼ カスタムモデルの指定（学習に使うモデルを、ここで入力します）", colAccent),
			a.label("1. アーキテクチャ（モデルの種類）:"),
			a.choice("t.arch", tr.ModelArch, [][2]string{{"anima", "Anima"}, {"flux", "FLUX"}, {"sdxl", "SDXL"}, {"qwen_image", "Qwen-Image"}}, func(v string) {
				tr.ModelArch = v
				_ = w.Save()
			}),
			vgap(4),
			a.label("2. 学習に使うモデル:"),
			a.pathField("モデル", "t.base", &tr.BaseModel, "例: circlestone-labs/Anima-Base-v1.0-Diffusers", "Diffusers 形式のモデルのフォルダを選ぶ"),
			a.colored("Hugging Face の「所有者/モデル名」を入力するか、右のフォルダのボタンで、ローカルの Diffusers 形式のフォルダ（model_index.json があるフォルダ）を選びます。画像生成用のチェックポイント（.safetensors 1 個）は使えません。", colGray),
		)
		if msg := customModelWarning(tr.BaseModel, tr.Backend); msg != "" {
			backendWidgets = append(backendWidgets, a.colored(msg, colWarn))
		}
		backendWidgets = append(backendWidgets, a.btnW("t.base.save", "このモデルで保存", func() {
			tr.BaseModel = strings.TrimSpace(tr.BaseModel)
			_ = w.Save()
			a.setStatus("学習に使うモデルを保存しました: %s", tr.BaseModel)
		}))
	}
	if tr.Backend == "colab" {
		authTxt, authCol := colabAuthStatusText(a.set)
		backendWidgets = append(backendWidgets,
			vgap(6),
			a.colabGPUWidget(&tr.ColabGPU, &tr.ColabShape),
			vgap(4),
			a.row(
				a.colored(authTxt, authCol),
				a.btnW("t.opencolab", "Colab・ログ設定を開く", func() { a.page = 8 }),
			),
		)
	}

	var items []layout.Widget
	items = append(items, a.targetGenModelCard("tr", p))
	pl := p.BlockPlan()
	// ベースモデルは、プリセットで決まる（変えるときは「カスタム指定」を選び、上の欄で入力する）
	baseModelRow := a.label(Tf("ベースモデル: %s（選んだ学習モデルで決まります。別のモデルを使うときは、上で「カスタム指定（任意モデル）」を選んでください）", firstNonEmpty(tr.BaseModel, "-")))
	if curPreset == "custom" {
		baseModelRow = a.label(Tf("ベースモデル: %s（上の「カスタムモデルの指定」で変えられます）", firstNonEmpty(tr.BaseModel, "未指定")))
	}
	settingWidgets := append([]layout.Widget{}, backendWidgets...)
	settingWidgets = append(settingWidgets,
		vgap(6),
		a.colored(pl.Msg, levelColor(pl.Level)),
		a.autoBlockMatchRow("t", p),
		vgap(4),
		a.intField("土台のステップ数", "t.s1", &tr.Stage1Steps),
		a.intField("本学習のステップ数", "t.s2", &tr.Stage2Steps),
		a.intField("保存間隔（0 なら、最後のステップのものだけ保存）", "t.save", &tr.SaveEvery),
		a.floatField("学習率 lr", "t.lr", &tr.LR),
		a.intField("rank", "t.rank", &tr.Rank),
		a.intField("alpha", "t.alpha", &tr.Alpha),
		baseModelRow,
		a.intField("学習の土台の、DiT のブロック数（0 なら、ベースモデルから決める。Anima-Base = 28）", "t.blocks", &tr.Blocks),
		a.colored(Tf("現在の判定: %d ブロック。生成に使うチェックポイントと、この数が同じだと、LoRA が正しく効きます（違うと、ブロックの番号がずれます）。拡張版（40・52 ブロック）を土台に学習する場合は、その数を入れてください", p.TrainBlocks()), colGray),
		a.colored("学習用のベースモデルです（ai-toolkit が読み込む、Hugging Face 上のモデル名）。画像生成用のチェックポイントとは、別のものです。", colGray),
		a.field("既存の土台 LoRA（あれば、1段階目を省けます）", "t.baselora", &p.BaseLora, "例: Anima/my_char_anima_000002000", 1),
		a.btnW("t.save.b", "保存", func() {
			if strings.TrimSpace(p.TargetGenCheckpoint) != "" {
				p.SelectTargetGenModel(p.TargetGenCheckpoint)
			} else if picked, b, ok := p.AutoSelectCompatibleCheckpoint(nil); ok {
				a.resetEditors()
				_ = w.Save()
				a.setStatus("保存し、ブロック数が一致するチェックポイントを自動選択しました: %s（%d ブロック）", picked, b)
				return
			}
			_ = w.Save()
			a.setStatus("保存しました")
		}),
	)
	items = append(items, a.cardW("学習の設定", settingWidgets...))

	s1, s2 := w.trainNames()
	items = append(items, a.trainBlock("1段階目 土台の学習", s1, 1, tr.Stage1Steps))
	items = append(items, a.trainBlock("2段階目 本学習（ゼロから学習。土台の画像も、最終データに入れます）", s2, 2, tr.Stage2Steps))

	snap := a.colab.Snapshot()
	if tr.Backend == "colab" || snap.Running || snap.Terminating || snap.LastTerm != nil || snap.UnverifiedAlert {
		items = append(items, a.colabStatusAndChecksCard())
		if snap.Running || snap.UnverifiedAlert || snap.RuntimeName != "" {
			items = append(items, a.colabManualStopCard())
		}
	}
	items = append(items, a.colabLogViewerCard(240))
	return items
}

func (a *App) trainBlock(title, name string, stage, steps int) layout.Widget {
	w := a.ws
	logp := w.path("logs", "train_"+name+".log")
	tp := ReadTrainProgress(logp)
	colabAlive := a.colab.IsJobRunning(name)
	alive := w.TrainingAlive(name) || colabAlive
	files := a.trainFiles(stage)
	saved := w.SavedLoras(name)
	trainDst, trainCol := a.trainBackendInfo(w.P)
	stageDesc := "工程内容: 土台の採用画像から 1段階目の土台 LoRA を学習します。"
	if stage == 2 {
		stageDesc = "工程内容: 土台＋衣装入りの採用画像をまとめてゼロから本番 LoRA を学習します。"
	}
	var ws []layout.Widget
	ws = append(ws,
		a.label(stageDesc),
		a.colored(Tf("実行先（選択中）: %s  /  モデル: %s", trainDst, w.P.Train.BaseModel), trainCol),
	)
	if w.P.Train.Backend == "colab" {
		ws = append(ws, a.colored("※ Google Colab で実行するため、ローカルの ComfyUI・ai-toolkit の起動は不要です。", colGray))
	} else {
		ws = append(ws, a.colored("※ ローカル PC の ai-toolkit と GPU を使います（上の「学習の実行先」で Google Colab へ変更可）。", colGray))
	}
	ws = append(ws, a.label(Tf("学習に使う画像: %d 枚", len(files))))
	if a.train.confirm == name {
		confirmText := Tf("確認: ComfyUI のモデルを解放し、約 %d ステップの学習を始めます（%.0f 秒/ステップの目安で、数時間かかります）。学習中は、ComfyUI の生成を使わないでください。", steps, 6.0)
		if w.P.Train.Backend == "colab" {
			confirmText = Tf("確認: Google Colab (%s / %s) で %s を約 %d ステップ学習します。完了・中断時は 3重終了チェックで自動終了します。", w.P.Train.ColabGPU, w.P.Train.ColabShape, w.P.Train.BaseModel, steps)
		}
		ws = append(ws,
			a.colored(confirmText, colWarn),
			a.row(a.btnW("tr.go."+name, "開始する", func() { a.startTrain(name, stage, steps) }),
				a.btnW("tr.cancel."+name, "やめる", func() { a.train.confirm = "" })))
	} else {
		ws = append(ws, a.btnW("tr.ask."+name, "開始…", func() {
			if len(files) == 0 {
				a.train.msg = "学習に使う画像（キャプション付き）がありません"
				return
			}
			a.train.confirm = name
		}))
	}
	if alive || tp.Step > 0 {
		ws = append(ws, func(gtx C) D {
			frac := float32(0)
			if tp.Total > 0 {
				frac = float32(tp.Step) / float32(tp.Total)
			}
			st := "停止"
			if colabAlive {
				st = colabPhaseLabel(a.colab.Snapshot().Phase)
			} else if alive {
				st = "学習中"
			} else if tp.Done {
				st = "完了"
			}
			return a.progress(gtx, frac, Tf("%s  %d / %d ステップ  経過 %s  残り %s  %.1f 秒/ステップ  loss %.4f", st, tp.Step, tp.Total, tp.Elapsed, tp.Remain, tp.SecPerIt, tp.Loss))
		})
		series := ReadLossSeries(logp, 400)
		ws = append(ws, func(gtx C) D { return lossGraph(gtx, series) })
		if tp.Err != "" {
			ws = append(ws, a.colored(tp.Err, colErr))
		}
		if alive && !tp.Done && !colabAlive {
			if d := TrainLogStale(logp); d > 30*time.Minute {
				ws = append(ws, a.colored(Tf("ログが %s 以上、更新されていません。学習が止まっている可能性があります（GPU の使用率とログを確認し、必要なら「学習を止める」で止めてください）", fmtDur(d)), colWarn))
			}
		}
	}
	if snap := a.colab.Snapshot(); colabAlive && snap.RuntimeName == "" && (snap.Phase == "waiting_gpu" || snap.Phase == "creating_runtime") {
		ws = append(ws, a.btnColorW("tr.cbwait."+name, "GPU の空き待ちをやめる", colErr, func() {
			a.colab.ManualStopJob(true)
			a.setStatus("GPU の空き待ちをやめました")
		}))
	} else if colabAlive {
		ws = append(ws, a.row(
			a.btnW("tr.cbstop."+name, "手動終了コマンドを送信（保存済み回収して 3重終了）", func() {
				a.colab.ManualStopJob(true)
				a.setStatus("Colab へ手動終了コマンドを送信しました")
			}),
			a.btnW("tr.cbforce."+name, "即時強制終了", func() {
				a.colab.ManualStopJob(false)
				a.setStatus("Colab へ即時強制終了コマンドを送信しました")
			}),
		))
	} else if alive {
		ws = append(ws, a.btnW("tr.stop."+name, "学習を止める", func() {
			w.StopTraining(name)
			a.setStatus("学習を止めました（保存済みのステップは残っています）")
		}))
	}
	if len(saved) > 0 {
		pl := w.P.BlockPlan()
		ws = append(ws, a.label("保存済み:"))
		for _, f := range saved {
			f := f
			row := []layout.Widget{a.label(filepath.Base(f))}
			if stage == 1 {
				row = append(row, a.btnW("tr.use."+f, "これを土台にする", func() { a.useAsBase(f) }))
			}
			if pl.NeedRemap && pl.Possible && !strings.Contains(filepath.Base(f), Tf("_blk%d", pl.Target)) {
				targetB := pl.Target
				row = append(row, a.btnW("tr.conv."+f, Tf("%d ブロック用に変換", targetB), func() {
					go func() {
						defer handlePanic()
						cf, info, err := w.ConvertForTarget(f)
						if err != nil {
							a.setStatus("エラー: %s", err)
							return
						}
						w.invalidateCache("saved:" + name)
						a.setStatus("変換しました: %s（%s）", filepath.Base(cf), info)
					}()
				}))
			}
			ws = append(ws, a.row(row...))
		}
	}
	if a.train.msg != "" {
		ws = append(ws, a.colored(a.train.msg, colErr))
	}
	return a.cardW(title, ws...)
}

// 学習データ: 1段階目=土台の採用画像、2段階目=土台の採用画像＋本学習の採用画像
func (a *App) trainFiles(stage int) []string {
	w := a.ws
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for _, im := range w.S.Images {
		if im.Status != StAccepted || im.Caption == "" {
			continue
		}
		if stage == 1 && im.Stage != 1 {
			continue
		}
		if p := w.relPath(im.Rel); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (a *App) startTrain(name string, stage, steps int) {
	a.train.confirm, a.train.msg = "", ""
	go func() {
		defer handlePanic()
		if err := a.launchTrain(name, stage, steps); err != nil {
			a.train.msg = err.Error()
			a.invalidate()
		}
	}()
}

// launchTrain: 学習を始める（ローカル: ai-toolkit を起動、Colab: ジョブを始める）。終わるのは待たない
func (a *App) launchTrain(name string, stage, steps int) error {
	w := a.ws
	w.P.Sanitize()
	if w.P.Train.Backend == "colab" {
		gpu := w.P.Train.ColabGPU
		shape := w.P.Train.ColabShape
		if gpu == "" {
			gpu = firstNonEmpty(a.set.ColabDefaultGPU, "L4")
		}
		if shape == "" {
			shape = firstNonEmpty(a.set.ColabDefaultShape, "SHAPE_STANDARD")
		}
		if err := a.colab.StartJob(w, name, stage, steps, gpu, shape); err != nil {
			return err
		}
		a.setStatus("Colab 学習を開始しました: %s（%d ステップ / %s）", name, steps, gpu)
		return nil
	}
	if w.TrainingAliveNow(name) { // データセットを作り直す前に確かめる（動いている学習の入力を、消さないため）
		return Te("この名前の学習が、すでに動いています（%s）。止めてから、始めてください", name)
	}
	files := a.trainFiles(stage)
	c := NewComfy(w.P.ComfyURL)
	if c.Alive() {
		_ = c.Free() // ComfyUI のモデルを解放して、VRAM を空ける
		time.Sleep(3 * time.Second)
	}
	if err := w.ValidateDataset(files); err != nil {
		return err
	}
	if err := trainingResourceCheck(w.Dir); err != nil {
		return err
	}
	dir, n, err := w.BuildDataset(stage, files)
	if err != nil {
		return err
	}
	yml := w.TrainYAML(name, dir, steps)
	models := filepath.Join(w.P.ComfyDir, "models")
	if _, err := w.StartTraining(name, yml, models); err != nil {
		return err
	}
	w.S.Stage = Tf("train%d", stage)
	_ = w.Save()
	a.setStatus("学習を開始しました: %s（画像 %d 枚、%d ステップ）", name, n, steps)
	return nil
}

func (a *App) useAsBase(f string) {
	if !a.baseBusy.CompareAndSwap(false, true) { // 連打と、変換中の画面の停止を避ける
		return
	}
	go func() {
		defer handlePanic()
		defer a.baseBusy.Store(false)
		a.useAsBaseNow(f)
	}()
}

func (a *App) useAsBaseNow(f string) {
	w := a.ws
	dst, err := w.DeployLoras([]string{f}, nil)
	if err != nil || len(dst) == 0 {
		a.setStatus("エラー: %v", err)
		return
	}
	base := strings.TrimSuffix(filepath.Base(dst[0]), ".safetensors")
	if pl := w.P.BlockPlan(); pl.NeedRemap && pl.Possible { // 生成に使うチェックポイントが、土台と違う構造なら、変換したものを土台にする
		cf, info, err := w.ConvertForTarget(f)
		if err != nil {
			a.setStatus("エラー: %s", err)
			return
		}
		if cf != f {
			d2, err := w.DeployLoras([]string{cf}, nil)
			if err != nil || len(d2) == 0 {
				a.setStatus("エラー: %v", err)
				return
			}
			base = strings.TrimSuffix(filepath.Base(d2[0]), ".safetensors")
			w.Logf("%s", info)
		}
	}
	// 置いただけでは LoraManager が知らないため、再スキャンして、認識されるまで待つ（しないと /prompt が
	// 「Missing LoRA(s) in local library」で通らない）
	if c := NewComfy(w.P.ComfyURL); c.Alive() {
		deployed := filepath.Join(filepath.Dir(dst[0]), base+".safetensors")
		if err := rescanLoraManager(c, []string{deployed}, 90*time.Second); err != nil {
			w.Logf("LoraManager の再スキャン: %v", err)
		}
	}
	w.P.BaseLora = "Anima/" + base
	_ = w.Save()
	a.resetEditors()
	a.setStatus("土台の LoRA に設定しました: %s（ComfyUI の loras\\Anima に配置しました）", w.P.BaseLora)
}

func lossGraph(gtx C, vals []float64) D {
	h := gtx.Dp(unit.Dp(100))
	w := gtx.Constraints.Max.X
	size := image.Pt(w, h)
	fill(gtx, color.NRGBA{R: 0xee, G: 0xee, B: 0xf2, A: 0xff}, size)
	if len(vals) < 2 {
		return D{Size: size}
	}
	mn, mx := vals[0], vals[0]
	for _, v := range vals {
		if v < mn {
			mn = v
		}
		if v > mx {
			mx = v
		}
	}
	if mx-mn < 1e-9 {
		mx = mn + 1
	}
	var p clip.Path
	p.Begin(gtx.Ops)
	for i, v := range vals {
		x := float32(i) / float32(len(vals)-1) * float32(w)
		y := float32(h) - float32((v-mn)/(mx-mn))*float32(h-8) - 4
		if i == 0 {
			p.MoveTo(f32.Pt(x, y))
		} else {
			p.LineTo(f32.Pt(x, y))
		}
	}
	st := clip.Stroke{Path: p.End(), Width: 2}.Op().Push(gtx.Ops)
	paint.ColorOp{Color: colAccent}.Add(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
	st.Pop()
	return D{Size: size}
}

// ---------- 完了 ----------

func (a *App) pageDone(gtx C) []layout.Widget {
	if a.ws == nil {
		return a.needWS()
	}
	w := a.ws
	p := w.P
	_, s2 := w.trainNames()
	saved := w.SavedLoras(s2)
	var items []layout.Widget
	e := a.editor("done.prompt", p.CopyPrompt(), false)
	e.ReadOnly = true
	if e.Text() != p.CopyPrompt() {
		e.SetText(p.CopyPrompt())
	}
	items = append(items, a.cardW("コピーして使えるプロンプトの先頭（選択してコピーできます）",
		func(gtx C) D {
			return a.border(gtx, func(gtx C) D {
				return layout.UniformInset(unit.Dp(6)).Layout(gtx, material.Editor(a.th, e, "").Layout)
			})
		},
		a.label("トリガーワードの直後に、必ず「, 」を入れます（このプロンプトは、そうなっています）。"),
	))
	var rows []layout.Widget
	if len(saved) == 0 {
		rows = append(rows, a.label("本学習の LoRA は、まだありません。"))
	}
	for _, f := range saved {
		f := f
		rows = append(rows, a.label(filepath.Base(f)))
	}
	rows = append(rows,
		a.colored("工程内容: 完成した LoRA を ComfyUI へ配置し、LoraManager へ登録・検証画像を生成します。 / 実行先: ローカル PC（ComfyUI）", colGray),
		a.label(Tf("出力先: %s", w.path("loras", "_train", s2))),
		a.label(Tf("ComfyUI への配置先: %s", filepath.Join(p.ComfyDir, "models", "loras", "Anima"))),
		vgap(4),
		a.row(a.btnW("d.deploy", "ComfyUI の loras\\Anima に配置し、LoraManager に登録", func() { go func() { defer handlePanic(); a.deployAndRegister(saved) }() })),
	)
	items = append(items, a.cardW("LoraManager に登録する語",
		a.label("トリガーワードのチップの内容を選びます。髪型の語は入れないので、髪型を変えても衝突しません。"),
		vgap(4),
		a.choice("d.reg", p.TriggerRegister, [][2]string{{"trigger", "トリガーのみ"}, {"with_fixed", "トリガー＋髪色・瞳（保険）"}}, func(v string) { p.TriggerRegister = v; _ = w.Save() }),
		vgap(4),
		a.label(Tf("登録される語: %s", strings.Join(p.LMTriggerWords(), " / "))),
	))
	items = append(items, a.cardW("完成した LoRA", rows...))
	items = append(items, a.verifyItems(saved)...)
	items = append(items, a.cardW("使う側の注意",
		a.colored("LoraManager の TriggerWord Toggle の出力は、末尾にカンマが付きません。", colWarn),
		a.label("ワークフローの StringConcatenate の delimiter を「, 」（カンマ＋半角スペース）にしないと、トリガーワードが次の語とくっつきます（例: mychar01anime）。"),
		a.label("手作業で登録する場合: LoRA を loras\\Anima に置く → LoraManager を全件再スキャン → .metadata.json に base_model=Anima と trainedWords を書く → 再スキャン。"),
	))
	items = append(items, a.cardW("", a.btnW("d.done", "このキャラを「完了」にする", func() { w.S.Stage = "done"; _ = w.Save() })))
	return items
}

func (a *App) deployAndRegister(files []string) {
	if !a.deployBusy.CompareAndSwap(false, true) { // 連打で、配置と登録が、同時に走らないように
		return
	}
	defer a.deployBusy.Store(false)
	w := a.ws
	if len(files) == 0 {
		a.setStatus("エラー: 配置する LoRA がありません")
		return
	}
	// 生成に使うチェックポイントの、ブロック数に合わせる（必要なら、変換したものも、一緒に配置・登録する）
	if pl := w.P.BlockPlan(); pl.NeedRemap && pl.Possible {
		var conv []string
		for _, f := range files {
			cf, info, err := w.ConvertForTarget(f)
			if err != nil { // 変換できなくても、元のファイルは配置する
				w.Logf("%s: %v", filepath.Base(f), err)
				a.setStatus("変換できなかったため、元のファイルだけを配置します: %v", err)
				continue
			}
			w.Logf("%s", info)
			if cf != f {
				conv = append(conv, cf)
			}
		}
		files = append(files, conv...)
	}
	dst, err := w.DeployLoras(files, nil)
	if err != nil {
		a.setStatus("エラー: %s", err)
		return
	}
	c := NewComfy(w.P.ComfyURL)
	if !c.Alive() {
		a.setStatus("配置しました（%d 個）。ComfyUI が未接続のため、LoraManager への登録は手作業です", len(dst))
		return
	}
	if err := registerLoraManager(c, dst, w.P.LMTriggerWords()); err != nil {
		a.setStatus("配置しました。LoraManager への登録に失敗: %s", err)
		return
	}
	a.setStatus("配置と LoraManager への登録が終わりました（%d 個）", len(dst))
	beep()
}

// rescanLoraManager: LoraManager を全件再スキャンし、指定の LoRA の .metadata.json ができる（認識される）まで待つ
func rescanLoraManager(c *Comfy, files []string, timeout time.Duration) error {
	r, err := c.Client.Get(c.Base + "/api/lm/loras/scan?full_rebuild=true")
	if err != nil {
		return err
	}
	r.Body.Close()
	deadline := time.Now().Add(timeout)
	for {
		missing := ""
		for _, f := range files {
			if _, err := os.Stat(strings.TrimSuffix(f, ".safetensors") + ".metadata.json"); err != nil {
				missing = filepath.Base(f)
				break
			}
		}
		if missing == "" {
			time.Sleep(2 * time.Second) // 一覧への反映を少し待つ
			return nil
		}
		if time.Now().After(deadline) {
			return Te("LoraManager が .metadata.json を作っていません: %s", missing)
		}
		time.Sleep(2 * time.Second)
	}
}

// LoraManager: 全件再スキャン → 自動作成された .metadata.json に base_model / trainedWords を書く → 再スキャン
func registerLoraManager(c *Comfy, files []string, words []string) error {
	scan := func() error {
		r, err := c.Client.Get(c.Base + "/api/lm/loras/scan?full_rebuild=true")
		if err != nil {
			return err
		}
		r.Body.Close()
		time.Sleep(6 * time.Second)
		return nil
	}
	if err := scan(); err != nil {
		return err
	}
	for _, f := range files {
		meta := strings.TrimSuffix(f, ".safetensors") + ".metadata.json"
		b, err := os.ReadFile(meta)
		if err != nil {
			return Te("LoraManager が .metadata.json を作っていません: %s", filepath.Base(meta))
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			return err
		}
		m["base_model"] = "Anima"
		civ, _ := m["civitai"].(map[string]any)
		if civ == nil {
			civ = map[string]any{}
		}
		civ["trainedWords"] = words
		civ["baseModel"] = "Anima"
		m["civitai"] = civ
		nb, _ := json.MarshalIndent(m, "", "  ")
		if err := os.WriteFile(meta, nb, 0o644); err != nil {
			return err
		}
	}
	return scan()
}

var hfTokCache struct {
	sync.Mutex
	at  time.Time
	set bool
}

// hfTokenSet: Hugging Face のトークンが設定済みか。画面の描画のたびにファイルを読まないよう、3 秒使い回す
func hfTokenSet() bool {
	hfTokCache.Lock()
	defer hfTokCache.Unlock()
	if time.Since(hfTokCache.at) > 3*time.Second {
		st, _ := LoadColabAuth()
		hfTokCache.set = strings.TrimSpace(st.HFToken) != ""
		hfTokCache.at = time.Now()
	}
	return hfTokCache.set
}
