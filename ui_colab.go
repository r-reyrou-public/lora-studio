package main

import (
	"context"
	"fmt"
	"image/color"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

type colabUIState struct {
	initDone        bool
	authLoaded      bool
	logTab          int // 0:Colab, 1:Stage1, 2:Stage2, 3:Tool
	autoRefresh     bool
	manualRuntimeID string
	confirmKillAll  bool

	clientID     string
	clientSecret string
	hfToken      string

	authBusy        atomic.Bool
	mu              sync.Mutex
	authMsg         string
	authErr         bool
	authURL         string
	authRedirectURI string
	authCancel      context.CancelFunc
	manualCodeCh    chan string
	manualCodeInput string
	authURLEd       *widget.Editor

	lastLogKey string
	logText    string
	logEd      *widget.Editor
}

func (ui *colabUIState) setAuthResult(isErr bool, format string, a ...any) {
	ui.mu.Lock()
	ui.authErr = isErr
	ui.authMsg = Tf(format, a...)
	ui.mu.Unlock()
}

func (ui *colabUIState) setAuthURL(u, ruri string) {
	ui.mu.Lock()
	ui.authURL = u
	ui.authRedirectURI = ruri
	ui.mu.Unlock()
}

func (ui *colabUIState) beginAuthSession(cancel context.CancelFunc, ch chan string) {
	ui.mu.Lock()
	ui.authCancel = cancel
	ui.manualCodeCh = ch
	ui.authURL = ""
	ui.authRedirectURI = ""
	ui.mu.Unlock()
}

func (ui *colabUIState) clearAuthSession() {
	ui.mu.Lock()
	ui.authCancel = nil
	ui.manualCodeCh = nil
	ui.authURL = ""
	ui.authRedirectURI = ""
	ui.mu.Unlock()
}

func (ui *colabUIState) cancelAuth() {
	ui.mu.Lock()
	cancel := ui.authCancel
	ui.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (ui *colabUIState) sendManualCode(raw string) bool {
	ui.mu.Lock()
	ch := ui.manualCodeCh
	ui.mu.Unlock()
	if ch == nil {
		return false
	}
	select {
	case ch <- raw:
		return true
	default:
		return false
	}
}

func (ui *colabUIState) getAuthState() (msg string, isErr bool, authURL, redirectURI string) {
	ui.mu.Lock()
	defer ui.mu.Unlock()
	return ui.authMsg, ui.authErr, ui.authURL, ui.authRedirectURI
}

func (ui *colabUIState) ensureInit() {
	if !ui.initDone {
		ui.initDone = true
		ui.autoRefresh = true
	}
	if !ui.authLoaded {
		ui.authLoaded = true
		if st, err := LoadColabAuth(); err == nil {
			ui.clientID = st.ClientID
			ui.clientSecret = st.ClientSecret
			ui.hfToken = st.HFToken
		}
	}
	if ui.logEd == nil {
		ui.logEd = &widget.Editor{ReadOnly: true}
	}
	if ui.authURLEd == nil {
		ui.authURLEd = &widget.Editor{ReadOnly: true, SingleLine: true}
	}
}

// wrapChoices: 多数の選択肢ボタンを複数行に折り返して表示する
func (a *App) wrapChoices(key, cur string, opts [][2]string, perRow int, onPick func(string)) layout.Widget {
	if perRow <= 0 {
		perRow = 4
	}
	var rows []layout.Widget
	for i := 0; i < len(opts); i += perRow {
		end := i + perRow
		if end > len(opts) {
			end = len(opts)
		}
		chunk := opts[i:end]
		rows = append(rows, a.choice(key+fmt.Sprintf(".r%d", i), cur, chunk, onPick))
		if end < len(opts) {
			rows = append(rows, vgap(4))
		}
	}
	return a.col(rows...)
}

func colabPhaseLabel(phase string) string {
	switch phase {
	case "":
		return "待機中"
	case "creating_runtime":
		return "ランタイム確保中"
	case "waiting_gpu":
		return "GPU の空き待ち（「GPU の空き待ちをやめる」で中止できます）"
	case "uploading":
		return "データ・設定転送中"
	case "starting":
		return "ランナー起動中"
	case "preparing":
		return "環境準備中"
	case "installing":
		return "ai-toolkit セットアップ中"
	case "training":
		return "学習実行中"
	case "downloading":
		return "LoRA ダウンロード中"
	case "terminating":
		return "3重終了チェック実行中"
	case "terminated":
		return "終了完了 (3重チェック合格)"
	case "terminate_failed":
		return "終了未確認 (要手動確認)"
	case "done":
		return "学習完了"
	case "stopped":
		return "停止完了"
	case "error":
		return "エラー終了"
	default:
		return phase
	}
}

func colabCheckBadge(st ColabCheckStep) (string, color.NRGBA) {
	switch st.Status {
	case "ok":
		return "[合格]", colOK
	case "fail":
		return "[失敗]", colErr
	case "running":
		return "[確認中...]", colAccent
	default:
		return "[待機中]", colGray
	}
}

func colabAuthStatusText(set Settings) (string, color.NRGBA) {
	if set.ColabAuthMode == "adc" {
		return "認証方式: gcloud ADC (gcloud auth application-default login)", colAccent
	}
	st, err := LoadColabAuth()
	if err != nil {
		return "認証状態: 設定読込エラー", colErr
	}
	if st.RefreshToken == "" && st.AccessToken == "" {
		return "認証状態: 未ログイン（Google でログインしてください）", colWarn
	}
	if !st.Expiry.IsZero() {
		if time.Now().After(st.Expiry) {
			if st.RefreshToken != "" {
				return "認証状態: ログイン済み（リフレッシュトークンで自動更新可）", colOK
			}
			return "認証状態: トークン期限切れ（再ログインしてください）", colWarn
		}
		return Tf("認証状態: ログイン済み（トークン期限: %s）", st.Expiry.Local().Format("15:04:05")), colOK
	}
	return "認証状態: ログイン済み", colOK
}

func (a *App) colabGPUWidget(gpu *string, shape *string) layout.Widget {
	snap := a.colab.Snapshot()
	var gpuOpts = [][2]string{
		{"T4", "T4 (無料枠/標準)"},
		{"L4", "L4 (推奨)"},
		{"A100", "A100 (高速)"},
		{"H100", "H100 (最速)"},
		{"CPU", "CPU (試験用)"},
	}
	var specWidgets []layout.Widget
	if len(snap.Specs) > 0 {
		specWidgets = append(specWidgets, vgap(4), a.label("アカウントから取得した利用可能スペック:"))
		for _, sp := range snap.Specs {
			sp := sp
			acc := sp.Key.Accelerator
			if sp.Key.Variant == "VARIANT_CPU" {
				acc = "CPU"
			}
			tag := "[利用可]"
			col := colOK
			if !sp.Eligible {
				tag, col = "[対象外]", colGray
			}
			shLabel := "標準"
			if sp.Key.Shape == "SHAPE_HIGHMEM" {
				shLabel = "ハイメモリ"
			}
			row := []layout.Widget{
				a.colored(tag, col),
				a.label(Tf("%s (%s / %s)", acc, sp.Key.Variant, shLabel)),
			}
			if sp.Eligible {
				row = append(row, a.btnW("cb.pickspec."+acc+"."+sp.Key.Shape, "選択", func() {
					*gpu = acc
					*shape = sp.Key.Shape
					if a.ws != nil {
						_ = a.ws.Save()
					} else {
						a.saveSettings()
					}
					a.setStatus("Colab マシンを選択しました: %s (%s)", acc, shLabel)
				}))
			}
			specWidgets = append(specWidgets, a.row(row...))
		}
	}
	ws := []layout.Widget{
		a.label("Colab GPU / アクセラレータ選択:"),
		a.wrapChoices("cb.gpu", *gpu, gpuOpts, 3, func(v string) {
			*gpu = v
			if a.ws != nil {
				_ = a.ws.Save()
			} else {
				a.saveSettings()
			}
		}),
		vgap(4),
		a.label("メモリ構成:"),
		a.choice("cb.shape", *shape, [][2]string{{"SHAPE_STANDARD", "標準 (Standard)"}, {"SHAPE_HIGHMEM", "ハイメモリ (High-RAM)"}}, func(v string) {
			*shape = v
			if a.ws != nil {
				_ = a.ws.Save()
			} else {
				a.saveSettings()
			}
		}),
		vgap(4),
		a.label("GPU に空きが無いとき、やり直す回数:"),
		a.choice("cb.busyn", strconv.Itoa(a.set.ColabBusyRetries), [][2]string{{"0", "やり直さない"}, {"3", "3 回"}, {"6", "6 回"}, {"12", "12 回"}, {"24", "24 回"}}, func(v string) {
			a.set.ColabBusyRetries, _ = strconv.Atoi(v)
			a.saveSettings()
		}),
		a.label("やり直す間隔:"),
		a.choice("cb.busyw", strconv.Itoa(a.set.ColabBusyWaitMin), [][2]string{{"2", "2 分"}, {"5", "5 分"}, {"10", "10 分"}, {"15", "15 分"}}, func(v string) {
			a.set.ColabBusyWaitMin, _ = strconv.Atoi(v)
			a.saveSettings()
		}),
	}
	ws = append(ws, specWidgets...)
	return a.col(ws...)
}

func (a *App) colabStatusAndChecksCard() layout.Widget {
	snap := a.colab.Snapshot()
	var ws []layout.Widget

	if snap.UnverifiedAlert {
		ws = append(ws, a.colored("警告: 未終了または終了未確認の Colab ランタイムが残っている可能性があります。下の「手動終了コマンド」で確実に停止を確認してください。", colErr))
		ws = append(ws, vgap(4))
	}

	phaseCol := colGray
	switch {
	case snap.Terminating:
		phaseCol = colWarn
	case snap.Running:
		phaseCol = colAccent
	case snap.LastTerm != nil && snap.LastTerm.AllOK:
		phaseCol = colOK
	case snap.Err != "" || snap.Phase == "terminate_failed":
		phaseCol = colErr
	}
	ws = append(ws, a.colored(Tf("状態: %s", colabPhaseLabel(snap.Phase)), phaseCol))
	if snap.JobName != "" {
		ws = append(ws, a.label(Tf("ジョブ: %s (段階 %d)", snap.JobName, snap.Stage)))
	}
	if snap.RuntimeName != "" {
		ws = append(ws, a.label(Tf("ランタイム ID: %s (%s / %s)", snap.RuntimeName, snap.GPU, snap.Shape)))
	}
	if !snap.StartedAt.IsZero() && (snap.Running || snap.Terminating) {
		ws = append(ws, a.label(Tf("経過時間: %s", fmtDur(time.Since(snap.StartedAt)))))
	}
	if !snap.ConnExpireAt.IsZero() && snap.Running {
		ws = append(ws, a.label(Tf("プロキシトークン期限: %s", snap.ConnExpireAt.Local().Format("15:04:05"))))
	}
	if snap.Msg != "" {
		ws = append(ws, a.label(snap.Msg))
	}
	if snap.Err != "" {
		ws = append(ws, a.colored(snap.Err, colErr))
	}

	ws = append(ws, vgap(6), a.label("終了時の 3重終了チェック:"))
	if snap.LastTerm != nil {
		rep := snap.LastTerm
		ws = append(ws, a.label(Tf("対象: %s (理由: %s)", rep.RuntimeName, rep.Reason)))
		for _, st := range rep.Steps {
			mark, col := colabCheckBadge(st)
			line := st.Name
			if st.Detail != "" {
				line += " - " + st.Detail
			}
			ws = append(ws, a.row(a.colored(mark, col), a.label(line)))
		}
		if !rep.FinishedAt.IsZero() {
			if rep.AllOK {
				ws = append(ws, a.colored(Tf("3重チェック完了 (%s): ランタイム完全終了を確認済み", rep.FinishedAt.Local().Format("15:04:05")), colOK))
			} else {
				ws = append(ws, a.colored(Tf("3重チェックに未合格あり (%s): 手動終了を再実行してください", rep.FinishedAt.Local().Format("15:04:05")), colErr))
			}
		}
	} else {
		ws = append(ws, a.colored("まだ終了チェック履歴はありません（学習完了・停止・手動終了時に 1/3→2/3→3/3 を自動実行します）。", colGray))
	}
	return a.cardW("Colab 現状ステータス & 3重終了チェック", ws...)
}

func (a *App) colabManualStopCard() layout.Widget {
	ui := &a.colabUI
	ui.ensureInit()
	snap := a.colab.Snapshot()
	var ws []layout.Widget

	// 1. 実行中または直近のジョブに対する手動終了コマンド
	var jobBtns []layout.Widget
	if snap.Running && snap.RuntimeName == "" && (snap.Phase == "waiting_gpu" || snap.Phase == "creating_runtime") {
		jobBtns = append(jobBtns, a.btnColorW("cb.stop.wait", "GPU の空き待ちをやめる", colErr, func() {
			a.colab.ManualStopJob(true)
		}))
	} else if snap.Running {
		jobBtns = append(jobBtns,
			a.btnW("cb.stop.save", "手動停止コマンドを送る（保存済み回収して 3重終了）", func() {
				a.colab.ManualStopJob(true)
			}),
			a.btnW("cb.stop.force", "即時強制終了コマンドを送る", func() {
				a.colab.ManualStopJob(false)
			}),
		)
	} else if snap.RuntimeName != "" {
		jobBtns = append(jobBtns, a.btnW("cb.stop.cur", Tf("未確認ランタイム (%s) へ手動終了コマンドを送る", snap.RuntimeName), func() {
			a.colab.ManualTerminateRuntime(snap.RuntimeName, ColabConnInfo{}, "手動終了コマンド")
		}))
	}
	if len(jobBtns) > 0 {
		ws = append(ws, a.row(jobBtns...), vgap(6))
	}

	// 2. API 上の稼働中ランタイム一覧と個別/全終了
	var listBtns []layout.Widget
	refreshLbl := "稼働中ランタイム一覧を取得"
	if snap.ListBusy {
		refreshLbl = "取得中..."
	}
	listBtns = append(listBtns, a.btnW("cb.rt.refresh", refreshLbl, func() {
		if !snap.ListBusy {
			a.setStatus("稼働ランタイム一覧を Colab に要求しました")
			a.colab.RefreshRuntimes()
		}
	}))
	if ui.confirmKillAll {
		listBtns = append(listBtns,
			a.btnW("cb.rt.killall.yes", "確認: すべてのランタイムを手動終了する", func() {
				ui.confirmKillAll = false
				a.colab.ManualTerminateAll()
			}),
			a.btnW("cb.rt.killall.no", "キャンセル", func() {
				ui.confirmKillAll = false
			}),
		)
	} else {
		listBtns = append(listBtns, a.btnW("cb.rt.killall.ask", "全ランタイムを手動終了…", func() {
			ui.confirmKillAll = true
		}))
	}
	ws = append(ws, a.row(listBtns...), vgap(4))

	// 一覧の取得の状態（送ったか・結果はどうか）
	switch {
	case snap.ListBusy:
		ws = append(ws, a.colored("取得中: Colab に一覧を要求しています（GET v1beta/runtimes）...", colAccent))
	case snap.ListAt.IsZero():
		ws = append(ws, a.label("まだ取得していません。「稼働中ランタイム一覧を取得」で、Colab に問い合わせます。"))
	case snap.ListErr != "":
		ws = append(ws, a.colored(Tf("取得に失敗しました（%s）: %s", snap.ListAt.Format("15:04:05"), snap.ListErr), colErr))
	default:
		ws = append(ws, a.colored(Tf("取得しました（%s）: 稼働中のランタイム %d 件", snap.ListAt.Format("15:04:05"), len(snap.RemoteRuntimes)), colOK))
	}
	if len(snap.RemoteRuntimes) == 0 {
		if !snap.ListAt.IsZero() && snap.ListErr == "" {
			ws = append(ws, a.label("稼働中のランタイムはありません（計算単位は消費されていません）。"))
		}
	} else {
		ws = append(ws, a.colored(Tf("取得済みの稼働ランタイム: %d 件（動いている間、計算単位を消費します）", len(snap.RemoteRuntimes)), colWarn))
		for _, rt := range snap.RemoteRuntimes {
			rt := rt
			ws = append(ws, a.row(
				a.label(Tf("%s  [%s / %s]", rt.Name, rt.RuntimeSpec.Accelerator, rt.RuntimeSpec.Shape)),
				a.btnW("cb.kill."+rt.Name, "手動終了コマンドを送る", func() {
					a.colab.ManualTerminateRuntime(rt.Name, rt.ConnectionInfo, "一覧から手動終了")
				}),
			))
		}
	}

	ws = append(ws, vgap(6),
		a.field("指定ランタイム ID", "cb.manualid", &ui.manualRuntimeID, "runtimes/xxxx または ID", 1),
		a.btnW("cb.kill.manual", "指定 ID へ手動終了コマンドを送信（3重チェック）", func() {
			id := strings.TrimSpace(ui.manualRuntimeID)
			if id == "" {
				a.setStatus("終了するランタイム ID を入力してください")
				return
			}
			a.colab.ManualTerminateRuntime(id, ColabConnInfo{}, "ID 指定手動終了")
		}),
	)
	return a.cardW("手動終了コマンドの送信", ws...)
}

func formatLogForViewer(raw string) string {
	if raw == "" {
		return ""
	}
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		if idx := strings.LastIndex(ln, "\r"); idx >= 0 {
			ln = ln[idx+1:]
		}
		if strings.TrimSpace(ln) != "" {
			out = append(out, ln)
		}
	}
	if len(out) > 400 {
		out = out[len(out)-400:]
	}
	res := strings.Join(out, "\n")
	const maxViewBytes = 32 << 10
	if len(res) > maxViewBytes {
		res = res[len(res)-maxViewBytes:]
		for !utf8.ValidString(res) && len(res) > 0 {
			res = res[1:]
		}
	}
	return res
}

func (a *App) currentLogSource() (text string, filePath string) {
	ui := &a.colabUI
	switch ui.logTab {
	case 0:
		snap := a.colab.Snapshot()
		p := colabGlobalLogPath()
		if snap.JobLogPath != "" {
			p = snap.JobLogPath
		}
		return formatLogForViewer(a.colab.LogsText()), p
	case 1:
		if a.ws == nil {
			return "プロジェクトを開くと 1段階目の学習ログを表示できます。", ""
		}
		s1, _ := a.ws.trainNames()
		p := a.ws.path("logs", "train_"+s1+".log")
		raw, _ := readTailCached(p, 64<<10)
		return formatLogForViewer(raw), p
	case 2:
		if a.ws == nil {
			return "プロジェクトを開くと 2段階目の学習ログを表示できます。", ""
		}
		_, s2 := a.ws.trainNames()
		p := a.ws.path("logs", "train_"+s2+".log")
		raw, _ := readTailCached(p, 64<<10)
		return formatLogForViewer(raw), p
	case 3:
		if a.ws == nil {
			return "プロジェクトを開くとツールログを表示できます。", ""
		}
		p := a.ws.path("logs", "tool.log")
		raw, _ := readTailCached(p, 64<<10)
		return formatLogForViewer(raw), p
	}
	return "", ""
}

func (a *App) colabLogViewerCard(heightDp float32) layout.Widget {
	ui := &a.colabUI
	ui.ensureInit()

	txt, logPath := a.currentLogSource()
	if txt == "" {
		txt = "（ログはまだありません）"
	}
	key := strconv.Itoa(ui.logTab) + "|" + logPath
	if ui.autoRefresh || ui.lastLogKey != key {
		if ui.logText != txt || ui.lastLogKey != key {
			ui.logText = txt
			ui.lastLogKey = key
			ui.logEd.SetText(txt)
			if ui.autoRefresh {
				n := utf8.RuneCountInString(txt)
				ui.logEd.SetCaret(n, n)
			}
		}
	}

	tabOpts := [][2]string{
		{"0", "Colab 実行・終了ログ"},
		{"1", "学習ログ (1段階目)"},
		{"2", "学習ログ (2段階目)"},
		{"3", "ツールログ"},
	}

	return a.cardW("ログビューア（現状確認）",
		a.choice("cb.logtab", strconv.Itoa(ui.logTab), tabOpts, func(v string) {
			ui.logTab = atoiDef(v, 0)
			ui.lastLogKey = ""
		}),
		vgap(4),
		a.row(
			a.check("自動更新", "cb.logauto", &ui.autoRefresh),
			a.btnW("cb.logreload", "再読み込み", func() {
				ui.lastLogKey = ""
				t2, p2 := a.currentLogSource()
				if t2 == "" {
					t2 = "（ログはまだありません）"
				}
				ui.logText = t2
				ui.lastLogKey = strconv.Itoa(ui.logTab) + "|" + p2
				ui.logEd.SetText(t2)
			}),
			a.btnW("cb.logcopy", "コピー", func() {
				copyTextToClipboard(ui.logText)
				a.setStatus("ログをクリップボードへコピーしました")
			}),
			a.btnW("cb.logopen", "メモ帳で開く", func() {
				if logPath != "" {
					openFileInNotepad(logPath)
				}
			}),
		),
		func() layout.Widget {
			if logPath != "" {
				return a.colored(Tf("ログファイル: %s", logPath), colGray)
			}
			return func(gtx C) D { return D{} }
		}(),
		vgap(4),
		func(gtx C) D {
			return a.border(gtx, func(gtx C) D {
				return layout.UniformInset(unit.Dp(6)).Layout(gtx, func(gtx C) D {
					h := gtx.Dp(unit.Dp(heightDp))
					gtx.Constraints.Min.Y = h
					gtx.Constraints.Max.Y = h
					return material.Editor(a.th, ui.logEd, "").Layout(gtx)
				})
			})
		},
	)
}

func trainShapeShort(shape string) string {
	if shape == "SHAPE_HIGHMEM" {
		return "ハイメモリ"
	}
	return "標準"
}

func (a *App) trainBackendInfo(p *Project) (string, color.NRGBA) {
	if p != nil && p.Train.Backend == "colab" {
		gpu := firstNonEmpty(p.Train.ColabGPU, a.set.ColabDefaultGPU, "L4")
		shape := firstNonEmpty(p.Train.ColabShape, a.set.ColabDefaultShape, "SHAPE_STANDARD")
		return Tf("Google Colab (%s / %s)", gpu, trainShapeShort(shape)), colAccent
	}
	return "ローカル PC (ai-toolkit)", colOK
}

func (a *App) taggerBackendInfo(p *Project) string {
	if p != nil && p.TaggerGPU {
		return "ローカル PC (WD タガー / 選択中: GPU)"
	}
	return "ローカル PC (WD タガー / 選択中: CPU)"
}

// workflowGuideCard: 全 8 工程の内容・実行先・選択可能な実行先の現在値を一覧表示する
func (a *App) workflowGuideCard(idPrefix string) layout.Widget {
	p := a.envP
	if a.ws != nil {
		p = a.ws.P
	}
	trainDst, trainCol := a.trainBackendInfo(p)
	tagDst := a.taggerBackendInfo(p)

	rows := []layout.Widget{
		a.label("各工程の作業内容と、計算を行う実行先の一覧です。実行先を選べる工程は、現在の選択先を表示しています。"),
		vgap(4),
		a.row(a.colored("[1. マスター]", colAccent), a.label("マスター画像の読込／候補生成  →  実行先: ローカル PC（ComfyUI）")),
		a.row(a.colored("[2. 土台の生成]", colAccent), a.label("表情・角度違い約 26 枚を生成  →  実行先: ローカル PC（ComfyUI + LivePortrait）")),
		a.row(a.colored("[3. 土台の学習]", trainCol), a.label(Tf("1段階目の土台 LoRA 学習  →  実行先（選択可: ローカル / Colab）: 選択中 = %s", trainDst))),
		a.row(a.colored("[4. 衣装の生成]", colAccent), a.label("衣装入りの学習画像を生成  →  実行先: ローカル PC（ComfyUI）")),
		a.row(a.colored("[5. 自動除外]", colAccent), a.label(Tf("タグ付け・自動除外  →  実行先（選択可: CPU / GPU）: 選択中 = %s", tagDst))),
		a.row(a.colored("[6. 目視選別]", colGray), a.label("採用・除外の手動選別  →  実行先: ローカル PC（アプリ内）")),
		a.row(a.colored("[7. 本学習]", trainCol), a.label(Tf("2段階目の本番 LoRA 学習  →  実行先（選択可: ローカル / Colab）: 選択中 = %s", trainDst))),
		a.row(a.colored("[8. 完了・検証]", colAccent), a.label("LoRA 配置・LoraManager 登録・検証生成  →  実行先: ローカル PC（ComfyUI）")),
		vgap(6),
		a.colored("※ Google Colab を計算資源として使えるのは「3. 土台の学習」「7. 本学習」です。画像生成（1・2・4・8）はローカル ComfyUI の起動が必要です。", colGray),
	}
	if a.ws != nil {
		rows = append(rows, vgap(4), a.row(
			a.btnW(idPrefix+".go.env", "環境チェックへ（タグ付け CPU/GPU 切替）", func() { a.page = 1 }),
			a.btnW(idPrefix+".go.train", "学習タブへ（ローカル / Colab 切替）", func() { a.page = 7 }),
			a.btnW(idPrefix+".go.colab", "Colab・ログへ", func() { a.page = 8 }),
		))
	} else {
		rows = append(rows, vgap(4), a.row(
			a.btnW(idPrefix+".go.env", "環境チェックへ", func() { a.page = 1 }),
			a.btnW(idPrefix+".go.colab", "Colab・ログへ", func() { a.page = 8 }),
		))
	}
	return a.cardW("工程内容と実行先（ローカル / Google Colab）", rows...)
}

func (a *App) pageColab(gtx C) []layout.Widget {
	ui := &a.colabUI
	ui.ensureInit()
	snap := a.colab.Snapshot()
	var items []layout.Widget

	var curProj *Project
	if a.ws != nil {
		curProj = a.ws.P
	}
	trainDst, trainCol := a.trainBackendInfo(curProj)
	scopeRows := []layout.Widget{
		a.label("Google Colab を計算資源として利用できる工程は、「学習」タブの 1段階目（土台の学習）・2段階目（本学習）です。"),
		a.colored("※ マスター候補生成・土台画像生成・衣装入り画像生成・検証生成はローカル PC の ComfyUI を使います。", colGray),
		vgap(4),
		a.colored(Tf("現在の学習の実行先（選択中）: %s", trainDst), trainCol),
	}
	if a.ws != nil {
		scopeRows = append(scopeRows, vgap(4), a.btnW("cb.gotrain", "学習タブで実行先・モデルを選ぶ", func() { a.page = 7 }))
	}
	items = append(items, a.cardW("Google Colab の利用範囲と現在の選択先", scopeRows...))

	authTxt, authCol := colabAuthStatusText(a.set)
	busy := ui.authBusy.Load()
	loginLabel := "Google でログイン"
	if busy {
		loginLabel = "ログイン待機中..."
	}

	items = append(items, a.cardW("Google Colab 認証・接続設定",
		a.colored("注意: トークンやシークレットはプロジェクトには保存せず、専用の認証ファイルに分離保存します。", colGray),
		a.label("手順: Google Cloud Console で Colab API (colaboratory.googleapis.com) を有効化し、OAuth クライアント ID（デスクトップアプリ）を作成して JSON を読み込むか、gcloud ADC を使ってください。"),
		vgap(4),
		a.choice("cb.authmode", a.set.ColabAuthMode, [][2]string{{"oauth", "OAuth 2.0 (Google ログイン)"}, {"adc", "gcloud ADC"}}, func(v string) {
			a.set.ColabAuthMode = v
			a.colab.Auth.SetMode(v)
			a.saveSettings()
		}),
		vgap(4),
		a.colored(authTxt, authCol),
		func() layout.Widget {
			if snap.Subscription != "" {
				return a.colored(Tf("アカウントプラン: %s", snap.Subscription), colAccent)
			}
			return func(gtx C) D { return D{} }
		}(),
		vgap(4),
		a.field("OAuth クライアント ID", "cb.cid", &ui.clientID, "xxxx.apps.googleusercontent.com", 1),
		a.field("OAuth シークレット", "cb.csec", &ui.clientSecret, "GOCSPX-...", 1),
		a.field("GCP プロジェクト ID (任意)", "cb.proj", &a.set.ColabProjectID, "x-goog-user-project 用 (例: my-colab-proj)", 1),
		a.field("HF トークン (任意)", "cb.hf", &ui.hfToken, "FLUX.1-dev など承認制モデル用 (hf_...)", 1),
		vgap(4),
		a.row(
			a.btnW("cb.loadjson", "client_secret.json を読み込む", func() {
				go func() {
					defer handlePanic()
					f := pickFile("OAuth クライアント JSON", "JSON (*.json)|*.json")
					if f == "" {
						return
					}
					cid, csec, err := ImportGoogleClientSecretJSON(f)
					if err != nil {
						ui.setAuthResult(true, "%s", err.Error())
						a.invalidate()
						return
					}
					ui.clientID, ui.clientSecret = cid, csec
					st, _ := LoadColabAuth()
					st.ClientID, st.ClientSecret = cid, csec
					st.HFToken = strings.TrimSpace(ui.hfToken)
					_ = SaveColabAuth(st)
					a.resetEditors()
					ui.setAuthResult(false, "OAuth クライアント JSON を読み込みました")
					a.invalidate()
				}()
			}),
			a.btnW("cb.saveauth", "認証設定を保存", func() {
				st, _ := LoadColabAuth()
				st.ClientID = strings.TrimSpace(ui.clientID)
				st.ClientSecret = strings.TrimSpace(ui.clientSecret)
				st.HFToken = strings.TrimSpace(ui.hfToken)
				if err := SaveColabAuth(st); err != nil {
					ui.setAuthResult(true, "保存に失敗しました: %v", err)
					return
				}
				a.saveSettings()
				ui.setAuthResult(false, "認証設定を保存しました")
			}),
		),
		vgap(4),
		a.row(
			a.btnW("cb.login", loginLabel, func() {
				cid := strings.TrimSpace(ui.clientID)
				csec := strings.TrimSpace(ui.clientSecret)
				hf := strings.TrimSpace(ui.hfToken)
				st, _ := LoadColabAuth()
				st.ClientID, st.ClientSecret, st.HFToken = cid, csec, hf
				_ = SaveColabAuth(st)
				a.saveSettings()
				if cid == "" {
					ui.setAuthResult(true, "OAuth クライアント ID が空です。client_secret.json を読み込むか、ID を入力してください")
					a.colab.Logf("Google OAuth ログイン失敗: クライアント ID が未入力です")
					return
				}
				if !ui.authBusy.CompareAndSwap(false, true) {
					return
				}
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
				mch := make(chan string, 1)
				ui.beginAuthSession(cancel, mch)
				go func() {
					defer handlePanic()
					defer func() {
						cancel()
						ui.clearAuthSession()
						ui.authBusy.Store(false)
						a.invalidate()
					}()
					ui.setAuthResult(false, "ブラウザで Google ログインを完了してください...")
					a.colab.Logf("Google OAuth ログインを開始します")
					a.invalidate()
					hooks := OAuthLoginHooks{
						OnAuthURL: func(authURL, redirectURI string) {
							ui.setAuthURL(authURL, redirectURI)
							a.invalidate()
						},
						ManualCodeCh: mch,
						Logf:         a.colab.Logf,
					}
					if _, err := StartOAuthBrowserLoginWithHooks(ctx, cid, csec, "", hooks); err != nil {
						ui.setAuthResult(true, "%s", err.Error())
						a.colab.Logf("Google ログイン失敗: %v", err)
						return
					}
					ui.mu.Lock()
					ui.manualCodeInput = ""
					ui.mu.Unlock()
					ui.setAuthResult(false, "Google Colab ログインに成功しました")
					a.colab.Logf("Google Colab OAuth ログインに成功しました")
					a.colab.RefreshSpecsAndSub()
				}()
			}),
			a.btnW("cb.test", "接続テスト & GPU 一覧取得", func() {
				a.saveSettings()
				a.colab.RefreshSpecsAndSub()
			}),
			a.btnW("cb.logout", "ログアウト（トークン削除）", func() {
				if snap := a.colab.Snapshot(); snap.Running || snap.Terminating {
					a.setStatus("Colab のジョブまたは終了処理の実行中は、ログアウトできません（トークンが無いと、ランタイムを終了できなくなります）")
					return
				}
				_ = ClearColabTokens()
				ui.setAuthResult(false, "保存済みアクセストークンを削除しました")
				a.colab.Logf("Google Colab のログイントークンを削除しました")
			}),
		),
		func() layout.Widget {
			msg, isErr, authURL, _ := ui.getAuthState()
			var extra []layout.Widget
			if busy && authURL != "" {
				if ui.authURLEd.Text() != authURL {
					ui.authURLEd.SetText(authURL)
				}
				extra = append(extra,
					vgap(6),
					a.label("ブラウザが自動で開かない場合は、下の URL を開くかコピーしてブラウザでログインしてください:"),
					func(gtx C) D {
						return a.border(gtx, func(gtx C) D {
							return layout.UniformInset(unit.Dp(6)).Layout(gtx, material.Editor(a.th, ui.authURLEd, "").Layout)
						})
					},
					vgap(4),
					a.row(
						a.btnW("cb.reopen", "ブラウザでもう一度開く", func() {
							if err := openAuthURLInBrowser(authURL); err != nil {
								ui.setAuthResult(true, "ブラウザ起動エラー: %v", err)
								a.colab.Logf("ブラウザ再起動に失敗しました: %v", err)
							} else {
								a.colab.Logf("ブラウザで認証 URL を再度開きました")
							}
						}),
						a.btnW("cb.copyurl", "認可 URL をコピー", func() {
							copyTextToClipboard(authURL)
							ui.setAuthResult(false, "認可 URL をクリップボードへコピーしました")
						}),
						a.btnW("cb.logincancel", "ログインをキャンセル", func() {
							ui.cancelAuth()
							a.colab.Logf("Google OAuth ログインを手動キャンセルしました")
						}),
					),
					vgap(4),
					a.colored("ブラウザが localhost へ戻れない場合は、リダイレクト先の URL（または認可コード）を貼って完了できます。", colGray),
					a.field("コールバック URL / コード", "cb.manualcode", &ui.manualCodeInput, "http://127.0.0.1:.../callback?code=... または 4/0...", 1),
					a.btnW("cb.manualsubmit", "貼り付けた内容でログイン完了", func() {
						if !ui.sendManualCode(ui.manualCodeInput) {
							ui.setAuthResult(true, "入力を送信できませんでした。ログイン待機中か確認してください")
						} else {
							a.colab.Logf("手動入力されたコールバック URL / 認可コードで認証を続行します")
						}
					}),
				)
			}
			if msg != "" {
				c := colOK
				if isErr {
					c = colErr
				}
				extra = append(extra, vgap(4), a.colored(msg, c))
			}
			if len(extra) == 0 {
				return func(gtx C) D { return D{} }
			}
			return a.col(extra...)
		}(),
	))

	gpu := &a.set.ColabDefaultGPU
	shape := &a.set.ColabDefaultShape
	if a.ws != nil {
		gpu = &a.ws.P.Train.ColabGPU
		shape = &a.ws.P.Train.ColabShape
	}
	items = append(items, a.cardW("Colab GPU / マシンモデル選択", a.colabGPUWidget(gpu, shape)))
	items = append(items, a.colabStatusAndChecksCard())
	items = append(items, a.colabManualStopCard())
	items = append(items, a.colabLogViewerCard(360))
	return items
}

func copyTextToClipboard(s string) {
	go func() {
		defer handlePanic()
		_ = setClipboardText(s) // Windows のクリップボードへ、UTF-16 で直接書く（PowerShell 経由は、文字コードの違いで化けた）
	}()
}

func openFileInNotepad(path string) {
	clean := filepath.Clean(path)
	if !fileOK(clean) {
		return
	}
	go func() {
		defer handlePanic()
		_ = exec.Command("notepad.exe", clean).Start()
	}()
}
