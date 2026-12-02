package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// ---------- 長い処理の進捗（画面が読む） ----------

type Task struct {
	mu          sync.Mutex
	Name        string
	Done        int
	Total       int
	Msg         string
	Err         string
	Running     bool
	cancel      bool
	paused      bool
	pauseAt     time.Time
	pausedTotal time.Duration
	pauseFile   string
	Started     time.Time
	Thumbs      []string // 直近の画像
	NoETA       bool     // 1 件ごとの長さがばらばら（自動の進行など）で、残り時間を出さない
	// 残り時間の計算: 実際に進んだ分だけの時間と件数（進んでいない間は、数えない。飛ばした分も、数えない）
	lastEl    time.Duration // 最後に進んだときの、作業時間
	rateTime  time.Duration
	rateItems int
}

func (t *Task) Start(name string, total int) {
	t.mu.Lock()
	oldPF := t.pauseFile
	t.Name, t.Total, t.Done, t.Msg, t.Err, t.Running, t.cancel = name, total, 0, "", "", true, false
	t.paused, t.pauseAt, t.pausedTotal, t.pauseFile = false, time.Time{}, 0, ""
	t.Started = time.Now()
	t.Thumbs = nil
	t.NoETA, t.lastEl, t.rateTime, t.rateItems = false, 0, 0, 0
	t.mu.Unlock()
	if oldPF != "" {
		_ = os.Remove(oldPF)
	}
}
func (t *Task) Set(done, total int, msg string) {
	t.mu.Lock()
	if done > t.Done {
		el := t.activeElapsedLocked()
		dt, n := el-t.lastEl, done-t.Done
		if dt >= time.Duration(n)*500*time.Millisecond { // 一瞬で進んだ分（生成済みを飛ばした、など）は、速さの計算に入れない
			t.rateTime += dt
			t.rateItems += n
		}
		t.lastEl = el
	} else if done < t.Done { // 数え直し（工程が変わった）
		t.lastEl, t.rateTime, t.rateItems = t.activeElapsedLocked(), 0, 0
	}
	t.Done, t.Total, t.Msg = done, total, msg
	t.mu.Unlock()
}

// PerItem: 1 件あたりの時間（実際に進んだ分から。まだ分からなければ 0）
func (t *Task) PerItem() time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.NoETA || t.rateItems == 0 {
		return 0
	}
	return t.rateTime / time.Duration(t.rateItems)
}

// SetNoETA: 残り時間・1 件あたりの時間を出さない
func (t *Task) SetNoETA() {
	t.mu.Lock()
	t.NoETA = true
	t.mu.Unlock()
}
func (t *Task) Finish(err error) {
	t.mu.Lock()
	pf := t.pauseFile
	t.Running = false
	t.paused = false
	t.pauseAt = time.Time{}
	t.pauseFile = ""
	if err != nil {
		t.Err = err.Error()
	}
	t.mu.Unlock()
	if pf != "" {
		_ = os.Remove(pf)
	}
}
func (t *Task) Cancelled() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cancel
}
func (t *Task) Cancel() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.cancel = true
	t.paused = false
	t.pauseAt = time.Time{}
	pf := t.pauseFile
	t.mu.Unlock()
	if pf != "" {
		_ = os.Remove(pf)
	}
}
func (t *Task) Paused() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.Running && t.paused && !t.cancel
}
func (t *Task) Pause() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	if !t.Running || t.cancel || t.paused {
		p := t.Running && t.paused && !t.cancel
		t.mu.Unlock()
		return p
	}
	t.paused = true
	t.pauseAt = time.Now()
	pf := t.pauseFile
	t.mu.Unlock()
	if pf != "" {
		_ = os.WriteFile(pf, []byte("1"), 0o644)
	}
	return true
}
func (t *Task) Resume() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	if !t.paused {
		t.mu.Unlock()
		return false
	}
	if !t.pauseAt.IsZero() {
		t.pausedTotal += time.Since(t.pauseAt)
	}
	t.paused = false
	t.pauseAt = time.Time{}
	pf := t.pauseFile
	t.mu.Unlock()
	if pf != "" {
		_ = os.Remove(pf)
	}
	return true
}
func (t *Task) TogglePause() (nowPaused bool) {
	if t == nil {
		return false
	}
	if t.Paused() {
		t.Resume()
		return false
	}
	return t.Pause()
}
func (t *Task) SetPauseFile(path string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.pauseFile = path
	isPaused := t.Running && t.paused && !t.cancel
	t.mu.Unlock()
	if path != "" {
		if isPaused {
			_ = os.WriteFile(path, []byte("1"), 0o644)
		} else {
			_ = os.Remove(path)
		}
	}
}
func (t *Task) ClearPauseFile() {
	if t == nil {
		return
	}
	t.mu.Lock()
	pf := t.pauseFile
	t.pauseFile = ""
	t.mu.Unlock()
	if pf != "" {
		_ = os.Remove(pf)
	}
}
func (t *Task) WaitIfPaused() (cancelled bool) {
	if t == nil {
		return false
	}
	notified := false
	for {
		t.mu.Lock()
		if t.cancel {
			t.mu.Unlock()
			return true
		}
		if !t.paused {
			t.mu.Unlock()
			return false
		}
		if !notified {
			t.Msg = T("一時停止中（再開待ち）")
			notified = true
		}
		t.mu.Unlock()
		time.Sleep(200 * time.Millisecond)
	}
}
func (t *Task) activeElapsedLocked() time.Duration {
	if t.Started.IsZero() {
		return 0
	}
	el := time.Since(t.Started) - t.pausedTotal
	if t.paused && !t.pauseAt.IsZero() {
		el -= time.Since(t.pauseAt)
	}
	if el < 0 {
		return 0
	}
	return el
}
func (t *Task) ActiveElapsed() time.Duration {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.activeElapsedLocked()
}
func (t *Task) Snap() (name string, done, total int, msg, errs string, running bool, eta time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	// 残り時間は、実際に進んだ速さから求める。進んでいない間は、増えも減りもしない（最後に進んだときの値のまま）
	if !t.NoETA && t.rateItems > 0 && t.Total > t.Done {
		per := t.rateTime / time.Duration(t.rateItems)
		eta = per * time.Duration(t.Total-t.Done)
	}
	return t.Name, t.Done, t.Total, t.Msg, t.Err, t.Running, eta
}
func (t *Task) AddThumb(p string) {
	t.mu.Lock()
	t.Thumbs = append(t.Thumbs, p)
	if len(t.Thumbs) > 6 {
		t.Thumbs = t.Thumbs[len(t.Thumbs)-6:]
	}
	t.mu.Unlock()
}

// ---------- マスター ----------

func (w *Workspace) SetMaster(src string) (MasterInfo, error) {
	cp, err := ExtractPrompt(src)
	if err != nil {
		return MasterInfo{}, err
	}
	nodes := w.P.Nodes
	if _, ok := DetectNodeMap(cp); !ok && ValidateMasterGraph(cp, nodes) != nil {
		// 標準の構成ではない。ワークフローは動かさず、設定値だけ読み取って、標準のワークフローを組み直す
		if r, ok := ReadSettingsOnly(cp); ok {
			return w.setMasterRebuilt(src, r)
		}
	}
	err = ValidateMasterGraph(cp, nodes) // 他人から受け取った画像のワークフローを、そのまま ComfyUI に投入しない
	var se *StructureError
	if errors.As(err, &se) { // ノードの番号が、既定と違うだけなら、つなぎ方から、役割を見つけて使う
		if dn, ok := DetectNodeMap(cp); ok {
			if err2 := ValidateMasterGraph(cp, dn); err2 == nil {
				nodes, err = dn, nil
			}
		}
	}
	if err != nil {
		return MasterInfo{}, err
	}
	w.P.Nodes = nodes
	dst := w.path("master", filepath.Base(src))
	if err := copyFile(src, dst); err != nil {
		return MasterInfo{}, err
	}
	b, _ := json.MarshalIndent(cp, "", " ")
	_ = os.WriteFile(w.path("master", "workflow.json"), b, 0o644)
	mi := ReadMasterInfo(cp, w.P.Nodes)
	w.P.Master = filepath.Base(src)
	w.P.Style = firstNonEmpty(mi.Style, w.P.Style)
	w.P.Negative = mi.Negative
	w.P.Gen.Checkpoint = mi.Checkpoint
	if mi.Steps > 0 {
		w.P.Gen.Steps = mi.Steps
	}
	if mi.CFG > 0 {
		w.P.Gen.CFG = mi.CFG
	}
	w.P.Gen.Loras = mi.Loras
	w.P.Features = splitFeatures(mi.Features, w.P.Features)
	return mi, nil
}

func firstNonEmpty(a ...string) string {
	for _, s := range a {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

var (
	hairTagRe = regexp.MustCompile(`(?i)hair|bangs|ahoge|sidelocks|braid|ponytail|twintails`)
	eyeTagRe  = regexp.MustCompile(`(?i)\beyes?\b|eyelash|pupil|iris`)
	bodyTagRe = regexp.MustCompile(`(?i)breast|chest|slender|waist|slim|hips|build|torso|bust|petite`)
	faceTagRe = regexp.MustCompile(`(?i)face|chin|jaw|nose|lips|eyebrow|forehead`)
	skinTagRe = regexp.MustCompile(`(?i)skin`)
	qualRe    = regexp.MustCompile(`(?i)masterpiece|best quality|newest|score_|safe|professional|very aesthetic|highres`)
)

// マスターの特徴文を、グループに振り分ける（あとで画面で直せる）
func splitFeatures(text string, prev Features) Features {
	f := Features{UseHairColor: prev.UseHairColor, UseHairStyle: prev.UseHairStyle, UseEyes: prev.UseEyes, UseBody: prev.UseBody, UseFace: prev.UseFace, UseSkin: prev.UseSkin, UseFree: prev.UseFree}
	var hairC, hairS, eyes, body, face, skin, free []string
	for _, t := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == '\n' }) {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		plain := plainTags(t)
		switch {
		case qualRe.MatchString(t) || regexp.MustCompile(`(?i)^(1girl|solo|young woman)$`).MatchString(plain):
		case eyeTagRe.MatchString(plain) && !faceTagRe.MatchString(strings.ReplaceAll(plain, "eyebrow", "")) || regexp.MustCompile(`(?i)eyes$`).MatchString(plain):
			eyes = append(eyes, plain)
		case hairTagRe.MatchString(plain):
			if isHairColorTag(plain) {
				hairC = append(hairC, plain)
			} else {
				hairS = append(hairS, plain)
			}
		case bodyTagRe.MatchString(plain):
			body = append(body, plain)
		case skinTagRe.MatchString(plain):
			skin = append(skin, plain)
		case faceTagRe.MatchString(plain):
			face = append(face, plain)
		default:
			free = append(free, plain)
		}
	}
	f.HairColor, f.HairStyle = strings.Join(hairC, ", "), strings.Join(hairS, ", ")
	f.Eyes, f.Body = strings.Join(eyes, ", "), strings.Join(body, ", ")
	f.Face, f.Skin, f.Free = strings.Join(face, ", "), strings.Join(skin, ", "), strings.Join(free, ", ")
	return f
}

func (w *Workspace) MasterPrompt() (ComfyPrompt, error) {
	b, err := os.ReadFile(w.path("master", "workflow.json"))
	if err != nil {
		return nil, Te("マスター画像が未設定です")
	}
	var cp ComfyPrompt
	if err := json.Unmarshal(bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF}), &cp); err != nil {
		return nil, err
	}
	// 保存してあるワークフローも、使う前に、毎回点検する（あとから書き換えられていても、動かさない）
	if err := ValidateMasterGraph(cp, w.P.Nodes); err != nil {
		return nil, err
	}
	return cp, nil
}

// ---------- 生成 ----------

var slugRe = regexp.MustCompile(`[^A-Za-z0-9]+`)

func slug(s string) string {
	s = strings.Trim(slugRe.ReplaceAllString(s, "_"), "_")
	if s == "" {
		s = "x"
	}
	if len(s) > 24 {
		s = s[:24]
	}
	return s
}

// OutfitPlan: 衣装ごとの生成数。1つの衣装の上限（%）を超えないようにする
func OutfitPlan(outfits []Outfit, n, maxPct int) map[string]int {
	var act []Outfit
	for _, o := range outfits {
		if o.Active && strings.TrimSpace(o.Prompt) != "" {
			act = append(act, o)
		}
	}
	plan := map[string]int{}
	if len(act) == 0 {
		return plan
	}
	cap := n
	if maxPct > 0 && maxPct < 100 {
		cap = (n*maxPct + 99) / 100
		if cap*len(act) < n { // 衣装が少なすぎて上限を守れないときは、均等に
			cap = (n + len(act) - 1) / len(act)
		}
	}
	for i := 0; i < n; {
		progressed := false
		for _, o := range act {
			if i >= n {
				break
			}
			if plan[o.Name] < cap {
				plan[o.Name]++
				i++
				progressed = true
			}
		}
		if !progressed {
			break
		}
	}
	return plan
}

// GenerateOutfits: 衣装入りの画像を n 枚つくる。出力は stage2\generated
func (w *Workspace) GenerateOutfits(c *Comfy, n int, loras []LoraSel, stage int, t *Task) error {
	master, err := w.MasterPrompt()
	if err != nil {
		return err
	}
	if !c.Alive() {
		return Te("ComfyUI に接続できません: %s", w.P.ComfyURL)
	}
	plan := OutfitPlan(w.P.Outfits, n, w.P.MaxOutfitPct)
	if len(plan) == 0 {
		return Te("有効な衣装プロンプトがありません")
	}
	outDir := w.path("stage2", "generated")
	rnd := rand.New(rand.NewSource(time.Now().UnixNano()))
	names := make([]string, 0, len(plan))
	for k := range plan {
		names = append(names, k)
	}
	sort.Strings(names)
	w.mu.Lock()
	w.S.Gen2Count += 0
	seed := w.P.Gen.SeedBase + len(w.S.Images)*7 + rnd.Intn(1000)
	w.mu.Unlock()
	var all []GenJob
	for _, name := range names {
		var text string
		for _, o := range w.P.Outfits {
			if o.Name == name {
				text = o.Prompt
			}
		}
		for i := 0; i < plan[name]; i++ {
			seed++
			w.mu.Lock()
			for w.S.Images[Tf("s%d_%s_%d.png", stage, slug(name), seed)] != nil { // 前回と同じ番号なら、既存の画像を上書きしてしまう
				seed++
			}
			w.mu.Unlock()
			g := GenJob{Outfit: name, OutfitText: strings.TrimSpace(text), Seed: seed, Loras: loras}
			// 髪型のバリエーション（髪色・瞳は固定のまま、髪型だけを変える）
			if hs := w.P.Gen.HairStyles; len(hs) > 0 && rnd.Intn(100) >= w.P.Gen.BaseStylePct {
				g.HairStyle = hs[rnd.Intn(len(hs))]
			}
			if len(w.P.Gen.Poses) > 0 {
				g.Pose = w.P.Gen.Poses[rnd.Intn(len(w.P.Gen.Poses))]
			}
			if len(w.P.Gen.Backgrounds) > 0 {
				g.Background = w.P.Gen.Backgrounds[rnd.Intn(len(w.P.Gen.Backgrounds))]
			}
			g.Prefix = Tf("lorastudio/%s/s%d_%s_%d", w.P.Name, stage, slug(name), seed)
			all = append(all, g)
		}
	}
	rnd.Shuffle(len(all), func(i, j int) { all[i], all[j] = all[j], all[i] })
	t.Set(0, len(all), "ComfyUI に投入中")
	defer func() { // 途中で失敗したときに、結果のない「待ち」を残さない
		w.mu.Lock()
		for k, im := range w.S.Images {
			if im.Status == "queued" && im.Rel == "" {
				delete(w.S.Images, k)
			}
		}
		w.mu.Unlock()
	}()
	done := 0
	for _, g := range all {
		if t.WaitIfPaused() {
			break
		}
		base := Tf("s%d_%s_%d.png", stage, slug(g.Outfit), g.Seed)
		t.Set(done, len(all), Tf("生成中 %d / %d", done+1, len(all)))
		id, err := c.Submit(BuildPrompt(master, w.P, g))
		if err != nil {
			return Te("投入に失敗: %w", err)
		}
		w.mu.Lock()
		w.S.Images[base] = &ImgState{File: base, Outfit: g.Outfit, Status: "queued", Stage: stage, Seed: g.Seed, HairStyle: g.HairStyle}
		w.mu.Unlock()
		sw := &stallWatch{}
		for !t.Cancelled() {
			time.Sleep(2 * time.Second)
			ok, imgs, err := c.History(id)
			if err != nil {
				w.mu.Lock()
				delete(w.S.Images, base)
				w.mu.Unlock()
				w.Logf("生成エラー: %s", err)
				done++
				t.Set(done, len(all), Tf("生成中 %d / %d", done, len(all)))
				break
			}
			if !ok || len(imgs) == 0 {
				if sw.check(c, 1) {
					return Te("ComfyUI のキューが空になりましたが、%d 件の結果が届いていません（ComfyUI を再起動した、または取り消した可能性があります）", len(all)-done)
				}
				continue
			}
			dst := filepath.Join(outDir, base)
			if err := c.Download(imgs[0], dst); err != nil {
				return err
			}
			w.mu.Lock()
			if im := w.S.Images[base]; im != nil {
				im.Status = "new"
				im.Rel = filepath.ToSlash(filepath.Join("stage2", "generated", base))
			}
			w.mu.Unlock()
			t.AddThumb(dst)
			done++
			t.Set(done, len(all), Tf("生成中 %d / %d", done, len(all)))
			break
		}
		if t.Cancelled() { // 取り消したジョブを、ComfyUI に残さない（残ると、画像が出力され、次の生成が待たされる）
			c.Cancel(id)
			w.mu.Lock()
			if im := w.S.Images[base]; im != nil && im.Status == "queued" {
				delete(w.S.Images, base)
			}
			w.mu.Unlock()
		}
	}
	_ = w.Save()
	return nil
}

// ---------- 自動判定（タグ → 測定 → ルール → キャプション） ----------

func (w *Workspace) ImgPath(im *ImgState) string { return w.relPath(im.Rel) }

func (w *Workspace) AnalyzeNew(tg *TaggerEnv, t *Task) error {
	var todo []*ImgState
	w.mu.Lock()
	for _, im := range w.S.Images {
		if im.Status == "new" {
			todo = append(todo, im)
		}
	}
	w.mu.Unlock()
	sort.Slice(todo, func(i, j int) bool { return todo[i].File < todo[j].File })
	if w.updateMasterTraits() || w.ReevaluateAuto() > 0 { // ルールや髪色を直したあとに、判定を押し直したときのため
		_ = w.Save()
	}
	if len(todo) == 0 {
		return nil
	}
	if !tg.Ready() {
		return Te("タグ付けの環境が未導入です（環境チェックの画面で導入してください）")
	}
	paths := make([]string, len(todo))
	for i, im := range todo {
		paths[i] = w.ImgPath(im)
	}
	// 進み具合は「タグ付け n 枚 ＋ 判定 n 枚」で数える（タグ付けの後で、バーが 0 に戻らないように）
	n2 := len(todo) * 2
	t.Set(0, n2, Tf("タグ付け中 %d / %d", 0, len(todo)))
	res, err := tg.TagTask(paths, w.P.TaggerGPU, t, func(d, n int) { t.Set(d, n2, Tf("タグ付け中 %d / %d", d, n)) })
	if err != nil {
		return err
	}
	if t.Cancelled() || res == nil {
		return nil
	}
	for i, im := range todo { // マスター原本を先に見て、キャラの特徴を決める（その特徴で、ほかの画像を除外しない）
		if im.File == masterOrigFile {
			if nt := MasterTraitsFromTags(w.P, res[paths[i]]); strings.Join(nt, ",") != strings.Join(w.P.MasterTraits, ",") {
				w.P.MasterTraits = nt
				if len(nt) > 0 {
					w.Logf("マスター画像にある特徴（%s）は、キャラの特徴として、除外ルールの対象から外します", strings.Join(nt, ", "))
				}
			}
		}
	}
	for i, im := range todo {
		if t.WaitIfPaused() {
			break
		}
		tags := res[paths[i]]
		if msg := tagError(tags); msg != "" { // 壊れた画像など。タグなしの「合格候補」にしない（判定を飛ばし、未判定のまま残す）
			w.Logf("タグ付けに失敗したため、判定を飛ばしました: %s（%s）", im.File, msg)
			t.Set(len(todo)+i+1, n2, Tf("判定中 %d / %d", i+1, len(todo)))
			continue
		}
		m, merr := Analyze(paths[i], w.P, tags)
		if merr != nil {
			w.Logf("画像の測定に失敗しました（測定なしで判定します）: %s（%v）", im.File, merr)
			m = nil
		}
		v := Evaluate(w.P, tags, m)
		keep := map[string]float64{}
		for k, val := range tags {
			if val >= 0.10 {
				keep[k] = val
			}
		}
		w.mu.Lock()
		im.Tags = keep
		im.Status, im.Rule = v.Status, v.Rule
		if im.Stage == 1 && (v.Status == StPending || v.Status == StReview) && w.stage1SkipsReview(im) {
			im.Status = StAccepted // マスター原本と、目視選別をしない設定の土台は、そのまま採用（自動除外にかかったものだけ外す）
		}
		if m != nil && m.Note != "" {
			im.Measure = m.Note
		}
		im.Caption = BuildCaption(w.P, keep, BackgroundName(paths[i]), im.HairStyle)
		w.mu.Unlock()
		if v.Status == StAutoRejected {
			w.moveImage(im, "rejected_auto")
		}
		t.Set(len(todo)+i+1, n2, Tf("判定中 %d / %d", i+1, len(todo)))
	}
	w.rebuildOrder()
	return w.Save()
}

// 保存先を移す（採用・除外などのフォルダ）
func (w *Workspace) moveImage(im *ImgState, folder string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if im.Rel == "" {
		return
	}
	old := w.relPath(im.Rel)
	if old == "" || !plainFileName(im.File) {
		return
	}
	dstRel := filepath.ToSlash(filepath.Join("stage2", folder, im.File))
	if strings.HasPrefix(im.Rel, "stage1/") {
		return
	}
	if im.Rel == dstRel {
		return
	}
	dst := w.relPath(dstRel)
	if dst == "" {
		return
	}
	if err := os.Rename(old, dst); err != nil {
		go w.Logf("画像を移せませんでした（%s → %s）: %v", im.File, folder, err)
		return
	}
	im.Rel = dstRel
}

// 目視選別の順番: 要確認を先頭に、あとは生成順
func (w *Workspace) rebuildOrder() {
	w.mu.Lock()
	defer w.mu.Unlock()
	var rev, rest []string
	for k, im := range w.S.Images {
		if im.Status == StReview {
			rev = append(rev, k)
		} else if im.Status == StPending {
			rest = append(rest, k)
		}
	}
	sort.Strings(rev)
	sort.Strings(rest)
	// すでに判定した画像も、戻れるよう末尾に置く
	var done []string
	for k, im := range w.S.Images {
		if im.Status == StAccepted || im.Status == StRejected {
			done = append(done, k)
		}
	}
	sort.Strings(done)
	w.S.Order = append(append(rev, rest...), done...)
}

// ---------- 目視選別 ----------

func (w *Workspace) Decide(key string, accept bool) {
	w.mu.Lock()
	im := w.S.Images[key]
	if im == nil {
		w.mu.Unlock()
		return
	}
	prev := im.Status
	w.S.Undo = append(w.S.Undo, key+"|"+prev)
	w.mu.Unlock()
	if accept {
		w.setStatus(im, StAccepted, "accepted")
	} else {
		w.setStatus(im, StRejected, "rejected_manual")
	}
}

func (w *Workspace) setStatus(im *ImgState, st, folder string) {
	w.moveImage(im, folder)
	w.mu.Lock()
	im.Status = st
	w.mu.Unlock()
}

func (w *Workspace) UndoLast() string {
	w.mu.Lock()
	if len(w.S.Undo) == 0 {
		w.mu.Unlock()
		return ""
	}
	last := w.S.Undo[len(w.S.Undo)-1]
	w.S.Undo = w.S.Undo[:len(w.S.Undo)-1]
	w.mu.Unlock()
	parts := strings.SplitN(last, "|", 2)
	w.mu.Lock()
	im := w.S.Images[parts[0]]
	w.mu.Unlock()
	if im == nil {
		return ""
	}
	folder := "generated"
	switch parts[1] {
	case StReview, StPending, "new":
		folder = "generated"
	}
	w.moveImage(im, folder)
	w.mu.Lock()
	im.Status = parts[1]
	w.mu.Unlock()
	return parts[0]
}

// 自動除外の画像を戻す
func (w *Workspace) RestoreAuto(key string) {
	w.mu.Lock()
	im := w.S.Images[key]
	w.mu.Unlock()
	if im == nil || im.Status != StAutoRejected {
		return
	}
	w.moveImage(im, "generated")
	w.mu.Lock()
	im.Status = StPending
	if im.Stage == 1 && w.stage1SkipsReview(im) {
		im.Status = StAccepted // マスター原本と、目視選別をしない設定の土台は、そのまま採用
	}
	w.mu.Unlock()
	w.rebuildOrder()
}

// DeleteAutoRejected: 自動除外された画像を、画像とキャプションのファイルごと削除する。
// 記録は「削除済み」として残す（土台の画像を取り込み直したり、作り直したりしないため）
func (w *Workspace) DeleteAutoRejected(key string) error {
	if err := w.deleteAutoRejectedNoSave(key); err != nil {
		return err
	}
	return w.Save()
}

func (w *Workspace) deleteAutoRejectedNoSave(key string) error {
	w.mu.Lock()
	im := w.S.Images[key]
	if im == nil || im.Status != StAutoRejected {
		w.mu.Unlock()
		return nil
	}
	rel := im.Rel
	w.mu.Unlock()
	if rel != "" {
		if p := w.relPath(rel); p != "" {
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
				return Te("画像を削除できません: %w", err)
			}
			_ = os.Remove(strings.TrimSuffix(p, filepath.Ext(p)) + ".txt")
		}
	}
	w.mu.Lock()
	im.Status = StDeleted
	im.Rel = ""
	im.Tags = nil
	w.mu.Unlock()
	return nil
}

// DeleteAllAutoRejected: 自動除外された画像をすべて削除する。削除した枚数を返す
func (w *Workspace) DeleteAllAutoRejected() (int, error) {
	var keys []string
	w.mu.Lock()
	for k, im := range w.S.Images {
		if im != nil && im.Status == StAutoRejected {
			keys = append(keys, k)
		}
	}
	w.mu.Unlock()
	n := 0
	for _, k := range keys {
		if err := w.deleteAutoRejectedNoSave(k); err != nil {
			_ = w.Save()
			return n, err
		}
		n++
	}
	return n, w.Save() // 保存は最後に 1 回（1 枚ごとに state.json を書き直さない）
}

const masterOrigFile = "s1_00_master_original.png"

// updateMasterTraits: マスター画像（土台のマスター原本）のタグから、キャラの特徴を決め直す。変わったら true
func (w *Workspace) updateMasterTraits() bool {
	w.mu.Lock()
	im := w.S.Images[masterOrigFile]
	var tags map[string]float64
	if im != nil {
		tags = im.Tags
	}
	w.mu.Unlock()
	if len(tags) == 0 {
		return false
	}
	nt := MasterTraitsFromTags(w.P, tags)
	if strings.Join(nt, ",") == strings.Join(w.P.MasterTraits, ",") {
		return false
	}
	w.P.MasterTraits = nt
	if len(nt) > 0 {
		w.Logf("マスター画像にある特徴（%s）は、キャラの特徴として、除外ルールの対象から外します", strings.Join(nt, ", "))
	}
	return true
}

// ReevaluateAuto: 自動除外した画像を、いまのルールで判定し直す（ルールや髪色を直したとき）。
// 除外に当たらなくなったものだけを戻す（目視の結果・合格・要確認は変えない）。戻した数を返す
func (w *Workspace) ReevaluateAuto() int {
	var back []string
	w.mu.Lock()
	for k, im := range w.S.Images {
		if im == nil || im.Status != StAutoRejected || len(im.Tags) == 0 {
			continue
		}
		if v := Evaluate(w.P, im.Tags, nil); v.Status != StAutoRejected {
			back = append(back, k)
		}
	}
	w.mu.Unlock()
	for _, k := range back {
		w.RestoreAuto(k)
	}
	if len(back) > 0 {
		w.Logf("いまのルールで判定し直し、自動除外から %d 枚を戻しました", len(back))
	}
	return len(back)
}

func (w *Workspace) AcceptedFiles() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for _, im := range w.S.Images {
		if im.Status == StAccepted {
			if p := w.relPath(im.Rel); p != "" {
				out = append(out, p)
			}
		}
	}
	sort.Strings(out)
	return out
}

// キャプションの設定（グループ・トリガー）を変えたとき、タグから作り直す
func (w *Workspace) RebuildCaptions() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, im := range w.S.Images {
		if im.Tags == nil || im.Rel == "" {
			continue
		}
		im.Caption = BuildCaption(w.P, im.Tags, BackgroundName(w.relPath(im.Rel)), im.HairStyle)
	}
}

// トリガーワードを変える。キャプションも書き換える
func (w *Workspace) ChangeTrigger(newT string) error {
	if err := ValidateTrigger(newT); err != nil {
		return err
	}
	w.P.Trigger = newT
	w.RebuildCaptions()
	return w.Save()
}

// ---------- 土台（1段階目） ----------

func (w *Workspace) Stage1Presets() (string, error) {
	b, err := os.ReadFile(filepath.Join(toolDir(), "helpers", "stage1_presets_template.json"))
	if err != nil {
		return "", err
	}
	var cfg map[string]any
	if err := json.Unmarshal((bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})), &cfg); err != nil {
		return "", err
	}
	feat := w.P.Features.PromptTags()
	cfg["character_settings"] = map[string]any{
		"character_name": w.P.Name, "trigger_word": w.P.Trigger, "gender_base_tag": "1girl, solo",
		"character_features_anima": "1girl, solo, " + feat, "character_features_moss": feat,
		"base_outfit_and_bg_tags": "waist up, white t-shirt, simple background, grey background",
	}
	out := w.path("stage1", "presets.json")
	nb, _ := json.MarshalIndent(cfg, "", " ")
	return out, os.WriteFile(out, nb, 0o644)
}

func (w *Workspace) GenerateStage1(t *Task, py string) error {
	if w.P.Master == "" {
		return Te("マスター画像が未設定です")
	}
	presets, err := w.Stage1Presets()
	if err != nil {
		return err
	}
	if t.WaitIfPaused() {
		return nil
	}
	pauseFile := w.path("stage1", "pause.flag")
	_ = os.MkdirAll(filepath.Dir(pauseFile), 0o755)
	t.SetPauseFile(pauseFile)
	defer t.ClearPauseFile()
	s1Args := []string{"-X", "utf8", filepath.Join(toolDir(), "helpers", "generate_lora_dataset.py"),
		"--image", w.path("master", w.P.Master), "--model", "anima", "--presets", presets, "--url", w.P.ComfyURL,
		"--repeats", "10", "--output-dir", w.path("stage1", "gen"), "--pause-file", pauseFile}
	if ck := w.P.EffectiveTargetCheckpoint(); ck != "" {
		s1Args = append(s1Args, "--ckpt", ck)
	}
	cmd := exec.Command(py, s1Args...)
	hideWindow(cmd)
	so, _ := cmd.StdoutPipe()
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return err
	}
	doneWatch := make(chan struct{})
	go func() {
		tk := time.NewTicker(200 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-doneWatch:
				return
			case <-tk.C:
				if t.Cancelled() {
					killTree(cmd)
					return
				}
			}
		}
	}()
	s1ProgRe := regexp.MustCompile(`^\[(\d+)/(\d+)\]`)
	buf := make([]byte, 4096)
	var acc string
	cur := 0 // いま処理している画像の番号
	for {
		n, err := so.Read(buf)
		if n > 0 {
			acc += strings.ReplaceAll(string(buf[:n]), "\r", "\n") // CR だけで進み具合を出すものも、行に分ける
			if len(acc) > 1<<20 {                                  // 改行の無い出力で、際限なく伸びないように
				acc = acc[len(acc)-4096:]
			}
			lines := strings.Split(acc, "\n")
			acc = lines[len(lines)-1]
			for _, l := range lines[:len(lines)-1] {
				if l = strings.TrimSpace(l); l != "" {
					w.Logf("土台: %s", l)
					_, done, total, _, _, _, _ := t.Snap()
					if m := s1ProgRe.FindStringSubmatch(l); len(m) == 3 {
						cur = atoiDef(m[1], cur)
						total = atoiDef(m[2], total)
						done = cur
						if strings.Contains(l, "生成中") { // 生成を始めた 1 枚は、まだ終わっていない
							done = cur - 1
						}
					} else if strings.Contains(l, "保存完了") || strings.Contains(l, "スキップします") {
						done = cur
					}
					if done < 0 {
						done = 0
					}
					if strings.HasPrefix(l, "PAUSED") {
						t.Set(done, total, T("一時停止中（再開待ち）"))
					} else {
						t.Set(done, total, l)
					}
				}
			}
		}
		if err != nil {
			break
		}
		if t.Cancelled() {
			killTree(cmd)
			break
		}
	}
	waitErr := cmd.Wait()
	close(doneWatch)
	w.invalidateCache("s1prog")
	if waitErr != nil && !t.Cancelled() {
		return Te("土台の生成が失敗: %w", waitErr)
	}
	if t.Cancelled() {
		_ = w.ImportStage1()
		return nil
	}
	return w.ImportStage1()
}

// 土台の画像を state に取り込む（タグ付けは別途）
func (w *Workspace) ImportStage1() error {
	root := w.path("stage1", "gen")
	var files []string
	filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && strings.HasSuffix(strings.ToLower(p), ".png") {
			files = append(files, p)
		}
		return nil
	})
	if len(files) == 0 {
		return Te("土台の画像が見つかりません: %s", root)
	}
	imgDir := w.path("stage1", "images")
	os.MkdirAll(imgDir, 0o755)
	// 画像のコピーは、ロックの外で行う（コピーの間、画面が止まらないように）
	var todo []string
	w.mu.Lock()
	for _, f := range files {
		if _, ok := w.S.Images["s1_"+filepath.Base(f)]; !ok {
			todo = append(todo, f)
		}
	}
	w.mu.Unlock()
	for _, f := range todo {
		base := "s1_" + filepath.Base(f)
		if err := copyFile(f, filepath.Join(imgDir, base)); err != nil {
			return err
		}
		w.mu.Lock()
		if _, ok := w.S.Images[base]; !ok {
			w.S.Images[base] = &ImgState{File: base, Outfit: "stage1", Status: "new", Stage: 1, Rel: "stage1/images/" + base}
		}
		w.mu.Unlock()
	}
	return nil
}

// tagError: タグ付けが失敗した画像に付く「error:…」のキーがあれば、その内容を返す
func tagError(tags map[string]float64) string {
	for k := range tags {
		if strings.HasPrefix(k, "error:") {
			return strings.TrimPrefix(k, "error:")
		}
	}
	return ""
}
