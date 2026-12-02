package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// 頑丈さのための部品: 安全な参照、キャッシュ、巨大ファイルの扱い、入力の検査、異常終了の記録。

// ---------- 画像の状態の、安全な参照（画面は、複製を見る。作業の側は、ロックして書く） ----------

// Img: 画像の状態の複製（なければ ok=false）。画面の描画では、これだけを使う
func (w *Workspace) Img(key string) (ImgState, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	im := w.S.Images[key]
	if im == nil {
		return ImgState{}, false
	}
	c := *im
	c.Tags = nil // 画面では使わない（大きいので、複製しない）
	return c, true
}

func (w *Workspace) ImgPathOf(im ImgState) string { return w.relPath(im.Rel) }

// relPath: プロジェクトの外に出る相対パスは、空にする
func (w *Workspace) relPath(rel string) string {
	p, _ := w.safeJoin(rel)
	return p
}

// ReviewQueue: 目視選別の待ち（要確認が先頭、あとは名前順）と、選別の対象の全体の数
func (w *Workspace) ReviewQueue() (queue []string, total int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var rev, pend []string
	for k, im := range w.S.Images {
		switch im.Status {
		case StReview:
			rev = append(rev, k)
			total++
		case StPending:
			pend = append(pend, k)
			total++
		case StAccepted, StRejected:
			total++
		}
	}
	sort.Strings(rev)
	sort.Strings(pend)
	return append(rev, pend...), total
}

// ---------- 小さなキャッシュ（画面の描画のたびに、ファイルやプロセスを調べないため） ----------

type cacheItem struct {
	at  time.Time
	val any
}

func (w *Workspace) cached(key string, ttl time.Duration, f func() any) any {
	w.mu.Lock()
	if c, ok := w.cache[key]; ok && time.Since(c.at) < ttl {
		v := c.val
		w.mu.Unlock()
		return v
	}
	w.mu.Unlock()
	v := f()
	w.mu.Lock()
	if w.cache == nil {
		w.cache = map[string]cacheItem{}
	}
	w.cache[key] = cacheItem{time.Now(), v}
	w.mu.Unlock()
	return v
}

func (w *Workspace) invalidateCache(key string) {
	w.mu.Lock()
	delete(w.cache, key)
	w.mu.Unlock()
}

var vocabCache struct {
	sync.Mutex
	path string
	mt   time.Time
	sz   int64
	v    map[string]bool
}

// LoadVocabCached: タグの語彙（約 1 万行）を、ファイルが変わるまで、使い回す
func LoadVocabCached(path string) map[string]bool {
	st, err := os.Stat(path)
	if err != nil {
		return nil
	}
	vocabCache.Lock()
	defer vocabCache.Unlock()
	if vocabCache.path == path && vocabCache.mt.Equal(st.ModTime()) && vocabCache.sz == st.Size() && vocabCache.v != nil {
		return vocabCache.v
	}
	v := LoadVocab(path)
	vocabCache.path, vocabCache.mt, vocabCache.sz, vocabCache.v = path, st.ModTime(), st.Size(), v
	return v
}

// ---------- 巨大なファイル ----------

const (
	maxPixels      = 50_000_000 // 画像の最大の画素数（5 千万。これを超える画像は、読み込まない。全体を展開すると、数百 MB になるため）
	maxTextChunk   = 64 << 20   // PNG のテキスト部分の最大（64MB）
	maxLogTail     = 256 << 10  // 学習ログの進捗は、末尾だけ読む
	maxLossLogRead = 32 << 20   // loss の履歴は、末尾の 32MB まで
)

// checkImageSize: 画像のヘッダーだけを読んで、大きすぎないか確かめる（全体は、読み込まない）
func checkImageSize(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > maxPixels {
		return Te("画像が大きすぎます（%d × %d）。読み込みを省きました", cfg.Width, cfg.Height)
	}
	return nil
}

// ReadPNGText: PNG の tEXt / iTXt チャンクを読む。画像のデータ（IDAT）は、読み飛ばす（巨大な PNG でも、メモリを使わない）
func ReadPNGText(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sig := make([]byte, 8)
	if _, err := io.ReadFull(f, sig); err != nil || string(sig[1:4]) != "PNG" {
		return nil, Te("PNG ではありません")
	}
	out := map[string]string{}
	hdr := make([]byte, 8)
	for {
		if _, err := io.ReadFull(f, hdr); err != nil {
			break
		}
		n := int64(binary.BigEndian.Uint32(hdr[:4]))
		typ := string(hdr[4:8])
		switch typ {
		case "tEXt", "iTXt":
			if n > maxTextChunk {
				f.Seek(n+4, io.SeekCurrent)
				continue
			}
			data := make([]byte, n)
			if _, err := io.ReadFull(f, data); err != nil {
				return out, nil
			}
			f.Seek(4, io.SeekCurrent) // CRC
			parsePNGTextChunk(typ, data, out)
		case "IEND":
			return out, nil
		default:
			f.Seek(n+4, io.SeekCurrent)
		}
	}
	return out, nil
}

func parsePNGTextChunk(typ string, data []byte, out map[string]string) {
	switch typ {
	case "tEXt":
		if k := bytes.IndexByte(data, 0); k > 0 {
			out[string(data[:k])] = string(data[k+1:])
		}
	case "iTXt":
		if k := bytes.IndexByte(data, 0); k > 0 && len(data) > k+3 {
			key := string(data[:k])
			rest := data[k+3:]       // 圧縮フラグ・方式を飛ばす
			for c := 0; c < 2; c++ { // 言語タグ・翻訳キーを飛ばす
				j := bytes.IndexByte(rest, 0)
				if j < 0 {
					return
				}
				rest = rest[j+1:]
			}
			if data[k+1] == 0 {
				out[key] = string(rest)
			}
		}
	}
}

// readTail: ファイルの末尾 n バイトを読む
func readTail(path string, n int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	off := st.Size() - n
	if off < 0 {
		off = 0
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return "", err
	}
	b, err := io.ReadAll(f)
	return string(b), err
}

func (w *Workspace) Candidates() []string {
	return w.cached("cands", time.Second, func() any {
		g, _ := filepath.Glob(filepath.Join(w.candDir(), "*.png"))
		sort.Strings(g)
		return g
	}).([]string)
}

// ---------- 学習ログ ----------

var progLineRe = progRe

func ReadTrainProgress(logPath string) TrainProgress {
	var tp TrainProgress
	s, err := readTailCached(logPath, maxLogTail)
	if err != nil {
		return tp
	}
	s = strings.ReplaceAll(s, "\r", "\n")
	lines := strings.Split(s, "\n")
	progPos := -1 // 最後の進み具合の行の位置
	for i := len(lines) - 1; i >= 0 && i > len(lines)-80; i-- {
		if m := progLineRe.FindStringSubmatch(lines[i]); m != nil {
			progPos = strings.LastIndex(s, lines[i])
			tp.Step, _ = strconv.Atoi(m[1])
			tp.Total, _ = strconv.Atoi(m[2])
			tp.Elapsed, tp.Remain = m[3], m[4]
			v, _ := strconv.ParseFloat(m[5], 64)
			if m[6] == "it/s" && v > 0 {
				v = 1 / v
			}
			tp.SecPerIt = v
			tp.LR, _ = strconv.ParseFloat(m[7], 64)
			tp.Loss, _ = strconv.ParseFloat(m[8], 64)
			break
		}
	}
	// 進み具合の行より「あとに」エラーが出ていれば、止まったとみなす。進み具合が出る前（モデルの読み込み中など）に
	// 落ちた場合（Total = 0）も含める。学習の途中で出る、無害な警告の Traceback では、エラーにしない
	if tb := strings.LastIndex(s, "Traceback (most recent call last)"); tb >= 0 && tb > progPos && !(tp.Total > 0 && tp.Step >= tp.Total) {
		tp.Err = "学習がエラーで止まりました。ログを確認してください"
	}
	if tp.Total > 0 && tp.Step >= tp.Total {
		tp.Done = true
	}
	return tp
}

// loss の履歴は、ログごとに持つ（1 段階目・2 段階目を交互に描くと、1 つだけでは毎回読み直しになっていた）
var lossCache = struct {
	sync.Mutex
	m map[string]lossItem
}{m: map[string]lossItem{}}

type lossItem struct {
	key string
	at  time.Time
	val []float64
}

// tailCache: ログの末尾。ファイルが変わるまで使い回す（画面の描画のたびに、読み直さない）
var tailCache = struct {
	sync.Mutex
	m map[string]tailItem
}{m: map[string]tailItem{}}

type tailItem struct {
	size int64
	mod  time.Time
	s    string
}

func readTailCached(path string, n int64) (string, error) {
	st, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	k := fmt.Sprintf("%s|%d", path, n)
	tailCache.Lock()
	if c, ok := tailCache.m[k]; ok && c.size == st.Size() && c.mod.Equal(st.ModTime()) {
		tailCache.Unlock()
		return c.s, nil
	}
	tailCache.Unlock()
	s, err := readTail(path, n)
	if err != nil {
		return "", err
	}
	tailCache.Lock()
	if len(tailCache.m) > 32 {
		tailCache.m = map[string]tailItem{}
	}
	tailCache.m[k] = tailItem{st.Size(), st.ModTime(), s}
	tailCache.Unlock()
	return s, nil
}

// ReadLossSeries: loss の履歴（間引き）。ログが変わるまで、使い回す。巨大なログは、末尾だけ読む
func ReadLossSeries(logPath string, maxPts int) []float64 {
	st, err := os.Stat(logPath)
	if err != nil {
		return nil
	}
	key := fmt.Sprintf("%s|%d|%d|%d", logPath, st.Size(), st.ModTime().UnixNano(), maxPts)
	ck := fmt.Sprintf("%s|%d", logPath, maxPts)
	lossCache.Lock()
	// 同じなら使い回す。学習中（ログが増え続ける）は、大きな読み込みを 15 秒に 1 回までにする
	if c, ok := lossCache.m[ck]; ok && (c.key == key || time.Since(c.at) < 15*time.Second) {
		v := c.val
		lossCache.Unlock()
		return v
	}
	lossCache.Unlock()
	s, err := readTail(logPath, maxLossLogRead)
	if err != nil {
		return nil
	}
	s = strings.ReplaceAll(s, "\r", "\n")
	var out []float64
	last := -1
	for _, ln := range strings.Split(s, "\n") {
		if m := progLineRe.FindStringSubmatch(ln); m != nil && m[8] != "" {
			stp, _ := strconv.Atoi(m[1])
			if stp == last {
				continue
			}
			last = stp
			v, _ := strconv.ParseFloat(m[8], 64)
			out = append(out, v)
		}
	}
	if maxPts > 0 && len(out) > maxPts {
		k := (len(out) + maxPts - 1) / maxPts // 切り上げ（切り捨てだと、199 点・上限 100 点で間引かれない）
		var o2 []float64
		for i := 0; i < len(out); i += k {
			end := i + k
			if end > len(out) {
				end = len(out) // 最後の端数も、1 点にする
			}
			sum := 0.0
			for _, v := range out[i:end] {
				sum += v
			}
			o2 = append(o2, sum/float64(end-i))
		}
		out = o2
	}
	lossCache.Lock()
	if len(lossCache.m) > 16 {
		lossCache.m = map[string]lossItem{}
	}
	lossCache.m[ck] = lossItem{key, time.Now(), out}
	lossCache.Unlock()
	return out
}

// ---------- 学習のプロセス ----------

// pidIsPython: その PID が、いま動いている python か（PID の使い回しで、無関係のプロセスを止めないため）
func pidIsPython(pid int) bool {
	if pid <= 0 {
		return false
	}
	c := exec.Command("tasklist", "/FI", fmt.Sprintf("PID eq %d", pid), "/FO", "CSV", "/NH")
	hideWindow(c)
	out, err := c.Output()
	if err != nil {
		return false
	}
	line := strings.ToLower(strings.TrimSpace(string(out)))
	if !strings.HasPrefix(line, `"python`) {
		return false
	}
	return pidRunsTrainer(pid)
}

var (
	trainerCheckMu sync.Mutex
	trainerCheck   = map[int]trainerCheckEntry{}
)

type trainerCheckEntry struct {
	at time.Time
	ok bool
}

// pidRunsTrainer: その python が、学習（ai-toolkit の run.py）か。PID は使い回されるので、別の python
// （ComfyUI など）を、学習と取り違えて止めないために、コマンドラインを確かめる。調べられなければ「学習」とみなす
func pidRunsTrainer(pid int) bool {
	trainerCheckMu.Lock()
	if e, ok := trainerCheck[pid]; ok && time.Since(e.at) < 30*time.Second {
		trainerCheckMu.Unlock()
		return e.ok
	}
	trainerCheckMu.Unlock()
	c := exec.Command("powershell", "-NoProfile", "-Command",
		fmt.Sprintf("(Get-CimInstance Win32_Process -Filter 'ProcessId=%d').CommandLine", pid))
	hideWindow(c)
	out, err := c.Output()
	ok := true
	if cl := strings.TrimSpace(string(out)); err == nil && cl != "" {
		ok = strings.Contains(strings.ToLower(cl), "run.py")
	}
	trainerCheckMu.Lock()
	if len(trainerCheck) > 64 {
		trainerCheck = map[int]trainerCheckEntry{}
	}
	trainerCheck[pid] = trainerCheckEntry{time.Now(), ok}
	trainerCheckMu.Unlock()
	return ok
}

func (w *Workspace) trainPID(name string) int {
	b, err := os.ReadFile(w.path("logs", name+".pid"))
	if err != nil {
		return 0
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return pid
}

// TrainingAliveNow: 毎回、プロセスを調べる（開始の前の確認用）
func (w *Workspace) TrainingAliveNow(name string) bool { return pidIsPython(w.trainPID(name)) }

// TrainingAlive: 画面の描画用。2 秒だけ使い回す（描画のたびに、プロセスの一覧を呼ばない）
func (w *Workspace) TrainingAlive(name string) bool {
	return w.cached("alive:"+name, 2*time.Second, func() any { return w.TrainingAliveNow(name) }).(bool)
}

func (w *Workspace) StopTraining(name string) {
	pid := w.trainPID(name)
	if pid <= 0 {
		return
	}
	if !pidIsPython(pid) { // すでに終わっていて、PID が別のプロセスに使われているかもしれない
		_ = os.Remove(w.path("logs", name+".pid"))
		return
	}
	c := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
	hideWindow(c)
	_ = c.Run()
	w.invalidateCache("alive:" + name)
}

func (w *Workspace) SavedLoras(name string) []string {
	return w.cached("saved:"+name, 2*time.Second, func() any {
		dir := filepath.Join(w.path("loras", "_train"), name)
		ents, _ := os.ReadDir(dir)
		var out []string
		for _, e := range ents {
			if strings.HasSuffix(e.Name(), ".safetensors") {
				out = append(out, filepath.Join(dir, e.Name()))
			}
		}
		return out
	}).([]string)
}

// ---------- ダウンロード ----------

// Download: 一時ファイルに書いて、最後に改名する（途中で止まっても、壊れたファイルが残らない）
func (c *Comfy) Download(im OutImage, dest string) error {
	q := urlValues(im)
	r, err := c.Client.Get(c.Base + "/view?" + q)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return Te("view: %d", r.StatusCode)
	}
	tmp := dest + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(r.Body, maxDownloadImage+1))
	f.Close()
	if err == nil && n > maxDownloadImage {
		err = Te("画像が大きすぎます（256MB 超）")
	}
	if err != nil || n == 0 {
		os.Remove(tmp)
		if err == nil {
			err = Te("画像が空でした")
		}
		return err
	}
	return os.Rename(tmp, dest)
}

const (
	maxAPIResponse   = 64 << 20  // ComfyUI の応答の最大（64MB）
	maxDownloadImage = 256 << 20 // 画像 1 枚の最大（256MB）
)

// 大きなモデルのダウンロード用（本体の取得は、時間がかかるため、長めに待つ。止まったままにはしない）
var bigDownloadClient = &http.Client{Timeout: 90 * time.Minute}

// ---------- 入力の検査 ----------

var reservedNames = map[string]bool{"con": true, "prn": true, "aux": true, "nul": true}

// ValidateProjectName: フォルダ名にできる名前か（パスの区切りや、使えない文字で、置き場所の外に出ないように）
func ValidateProjectName(n string) error {
	t := strings.TrimSpace(n)
	if t == "" {
		return Te("プロジェクト名が空です")
	}
	if len([]rune(t)) > 64 {
		return Te("プロジェクト名が長すぎます（64 文字まで）")
	}
	if t == "." || t == ".." || strings.HasSuffix(t, ".") {
		return Te("プロジェクト名に、使えない形です: %s", t)
	}
	for _, r := range t {
		if r < 0x20 || strings.ContainsRune(`<>:"/\|?*`, r) || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) || r == 0x200E || r == 0x200F {
			return Te("プロジェクト名に、使えない文字があります（ / \\ : * ? \" < > | など）")
		}
	}
	base := strings.ToLower(strings.SplitN(t, ".", 2)[0])
	if reservedNames[base] || regexp.MustCompile(`^(com|lpt)[1-9]$`).MatchString(base) {
		return Te("Windows が予約している名前です: %s", t)
	}
	return nil
}

func clampInt(v *int, lo, hi int) {
	if *v < lo {
		*v = lo
	}
	if *v > hi {
		*v = hi
	}
}

// Sanitize: 範囲を外れた数値を、使える範囲に収める（巨大な値で、生成や学習が、終わらなくなるのを防ぐ）
func (p *Project) Sanitize() {
	clampInt(&p.Gen.Steps, 1, 200)
	p.sanitizeFloats()
	if !(p.Gen.CFG >= 0 && p.Gen.CFG <= 30) {
		p.Gen.CFG = 4.5
	}
	{ // 解像度: 範囲外の値は捨てる（空になれば既定）
		var rs []int
		for _, r := range p.Train.Resolution {
			if r >= 64 && r <= 4096 {
				rs = append(rs, r)
			}
		}
		if len(rs) == 0 {
			rs = []int{896, 1024}
		}
		p.Train.Resolution = rs
	}
	clampInt(&p.Target, 1, 100000)
	clampInt(&p.MaxOutfitPct, 1, 100)
	clampInt(&p.Gen.BaseStylePct, 0, 100)
	clampInt(&p.Train.Stage1Steps, 1, 200000)
	clampInt(&p.Train.Stage2Steps, 1, 200000)
	clampInt(&p.Train.SaveEvery, 0, 200000)
	clampInt(&p.Train.Rank, 1, 256)
	clampInt(&p.Train.Alpha, 1, 256)
	clampInt(&p.Train.Repeats, 1, 1000)
	clampInt(&p.Train.Blocks, 0, 256)
	if !(p.Train.LR > 0 && p.Train.LR <= 1) {
		p.Train.LR = 2e-4
	}
	g := &p.MasterGen
	if g.Count != 0 {
		clampInt(&g.Count, 1, 64)
	}
	if g.Width != 0 || g.Height != 0 {
		clampInt(&g.Width, 64, 4096)
		clampInt(&g.Height, 64, 4096)
		g.Width, g.Height = g.Width/8*8, g.Height/8*8 // 潜在空間の都合で、8 の倍数
	}
}

// ---------- JSON の読み込み（BOM の除去） ----------

func readJSONFile(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF}) // メモ帳などで保存すると付く BOM
	return json.Unmarshal(b, v)
}

// ---------- 異常終了の記録 ----------

func crashLogPath() string {
	d := os.Getenv("APPDATA")
	if d == "" {
		d = toolDir()
	}
	return filepath.Join(d, "LoRAStudio", "crash.log")
}

func logCrash(r any) {
	p := crashLogPath()
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	if st, err := os.Stat(p); err == nil && st.Size() > 1<<20 { // 際限なく増えないように、1MB を超えたら、古い記録を 1 つだけ残して入れ替える
		_ = os.Rename(p, p+".old")
	}
	if f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintf(f, "%s panic: %v\n%s\n\n", time.Now().Format("2006-01-02 15:04:05"), r, debug.Stack())
		f.Close()
	}
}

// frameStart: 描画を始めた時刻（UnixNano。描画中でなければ 0）
var frameStart atomic.Int64

// watchFrameStall: 1 回の描画が 8 秒を超えたら（画面が固まったら）、全 goroutine の状態を crash.log に書く（1 回の固まりにつき 1 回）
func watchFrameStall() {
	defer handlePanic()
	var reported int64
	for range time.Tick(2 * time.Second) {
		s := frameStart.Load()
		if s == 0 || s == reported || time.Since(time.Unix(0, s)) < 8*time.Second {
			continue
		}
		reported = s
		buf := make([]byte, 4<<20)
		buf = buf[:runtime.Stack(buf, true)]
		logCrash(Tf("画面の描画が %s 以上止まっています（フリーズ）。全 goroutine の状態:\n%s", time.Since(time.Unix(0, s)).Round(time.Second), buf))
	}
}

// handlePanic: 作業用の goroutine の先頭で `defer handlePanic()` と書く。
// 想定外の異常が起きても、アプリ全体を落とさず、記録だけ残す
func handlePanic() {
	if r := recover(); r != nil {
		logCrash(r)
	}
}

// ---------- ジョブが消えたことの検出 ----------

type stallWatch struct{ empty int }

// check: ComfyUI のキューが空なのに、結果が届かないジョブが残る状態が続いたら true
// （ComfyUI を再起動した・取り消したときに、待ち続けないため）
func (s *stallWatch) check(c *Comfy, pending int) bool {
	q, err := c.Queue()
	if err == nil && q.Running == 0 && q.Pending == 0 && pending > 0 {
		s.empty++
	} else {
		s.empty = 0
	}
	return s.empty >= 4
}

func urlValues(im OutImage) string {
	q := url.Values{"filename": {im.Filename}, "subfolder": {im.Subfolder}, "type": {im.Type}}
	return q.Encode()
}

// sanitizeFloats: NaN・無限大の数値（入力欄からの不正な値）を、使える値に直す
func (p *Project) sanitizeFloats() {
	bad := func(f float64) bool { return math.IsNaN(f) || math.IsInf(f, 0) }
	if bad(p.Gen.CFG) {
		p.Gen.CFG = 4.5
	}
	if bad(p.Train.LR) {
		p.Train.LR = 2e-4
	}
	if bad(p.TaggerThreshold) {
		p.TaggerThreshold = 0.35
	}
	for i := range p.Gen.Loras {
		if bad(p.Gen.Loras[i].Strength) {
			p.Gen.Loras[i].Strength = 1
		}
	}
	for i := range p.Rules {
		if bad(p.Rules[i].Threshold) {
			p.Rules[i].Threshold = 0.35
		}
	}
}
