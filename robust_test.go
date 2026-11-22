package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// 壊れやすい所を、まとめて叩く試験: go test -run Robust -v

func newTestWS(t *testing.T) *Workspace {
	t.Helper()
	w, err := CreateWorkspace(t.TempDir(), "rt", "rtchar")
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// 連打・同時アクセス: 作業の側が書き換え続ける間、画面の側が読み続けても、落ちない・矛盾しない
func TestRobustConcurrentImageAccess(t *testing.T) {
	w := newTestWS(t)
	for i := 0; i < 2000; i++ {
		k := fmt.Sprintf("img_%05d.png", i)
		w.S.Images[k] = &ImgState{File: k, Status: StPending, Rel: "stage2/generated/" + k, Stage: 2}
	}
	stop := time.Now().Add(2 * time.Second)
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ { // 書く側（生成・判定・採用・除外の、連打に相当）
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			rnd := rand.New(rand.NewSource(int64(g)))
			for time.Now().Before(stop) {
				k := fmt.Sprintf("img_%05d.png", rnd.Intn(2200))
				w.mu.Lock()
				switch rnd.Intn(4) {
				case 0:
					delete(w.S.Images, k)
				case 1:
					w.S.Images[k] = &ImgState{File: k, Status: StReview, Rel: "x/" + k}
				case 2:
					if im := w.S.Images[k]; im != nil {
						im.Status = []string{StAccepted, StRejected, StPending, StAutoRejected}[rnd.Intn(4)]
					}
				default:
					w.S.Undo = append(w.S.Undo, k+"|pending")
				}
				w.mu.Unlock()
			}
		}(g)
	}
	for g := 0; g < 4; g++ { // 読む側（画面の描画に相当）
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Now().Before(stop) {
				q, total := w.ReviewQueue()
				if len(q) > total {
					t.Errorf("待ち %d が全体 %d より多い", len(q), total)
					return
				}
				for _, k := range q[:minInt(len(q), 20)] {
					if im, ok := w.Img(k); ok && im.File != k {
						t.Errorf("複製が食い違い: %s != %s", im.File, k)
						return
					}
				}
				w.Counts()
				w.Img("none")
			}
		}()
	}
	wg.Wait()
}

// 巨大な PNG（画像データが数百 MB）でも、テキスト部分だけを読んで、メモリを使わない
func TestRobustHugePNGText(t *testing.T) {
	p := filepath.Join(t.TempDir(), "huge.png")
	var b bytes.Buffer
	b.Write([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a})
	chunk := func(typ string, data []byte) {
		binary.Write(&b, binary.BigEndian, uint32(len(data)))
		b.WriteString(typ)
		b.Write(data)
		binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(append([]byte(typ), data...)))
	}
	chunk("tEXt", append([]byte("prompt\x00"), []byte(`{"1":{"class_type":"X","inputs":{"v":NaN}}}`)...))
	f, _ := os.Create(p)
	f.Write(b.Bytes())
	// IDAT: 400MB（疎なファイルにして、作る時間を省く）
	binary.Write(f, binary.BigEndian, uint32(400<<20))
	f.WriteString("IDAT")
	st, _ := f.Stat()
	f.Truncate(st.Size() + 400<<20 + 4)
	f.Seek(0, 2)
	f.Write([]byte{0, 0, 0, 0, 0, 0, 0, 0, 'I', 'E', 'N', 'D', 0, 0, 0, 0})
	f.Close()
	var m0, m1 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m0)
	t0 := time.Now()
	cp, err := ExtractPrompt(p)
	el := time.Since(t0)
	runtime.ReadMemStats(&m1)
	if err != nil {
		t.Fatalf("読めない: %v", err)
	}
	if cp["1"]["class_type"] != "X" {
		t.Errorf("中身が違う: %v", cp)
	}
	if el > 2*time.Second || m1.TotalAlloc-m0.TotalAlloc > 20<<20 {
		t.Errorf("巨大な PNG で、遅い・メモリを使いすぎ: %v, %d MB", el, (m1.TotalAlloc-m0.TotalAlloc)>>20)
	}
}

// 画素数が巨大な画像（ヘッダーだけで、全体は小さい）を、展開しない
func TestRobustHugeDimensionImage(t *testing.T) {
	p := filepath.Join(t.TempDir(), "bomb.png")
	var b bytes.Buffer
	b.Write([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a})
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], 100000)
	binary.BigEndian.PutUint32(ihdr[4:], 100000)
	ihdr[8], ihdr[9] = 8, 6
	binary.Write(&b, binary.BigEndian, uint32(13))
	b.WriteString("IHDR")
	b.Write(ihdr)
	binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(append([]byte("IHDR"), ihdr...)))
	os.WriteFile(p, b.Bytes(), 0o644)
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	if err := checkImageSize(p); err == nil {
		t.Errorf("1 万 × 1 万を超える画像を、許してしまう")
	}
	if _, err := loadHSV(p, 512); err == nil {
		t.Errorf("loadHSV が、巨大な画像を展開しようとする")
	}
	runtime.ReadMemStats(&m1)
	if m1.TotalAlloc-m0.TotalAlloc > 20<<20 {
		t.Errorf("メモリを使いすぎ: %d MB", (m1.TotalAlloc-m0.TotalAlloc)>>20)
	}
}

// 数百 MB の学習ログでも、進捗は末尾だけ読む（描画のたびに、全体を読まない）
func TestRobustHugeLog(t *testing.T) {
	p := filepath.Join(t.TempDir(), "train.log")
	f, _ := os.Create(p)
	f.Truncate(300 << 20)
	f.Seek(0, 2)
	f.WriteString("\nchar:  50%|#####     | 1250/2500 [2:00:00<2:00:00,  5.76s/it, lr: 2.0e-04 loss: 4.5e-02]\r")
	f.Close()
	t0 := time.Now()
	tp := ReadTrainProgress(p)
	el := time.Since(t0)
	if tp.Step != 1250 || tp.Total != 2500 {
		t.Errorf("進捗を読めない: %+v", tp)
	}
	if el > 300*time.Millisecond {
		t.Errorf("巨大なログで遅い: %v", el)
	}
	t0 = time.Now()
	ReadLossSeries(p, 100)
	first := time.Since(t0)
	t0 = time.Now()
	for i := 0; i < 1000; i++ {
		ReadLossSeries(p, 100) // 2 回目以降は、キャッシュ
	}
	if time.Since(t0) > 200*time.Millisecond {
		t.Errorf("loss の履歴が、キャッシュされていない（最初 %v）", first)
	}
}

func TestRobustProjectBOMAndCorruptState(t *testing.T) {
	w := newTestWS(t)
	// BOM つきの project.json（メモ帳で保存したもの）
	b, _ := os.ReadFile(w.path("project.json"))
	os.WriteFile(w.path("project.json"), append([]byte{0xEF, 0xBB, 0xBF}, b...), 0o644)
	if _, err := OpenWorkspace(w.Dir); err != nil {
		t.Errorf("BOM つきの project.json を開けない: %v", err)
	}
	// 壊れた state.json（途中で切れた）: 退避して、新しく始める
	os.WriteFile(w.path("state.json"), []byte(`{"stage":"review","images":{"a":{`), 0o644)
	w2, err := OpenWorkspace(w.Dir)
	if err != nil || w2.LoadWarn == "" {
		t.Fatalf("壊れた state.json で、開けない・警告がない: %v %q", err, w2.LoadWarn)
	}
	ents, _ := filepath.Glob(w.path("state.json.corrupt-*"))
	if len(ents) != 1 {
		t.Errorf("壊れたファイルを、退避していない")
	}
	// バックアップがあれば、そこから復元
	good := &State{Stage: "review", Images: map[string]*ImgState{"k.png": {File: "k.png", Status: StAccepted}}}
	writeJSON(w.path("state.json.bak"), good)
	os.WriteFile(w.path("state.json"), []byte("{broken"), 0o644)
	w3, err := OpenWorkspace(w.Dir)
	if err != nil || w3.S.Images["k.png"] == nil {
		t.Errorf("バックアップから、復元できない: %v", err)
	}
	// 結果のない「待ち」は、開くときに掃除される
	writeJSON(w.path("state.json"), &State{Images: map[string]*ImgState{"q.png": {File: "q.png", Status: "queued"}, "ok.png": {File: "ok.png", Status: StAccepted, Rel: "stage2/accepted/ok.png"}}})
	w4, _ := OpenWorkspace(w.Dir)
	if w4.S.Images["q.png"] != nil || w4.S.Images["ok.png"] == nil {
		t.Errorf("未完了の「待ち」を、掃除できない")
	}
}

func TestRobustProjectNames(t *testing.T) {
	for _, bad := range []string{"", "   ", "..", ".", "a/b", `a\b`, "con", "COM1", "nul.txt", "x.", "a:b", "a*b", "q?", strings.Repeat("あ", 65), "tab\tname"} {
		if ValidateProjectName(bad) == nil {
			t.Errorf("通ってしまう: %q", bad)
		}
	}
	for _, good := range []string{"mia_girl", "日本語のキャラ", "char 02", "a-b_c.d"} {
		if err := ValidateProjectName(good); err != nil {
			t.Errorf("弾いてしまう: %q %v", good, err)
		}
	}
	if _, err := CreateWorkspace(t.TempDir(), `..\escape`, "okname"); err == nil {
		t.Errorf("置き場所の外に出る名前で、作れてしまう")
	}
}

func TestRobustSanitize(t *testing.T) {
	p := NewProject("t", "tt")
	p.Gen.Steps, p.Gen.CFG, p.Target, p.MaxOutfitPct = 999999999, -5, 0, 5000
	p.Train.Stage2Steps, p.Train.Rank, p.Train.LR = -1, 100000, 99
	p.MasterGen = MasterGen{Count: 100000, Width: 100001, Height: 3}
	p.Sanitize()
	if p.Gen.Steps != 200 || p.Gen.CFG != 4.5 || p.Target != 1 || p.MaxOutfitPct != 100 || p.Train.Stage2Steps != 1 || p.Train.Rank != 256 || p.Train.LR != 2e-4 {
		t.Errorf("範囲に収まらない: %+v", p.Train)
	}
	if p.MasterGen.Count != 64 || p.MasterGen.Width%8 != 0 || p.MasterGen.Width > 4096 || p.MasterGen.Height < 64 {
		t.Errorf("マスター生成の値が範囲外: %+v", p.MasterGen)
	}
}

func TestRobustJSONFuzz(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	alpha := []string{"NaN", "Infinity", "-Infinity", `"`, `\`, `\"`, "{", "}", ":", ",", "1", "x", `"NaN"`, " ", "\n", "é", "あ"}
	for i := 0; i < 20000; i++ {
		var sb strings.Builder
		for j := rnd.Intn(30); j >= 0; j-- {
			sb.WriteString(alpha[rnd.Intn(len(alpha))])
		}
		_ = fixPythonJSON(sb.String()) // 落ちない
	}
	// 文字列の中の語は、そのまま。外の語だけ置き換わる
	in := `{"a":"NaN \" Infinity","b":NaN,"c":[Infinity,-Infinity]}`
	var v map[string]any
	if err := json.Unmarshal([]byte(fixPythonJSON(in)), &v); err != nil || v["a"] != `NaN " Infinity` || v["b"] != nil {
		t.Errorf("置き換えが正しくない: %v %v", err, v)
	}
	// 大きな JSON（約 30MB）が、現実的な時間で処理できる
	big := `{"x":[` + strings.Repeat(`NaN,"abc \" def",1.5,`, 1_500_000) + `0]}`
	t0 := time.Now()
	out := fixPythonJSON(big)
	if json.Valid([]byte(out)) == false || time.Since(t0) > 3*time.Second {
		t.Errorf("大きな JSON で、遅い・壊れる: %v", time.Since(t0))
	}
}

func TestRobustINIFuzz(t *testing.T) {
	rnd := rand.New(rand.NewSource(2))
	parts := []string{"[general]", "[", "]", "=", "lang=en", "x=1\r\n", "\x00", "\ufeff", "root=M:\\あ\\x", "text_size=NaN", "width=99999999999999999999", ";c", "\n", "\r\n", "valid=maybe", strings.Repeat("a", 100000)}
	for i := 0; i < 5000; i++ {
		var sb strings.Builder
		for j := rnd.Intn(20); j >= 0; j-- {
			sb.WriteString(parts[rnd.Intn(len(parts))])
		}
		d := parseINI(sb.String())
		_ = d.integer("window", "width", 0)
		_ = d.boolean("window", "valid", false)
	}
	os.Setenv("APPDATA", t.TempDir())
	os.MkdirAll(filepath.Dir(settingsPath()), 0o755)
	os.WriteFile(settingsPath(), []byte("[general]\r\ntext_size=999\r\nlang=xx\r\ntheme=pink\r\n[window]\r\nwidth=abc\r\n"), 0o644)
	s := LoadSettings()
	if s.TextSize != 14 || s.Lang != "ja" || s.Theme != "system" {
		t.Errorf("不正な値が、既定に戻らない: %+v", s)
	}
}

// ComfyUI を再起動して、ジョブが消えたとき、待ち続けない
func TestRobustStallWatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/queue" {
			w.Write([]byte(`{"queue_running":[],"queue_pending":[]}`))
			return
		}
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := NewComfy(srv.URL)
	sw := &stallWatch{}
	n := 0
	for i := 0; i < 10 && !sw.check(c, 3); i++ {
		n++
	}
	if n != 3 {
		t.Errorf("4 回続いたら、検出するはずが %d 回目", n+1)
	}
	if (&stallWatch{}).check(c, 0) {
		t.Errorf("待ちがないのに、検出してしまう")
	}
}

// 学習の PID が、別のプロセスに使い回されていても、止めない
func TestRobustStopTrainingSafety(t *testing.T) {
	w := newTestWS(t)
	// 自分自身（テストのプロセス）は python ではない。止めてはいけない
	os.WriteFile(w.path("logs", "x.pid"), []byte(fmt.Sprint(os.Getpid())), 0o644)
	if w.TrainingAliveNow("x") {
		t.Errorf("python ではないプロセスを、学習として扱っている")
	}
	w.StopTraining("x") // 自分が死ななければ、よい
	if _, err := os.Stat(w.path("logs", "x.pid")); err == nil {
		t.Errorf("古い PID ファイルが残っている")
	}
}

// 描画のたびに呼ぶ処理は、5000 枚でも軽い
func TestRobustPerFrameCost(t *testing.T) {
	w := newTestWS(t)
	for i := 0; i < 5000; i++ {
		k := fmt.Sprintf("i%05d.png", i)
		w.S.Images[k] = &ImgState{File: k, Status: []string{StPending, StReview, StAccepted}[i%3], Rel: "r/" + k, Tags: map[string]float64{"a": 1}}
	}
	t0 := time.Now()
	for i := 0; i < 200; i++ {
		w.ReviewQueue()
		w.Counts()
		w.Img("i00001.png")
	}
	if per := time.Since(t0) / 200; per > 5*time.Millisecond {
		t.Errorf("1 回の描画の分が重い: %v（5000 枚）", per)
	}
}

// キャプションの作成に、極端な入力を与えても、落ちない・長くなりすぎない
func TestRobustCaptionExtremes(t *testing.T) {
	p := NewProject("t", "tt")
	tags := map[string]float64{}
	for i := 0; i < 100000; i++ {
		tags[fmt.Sprintf("tag_%d", i)] = rand.Float64()
	}
	tags["closed_eyes"] = 0.9
	c := BuildCaption(p, tags, strings.Repeat("x", 10000), "ponytail")
	if n := strings.Count(c, ","); n > 60 {
		t.Errorf("キャプションが長すぎる（%d 語）", n)
	}
	_ = BuildCaption(p, nil, "")
	_ = Evaluate(p, nil, nil)
	_ = Evaluate(p, tags, &Measure{})
}
