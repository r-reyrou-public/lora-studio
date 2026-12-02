package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"gioui.org/app"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget/material"
)

// プロジェクトの置き場所の既定値（ユーザーフォルダの下）。設定画面・INI で変えられる
var defaultRoot = func() string {
	h, err := os.UserHomeDir()
	if err != nil {
		h = "."
	}
	return filepath.Join(h, "LoRAStudio", "projects")
}()

var pageNames = []string{"ホーム", "環境チェック", "マスター・特徴", "除外ルール", "衣装・生成設定", "生成と判定", "目視選別", "学習", "Colab・ログ", "完了", "設定"}

func main() {
	debug.SetMemoryLimit(768 << 20) // 使うメモリが 768MB に近づいたら、こまめに片付ける（上限ではない）
	if len(os.Args) > 1 && os.Args[1] == "-install-tagger" {
		err := NewTaggerEnv().Install(func(s string) { fmt.Println(s) })
		if err != nil {
			fmt.Println("失敗:", err)
			os.Exit(1)
		}
		fmt.Println("導入完了")
		os.Exit(0)
	}
	if len(os.Args) > 1 && os.Args[1] == "-new-project" {
		// 使い方: -new-project <置き場所> <名前> <トリガー> [マスター画像.png] [特徴.json]
		os.Exit(newProjectCLI(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "-remap" {
		os.Exit(remapCLI(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "-audit" {
		os.Exit(auditCLI(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "-verify" {
		os.Exit(verifyCLI(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "-selftest" {
		os.Exit(selfTest(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "-colab-list" {
		os.Exit(colabCLI(os.Args[2:], false))
	}
	if len(os.Args) > 1 && os.Args[1] == "-colab-stop" {
		os.Exit(colabCLI(os.Args[2:], true))
	}
	go func() {
		set := LoadSettings()
		SetLang(set.Lang)
		pathDefaults = PathDefaults{ComfyURL: set.ComfyURL, ComfyDir: set.ComfyDir, AiToolkit: set.AiToolkit}
		SetExtraAllowedClasses(strings.Split(set.AllowNodes, ","))
		w := new(app.Window)
		if set.RememberWin && set.Win.Valid && !set.Win.Max {
			earlyPlace(set.Win) // 表示される前に、保存した位置へ動かす（ちらつき防止）
		}
		sw, sh := unit.Dp(1280), unit.Dp(860)
		if set.RememberWin && set.Win.Valid && set.Win.W > 200 && set.Win.H > 150 {
			cw, ch := clientSizeDp(set.Win) // 保存した大きさで、最初から作る
			sw, sh = unit.Dp(cw), unit.Dp(ch)
		}
		w.Option(app.Title(T("LoRA Studio - キャラLoRA作成ツール")+" v"+appVersion), app.Size(sw, sh))
		if set.RememberWin && set.Win.Valid && set.Win.Max {
			w.Option(app.Maximized.Option())
		}
		a := &App{win: w, th: newTheme(), root: set.Root, tagger: NewTaggerEnv(), set: set,
			genTask: &Task{}, anaTask: &Task{}, instTask: &Task{}, s1Task: &Task{}, autoTask: &Task{}, mTask: &Task{}, vTask: &Task{}}
		a.colab = NewColabManager(&a.set, a.invalidate)
		a.list.Axis = layout.Vertical
		a.applyAppearance()
		if v := os.Getenv("LORASTUDIO_PROJECT"); v != "" { // 試験用: 設定に関係なく、指定のプロジェクトを開く
			if ws, err := OpenWorkspace(v); err == nil {
				a.ws = ws
			}
		}
		if v := os.Getenv("LORASTUDIO_PAGE"); v != "" {
			a.page = atoiDef(v, 0)
		}
		if v := os.Getenv("LORASTUDIO_SCROLL"); v != "" { // 試験用: 画面を、指定の項目まで送る
			a.list.Position.First = atoiDef(v, 0)
		}
		if set.OpenLast && set.LastProject != "" && os.Getenv("LORASTUDIO_PROJECT") == "" {
			if ws, err := OpenWorkspace(filepath.Join(set.Root, set.LastProject)); err == nil {
				a.ws = ws
				a.page = 2
			}
		}
		if err := a.run(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}()
	app.Main()
}

// 表示モード・文字サイズ・言語を、画面に反映する
func (a *App) applyAppearance() {
	a.pal = resolvePalette(a.set.Theme)
	colBG, colCard, colBorder = a.pal.BG, a.pal.Card, a.pal.Border
	a.th.Palette.Bg, a.th.Palette.Fg = a.pal.Card, a.pal.Fg
	a.th.TextSize = unit.Sp(a.set.TextSize)
	SetLang(a.set.Lang)
	a.win.Option(app.Title(T("LoRA Studio - キャラLoRA作成ツール") + " v" + appVersion))
	a.invalidate()
}

func (a *App) saveSettings() {
	if a.ws != nil {
		a.set.LastProject = filepath.Base(a.ws.Dir) // フォルダ名（プロジェクト名を変えても、次回開ける）
	}
	a.set.Root = a.root
	if p := a.envP; p != nil && a.ws == nil {
		a.set.ComfyURL, a.set.ComfyDir, a.set.AiToolkit = p.ComfyURL, p.ComfyDir, p.AiToolkit
	} else if a.ws != nil {
		a.set.ComfyURL, a.set.ComfyDir, a.set.AiToolkit = a.ws.P.ComfyURL, a.ws.P.ComfyDir, a.ws.P.AiToolkit
	}
	if a.colab != nil {
		a.colab.Auth.SetMode(a.set.ColabAuthMode)
	}
	if err := a.set.Save(); err != nil {
		a.setStatus("エラー: %v", err)
	}
}

// 画面の位置と大きさを、1秒ごとに見て、変わっていれば保存する
func (a *App) watchWindow() {
	if a.hwnd == 0 {
		return
	}
	// 起動直後は、Gio が自分で大きさを決めるため、少し待ってから保存した位置を当てる
	if !a.placeDone {
		if time.Since(a.hwndAt) > 700*time.Millisecond {
			if a.set.RememberWin && a.set.Win.Valid {
				setPlacement(a.hwnd, a.set.Win)
			}
			a.lastPlace = a.set.Win
			a.placeDone = true
		}
		return
	}
	a.saveWinPlace(false)
}

// saveWinPlace: いまの位置と大きさが、保存したものと違えば、設定ファイルに書く（閉じるときは、必ず書く）
func (a *App) saveWinPlace(closing bool) {
	if a.hwnd == 0 || !a.placeDone || !a.set.RememberWin {
		return
	}
	a.winMu.Lock()
	defer a.winMu.Unlock()
	p, ok := getPlacement(a.hwnd)
	if !ok || (p == a.lastPlace && !closing) {
		return
	}
	a.lastPlace = p
	a.set.Win = p
	_ = a.set.Save()
}

func (a *App) run() error {
	var ops op.Ops
	tick := time.NewTicker(1 * time.Second)
	defer tick.Stop()
	go func() {
		defer handlePanic()
		n := 0
		for range tick.C {
			n++
			a.watchWindow()
			if n%5 == 0 && a.set.Theme == "system" && resolvePalette("system").Dark != a.pal.Dark {
				a.later(a.applyAppearance) // 画面の色などは、画面の側で書き換える（描画との競合を避ける）
			}
			a.win.Invalidate() // 進捗の表示を更新
		}
	}()
	a.startEnvCheck()
	go watchFrameStall()
	for {
		switch e := a.win.Event().(type) {
		case app.Win32ViewEvent:
			if e.HWND != 0 {
				a.hwnd = e.HWND
				{
					x, y, w, h := windowRect(a.hwnd)
					dbg("viewevent visible=%v rect=%d,%d %dx%d", isVisible(a.hwnd), x, y, w, h)
				}
				dbg("viewevent %v valid=%v onscreen=%v", e.HWND, a.set.Win.Valid, onScreen(a.set.Win))
				a.hwndAt = time.Now()
				hookWindowPlacement(e.HWND, func(closing bool) { a.saveWinPlace(closing) })
			}
		case app.DestroyEvent:
			if a.ws != nil {
				_ = a.ws.Save()
			}
			a.saveSettings()
			return e.Err
		case app.FrameEvent:
			gtx := app.NewContext(&ops, e)
			a.frameNo++
			frameStart.Store(time.Now().UnixNano())
			a.safeDeferred()
			a.safeLayout(gtx)
			e.Frame(gtx.Ops)
			frameStart.Store(0)
			a.pruneClicks()
		}
	}
}

func (a *App) layoutRoot(gtx C) D {
	return layout.Stack{}.Layout(gtx,
		layout.Expanded(a.layoutMain),
		layout.Expanded(a.popupLayer), // 原寸の画像（クリックで閉じる）
	)
}

func (a *App) layoutMain(gtx C) D {
	fill(gtx, colBG, gtx.Constraints.Max)
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(a.stepper),
		layout.Flexed(1, func(gtx C) D {
			return layout.Flex{}.Layout(gtx,
				layout.Rigid(a.sidebar),
				layout.Flexed(1, a.content),
			)
		}),
		layout.Rigid(a.statusBar),
	)
}

// 画面の上部: 段階の進み具合
func (a *App) stepper(gtx C) D {
	done, cur := a.stageStatus()
	return layout.Inset{Top: unit.Dp(6), Bottom: unit.Dp(6), Left: unit.Dp(8), Right: unit.Dp(8)}.Layout(gtx, func(gtx C) D {
		var kids []layout.FlexChild
		for i, n := range stageNames {
			i, n := i, n
			kids = append(kids, layout.Flexed(1, func(gtx C) D {
				c := colGray
				prefix := "○ "
				if done[i] {
					c, prefix = colOK, "✓ "
				}
				if i == cur {
					c, prefix = colAccent, "▶ "
				}
				return layout.Inset{Right: unit.Dp(4)}.Layout(gtx, func(gtx C) D {
					macro := op.Record(gtx.Ops)
					d := layout.Inset{Top: unit.Dp(5), Bottom: unit.Dp(5)}.Layout(gtx, func(gtx C) D {
						gtx.Constraints.Min.X = gtx.Constraints.Max.X
						return layout.Center.Layout(gtx, func(gtx C) D {
							l := trBody2(a.th, prefix+T(n))
							l.Color = colWhite
							return l.Layout(gtx)
						})
					})
					call := macro.Stop()
					fill(gtx, c, d.Size)
					call.Add(gtx.Ops)
					return d
				})
			}))
		}
		return layout.Flex{}.Layout(gtx, kids...)
	})
}

func (a *App) sidebar(gtx C) D {
	gtx.Constraints.Min.X = gtx.Dp(unit.Dp(170))
	gtx.Constraints.Max.X = gtx.Dp(unit.Dp(170))
	var kids []layout.FlexChild
	for i, n := range pageNames {
		i, n := i, n
		for a.navBtns[i].Clicked(gtx) {
			if a.page != i {
				a.page = i
				a.list.Position = layout.Position{} // ページを変えたら、先頭から表示する
			}
		}
		kids = append(kids, layout.Rigid(func(gtx C) D {
			b := material.Button(a.th, &a.navBtns[i], T(n))
			if i != a.page {
				b.Background = colGray
			}
			return layout.Inset{Bottom: unit.Dp(4), Left: unit.Dp(6), Right: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				return b.Layout(gtx)
			})
		}))
	}
	// 常に表示: 合格枚数・ComfyUI・プロジェクト
	kids = append(kids, layout.Rigid(vgap(10)), layout.Rigid(func(gtx C) D {
		return layout.Inset{Left: unit.Dp(8), Right: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return a.alwaysInfo(gtx) }),
			)
		})
	}))
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, kids...)
}

func (a *App) alwaysInfo(gtx C) D {
	var kids []layout.FlexChild
	if a.ws != nil {
		acc, _, _, rev, _ := a.ws.Counts()
		kids = append(kids,
			layout.Rigid(trBody2(a.th, Tf("キャラ: %s", a.ws.P.Name)).Layout),
			layout.Rigid(trBody2(a.th, Tf("トリガー: %s", a.ws.P.Trigger)).Layout),
			layout.Rigid(trBody2(a.th, Tf("合格 %d / %d", acc, a.ws.P.Target)).Layout),
		)
		if rev > 0 {
			kids = append(kids, layout.Rigid(a.colored(Tf("要確認 %d 枚", rev), colWarn)))
		}
		trainDst, trainCol := a.trainBackendInfo(a.ws.P)
		tagMode := "CPU"
		if a.ws.P.TaggerGPU {
			tagMode = "GPU"
		}
		kids = append(kids,
			layout.Rigid(a.colored(Tf("学習先: %s", trainDst), trainCol)),
			layout.Rigid(a.colored(Tf("タグ付け: ローカル (%s)", tagMode), colGray)),
		)
	}
	a.mu.Lock()
	ok := a.comfyOK
	a.mu.Unlock()
	if ok {
		kids = append(kids, layout.Rigid(a.colored("ComfyUI: 接続中", colOK)))
	} else {
		kids = append(kids, layout.Rigid(a.colored("ComfyUI: 未接続", colErr)))
	}
	if a.colab != nil {
		snap := a.colab.Snapshot()
		switch {
		case snap.UnverifiedAlert:
			kids = append(kids, layout.Rigid(a.colored("Colab: 未終了の恐れあり", colErr)))
		case snap.Terminating:
			kids = append(kids, layout.Rigid(a.colored("Colab: 3重終了中", colWarn)))
		case snap.Running:
			kids = append(kids, layout.Rigid(a.colored(Tf("Colab: 稼働中 (%s)", snap.GPU), colAccent)))
		case snap.LastTerm != nil && snap.LastTerm.AllOK:
			kids = append(kids, layout.Rigid(a.colored("Colab: 3重終了OK", colOK)))
		}
	}
	if active := a.activeTasks(); len(active) > 0 {
		anyPaused := false
		names := make([]string, 0, len(active))
		for _, t := range active {
			n, d, tot, _, _, _, _ := t.Snap()
			if t.Paused() {
				anyPaused = true
			}
			if tot > 0 {
				names = append(names, Tf("%s (%d/%d)", n, d, tot))
			} else if n != "" {
				names = append(names, n)
			}
		}
		statusLabel := Tf("作業中: %s", strings.Join(names, ", "))
		statusCol := colAccent
		if anyPaused {
			statusLabel = Tf("【一時停止中】%s", strings.Join(names, ", "))
			statusCol = colWarn
		}
		kids = append(kids,
			layout.Rigid(vgap(6)),
			layout.Rigid(a.colored(statusLabel, statusCol)), // 一時停止・停止のボタンは、各画面の進み具合の下にだけ出す
		)
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, kids...)
}

func (a *App) statusBar(gtx C) D {
	a.mu.Lock()
	s := a.status
	a.mu.Unlock()
	var logs []string
	if a.ws != nil {
		a.ws.mu.Lock()
		n := len(a.ws.S.Log)
		if n > 3 {
			logs = append(logs, a.ws.S.Log[n-3:]...)
		} else {
			logs = append(logs, a.ws.S.Log...)
		}
		a.ws.mu.Unlock()
	}
	return layout.Inset{Left: unit.Dp(8), Right: unit.Dp(8), Top: unit.Dp(4), Bottom: unit.Dp(4)}.Layout(gtx, func(gtx C) D {
		var kids []layout.FlexChild
		if s != "" {
			kids = append(kids, layout.Rigid(func(gtx C) D {
				l := trBody2(a.th, s)
				l.State = a.selState("sb.status") // ドラッグで選択して Ctrl+C でコピー
				return l.Layout(gtx)
			}))
		}
		for i, l := range logs {
			i, l := i, l
			kids = append(kids, layout.Rigid(func(gtx C) D {
				c := trCaption(a.th, l)
				if len(l) > 9 && (contains(l, "エラー") || contains(l, "失敗")) {
					c.Color = colErr
				}
				c.State = a.selState(Tf("sb.log%d", i))
				return c.Layout(gtx)
			}))
		}
		return layout.Flex{Alignment: layout.Start}.Layout(gtx,
			layout.Flexed(1, func(gtx C) D { return layout.Flex{Axis: layout.Vertical}.Layout(gtx, kids...) }),
			layout.Rigid(func(gtx C) D {
				return layout.Inset{Left: unit.Dp(8)}.Layout(gtx, a.btnW("sb.copy", "ログをコピー", func() { a.copyRecentLog(s) }))
			}),
		)
	})
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// 各段階が終わったか／今どこか
func (a *App) stageStatus() (done [8]bool, cur int) {
	if a.ws == nil {
		return done, 0
	}
	w := a.ws
	acc, _, _, _, _ := w.Counts()
	w.mu.Lock()
	has1, has2, analyzed := false, false, false
	for _, im := range w.S.Images {
		if im.Stage == 1 {
			has1 = true
		} else {
			has2 = true
		}
		if im.Tags != nil && im.Stage == 2 {
			analyzed = true
		}
	}
	w.mu.Unlock()
	done[0] = w.P.Master != ""
	done[1] = has1 || w.P.BaseLora != ""
	done[2] = w.P.BaseLora != ""
	done[3] = has2
	done[4] = analyzed
	done[5] = w.P.Target > 0 && acc >= w.P.Target
	done[6] = w.S.Stage == "done"
	done[7] = w.S.Stage == "done"
	for i := range done {
		if !done[i] {
			return done, i
		}
	}
	return done, 7
}

func (a *App) content(gtx C) D {
	return layout.UniformInset(unit.Dp(8)).Layout(gtx, func(gtx C) D {
		var items []layout.Widget
		switch a.page {
		case 0:
			items = a.pageHome(gtx)
		case 1:
			items = a.pageEnv(gtx)
		case 2:
			items = a.pageMaster(gtx)
		case 3:
			items = a.pageRules(gtx)
		case 4:
			items = a.pageOutfits(gtx)
		case 5:
			items = a.pageGen(gtx)
		case 6:
			return a.pageReview(gtx)
		case 7:
			items = a.pageTrain(gtx)
		case 8:
			items = a.pageColab(gtx)
		case 9:
			items = a.pageDone(gtx)
		case 10:
			items = a.pageSettings(gtx)
		}
		return material.List(a.th, &a.list).Layout(gtx, len(items), func(gtx C, i int) D { return items[i](gtx) })
	})
}

func dbg(format string, a ...any) {
	if os.Getenv("LORASTUDIO_DEBUG") == "" {
		return
	}
	f, err := os.OpenFile(filepath.Join(os.TempDir(), "lorastudio_debug.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		fmt.Fprintf(f, format+"\n", a...)
		f.Close()
	}
}

// safeDeferred: 前の描画で頼まれた操作を行う（異常が起きても、アプリを落とさない）
func (a *App) safeDeferred() {
	defer func() {
		if r := recover(); r != nil {
			logCrash(r)
		}
	}()
	a.runDeferred()
}

// safeLayout: 描画の途中で想定外の異常が起きても、アプリ全体を落とさず、記録して、次の描画に進む
func (a *App) safeLayout(gtx C) {
	defer func() {
		if r := recover(); r != nil {
			logCrash(r)
			a.mu.Lock()
			a.status = Tf("エラー: 画面の描画で異常が起きました（記録: %s）", crashLogPath())
			a.mu.Unlock()
		}
	}()
	a.layoutRoot(gtx)
}

// copyRecentLog: 状態の文と、直近のログ（最大 200 行）を、クリップボードへコピーする
func (a *App) copyRecentLog(status string) {
	var lines []string
	if status != "" {
		lines = append(lines, status)
	}
	if a.ws != nil {
		a.ws.mu.Lock()
		n := len(a.ws.S.Log)
		from := n - 200
		if from < 0 {
			from = 0
		}
		lines = append(lines, a.ws.S.Log[from:]...)
		a.ws.mu.Unlock()
	}
	if len(lines) == 0 {
		return
	}
	copyTextToClipboard(strings.Join(lines, "\r\n"))
	a.setStatus("ログをクリップボードへコピーしました")
}
