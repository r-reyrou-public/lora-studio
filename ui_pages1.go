package main

import (
	"context"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget/material"
)

// ---------- 共通の入力部品 ----------

// 別の goroutine からも呼ばれるので、実際の破棄は、画面を描く側（editor）で行う
func (a *App) resetEditors() { a.editorsReset.Store(true) }

func (a *App) field(label, key string, val *string, hint string, lines int) layout.Widget {
	e := a.editor(key, *val, lines <= 1)
	if e.Text() != *val {
		*val = e.Text()
	}
	return func(gtx C) D {
		return layout.Inset{Bottom: unit.Dp(4)}.Layout(gtx, func(gtx C) D {
			return layout.Flex{Alignment: layout.Start}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					gtx.Constraints.Min.X = gtx.Dp(unit.Dp(150))
					gtx.Constraints.Max.X = gtx.Dp(unit.Dp(150))
					return layout.Inset{Top: unit.Dp(6)}.Layout(gtx, trBody2(a.th, label).Layout)
				}),
				layout.Flexed(1, func(gtx C) D {
					return a.border(gtx, func(gtx C) D {
						return layout.UniformInset(unit.Dp(6)).Layout(gtx, func(gtx C) D {
							if lines > 1 {
								gtx.Constraints.Min.Y = gtx.Dp(unit.Dp(float32(lines) * 20))
							}
							return material.Editor(a.th, e, T(hint)).Layout(gtx)
						})
					})
				}),
			)
		})
	}
}

func (a *App) intField(label, key string, val *int) layout.Widget {
	s := strconv.Itoa(*val)
	e := a.editor(key, s, true)
	if t := e.Text(); t != s {
		if v, err := strconv.Atoi(strings.TrimSpace(t)); err == nil {
			*val = v
		}
	}
	return a.field(label, key, &s, "", 1)
}

func (a *App) floatField(label, key string, val *float64) layout.Widget {
	s := strconv.FormatFloat(*val, 'g', -1, 64)
	e := a.editor(key, s, true)
	if t := e.Text(); t != s {
		if v, err := strconv.ParseFloat(strings.TrimSpace(t), 64); err == nil {
			*val = v
		}
	}
	return a.field(label, key, &s, "", 1)
}

func (a *App) check(label, key string, val *bool) layout.Widget {
	b := a.boolw(key, *val)
	return func(gtx C) D {
		if b.Update(gtx) {
			*val = b.Value
		}
		b.Value = *val
		return material.CheckBox(a.th, b, T(label)).Layout(gtx)
	}
}

func (a *App) row(ws ...layout.Widget) layout.Widget {
	return func(gtx C) D {
		var kids []layout.FlexChild
		for _, w := range ws {
			w := w
			kids = append(kids, layout.Rigid(w), hgap(8))
		}
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx, kids...)
	}
}

func (a *App) col(ws ...layout.Widget) layout.Widget {
	return func(gtx C) D {
		var kids []layout.FlexChild
		for _, w := range ws {
			kids = append(kids, layout.Rigid(w))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, kids...)
	}
}

func (a *App) btnW(key, text string, onClick func()) layout.Widget {
	return func(gtx C) D {
		d, p := a.btn(gtx, key, text)
		if p {
			onClick()
		}
		return d
	}
}

func (a *App) cardW(title string, ws ...layout.Widget) layout.Widget {
	inner := a.col(ws...)
	return func(gtx C) D { return a.card(gtx, title, inner) }
}

func (a *App) needWS() []layout.Widget {
	return []layout.Widget{a.cardW("",
		a.colored("先に「ホーム」でプロジェクトを作成するか、開いてください。", colWarn),
		vgap(6),
		a.btnW("needws.home", "ホームへ", func() { a.page = 0 }),
	)}
}

// ---------- ホーム ----------

type homeState struct {
	msg        string
	projects   []string
	scanned    string
	name, trig string
	confirmDel string
}

var nonAlnum = regexp.MustCompile(`[^a-z0-9_]+`)

func (a *App) pageHome(gtx C) []layout.Widget {
	h := &a.home
	if a.envP == nil {
		a.envP = NewProject("", "")
	}
	if h.scanned != a.root {
		h.projects = ListProjects(a.root)
		h.scanned = a.root
	}
	var items []layout.Widget
	rootStr := a.root
	items = append(items, a.cardW("プロジェクトの置き場所",
		a.pathField("フォルダ", "home.root", &rootStr, "", "プロジェクトの置き場所"),
		vgap(4),
		a.btnW("home.rescan", "再読み込み", func() { h.scanned = "" }),
	))
	if rootStr != a.root {
		a.root = rootStr
		h.scanned = ""
	}
	// 既存のプロジェクト
	var prj []layout.Widget
	if len(h.projects) == 0 {
		prj = append(prj, a.label("プロジェクトはまだありません。下で作成してください。"))
	}
	for _, name := range h.projects {
		name := name
		prj = append(prj, a.row(a.label(name), a.btnW("home.open."+name, "開く", func() {
			if msg := a.switchBlocker(); msg != "" {
				h.msg = msg
				return
			}
			w, err := OpenWorkspace(filepath.Join(a.root, name))
			if err != nil {
				h.msg = Tf("開けません: %s", err.Error())
				return
			}
			a.leaveWorkspace()
			a.ws = w
			autoMsg := ""
			if _, changed := w.P.SyncTargetGenModel(); changed {
				_ = w.Save()
			}
			if picked, b, ok := w.P.AutoSelectCompatibleCheckpoint(nil); ok {
				_ = w.Save()
				autoMsg = Tf("（ブロック数が一致するチェックポイントを自動選択: %s / %d ブロック）", picked, b)
			}
			a.resetEditors()
			a.review = reviewState{}
			a.page = 2
			if autoMsg != "" {
				a.setStatus("プロジェクトを開きました: %s %s", name, autoMsg)
			} else {
				a.setStatus("プロジェクトを開きました: %s", name)
			}
			if w.LoadWarn != "" {
				a.setStatus("%s", w.LoadWarn)
			}
		})))
		prj = append(prj, vgap(2))
	}
	items = append(items, a.cardW("プロジェクト（キャラごと）", prj...))
	if a.ws != nil {
		items = append(items, a.discardCard())
	}
	// 新規
	vocab := LoadVocabCached(a.tagger.Tags())
	items = append(items, func(gtx C) D { return D{} })
	items = append(items, a.cardW("新しいキャラクター",
		a.field("プロジェクト名", "home.newname", &h.name, "例: char03", 1),
		a.field("トリガーワード", "home.newtrig", &h.trig, "空なら、プロジェクト名から自動作成", 1),
		func(gtx C) D {
			t := h.trig
			if t == "" {
				t = autoTrigger(h.name)
			}
			var lines []layout.FlexChild
			if t != "" {
				if err := ValidateTrigger(t); err != nil {
					lines = append(lines, layout.Rigid(a.colored(err.Error(), colErr)))
				}
				for _, w := range CheckTrigger(t, vocab, a.otherTriggers()) {
					lines = append(lines, layout.Rigid(a.colored(Tf("警告: %s", w), colWarn)))
				}
				lines = append(lines, layout.Rigid(a.label(Tf("使うトリガーワード: %s", t))))
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx, lines...)
		},
		vgap(6),
		a.btnW("home.create", "作成", func() {
			t := h.trig
			if t == "" {
				t = autoTrigger(h.name)
			}
			if msg := a.switchBlocker(); msg != "" {
				h.msg = msg
				return
			}
			w, err := CreateWorkspace(a.root, h.name, t)
			if err != nil {
				h.msg = err.Error()
				return
			}
			w.P.ComfyURL, w.P.ComfyDir, w.P.AiToolkit = a.envP.ComfyURL, a.envP.ComfyDir, a.envP.AiToolkit
			_ = w.Save()
			a.leaveWorkspace()
			a.ws = w
			h.projects, h.scanned = nil, ""
			h.name, h.trig = "", ""
			a.resetEditors()
			a.page = 2
			a.setStatus("プロジェクトを作成しました: %s", w.P.Name)
		}),
		a.colored(h.msg, colErr),
	))
	items = append(items, a.workflowGuideCard("home"))
	return items
}

func autoTrigger(name string) string {
	t := nonAlnum.ReplaceAllString(strings.ToLower(name), "")
	return t
}

func (a *App) otherTriggers() []string {
	// 全プロジェクトの設定を開くため、5 秒だけ使い回す（描画のたびに、ファイルを読まない）
	if time.Since(a.trigAt) < 5*time.Second && a.trigRoot == a.root {
		return a.trigCache
	}
	var out []string
	for _, n := range ListProjects(a.root) {
		if a.ws != nil && n == a.ws.P.Name {
			continue
		}
		var p Project
		if readJSONFile(filepath.Join(a.root, n, "project.json"), &p) == nil {
			out = append(out, p.Trigger)
		}
	}
	a.trigCache, a.trigAt, a.trigRoot = out, time.Now(), a.root
	return out
}

// ---------- 環境チェック ----------

func (a *App) startEnvCheck() {
	a.mu.Lock()
	if a.checking {
		a.mu.Unlock()
		return
	}
	a.checking = true
	a.mu.Unlock()
	go func() {
		defer handlePanic()
		p := a.envP
		if a.ws != nil {
			p = a.ws.P
		}
		if p == nil {
			p = NewProject("", "")
			a.envP = p
		}
		beforeCkpt := p.Gen.Checkpoint
		items := RunChecks(p, a.root, a.tagger)
		if p.Gen.Checkpoint != beforeCkpt {
			a.resetEditors()
			if a.ws != nil && a.ws.P == p {
				_ = a.ws.Save()
			}
			a.setStatus("ブロック数が一致するチェックポイントを自動選択しました: %s", p.Gen.Checkpoint)
		}
		a.mu.Lock()
		a.checks, a.checking = items, false
		a.comfyOK = NewComfy(p.ComfyURL).Alive()
		a.mu.Unlock()
		a.invalidate()
	}()
}

func (a *App) pageEnv(gtx C) []layout.Widget {
	if a.envP == nil {
		a.envP = NewProject("", "")
	}
	p := a.envP
	if a.ws != nil {
		p = a.ws.P
	}
	var items []layout.Widget
	items = append(items, a.cardW("場所の設定",
		a.field("ComfyUI の URL", "env.url", &p.ComfyURL, "", 1),
		a.pathField("ComfyUI のフォルダ", "env.cdir", &p.ComfyDir, "", "ComfyUI のフォルダを選ぶ"),
		a.pathField("ai-toolkit のフォルダ", "env.ai", &p.AiToolkit, "", "ai-toolkit のフォルダを選ぶ"),
		a.check("タグ付けに GPU を使う（既定は CPU。生成との競合を避けます）", "env.gpu", &p.TaggerGPU),
		a.colored(Tf("現在のタグ付け実行先（選択中）: %s", a.taggerBackendInfo(p)), colAccent),
		vgap(4),
		a.btnW("env.recheck", "再確認", func() { a.startEnvCheck() }),
	))
	items = append(items, a.workflowGuideCard("env"))
	a.mu.Lock()
	checks := append([]CheckItem(nil), a.checks...)
	busy := a.checking
	a.mu.Unlock()
	var rows []layout.Widget
	if busy {
		rows = append(rows, a.label("確認中..."))
	}
	lastGroup := ""
	for i, c := range checks {
		c := c
		i := i
		if c.Group != lastGroup {
			g := c.Group
			rows = append(rows, func(gtx C) D {
				l := trBody1(a.th, "■ "+g)
				return layout.Inset{Top: unit.Dp(6)}.Layout(gtx, l.Layout)
			})
			lastGroup = c.Group
		}
		mark, col := "OK", colOK
		if c.Level == Warn {
			mark, col = "警告", colWarn
		}
		if c.Level == Missing {
			mark, col = "未導入", colErr
		}
		rows = append(rows, a.row(a.colored("["+mark+"]", col), a.label(c.Name+": "+c.Detail)))
		if c.Action == "install_tagger" && c.Level != OK {
			rows = append(rows, a.col(
				a.colored(Tf("導入の内容: 専用の Python 環境（約 300MB）と WD タガーのモデル（約 450MB）を、%s に入れます。ai-toolkit の環境には触れません。", a.tagger.Dir), colGray),
				a.btnW(Tf("env.install.%d", i), "導入する（上の内容を確認しました）", func() { a.installTagger() }),
			))
		}
	}
	items = append(items, a.cardW("環境の確認結果", rows...))
	if busy || len(checks) == 0 {
		// 確認中は、判定を出さない
	} else if AllNeededOK(checks) {
		items = append(items, a.cardW("", a.colored("必要な項目は、すべて OK です。", colOK)))
	} else {
		items = append(items, a.cardW("", a.colored("未導入の項目があります。解決するまで、生成・学習の段階は使えません。", colWarn)))
	}
	// 導入ログ
	_, done, total, msg, errs, running, _ := a.instTask.Snap()
	if running || msg != "" || errs != "" {
		items = append(items, a.cardW("導入の進み具合",
			func(gtx C) D {
				if running {
					return a.progress(gtx, float32(done)/float32(maxInt(total, 1)), msg)
				}
				return trBody2(a.th, msg).Layout(gtx)
			},
			a.colored(errs, colErr),
		))
	}
	return items
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func (a *App) installTagger() {
	t := a.instTask
	if _, _, _, _, _, running, _ := t.Snap(); running {
		return
	}
	t.Start("タグ付け環境の導入", 0)
	go func() {
		defer handlePanic()
		defer func() { // 異常終了しても、「実行中」のまま残さない
			if _, _, _, _, _, r, _ := t.Snap(); r {
				t.Finish(Te("内部エラーで中断しました"))
			}
		}()
		err := a.tagger.Install(func(s string) { t.Set(0, 0, s); a.invalidate() })
		if err == nil {
			t.Set(1, 1, "導入が完了しました")
			beep()
		}
		t.Finish(err)
		a.startEnvCheck()
		a.invalidate()
	}()
}

// ---------- マスター・特徴 ----------

type unitless struct{}

func guessEyeHue(eyes string) float64 {
	l := strings.ToLower(eyes)
	table := []struct {
		w string
		h float64
	}{{"sapphire", 218}, {"blue", 215}, {"cyan", 185}, {"aqua", 180}, {"teal", 175}, {"green", 125}, {"emerald", 140}, {"purple", 280}, {"violet", 270}, {"pink", 330}, {"amber", 38}, {"gold", 45}, {"yellow", 52}, {"orange", 28}, {"brown", 28}, {"red", 355}}
	for _, t := range table {
		if strings.Contains(l, t.w) {
			return t.h
		}
	}
	return 0
}

func (a *App) pageMaster(gtx C) []layout.Widget {
	a.flushTrApply()
	if a.ws == nil {
		return a.needWS()
	}
	w := a.ws
	p := w.P
	var items []layout.Widget
	items = append(items, a.choice("m.tab", a.masterTabOrDefault(), [][2]string{{"master", "マスター"}, {"gen", "マスター生成"}}, func(v string) {
		a.masterTab = v
	}))
	if a.masterTabOrDefault() == "gen" {
		return items
	}
	items = append(items, a.targetGenModelCard("m", p))
	mp := ""
	if p.Master != "" {
		mp = filepath.Join(w.Dir, "master", p.Master)
	}
	trLbl := a.translateBtnLabel()
	items = append(items, a.cardW("キャラクターのプロンプト",
		a.label("このキャラクターの特徴を、プロンプトで入力します（例: black hair, very long hair, blunt bangs, sapphire blue eyes, small breasts, fair skin）。"),
		a.label("日本語で入力して「日本語を英語に変換」を押すと、英語タグへ変換できます。髪・瞳・体型・顔・肌の語は、下の「キャラクターのタグ」の各グループに自動で振り分けます。"),
		vgap(4),
		a.field("プロンプト", "m.charprompt", &p.CharPrompt, "黒髪, 超ロング, ぱっつん前髪, 青い瞳 / black hair, very long hair, ...", 5),
		vgap(4),
		a.row(
			a.btnW("m.tr.char", trLbl, func() {
				a.translatePromptFields(w, []trField{{ptr: &p.CharPrompt}}, nil)
			}),
			a.btnW("m.split", "グループに振り分ける", func() {
				if p.SplitCharPrompt() {
					a.resetEditors()
					_ = w.Save()
					a.setStatus("キャラクターのプロンプトを、グループに振り分けました")
				}
			}),
		),
	))
	items = append(items, a.cardW("マスター画像",
		a.label("ComfyUI で作った画像（プロンプトが埋め込まれたもの）を選びます。埋め込みがない画像は、ComfyUI で再現生成した画像を選んでください。"),
		a.label("マスター画像がまだない場合は、「マスター生成」タブで作れます。"),
		vgap(4),
		a.label(Tf("現在: %s", firstNonEmpty(mp, T("（未設定）")))),
		vgap(4),
		a.row(a.btnW("m.pick", "画像を選ぶ", func() {
			go func() {
				defer handlePanic()
				f := pickFile("マスター画像", "PNG (*.png)|*.png")
				if f == "" {
					return
				}
				a.loadMaster(f)
			}()
		})),
	))
	items = append(items, a.unknownNodesCard())
	if p.Master != "" {
		items = append(items, func(gtx C) D {
			e := a.loadImage(mp)
			if !e.ok {
				return D{}
			}
			return a.card(gtx, "", func(gtx C) D {
				c := a.click("master.preview")
				for c.Clicked(gtx) {
					a.popup = mp // クリックで原寸
				}
				return c.Layout(gtx, func(gtx C) D {
					gtx.Constraints.Max.Y = gtx.Dp(unit.Dp(360))
					return imageFit(gtx, e)
				})
			})
		})
	}
	// トリガーワード
	trig := p.Trigger
	vocab := LoadVocabCached(a.tagger.Tags())
	items = append(items, a.cardW("トリガーワード",
		a.field("トリガー", "m.trig", &trig, "英数字とアンダースコア", 1),
		func(gtx C) D {
			var lines []layout.FlexChild
			if err := ValidateTrigger(trig); err != nil {
				lines = append(lines, layout.Rigid(a.colored(err.Error(), colErr)))
			}
			for _, x := range CheckTrigger(trig, vocab, a.otherTriggers()) {
				lines = append(lines, layout.Rigid(a.colored(Tf("警告: %s", x), colWarn)))
			}
			if trig != p.Trigger && ValidateTrigger(trig) == nil {
				lines = append(lines, layout.Rigid(a.colored("変更すると、すべてのキャプションを書き換えます（すでに学習した LoRA には効きません）。", colWarn)))
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx, lines...)
		},
		a.btnW("m.trigapply", "トリガーワードを変更して反映", func() {
			if err := w.ChangeTrigger(trig); err != nil {
				a.setStatus("エラー: %s", err)
			} else {
				a.setStatus("トリガーワードを %s にしました。キャプションを書き換えました", trig)
			}
		}),
	))
	f := &p.Features
	items = append(items, a.cardW("キャラクターのタグ（キャプションに入れるグループを選びます）",
		a.label("固定したい特徴（髪色・瞳）は、「入れない」にします。キャプションに書かないものは、トリガーワードに吸収されます。"),
		a.label("変えたい特徴（髪型・服・表情）は、「入れる」にします。書いたものは、プロンプトで変えやすくなります（髪型を変えても、トリガーと衝突しません）。"),
		vgap(4),
		a.check("髪色を入れる（固定したい色。通常は外す）", "f.uhaircolor", &f.UseHairColor),
		a.field("髪色", "f.haircolor", &f.HairColor, "black hair", 1),
		a.check("髪型を入れる（変えたい特徴。通常は入れる）", "f.uhairstyle", &f.UseHairStyle),
		a.field("髪型", "f.hairstyle", &f.HairStyle, "very long hair, straight hair, blunt bangs", 1),
		a.check("瞳を入れる（固定したい色。通常は外す。目を閉じた画像では自動で外す）", "f.ueyes", &f.UseEyes),
		a.field("瞳", "f.eyes", &f.Eyes, "sapphire blue eyes", 1),
		a.check("体型を入れる", "f.ubody", &f.UseBody),
		a.field("体型", "f.body", &f.Body, "small breasts, slender, slim waist", 1),
		a.check("顔を入れる", "f.uface", &f.UseFace),
		a.field("顔", "f.face", &f.Face, "round face, rounded chin", 1),
		a.check("肌を入れる", "f.uskin", &f.UseSkin),
		a.field("肌", "f.skin", &f.Skin, "fair skin", 1),
		a.check("自由記述を入れる", "f.ufree", &f.UseFree),
		a.field("自由記述", "f.free", &f.Free, "", 1),
		vgap(4),
		a.field("髪色（インナー判定の基準）", "f.hairhue", &p.HairHue, "black（黒髪以外は、タグ判定だけになります）", 1),
		a.floatField("瞳の色相(度)", "f.eyehue", &p.EyeHue),
		a.label("瞳の色相: 青=215 緑=125 紫=280 赤=355 金=45（0なら瞳の測定判定をしません）"),
		vgap(4),
		a.row(
			a.btnW("f.tr", trLbl, func() {
				a.translatePromptFields(w, []trField{
					{ptr: &f.HairColor}, {ptr: &f.HairStyle}, {ptr: &f.Eyes},
					{ptr: &f.Body}, {ptr: &f.Face}, {ptr: &f.Skin}, {ptr: &f.Free},
					{ptr: &p.HairHue, isHue: true},
				}, func() {
					if p.EyeHue == 0 {
						p.EyeHue = guessEyeHue(f.Eyes)
					}
				})
			}),
			a.btnW("f.recap", "キャプションを作り直す", func() { w.RebuildCaptions(); _ = w.Save(); a.setStatus("キャプションを作り直しました") }),
		),
	))
	items = append(items, a.cardW("画風とネガティブ",
		a.field("画風", "m.style", &p.Style, "", 2),
		a.field("ネガティブ（マスター由来）", "m.neg", &p.Negative, "", 4),
		a.label("除外ルールで ON のものは、そのネガティブの語が自動で足されます。"),
		vgap(4),
		a.btnW("m.tr.style", trLbl, func() {
			a.translatePromptFields(w, []trField{{ptr: &p.Style}, {ptr: &p.Negative}}, nil)
		}),
	))
	items = append(items, a.masterGenItems()...)
	items = append(items, a.cardW("完了画面で出す、コピー用プロンプト",
		func(gtx C) D { return trBody2(a.th, p.CopyPrompt()).Layout(gtx) },
	))
	allTrLbl := "このタブの日本語をすべて英語に変換"
	if a.trBusy.Load() {
		allTrLbl = "英語に変換中..."
	}
	items = append(items, a.cardW("", a.row(
		a.btnW("m.tr.all", allTrLbl, func() {
			a.translatePromptFields(w, []trField{
				{ptr: &p.CharPrompt},
				{ptr: &f.HairColor}, {ptr: &f.HairStyle}, {ptr: &f.Eyes},
				{ptr: &f.Body}, {ptr: &f.Face}, {ptr: &f.Skin}, {ptr: &f.Free},
				{ptr: &p.HairHue, isHue: true},
				{ptr: &p.Style}, {ptr: &p.Negative},
				{ptr: &p.MasterGen.Composition},
			}, func() {
				if p.EyeHue == 0 {
					p.EyeHue = guessEyeHue(f.Eyes)
				}
			})
		}),
		a.btnW("m.save", "保存", func() { _ = w.Save(); a.setStatus("保存しました") }),
	)))
	return items
}

func (a *App) masterTabOrDefault() string {
	if a.masterTab == "gen" {
		return "gen"
	}
	return "master"
}

type trField struct {
	ptr   *string
	isHue bool
}

func (a *App) translateBtnLabel() string {
	if a.trBusy.Load() {
		return "英語に変換中..."
	}
	return "日本語を英語に変換"
}

func (a *App) translatePromptFields(w *Workspace, fields []trField, after func()) {
	if w == nil || len(fields) == 0 {
		return
	}
	hasJa := false
	snapshots := make([]string, len(fields))
	for i, f := range fields {
		if f.ptr != nil {
			snapshots[i] = *f.ptr
			if HasJapanese(snapshots[i]) {
				hasJa = true
			}
		}
	}
	if !hasJa {
		a.setStatus("変換する日本語がありませんでした")
		return
	}
	if !a.trBusy.CompareAndSwap(false, true) {
		return
	}
	a.setStatus("日本語を英語タグへ変換しています...")
	go func() {
		defer handlePanic()
		defer func() {
			a.trBusy.Store(false)
			a.invalidate()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		totalConv := 0
		var unresolved []string
		var lastErr error
		results := make([]string, len(fields))
		changed := make([]bool, len(fields))

		for i, f := range fields {
			src := snapshots[i]
			if !HasJapanese(src) {
				results[i] = src
				continue
			}
			if f.isHue {
				if en, ok := TranslateHairHueJaToEn(src); ok {
					results[i] = en
					changed[i] = true
					totalConv++
					continue
				}
			}
			out, n, unres, err := TranslatePromptJaToEn(ctx, src, nil)
			results[i] = out
			if n > 0 && out != src {
				changed[i] = true
				totalConv += n
			}
			if len(unres) > 0 {
				unresolved = append(unresolved, unres...)
			}
			if err != nil {
				lastErr = err
			}
		}

		a.mu.Lock()
		a.trApply = func() {
			for i, f := range fields {
				if changed[i] && f.ptr != nil {
					*f.ptr = results[i]
				}
			}
			if after != nil {
				after()
			}
			if totalConv > 0 {
				a.resetEditors()
				_ = w.Save()
			}
		}
		a.mu.Unlock()
		switch {
		case totalConv > 0 && len(unresolved) == 0:
			a.setStatus("日本語を英語に変換しました（%d 語）", totalConv)
		case totalConv > 0 && len(unresolved) > 0:
			a.setStatus("英語に変換しました（%d 語。未変換 %d 語: %s）", totalConv, len(unresolved), strings.Join(unresolved, ", "))
		case lastErr != nil:
			a.setStatus("エラー: 日本語を英語に変換できませんでした: %v", lastErr)
		default:
			a.setStatus("変換できる日本語が見つかりませんでした")
		}
	}()
}

func (a *App) flushTrApply() {
	a.mu.Lock()
	fn := a.trApply
	a.trApply = nil
	a.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func imageFit(gtx C, e *imgEntry) D {
	return fitImage(gtx, e, 1)
}

// ---------- 除外ルール ----------

type rulesState struct {
	newName string
}

func (a *App) pageRules(gtx C) []layout.Widget {
	if a.ws == nil {
		return a.needWS()
	}
	w := a.ws
	p := w.P
	var items []layout.Widget
	items = append(items, a.cardW("除外ルール",
		a.label("ルールは設定データです。ON/OFF、しきい値、判定に使うタグ、生成時のネガティブを変えられます。"),
		a.label("「自動除外」しきい値以上で除外（あとで戻せます）、「要確認」しきい値以上は目視選別で優先して表示します。0 で使いません。"),
	))
	for i := range p.Rules {
		i := i
		r := &p.Rules[i]
		tags := strings.Join(r.Tags, ", ")
		items = append(items, a.cardW("",
			a.row(a.check(Tf("%s（%s）", T(r.Name), T(kindName(r.Kind))), "r.en."+r.ID, &r.Enabled),
				a.btnW("r.del."+r.ID, "削除", func() {
					id := r.ID
					a.later(func() {
						for j := range p.Rules { // 位置ではなく ID で探す（その間に一覧が変わっても、別のルールを消さない）
							if p.Rules[j].ID == id {
								name := p.Rules[j].Name
								p.Rules = append(p.Rules[:j], p.Rules[j+1:]...)
								a.resetEditors()
								_ = w.Save()
								a.setStatus("除外ルールを削除しました: %s", T(name))
								return
							}
						}
					})
				})),
			a.floatField("自動除外 しきい値", "r.th."+r.ID, &r.Threshold),
			a.floatField("要確認 しきい値", "r.rv."+r.ID, &r.ReviewAt),
			a.field("タグ（カンマ区切り）", "r.tags."+r.ID, &tags, "", 2),
			a.field("生成時のネガティブ", "r.neg."+r.ID, &r.Negative, "", 1),
			a.field("生成時のポジティブ", "r.pos."+r.ID, &r.Positive, "", 1),
			func() layout.Widget {
				r.Tags = splitTags(tags)
				return func(gtx C) D { return D{} }
			}(),
		))
	}
	nn := a.rulesUI.newName
	items = append(items, a.cardW("ルールを追加（タグ判定）",
		a.field("名前", "r.new", &nn, "例: 眼鏡", 1),
		a.btnW("r.add", "追加", func() {
			if strings.TrimSpace(nn) == "" {
				return
			}
			p.Rules = append(p.Rules, Rule{ID: nextRuleID(p.Rules), Name: nn, Enabled: true, Kind: "tag", Threshold: 0.35})
			a.rulesUI.newName = ""
			a.resetEditors()
		}),
	))
	a.rulesUI.newName = nn
	th := &p.Thresholds
	items = append(items, a.cardW("測定のしきい値（実画像 52 枚で調整した値が初期値。瞳の暗さは 0 で無効）",
		a.floatField("瞳の左右 色相差(度)以上", "t.hue", &th.EyeHueDiff),
		a.floatField("瞳の左右 彩度差以上", "t.sat", &th.EyeSatDiff),
		a.floatField("瞳の左右 明るさ差以上", "t.val", &th.EyeValDiff),
		a.floatField("瞳の暗さ 片目 未満", "t.d1", &th.EyeDarkOne),
		a.floatField("瞳の暗さ 両目平均 未満", "t.d2", &th.EyeDarkAvg),
		a.floatField("瞳の大きさの左右比 超", "t.sz", &th.EyeSizeRatio),
		a.floatField("髪の周辺の別色の割合 以上で要確認", "t.inner", &th.InnerFrac),
		a.floatField("タグ判定の初期値（キャプションに採るタグの確信度）", "t.tag", &p.TaggerThreshold),
		vgap(4),
		a.row(
			a.btnW("t.reset", "しきい値を初期値に戻す", func() { p.Thresholds = DefaultThresholds(); a.resetEditors() }),
			a.btnW("r.reset", "ルールを初期状態に戻す", func() { p.Rules = DefaultRules(); a.resetEditors() }),
			a.btnW("r.save", "保存", func() { _ = w.Save(); a.setStatus("保存しました") }),
		),
	))
	return items
}

func kindName(k string) string {
	switch k {
	case "tag":
		return "タグ判定"
	case "eye_odd":
		return "測定＋タグ"
	case "eye_dark":
		return "測定＋タグ"
	case "inner":
		return "タグ＋画素。怪しいものは要確認"
	}
	return k
}

func splitTags(s string) []string {
	var out []string
	for _, t := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '\n' || unicode.IsControl(r) }) {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// nextRuleID: 使われていない「user_N」の名前。削除してから追加しても、重ならない
func nextRuleID(rs []Rule) string {
	used := map[string]bool{}
	for _, r := range rs {
		used[r.ID] = true
	}
	for n := len(rs) + 1; ; n++ {
		if id := Tf("user_%d", n); !used[id] {
			return id
		}
	}
}
