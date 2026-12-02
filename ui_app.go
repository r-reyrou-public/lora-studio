package main

import (
	"image"
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"gioui.org/app"
	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/font/opentype"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

type (
	C = layout.Context
	D = layout.Dimensions
)

var (
	colAccent = color.NRGBA{R: 0x2b, G: 0x6c, B: 0xb0, A: 0xff}
	colOK     = color.NRGBA{R: 0x2e, G: 0x8b, B: 0x57, A: 0xff}
	colWarn   = color.NRGBA{R: 0xc7, G: 0x8a, B: 0x00, A: 0xff}
	colErr    = color.NRGBA{R: 0xc0, G: 0x39, B: 0x2b, A: 0xff}
	colGray   = color.NRGBA{R: 0x77, G: 0x77, B: 0x77, A: 0xff}
	colBG     = color.NRGBA{R: 0xf4, G: 0xf5, B: 0xf7, A: 0xff}
	colCard   = color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	colBorder = color.NRGBA{A: 0x40}
	colWhite  = color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
)

var stageNames = []string{"マスター", "土台の生成", "土台の学習", "衣装の生成", "自動除外", "目視選別", "本学習", "完了"}

type App struct {
	win            *app.Window
	frameNo        uint64                        // 描画の回数（画像のキャッシュの古さ）
	sels           map[string]*widget.Selectable // 選択してコピーできる文字の状態
	popup          string                        // 原寸で表示している画像（"" なら出さない）
	thumbs         map[string]*imgEntry          // 縮小したサムネイル
	autoConfirm    bool                          // 「自動で進める」の確認中
	autoDelConfirm bool                          // 自動除外の画像を、まとめて削除してよいか確認中
	s1ConfirmReset bool                          // 土台の「新規に生成」で、前回の結果を破棄してよいか確認中
	discardConfirm bool
	discardFor     string         // 確認を出したプロジェクトのフォルダ                          // 作成の途中の成果を、全部破棄してよいか確認中
	discardInfo    DiscardSummary // その確認で表示する、消すものの数
	discardBusy    atomic.Bool    // 破棄の実行中
	masterTab      string         // マスター・特徴の画面の内側のタブ（"" / "master": マスター、"gen": マスター生成）
	th             *material.Theme

	mu     sync.Mutex
	root   string
	ws     *Workspace
	page   int
	tagger *TaggerEnv

	checks   []CheckItem
	checking bool

	navBtns [11]widget.Clickable
	list    widget.List
	editors map[string]*widget.Editor
	clicks  map[string]*widget.Clickable
	// clickUsed: ボタンの状態を最後に使った描画の番号（古いものを捨てるため）
	clickUsed map[string]uint64
	// deferred: 次の描画の最初に行う操作（一覧の項目の削除など。描画の途中で一覧を変えないため）
	deferred []func()
	deferMu  sync.Mutex // later は、作業の goroutine からも呼ばれる
	bools    map[string]*widget.Bool
	lists    map[string]*widget.List

	genTask, anaTask, instTask, s1Task, mTask, autoTask *Task
	ckpts                                               []string
	localCkpts                                          []string
	localCkptsDir                                       string
	localCkptsAt                                        time.Time
	ckptFilter                                          string

	images  map[string]*imgEntry
	status  string
	statusT time.Time

	review  reviewState
	home    homeState
	train   trainState
	rulesUI rulesState
	colab   *ColabManager
	colabUI colabUIState

	set          Settings
	picked       map[string]string
	trigCache    []string
	trigAt       time.Time
	trigRoot     string
	pickBusy     atomic.Bool
	deployBusy   atomic.Bool
	baseBusy     atomic.Bool
	trBusy       atomic.Bool
	trApply      func()
	editorsReset atomic.Bool
	vTask        *Task
	verifyLoras  string
	verifyRows   []VerifyRow
	verifyLoaded bool
	hwnd         uintptr
	hwndAt       time.Time
	winMu        sync.Mutex // 位置の保存（画面の処理と、ウィンドウのメッセージの処理から呼ぶ）
	placeDone    bool
	lastPlace    WinPlace
	setMsg       string
	pal          Palette

	envP    *Project
	comfyOK bool
	genNStr string
}

type imgEntry struct {
	msg  string // 読み込めなかった理由
	op   paint.ImageOp
	w, h int
	ok   bool
	used uint64 // 最後に使った画面の番号（古いものから捨てるため）
	// 読み込んだときのファイルの更新時刻・大きさ。同じ名前で作り直された画像を、読み直すため
	mt  time.Time
	sz  int64
	chk time.Time // 最後にファイルを確かめた時刻
}

// stampEntry: 読み込む前に、ファイルの更新時刻と大きさを控える
func stampEntry(e *imgEntry, path string) {
	e.chk = time.Now()
	e.mt, e.sz = fileStamp(path)
}

func fileStamp(path string) (time.Time, int64) {
	fi, err := os.Stat(path)
	if err != nil {
		return time.Time{}, -1
	}
	return fi.ModTime(), fi.Size()
}

// entryFresh: キャッシュの画像が、いまのファイルと同じか（確かめるのは、2 秒に 1 回まで）
func entryFresh(e *imgEntry, path string) bool {
	if time.Since(e.chk) < 2*time.Second {
		return true
	}
	e.chk = time.Now()
	mt, sz := fileStamp(path)
	return mt.Equal(e.mt) && sz == e.sz
}

const (
	maxFullImages = 6   // 原寸の画像（マスター・目視選別・ポップアップ）
	maxThumbs     = 120 // 縮小したサムネイル（1 枚 1MB 弱）
)

// evictOldest: 上限を超えたら、いちばん長く使っていないものから捨てる
func evictOldest(m map[string]*imgEntry, max int) {
	for len(m) > max {
		oldK, oldU := "", uint64(1<<63)
		for k, e := range m {
			if e.used < oldU {
				oldK, oldU = k, e.used
			}
		}
		delete(m, oldK)
	}
}

func (a *App) invalidate() { a.win.Invalidate() }

func (a *App) setStatus(format string, args ...any) {
	a.mu.Lock()
	a.status = Tf(format, args...)
	a.statusT = time.Now()
	a.mu.Unlock()
	if a.ws != nil {
		a.ws.Logf("%s", Tf(format, args...))
	}
	a.invalidate()
}

// ---------- 日本語フォント ----------

func loadFonts() ([]font.FontFace, string) {
	var coll []font.FontFace
	face := ""
	for _, name := range []string{"meiryo.ttc", "YuGothR.ttc", "YuGothM.ttc", "BIZ-UDGothicR.ttc", "msgothic.ttc", "yugothic.ttf"} {
		b, err := os.ReadFile(filepath.Join(os.Getenv("WINDIR"), "Fonts", name))
		if err != nil {
			continue
		}
		fs, err := opentype.ParseCollection(b)
		if err != nil || len(fs) == 0 {
			continue
		}
		coll = append(coll, fs...)
		face = string(fs[0].Font.Typeface)
		break
	}
	coll = append(coll, gofont.Collection()...)
	return coll, face
}

func newTheme() *material.Theme {
	th := material.NewTheme()
	coll, face := loadFonts()
	th.Shaper = text.NewShaper(text.NoSystemFonts(), text.WithCollection(coll))
	if face != "" {
		th.Face = font.Typeface(face)
	}
	th.TextSize = unit.Sp(14)
	th.Palette.ContrastBg = colAccent
	return th
}

// ---------- 部品 ----------

func (a *App) editor(key, initial string, single bool) *widget.Editor {
	if a.editorsReset.Swap(false) {
		a.editors = nil
	}
	if a.editors == nil {
		a.editors = map[string]*widget.Editor{}
	}
	e := a.editors[key]
	if e == nil {
		e = &widget.Editor{SingleLine: single}
		e.SetText(initial)
		a.editors[key] = e
	}
	return e
}

// 値と同期するエディタ。画面で編集されたら true を返す
func (a *App) syncField(gtx C, key string, val *string, single bool, hint string, minLines int) (layout.Widget, bool) {
	e := a.editor(key, *val, single)
	changed := false
	if e.Text() != *val {
		// 画面で編集された
		if gtx.Focused(e) || true {
			*val = e.Text()
			changed = true
		}
	}
	return func(gtx C) D {
		ed := material.Editor(a.th, e, T(hint))
		return a.border(gtx, func(gtx C) D {
			return layout.UniformInset(unit.Dp(6)).Layout(gtx, func(gtx C) D {
				if minLines > 0 {
					gtx.Constraints.Min.Y = gtx.Dp(unit.Dp(float32(minLines) * 20))
				}
				return ed.Layout(gtx)
			})
		})
	}, changed
}

func (a *App) setEditor(key, val string) {
	if e, ok := a.editors[key]; ok {
		e.SetText(val)
	}
}

func (a *App) click(key string) *widget.Clickable {
	if a.clicks == nil {
		a.clicks = map[string]*widget.Clickable{}
	}
	if a.clickUsed == nil {
		a.clickUsed = map[string]uint64{}
	}
	a.clickUsed[key] = a.frameNo
	c := a.clicks[key]
	if c == nil {
		c = &widget.Clickable{}
		a.clicks[key] = c
	}
	return c
}

// later: 操作を、次の描画の最初に行う。ボタンの処理は、ページの組み立てが終わった後（描くとき）に呼ばれるため、
// 組み立ての中で「押されたか」を見ても間に合わない。一覧の削除などは、これで行う
func (a *App) later(fn func()) {
	a.deferMu.Lock()
	a.deferred = append(a.deferred, fn)
	a.deferMu.Unlock()
	a.invalidate()
}

// runDeferred: later で頼まれた操作を行う（画面の処理の中で、描画の前に呼ぶ）
func (a *App) runDeferred() {
	a.deferMu.Lock()
	fs := a.deferred
	a.deferred = nil
	a.deferMu.Unlock()
	for _, fn := range fs {
		fn()
	}
}

// pruneClicks: 長く描いていないボタンの状態を捨てる（画像ごとのボタンなどで、際限なく増えないように）
func (a *App) pruneClicks() {
	const keep = 3000 // 描画の回数（1 秒に 1 回以上は描くので、少なくとも数十分）
	if a.frameNo%keep != 0 {
		return
	}
	for k, u := range a.clickUsed {
		if a.frameNo-u > keep {
			delete(a.clickUsed, k)
			delete(a.clicks, k)
		}
	}
}

func (a *App) boolw(key string, init bool) *widget.Bool {
	if a.bools == nil {
		a.bools = map[string]*widget.Bool{}
	}
	b := a.bools[key]
	if b == nil {
		b = &widget.Bool{Value: init}
		a.bools[key] = b
	}
	return b
}

func (a *App) border(gtx C, w layout.Widget) D {
	return widget.Border{Color: colBorder, Width: unit.Dp(1), CornerRadius: unit.Dp(3)}.Layout(gtx, w)
}

func fill(gtx C, c color.NRGBA, size image.Point) D {
	defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
	paint.ColorOp{Color: c}.Add(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
	return D{Size: size}
}

func (a *App) card(gtx C, title string, w layout.Widget) D {
	return layout.Inset{Bottom: unit.Dp(10)}.Layout(gtx, func(gtx C) D {
		macro := op.Record(gtx.Ops)
		dims := layout.UniformInset(unit.Dp(10)).Layout(gtx, func(gtx C) D {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					if title == "" {
						return D{}
					}
					l := trSubtitle1(a.th, title)
					l.Font.Weight = font.Bold
					return layout.Inset{Bottom: unit.Dp(6)}.Layout(gtx, l.Layout)
				}),
				layout.Rigid(w),
			)
		})
		call := macro.Stop()
		fill(gtx, colCard, dims.Size)
		call.Add(gtx.Ops)
		return dims
	})
}

func (a *App) label(s string) layout.Widget {
	return func(gtx C) D { return trBody2(a.th, s).Layout(gtx) }
}

func (a *App) colored(s string, c color.NRGBA) layout.Widget {
	return func(gtx C) D {
		l := trBody2(a.th, s)
		l.Color = c
		if c == colErr || c == colWarn { // エラー・警告は、選択してコピーできるように
			l.State = a.selState("c:" + s)
		}
		return l.Layout(gtx)
	}
}

// selState: 文字を選択（ドラッグ）して Ctrl+C でコピーできるようにする状態
func (a *App) selState(key string) *widget.Selectable {
	if a.sels == nil || len(a.sels) > 400 {
		a.sels = map[string]*widget.Selectable{}
	}
	s := a.sels[key]
	if s == nil {
		s = &widget.Selectable{}
		a.sels[key] = s
	}
	return s
}

func (a *App) button(key, text string) (layout.Widget, bool) {
	c := a.click(key)
	return func(gtx C) D { return material.Button(a.th, c, T(text)).Layout(gtx) }, false
}

// ボタンを描いて、押されたかを返す
func (a *App) btn(gtx C, key, text string) (D, bool) {
	c := a.click(key)
	pressed := false
	for c.Clicked(gtx) {
		pressed = true
	}
	return material.Button(a.th, c, T(text)).Layout(gtx), pressed
}

// 色付きボタン（一時停止・再開・停止など、状態を強調したい操作用）
func (a *App) btnColorW(key, text string, bg color.NRGBA, onClick func()) layout.Widget {
	return func(gtx C) D {
		c := a.click(key)
		for c.Clicked(gtx) {
			onClick()
		}
		b := material.Button(a.th, c, T(text))
		b.Background = bg
		return b.Layout(gtx)
	}
}

func vgap(dp float32) layout.Widget {
	return func(gtx C) D { return layout.Spacer{Height: unit.Dp(dp)}.Layout(gtx) }
}

func hgap(dp float32) layout.FlexChild {
	return layout.Rigid(layout.Spacer{Width: unit.Dp(dp)}.Layout)
}

func (a *App) progress(gtx C, frac float32, text string) D {
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D { return material.ProgressBar(a.th, frac).Layout(gtx) }),
		layout.Rigid(func(gtx C) D { return layout.Inset{Top: unit.Dp(2)}.Layout(gtx, trCaption(a.th, text).Layout) }),
	)
}

// ---------- ファイル・フォルダの選択（Windows の標準ダイアログ） ----------

func pickFile(title, filter string) string {
	ps := Tf(`Add-Type -AssemblyName System.Windows.Forms; $d=New-Object System.Windows.Forms.OpenFileDialog; $d.Title='%s'; $d.Filter='%s'; if($d.ShowDialog() -eq 'OK'){[Console]::OutputEncoding=[Text.Encoding]::UTF8; Write-Output $d.FileName}`, T(title), filter)
	return runPS(ps)
}

func pickFolder(title string) string {
	ps := Tf(`Add-Type -AssemblyName System.Windows.Forms; $d=New-Object System.Windows.Forms.FolderBrowserDialog; $d.Description='%s'; if($d.ShowDialog() -eq 'OK'){[Console]::OutputEncoding=[Text.Encoding]::UTF8; Write-Output $d.SelectedPath}`, title)
	return runPS(ps)
}

// 開始位置つきのフォルダ選択（エクスプローラーのダイアログ）
func pickFolderFrom(title, start string) string {
	esc := func(s string) string { return strings.ReplaceAll(s, "'", "''") }
	init := ""
	if st, err := os.Stat(start); err == nil && st.IsDir() {
		init = "$d.SelectedPath='" + esc(start) + "';"
	}
	ps := "Add-Type -AssemblyName System.Windows.Forms; $d=New-Object System.Windows.Forms.FolderBrowserDialog; $d.Description='" + esc(T(title)) + "'; $d.ShowNewFolderButton=$true; " + init +
		" if($d.ShowDialog() -eq 'OK'){[Console]::OutputEncoding=[Text.Encoding]::UTF8; Write-Output $d.SelectedPath}"
	return runPS(ps)
}

func runPS(script string) string {
	cmd := exec.Command("powershell", "-NoProfile", "-STA", "-Command", "[Console]::OutputEncoding=[Text.Encoding]::UTF8;"+script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func beep() {
	k := syscall.NewLazyDLL("user32.dll").NewProc("MessageBeep")
	k.Call(0x40)
}

// ---------- 画像の読み込み（キャッシュ） ----------

func (a *App) loadImage(path string) *imgEntry {
	if a.images == nil {
		a.images = map[string]*imgEntry{}
	}
	if e, ok := a.images[path]; ok && entryFresh(e, path) {
		e.used = a.frameNo
		return e
	}
	e := &imgEntry{used: a.frameNo}
	stampEntry(e, path)
	a.images[path] = e
	evictOldest(a.images, maxFullImages) // 原寸の画像は大きい（1 枚 4〜16MB）。いちばん長く使っていないものから捨てる
	if err := checkImageSize(path); err != nil {
		e.msg = err.Error()
		return e
	}
	f, err := os.Open(path)
	if err != nil {
		return e
	}
	defer f.Close()
	im, _, err := image.Decode(f)
	if err != nil {
		return e
	}
	e.op = paint.NewImageOp(im)
	e.w, e.h = im.Bounds().Dx(), im.Bounds().Dy()
	e.ok = true
	return e
}

func fmtDur(d time.Duration) string {
	if d <= 0 {
		return "-"
	}
	d = d.Round(time.Second)
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	s := int(d.Seconds()) % 60
	if h > 0 {
		return Tf("%d時間%02d分", h, m)
	}
	if m > 0 {
		return Tf("%d分%02d秒", m, s)
	}
	return Tf("%d秒", s)
}

func atoiDef(s string, d int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
		return v
	}
	return d
}
func atofDef(s string, d float64) float64 {
	if v, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
		return v
	}
	return d
}
