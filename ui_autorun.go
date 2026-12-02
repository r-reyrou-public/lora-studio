package main

import (
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gioui.org/layout"
)

// 土台の生成 → 土台の判定 → 土台の学習 → 衣装入りの生成 → 判定 を、順番に自動で進める。
// 終わっている工程は飛ばす（途中で止めても、もう一度押せば、続きから進む）。

const autoSteps = 5

func (a *App) autoRunCard() layout.Widget {
	w := a.ws
	_, _, _, _, _, running, _ := a.autoTask.Snap()
	ws := []layout.Widget{
		a.label("「土台の画像の生成 → 土台のタグ付け・判定 → 土台の学習 → 衣装入りの生成 → タグ付け・判定」を、順番に自動で進めます。終わっている工程は飛ばします（途中で止めても、もう一度押せば続きから進みます）。"),
		a.label("土台の LoRA がすでに設定されている場合は、土台の 3 工程を飛ばします。最後の目視選別は、手で行ってください。"),
		a.label("土台の画像を目視選別する設定のときは、土台の判定のあとで止まります。選別してから、もう一度押すと、除外した分を作り直して（最低枚数に足りるまで）、学習へ進みます。"),
	}
	if running {
		return a.cardW("土台から衣装入りまで自動で進める", ws...)
	}
	if a.autoConfirm {
		steps := w.P.Train.Stage1Steps
		msg := Tf("確認: 途中で土台の学習（約 %d ステップ、数時間）を行います。学習中は ComfyUI のモデルを解放するため、ComfyUI で別の生成をしないでください。ComfyUI は起動しておいてください。", steps)
		if w.P.BaseLora != "" {
			msg = Tf("確認: 土台の LoRA（%s）が設定済みのため、土台の工程を飛ばし、衣装入りの生成と判定を行います。ComfyUI は起動しておいてください。", w.P.BaseLora)
		}
		ws = append(ws, a.colored(msg, colWarn), a.row(
			a.btnColorW("auto.go", "開始する", colOK, func() { a.autoConfirm = false; a.startAutoRun() }),
			a.btnW("auto.cancel", "やめる", func() { a.autoConfirm = false }),
		))
	} else {
		ws = append(ws, a.btnColorW("auto.ask", "土台から衣装入りまで自動で進める…", colAccent, func() { a.autoConfirm = true }))
	}
	return a.cardW("土台から衣装入りまで自動で進める", ws...)
}

func (a *App) anyTaskRunning() bool {
	if a.discardBusy.Load() { // 破棄の最中は、ほかの作業を始めない（消しているフォルダへ書き込まないため）
		return true
	}
	for _, t := range []*Task{a.s1Task, a.genTask, a.anaTask, a.mTask, a.vTask, a.autoTask} {
		if _, _, _, _, _, r, _ := t.Snap(); r {
			return true
		}
	}
	return false
}

func (a *App) startAutoRun() {
	if a.anyTaskRunning() {
		a.setStatus("ほかの作業が実行中です。終わってから、もう一度押してください")
		return
	}
	t := a.autoTask
	t.Start("自動で進める", autoSteps)
	t.SetNoETA() // 工程ごとの長さが大きく違う（学習は数時間）ため、残り時間は出さない
	go func() {
		defer handlePanic()
		defer func() { // 異常終了しても、「実行中」のまま残らないようにする（残ると、ほかの作業が始められない）
			if _, _, _, _, _, r, _ := t.Snap(); r {
				t.Finish(Te("内部エラーで中断しました"))
			}
		}()
		err := a.autoRun(t)
		if errors.Is(err, errStage1Review) {
			err = nil
			acc, need, _, pend := a.ws.Stage1Counts()
			t.Set(1, autoSteps, T("土台の画像の目視選別待ち"))
			beep()
			a.setStatus("土台の画像 %d 枚の目視選別を待っています（採用 %d / 最低 %d 枚）。「目視選別」で選別してから、もう一度「自動で進める」を押してください（除外した分は作り直します）", pend, acc, need)
		} else if t.Cancelled() {
			a.setStatus("自動の進行を停止しました。もう一度押すと、続きから進みます")
		} else if err != nil {
			a.setStatus("自動の進行が止まりました: %s", err)
		} else {
			t.Set(autoSteps, autoSteps, T("完了"))
			beep()
			a.setStatus("土台から衣装入りの判定まで終わりました。「目視選別」に進んでください")
		}
		t.Finish(err)
		_ = a.ws.Save()
		a.invalidate()
	}()
}

// runSub: 各工程の Task を使って、工程を実行する（自動の進行を止めたら、その工程も止める）
func (a *App) runSub(t, sub *Task, name string, total int, fn func() error) error {
	sub.Start(name, total)
	stop := make(chan struct{})
	go func() {
		tk := time.NewTicker(300 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tk.C:
				if t.Cancelled() {
					sub.Cancel()
					return
				}
				if p := t.Paused(); p != sub.Paused() { // 一時停止・再開も、いま動いている工程に伝える
					if p {
						sub.Pause()
					} else {
						sub.Resume()
					}
				}
			}
		}
	}()
	var err error
	func() {
		defer close(stop) // fn が異常終了しても、監視の goroutine を残さない
		err = fn()
	}()
	sub.Finish(err)
	a.invalidate()
	if t.Cancelled() || sub.Cancelled() {
		t.Cancel()
		return nil
	}
	return err
}

func (a *App) autoRun(t *Task) error {
	w := a.ws
	step := func(i int, msg string) bool {
		if t.WaitIfPaused() || t.Cancelled() {
			return false
		}
		t.Set(i, autoSteps, T(msg))
		w.Logf("自動の進行: %s", T(msg))
		return true
	}
	if w.P.BaseLora == "" {
		// 1. 土台の画像の生成（途中なら、続きから）
		if !step(0, "1/5 土台の画像の生成") {
			return nil
		}
		if d, n := w.Stage1Progress(); d == 0 || d < n {
			if picked, b, ok := w.P.AutoSelectCompatibleCheckpoint(nil); ok {
				a.resetEditors()
				w.Logf("ブロック数が一致するチェックポイントを自動選択しました: %s（%d ブロック）", picked, b)
			}
			if w.P.SyncCharPrompt() {
				a.resetEditors()
			}
			py := findSystemPython()
			if a.tagger.HasVenv() {
				py = a.tagger.Python()
			}
			if py == "" {
				return Te("Python が見つかりません")
			}
			if err := a.runSub(t, a.s1Task, "土台の生成", 26, func() error { return w.GenerateStage1(a.s1Task, py) }); err != nil || t.Cancelled() {
				return err
			}
		} else if err := w.ImportStage1(); err != nil {
			return err
		}
		// 2. 土台のタグ付け・判定
		if !step(1, "2/5 土台のタグ付け・判定") {
			return nil
		}
		if err := a.runSub(t, a.s1Task, "判定", 0, func() error { return w.AnalyzeNew(a.tagger, a.s1Task) }); err != nil || t.Cancelled() {
			return err
		}
		// 2b. 除外で最低枚数に足りなければ、除外した分を作り直して、判定し直す
		if err := a.autoRegenStage1(t); err != nil || t.Cancelled() {
			return err
		}
		if _, _, _, pend := w.Stage1Counts(); pend > 0 {
			return errStage1Review // 目視選別を待つ（選別後に、もう一度押すと続きから進む）
		}
		// 3. 土台の学習 → 土台に設定
		if !step(2, "3/5 土台の学習") {
			return nil
		}
		if err := a.autoTrainBase(t); err != nil || t.Cancelled() {
			return err
		}
	}
	// 4. 衣装入りの生成
	if !step(3, "4/5 衣装入りの生成") {
		return nil
	}
	acc, _, _, _, _ := w.Counts()
	if need := w.P.Target - acc; need > 0 {
		n := atoiDef(a.genNStr, maxInt(need, 10)+maxInt(need/2, 5))
		if n <= 0 {
			n = 10
		}
		if n > 5000 {
			n = 5000
		}
		c := NewComfy(w.P.ComfyURL)
		if !c.Alive() {
			return Te("ComfyUI に接続できません: %s", w.P.ComfyURL)
		}
		loras := a.stage2Loras()
		if err := a.runSub(t, a.genTask, "衣装入りの生成", n, func() error { return w.GenerateOutfits(c, n, loras, 2, a.genTask) }); err != nil || t.Cancelled() {
			return err
		}
	} else {
		w.Logf("自動の進行: 合格が最低枚数に達しているため、衣装入りの生成を飛ばしました")
	}
	// 5. タグ付け・判定
	if !step(4, "5/5 衣装入りのタグ付け・判定") {
		return nil
	}
	return a.runSub(t, a.anaTask, "判定", 0, func() error { return w.AnalyzeNew(a.tagger, a.anaTask) })
}

// errStage1Review: 自動の進行を、土台の画像の目視選別のために止めた（失敗ではない）
var errStage1Review = errors.New("stage1 review")

// stage1RegenRounds: 自動の進行 1 回で、除外した土台の画像を作り直す回数の上限
const stage1RegenRounds = 3

// autoRegenStage1: 土台の採用が最低枚数に足りず、除外した画像があれば、その分を作り直して判定し直す
func (a *App) autoRegenStage1(t *Task) error {
	w := a.ws
	for round := 1; ; round++ {
		acc, need, exc, pend := w.Stage1Counts()
		if exc == 0 || acc >= need {
			return nil
		}
		if round > stage1RegenRounds {
			if pend > 0 {
				return nil // 目視選別へ（その後に、もう一度押せば、また作り直す）
			}
			return Te("土台の画像を %d 回作り直しても、最低枚数 %d 枚に足りません（採用 %d 枚）。毎回同じパターンが除外されている可能性があります。除外ルールを見直してください。このまま学習する場合は、「学習」の画面から始めてください", stage1RegenRounds, need, acc)
		}
		t.Set(1, autoSteps, Tf("2/5 除外した土台の画像の作り直し（%d 回目、%d 枚）", round, exc))
		w.Logf("自動の進行: 土台の採用 %d / 最低 %d 枚。除外した %d 枚を作り直します（%d 回目）", acc, need, exc, round)
		if _, err := w.ResetRejectedStage1(); err != nil {
			return err
		}
		py := a.stage1Python()
		if py == "" {
			return Te("Python が見つかりません")
		}
		if err := a.runSub(t, a.s1Task, "土台の作り直し", exc, func() error { return w.GenerateStage1(a.s1Task, py) }); err != nil || t.Cancelled() {
			return err
		}
		if err := a.runSub(t, a.s1Task, "判定", 0, func() error { return w.AnalyzeNew(a.tagger, a.s1Task) }); err != nil || t.Cancelled() {
			return err
		}
	}
}

// stage1Python: 土台の生成スクリプトを動かす Python（タグ付けの環境があれば、それを使う）
func (a *App) stage1Python() string {
	if a.tagger.HasVenv() {
		return a.tagger.Python()
	}
	return findSystemPython()
}

// autoTrainBase: 土台の学習を始めて、終わるまで待ち、できた LoRA を土台に設定する
func (a *App) autoTrainBase(t *Task) error {
	w := a.ws
	s1, _ := w.trainNames()
	if len(a.trainFiles(1)) == 0 {
		return Te("土台の学習に使う画像（採用済み・キャプション付き）がありません")
	}
	alive := func() bool { return w.TrainingAliveNow(s1) || a.colab.IsJobRunning(s1) }
	// 前回の学習が最後まで終わっている（最終の LoRA がある）なら、学習し直さずにそれを使う。
	// 例: 学習は終わったが、Colab の終了の確認だけが通らずに止まった後の、やり直し
	if !alive() {
		w.invalidateCache("saved:" + s1)
		for _, f := range w.SavedLoras(s1) {
			if filepath.Base(f) == s1+".safetensors" {
				a.setStatus("土台の学習は前回、最後まで終わっています。学習し直さずに、その結果を使います（学習し直す場合は「学習」の画面から行ってください）: %s", filepath.Base(f))
				a.useAsBaseNow(f)
				if w.P.BaseLora == "" {
					return Te("土台の LoRA を設定できませんでした")
				}
				return nil
			}
		}
	}
	if !alive() { // すでに学習中なら、それを待つ
		if err := a.launchTrain(s1, 1, w.P.Train.Stage1Steps); err != nil {
			return err
		}
	}
	logp := w.path("logs", "train_"+s1+".log")
	for alive() {
		if t.Cancelled() { // 自動の進行を止めたら、学習も止める（保存済みのステップは残る）
			if a.colab.IsJobRunning(s1) {
				a.colab.ManualStopJob(true)
			} else {
				w.StopTraining(s1)
			}
			return nil
		}
		tp := ReadTrainProgress(logp)
		if tp.Total > 0 {
			t.Set(2, autoSteps, Tf("3/5 土台の学習 %d / %d ステップ（残り %s）", tp.Step, tp.Total, tp.Remain))
		}
		time.Sleep(5 * time.Second)
	}
	if snap := a.colab.Snapshot(); w.P.Train.Backend == "colab" && snap.Phase == "stopped" && snap.RuntimeName == "" {
		return Te("Colab の GPU の空き待ちをやめたため、土台の学習を始めませんでした。もう一度押すと、続きから進みます")
	}
	if snap := a.colab.Snapshot(); snap.Err != "" && w.P.Train.Backend == "colab" {
		// 学習は終わり LoRA も回収できたが、終了の確認だけが通らなかった場合は、先へ進む（警告は Colab の画面に残る）
		w.invalidateCache("saved:" + s1)
		if snap.Phase == "terminate_failed" && finalLora(s1, w.SavedLoras(s1)) != "" {
			a.setStatus("注意: Colab の終了の確認に通らない項目がありましたが、学習の結果は回収できたので先へ進みます。Colab の画面で手動終了を確かめてください")
		} else {
			return Te("Colab の学習が失敗しました: %s", snap.Err)
		}
	}
	if tp := ReadTrainProgress(logp); tp.Err != "" {
		return Te("土台の学習が失敗しました: %s", tp.Err)
	}
	w.invalidateCache("saved:" + s1)
	f := finalLora(s1, w.SavedLoras(s1))
	if f == "" {
		return Te("土台の学習の結果（LoRA）が見つかりません")
	}
	a.useAsBaseNow(f)
	if w.P.BaseLora == "" {
		return Te("土台の LoRA を設定できませんでした")
	}
	return nil
}

// finalLora: 学習の結果から、最終の LoRA（無ければ、いちばん後のステップ）を選ぶ。変換版（_blk）は除く
func finalLora(name string, files []string) string {
	var cand []string
	for _, f := range files {
		b := filepath.Base(f)
		if strings.Contains(b, "_blk") {
			continue
		}
		if b == name+".safetensors" {
			return f
		}
		cand = append(cand, f)
	}
	if len(cand) == 0 {
		return ""
	}
	sort.Strings(cand)
	return cand[len(cand)-1]
}

func (a *App) autoBusy() bool {
	_, _, _, _, _, r, _ := a.autoTask.Snap()
	return r
}
