package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 悪意のある入力・壊れた入力への耐性の試験: go test -run Security -v

// テキストを埋め込んだ PNG を作る（ComfyUI が、プロンプトを埋め込む形）
func makePNG(t *testing.T, promptJSON string) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	img.Set(1, 1, color.NRGBA{255, 0, 0, 255})
	var raw bytes.Buffer
	png.Encode(&raw, img)
	b := raw.Bytes()
	// IHDR の直後（8 + 25 バイト）に、tEXt を挿入
	text := append([]byte("prompt\x00"), []byte(promptJSON)...)
	var chunk bytes.Buffer
	binary.Write(&chunk, binary.BigEndian, uint32(len(text)))
	chunk.WriteString("tEXt")
	chunk.Write(text)
	binary.Write(&chunk, binary.BigEndian, crc32.ChecksumIEEE(append([]byte("tEXt"), text...)))
	out := append(append(append([]byte{}, b[:33]...), chunk.Bytes()...), b[33:]...)
	p := filepath.Join(t.TempDir(), "m.png")
	if err := os.WriteFile(p, out, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func goodGraphJSON(t *testing.T, mut func(g map[string]map[string]any)) string {
	t.Helper()
	p := NewProject("sec", "secchar")
	p.Gen.Checkpoint = "x.safetensors"
	g := map[string]map[string]any(BuildMasterPrompt(p, 1, "x/y"))
	if mut != nil {
		mut(g)
	}
	b, _ := json.Marshal(g)
	return string(b)
}

func TestSecurityMasterImport(t *testing.T) {
	w := newTestWS(t)
	cases := []struct {
		name string
		json string
		ok   bool
		want string
	}{
		{"標準のワークフロー（正常）", goodGraphJSON(t, nil), true, ""},
		{"NaN を含む（正常）", strings.Replace(goodGraphJSON(t, nil), `"denoise":1`, `"denoise":1,"x_nan":NaN`, 1), true, ""},
		{"未知のノード（コードを動かしうるもの）", goodGraphJSON(t, func(g map[string]map[string]any) {
			g["900"] = map[string]any{"class_type": "ExecutePython", "inputs": map[string]any{"code": "import os; os.system('calc')"}}
		}), false, "ExecutePython"},
		{"大きすぎる画像サイズ", goodGraphJSON(t, func(g map[string]map[string]any) { g["11"]["inputs"].(map[string]any)["width"] = 1e9 }), false, "範囲外"},
		{"ステップ数が巨大", goodGraphJSON(t, func(g map[string]map[string]any) { g["13"]["inputs"].(map[string]any)["steps"] = 1e9 }), false, "範囲外"},
		{"必要なノードがない", goodGraphJSON(t, func(g map[string]map[string]any) { delete(g, "13") }), false, "標準の構成"},
		{"ノードが多すぎる", goodGraphJSON(t, func(g map[string]map[string]any) {
			for i := 0; i < 300; i++ {
				g[fmt.Sprint(1000+i)] = map[string]any{"class_type": "PreviewAny", "inputs": map[string]any{}}
			}
		}), false, "多すぎ"},
		{"inputs が文字列", goodGraphJSON(t, func(g map[string]map[string]any) { g["7"]["inputs"] = "x" }), false, "不正"},
		{"class_type が数値", goodGraphJSON(t, func(g map[string]map[string]any) { g["8"]["class_type"] = 5 }), false, "不正"},
		{"入力の文字列が長すぎる", goodGraphJSON(t, func(g map[string]map[string]any) {
			g["7"]["inputs"].(map[string]any)["value"] = strings.Repeat("a", 2<<20)
		}), false, "長すぎ"},
		{"空のワークフロー", `{}`, false, "空"},
		{"JSON ではない", `not json at all`, false, ""},
		{"深すぎる入れ子", strings.Repeat("[", 200000) + strings.Repeat("]", 200000), false, ""},
	}
	for _, c := range cases {
		p := makePNG(t, c.json)
		_, err := w.SetMaster(p)
		if c.ok && err != nil {
			t.Errorf("[%s] 正常なものを、断った: %v", c.name, err)
		}
		if !c.ok {
			if err == nil {
				t.Errorf("[%s] 危険・不正なものを、受け入れた", c.name)
			} else if c.want != "" && !strings.Contains(err.Error(), c.want) {
				t.Errorf("[%s] 理由が違う: %v", c.name, err)
			}
		}
	}
	// 断ったものは、ファイルを残さない
	w2 := newTestWS(t)
	w2.SetMaster(makePNG(t, goodGraphJSON(t, func(g map[string]map[string]any) {
		g["900"] = map[string]any{"class_type": "Evil", "inputs": map[string]any{}}
	})))
	if _, err := os.Stat(w2.path("master", "workflow.json")); err == nil {
		t.Errorf("断ったマスターの workflow.json が、残っている")
	}
	// 40MB の埋め込み（巨大）は、すぐ断る
	big := makePNG(t, `{"a":"`+strings.Repeat("x", 40<<20)+`"}`)
	t0 := time.Now()
	if _, err := w.SetMaster(big); err == nil || time.Since(t0) > 3*time.Second {
		t.Errorf("巨大な埋め込みを、断らない・遅い: %v %v", err, time.Since(t0))
	}
	// 利用者が、自分の責任で許可した種類は、通る
	SetExtraAllowedClasses([]string{"MyTrustedNode"})
	defer SetExtraAllowedClasses(nil)
	ok := makePNG(t, goodGraphJSON(t, func(g map[string]map[string]any) {
		g["900"] = map[string]any{"class_type": "MyTrustedNode", "inputs": map[string]any{}}
	}))
	if _, err := w.SetMaster(ok); err != nil {
		t.Errorf("許可した種類を、断った: %v", err)
	}
	// 取り込んだあとに、workflow.json を書き換えられても、使う前に断る
	var cp map[string]any
	b, _ := os.ReadFile(w.path("master", "workflow.json"))
	json.Unmarshal(b, &cp)
	cp["901"] = map[string]any{"class_type": "TamperedNode", "inputs": map[string]any{}}
	b, _ = json.Marshal(cp)
	os.WriteFile(w.path("master", "workflow.json"), b, 0o644)
	SetExtraAllowedClasses(nil)
	if _, err := w.MasterPrompt(); err == nil {
		t.Errorf("書き換えられた workflow.json を、そのまま使おうとする")
	}
}

func writeProject(t *testing.T, mut func(p map[string]any)) string {
	t.Helper()
	w := newTestWS(t)
	var p map[string]any
	b, _ := os.ReadFile(w.path("project.json"))
	json.Unmarshal(b, &p)
	mut(p)
	b, _ = json.Marshal(p)
	os.WriteFile(w.path("project.json"), b, 0o644)
	return w.Dir
}

func TestSecurityMaliciousProjectJSON(t *testing.T) {
	// トリガーに、YAML の構造を壊す文字
	for _, trig := range []string{"x\"\n  evil: 1", "a b", "a;b", "$(calc)", "a\"b"} {
		dir := writeProject(t, func(p map[string]any) { p["trigger"] = trig })
		if _, err := OpenWorkspace(dir); err == nil {
			t.Errorf("不正なトリガーを、受け入れた: %q", trig)
		}
	}
	// 実行するプログラムの場所・通信先は、設定の値を使う（プロジェクトの指定では、動かさない）
	old := pathDefaults
	defer func() { pathDefaults = old }()
	pathDefaults = PathDefaults{ComfyURL: "http://127.0.0.1:8188", ComfyDir: `C:\mine\ComfyUI`, AiToolkit: `C:\mine\ai-toolkit`}
	dir := writeProject(t, func(p map[string]any) {
		p["ai_toolkit"] = `\\evil-server\share\ai-toolkit`
		p["comfy_dir"] = `\\evil-server\share\comfy`
		p["comfy_url"] = "http://evil.example:9999"
	})
	w, err := OpenWorkspace(dir)
	if err != nil || w.P.AiToolkit != `C:\mine\ai-toolkit` || w.P.ComfyDir != `C:\mine\ComfyUI` || w.P.ComfyURL != "http://127.0.0.1:8188" {
		t.Errorf("プロジェクトの指定で、実行する場所を変えられる: %v %+v", err, w.P)
	}
	if w.LoadWarn == "" {
		t.Errorf("置き換えたのに、警告がない")
	}
	pathDefaults = PathDefaults{}
	for _, u := range []string{"file:///etc/passwd", "javascript:alert(1)", "ftp://x", "", "http://"} {
		d := writeProject(t, func(p map[string]any) { p["comfy_url"] = u })
		w, err := OpenWorkspace(d)
		if err != nil || w.P.ComfyURL != "http://127.0.0.1:8188" {
			t.Errorf("不正な URL が残る: %q → %q", u, w.P.ComfyURL)
		}
	}
	// ベースモデル
	for _, bm := range []string{"https://evil.example/m", "../../x", "evil/x y", `\\server\share\m`, "a/b/c", "http://x/y"} {
		d := writeProject(t, func(p map[string]any) { p["train"].(map[string]any)["base_model"] = bm })
		w, _ := OpenWorkspace(d)
		if w.P.Train.BaseModel != defaultBaseModel {
			t.Errorf("不正なベースモデルが残る: %q → %q", bm, w.P.Train.BaseModel)
		}
	}
	d := writeProject(t, func(p map[string]any) { p["train"].(map[string]any)["base_model"] = "someone/other-model" })
	w3, _ := OpenWorkspace(d)
	if w3.P.Train.BaseModel != "someone/other-model" || !strings.Contains(w3.LoadWarn, "既定と違います") {
		t.Errorf("別のモデルは、警告つきで残すはず: %q / %q", w3.P.Train.BaseModel, w3.LoadWarn)
	}
	// マスターのファイル名・名前・ノード表
	d = writeProject(t, func(p map[string]any) {
		p["master"] = `..\..\secret.png`
		p["name"] = "bad\"name\nx"
		p["nodes"] = map[string]any{"features": "7; rm", "style": "../x"}
	})
	w4, err := OpenWorkspace(d)
	if err != nil || w4.P.Master != "" || strings.ContainsAny(w4.P.Name, "\"\n") || w4.P.Nodes != DefaultNodes() {
		t.Errorf("不正な値が残る: %v %+v", err, w4.P)
	}
	// 巨大な一覧・長い文字列
	d = writeProject(t, func(p map[string]any) {
		var outs []map[string]any
		for i := 0; i < 50000; i++ {
			outs = append(outs, map[string]any{"name": "o", "prompt": "p", "active": true})
		}
		p["outfits"] = outs
		p["style"] = strings.Repeat("s", 30<<20)
	})
	t0 := time.Now()
	w5, err := OpenWorkspace(d)
	if err != nil || len(w5.P.Outfits) != 200 || len(w5.P.Style) > 100_000 || time.Since(t0) > 5*time.Second {
		t.Errorf("巨大な設定を、制限できない: %v %d %d %v", err, len(w5.P.Outfits), len(w5.P.Style), time.Since(t0))
	}
}

func TestSecurityMaliciousStateJSON(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "sentinel.txt")
	os.WriteFile(outside, []byte("do not touch"), 0o644)
	w := newTestWS(t)
	bad := map[string]*ImgState{
		"a.png":     {File: "a.png", Status: StAccepted, Rel: `..\..\sentinel.txt`},
		"b.png":     {File: "b.png", Status: StAccepted, Rel: outside},
		"c.png":     {File: "c.png", Status: StAccepted, Rel: "stage2/generated/../../../sentinel.txt"},
		"d.png":     {File: `..\x.png`, Status: StAccepted, Rel: "stage2/generated/d.png"},
		`..\e.png`:  {File: "e.png", Status: StAccepted, Rel: "stage2/generated/e.png"},
		"f.png":     {File: "f.png", Status: StAccepted, Rel: "C:/Windows/win.ini"},
		"g.png":     {File: "g.png", Status: StAccepted, Rel: `\\server\share\g.png`},
		"h.png":     {File: "h.png", Status: StAccepted, Rel: "other/h.png"},
		"good1.png": {File: "good1.png", Status: StAccepted, Rel: "stage2/accepted/good1.png"},
	}
	writeJSON(w.path("state.json"), &State{Images: bad})
	w2, err := OpenWorkspace(w.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(w2.S.Images) != 1 || w2.S.Images["good1.png"] == nil {
		t.Errorf("不正な項目が残る: %v", keys(w2.S.Images))
	}
	if w2.LoadWarn == "" {
		t.Errorf("取り除いたのに、警告がない")
	}
	// 読み込みのあとで、メモリの上に不正な値が入っても、外のファイルを動かさない
	w2.S.Images["x.png"] = &ImgState{File: "x.png", Status: StAccepted, Rel: `..\..\..\sentinel.txt`}
	w2.moveImage(w2.S.Images["x.png"], "rejected_manual")
	w2.S.Images["y.png"] = &ImgState{File: "y.png", Status: StAccepted, Rel: "stage2/accepted/y.png"}
	w2.moveImage(w2.S.Images["y.png"], `..\..\evil`) // 行き先に、不正な名前
	if _, err := os.Stat(outside); err != nil {
		t.Errorf("プロジェクトの外のファイルが、動かされた")
	}
	for _, f := range w2.AcceptedFiles() {
		if !strings.HasPrefix(f, w2.Dir) {
			t.Errorf("学習の対象に、プロジェクトの外のファイルが入る: %s", f)
		}
	}
	if w2.relPath(`..\..\x`) != "" || w2.relPath(`C:\x`) != "" || w2.relPath("") != "" {
		t.Errorf("relPath が、外を指す値を通す")
	}
	// 画像の数が異常に多い
	many := map[string]*ImgState{}
	for i := 0; i < maxStateImages+10; i++ {
		k := fmt.Sprintf("i%d.png", i)
		many[k] = &ImgState{File: k, Rel: "stage2/generated/" + k}
	}
	w3 := newTestWS(t)
	writeJSON(w3.path("state.json"), &State{Images: many})
	if _, err := OpenWorkspace(w3.Dir); err == nil {
		t.Errorf("異常な数の画像を、受け入れた")
	}
}

func keys(m map[string]*ImgState) []string {
	var k []string
	for x := range m {
		k = append(k, x)
	}
	return k
}

func TestSecurityYAMLInjection(t *testing.T) {
	w := newTestWS(t)
	w.P.Trigger = "ok"
	w.P.Train = TrainSettings{Rank: 16, Alpha: 8, Resolution: []int{896, 1024}, LR: 2e-4, SaveEvery: 1000, BaseModel: "a/b\"\n      evil_key: pwned"}
	y := w.TrainYAML("name\"\nevil2: 1", `C:\d"\nevil3: 1`, 100)
	for _, ln := range strings.Split(y, "\n") {
		t := strings.TrimSpace(ln)
		if strings.HasPrefix(t, "evil") {
			// 行頭に、注入したキーが出ていないこと
			panic("YAML に、注入されたキーがある: " + ln)
		}
	}
	if strings.Count(y, "\n") > 80 {
		t.Errorf("行が増えている（注入）: %d", strings.Count(y, "\n"))
	}
	if strings.Contains(yamlEsc("a\r\nb\x00c\u2028d"), "\n") {
		t.Errorf("改行が残る")
	}
}

func TestSecurityTrainingStuck(t *testing.T) {
	w := newTestWS(t)
	// 古い出力が残っていると、別の名前に移して、始め直せる
	out := filepath.Join(w.path("loras", "_train"), "nm")
	os.MkdirAll(out, 0o755)
	os.WriteFile(filepath.Join(out, "nm_000001000.safetensors"), []byte("old"), 0o644)
	moved, err := w.ArchiveOldOutput("nm")
	if err != nil || moved == "" {
		t.Fatalf("退避できない: %v", err)
	}
	if _, err := os.Stat(out); err == nil {
		t.Errorf("古い出力が、元の場所に残る（ai-toolkit が、続きとして扱ってしまう）")
	}
	if m2, _ := w.ArchiveOldOutput("nm"); m2 != "" {
		t.Errorf("空の場所で、退避してしまう")
	}
	// 壊れた画像・空のキャプション・少なすぎる枚数
	mk := func(name string, good bool) string {
		p := filepath.Join(w.Dir, "stage2", "accepted", name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		img := image.NewNRGBA(image.Rect(0, 0, 128, 128))
		for i := range img.Pix {
			img.Pix[i] = byte(i * 7)
		}
		var buf bytes.Buffer
		png.Encode(&buf, img)
		data := buf.Bytes()
		if !good {
			data = data[:len(data)/2] // 途中で切れた画像
		}
		os.WriteFile(p, data, 0o644)
		w.S.Images[name] = &ImgState{File: name, Status: StAccepted, Caption: "x, y", Rel: "stage2/accepted/" + name}
		return p
	}
	var files []string
	for i := 0; i < 6; i++ {
		files = append(files, mk(fmt.Sprintf("g%d.png", i), true))
	}
	if err := w.ValidateDataset(files); err != nil {
		t.Errorf("正常なデータを、断った: %v", err)
	}
	if err := w.ValidateDataset(files[:3]); err == nil {
		t.Errorf("少なすぎるデータを、断らない")
	}
	trunc := mk("trunc.png", false)
	if err := w.ValidateDataset(append(files, trunc)); err == nil {
		t.Errorf("途中で切れた画像を、前もって見つけられない（学習の途中で止まる）")
	}
	w.S.Images["g0.png"].Caption = "   "
	if err := w.ValidateDataset(files); err == nil {
		t.Errorf("空のキャプションを、見つけられない")
	}
	// ログが、長く更新されていない
	lp := filepath.Join(w.Dir, "logs", "stale.log")
	os.WriteFile(lp, []byte("x"), 0o644)
	os.Chtimes(lp, time.Now().Add(-2*time.Hour), time.Now().Add(-2*time.Hour))
	if d := TrainLogStale(lp); d < time.Hour {
		t.Errorf("古いログを、古いと判定できない: %v", d)
	}
	// 同じ名前の学習が動いていれば、二重には始めない（実際の python を、学習の代わりに動かす）
	cmd := exec.Command("python", "-c", "import time; time.sleep(60)", "run.py") // 学習（run.py）の見かけ
	if err := cmd.Start(); err == nil {
		defer cmd.Process.Kill()
		os.WriteFile(w.path("logs", "dup.pid"), []byte(fmt.Sprint(cmd.Process.Pid)), 0o644)
		if _, err := w.StartTraining("dup", "x", "y"); err == nil || !strings.Contains(err.Error(), "すでに動いています") {
			t.Errorf("二重起動を、止められない: %v", err)
		}
	}
}

func TestSecurityHostileComfyServer(t *testing.T) {
	huge := func(w http.ResponseWriter, r *http.Request) { // 終わらない応答
		w.Header().Set("Content-Type", "application/json")
		chunk := []byte(strings.Repeat("a", 1<<20))
		w.Write([]byte(`{"x":"`))
		for i := 0; i < 400; i++ {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/view"):
			for i := 0; i < 400; i++ { // 400MB の「画像」
				if _, err := w.Write(make([]byte, 1<<20)); err != nil {
					return
				}
			}
		case strings.HasPrefix(r.URL.Path, "/history"):
			huge(w, r)
		case r.URL.Path == "/prompt":
			w.Write([]byte("<html>not json</html>"))
		case r.URL.Path == "/queue":
			w.Write([]byte(`{"queue_running":"x","queue_pending":[[1,2,3]]}`))
		default:
			w.Write([]byte(`{"weird":[1,{"a":null}]}`))
		}
	}))
	defer srv.Close()
	c := NewComfy(srv.URL)
	c.Client.Timeout = 60 * time.Second
	dest := filepath.Join(t.TempDir(), "img.png")
	if err := c.Download(OutImage{Filename: "..\\..\\x.png", Subfolder: "../..", Type: "output"}, dest); err == nil {
		t.Errorf("400MB の画像を、受け取ってしまう")
	}
	if _, err := os.Stat(dest); err == nil {
		t.Errorf("途中の壊れたファイルが、残っている")
	}
	if _, err := os.Stat(dest + ".part"); err == nil {
		t.Errorf("一時ファイルが、残っている")
	}
	if _, _, err := c.History("abc"); err == nil {
		t.Errorf("終わらない応答を、読み切ってしまう")
	}
	if _, err := c.Submit(ComfyPrompt{}); err == nil {
		t.Errorf("JSON ではない応答を、成功と扱う")
	}
	if _, err := c.Queue(); err == nil {
		t.Errorf("型が違う応答を、成功と扱う")
	}
	if c.HasNode("X") {
		t.Errorf("存在しないノードを、あると言う")
	}
}

func TestSecurityHostileTaggerJSON(t *testing.T) {
	// タガーの出力に NaN が混ざっても、読める。壊れた JSON は、エラーにする（落ちない）
	var res map[string]map[string]float64
	if err := json.Unmarshal([]byte(fixPythonJSON(`{"a.png":{"black_hair":NaN,"x":0.5}}`)), &res); err != nil {
		t.Errorf("NaN の混ざった出力を、読めない: %v", err)
	}
	if err := json.Unmarshal([]byte(fixPythonJSON(`{"a.png":{"x":"text"}}`)), &res); err == nil {
		t.Errorf("型の違う値を、受け入れる")
	}
}

func TestDownloadVerifiesSHA256(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("hello")) }))
	defer srv.Close()
	dir := t.TempDir()
	good := "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	if err := download(srv.URL, filepath.Join(dir, "a"), good, func(string) {}); err != nil {
		t.Fatalf("正しいハッシュで失敗: %v", err)
	}
	if err := download(srv.URL, filepath.Join(dir, "b"), strings.Repeat("0", 64), func(string) {}); err == nil {
		t.Errorf("ハッシュの違うファイルを受け入れた")
	}
	if _, err := os.Stat(filepath.Join(dir, "b")); err == nil {
		t.Errorf("ハッシュの違うファイルが残った")
	}
	if _, err := os.Stat(filepath.Join(dir, "b.part")); err == nil {
		t.Errorf("一時ファイルが残った")
	}
}

// ノードの番号が、既定と違っていても（つなぎ方が標準なら）取り込める。許可していないノードは、種類つきの誤りになる
func TestMasterWithRenumberedNodes(t *testing.T) {
	var g map[string]map[string]any
	if err := json.Unmarshal([]byte(goodGraphJSON(t, nil)), &g); err != nil {
		t.Fatal(err)
	}
	renum := func(id string) string { return "9" + id }
	var fix func(v any) any
	fix = func(v any) any {
		switch x := v.(type) {
		case []any:
			if len(x) == 2 {
				if id, ok := x[0].(string); ok {
					if _, isNode := g[id]; isNode {
						return []any{renum(id), x[1]}
					}
				}
			}
			out := make([]any, len(x))
			for i := range x {
				out[i] = fix(x[i])
			}
			return out
		case map[string]any:
			for k, e := range x {
				x[k] = fix(e)
			}
			return x
		}
		return v
	}
	ng := map[string]map[string]any{}
	for id, nd := range g {
		ng[renum(id)] = fix(nd).(map[string]any)
	}
	b, _ := json.Marshal(ng)
	w := newTestWS(t)
	if _, err := w.SetMaster(makePNG(t, string(b))); err != nil {
		t.Fatalf("番号が違うだけのワークフローを、取り込めない: %v", err)
	}
	if w.P.Nodes.Features != renum(NewProject("a", "b").Nodes.Features) || w.P.Nodes.Negative == "" {
		t.Errorf("役割を見つけられていない: %+v", w.P.Nodes)
	}
	// つなぎ方が標準でないもの（サンプラーが無い）は、取り込めず、標準の構成の誤りになる
	for id, nd := range ng {
		if nd["class_type"] == "KSampler" {
			delete(ng, id)
		}
	}
	b, _ = json.Marshal(ng)
	_, err := newTestWS(t).SetMaster(makePNG(t, string(b)))
	var se *StructureError
	if !errors.As(err, &se) {
		t.Errorf("標準の構成の誤りになるはず: %v", err)
	}
	// 許可していないノード
	_, err = newTestWS(t).SetMaster(makePNG(t, goodGraphJSON(t, func(g map[string]map[string]any) {
		g["900"] = map[string]any{"class_type": "SomeCustomNode", "inputs": map[string]any{}}
	})))
	var un *UnknownNodesError
	if !errors.As(err, &un) || len(un.Classes) != 1 || un.Classes[0] != "SomeCustomNode" {
		t.Errorf("許可していないノードの誤りになるはず: %v", err)
	}
	// ComfyUI 本体のノードは、許可している
	if !allowedNodeClasses["CLIPTextEncodeLumina2"] || !allowedNodeClasses["PrimitiveInt"] {
		t.Errorf("本体のノードを許可していない")
	}
}

// 標準の構成ではない（カスタムノードで文章を作る）画像でも、設定値だけ読み取って、標準のワークフローを組み直す
func TestMasterNonStandardRebuilds(t *testing.T) {
	cp := ComfyPrompt{
		"1": node("CheckpointLoaderSimple", map[string]any{"ckpt_name": "Anima/x.safetensors"}),
		"2": node("Lora Loader (LoraManager)", map[string]any{"loras": map[string]any{"__value__": []any{map[string]any{"name": "A/b", "strength": 0.5, "active": true}}}, "model": []any{"1", 0}}),
		"3": node("LLMPromptPair", map[string]any{"evil": "x"}),
		"4": node("KSampler", map[string]any{"steps": 25.0, "cfg": 5.0, "sampler_name": "euler", "scheduler": "simple", "model": []any{"2", 0}, "negative": []any{"5", 0}}),
		"5": node("CLIPTextEncode", map[string]any{"text": "bad hands"}),
		"6": node("SaveImage", map[string]any{}),
		"7": node("EmptySD3LatentImage", map[string]any{"width": 640.0, "height": 960.0}),
	}
	r, ok := ReadSettingsOnly(cp)
	if !ok || r.Checkpoint != "Anima/x.safetensors" || r.Steps != 25 || len(r.Loras) != 1 || r.Negative != "bad hands" || r.W != 640 {
		t.Fatalf("読み取り結果が違います: %+v ok=%v", r, ok)
	}
	w := &Workspace{Dir: t.TempDir(), P: NewProject("x", "trg"), S: &State{Images: map[string]*ImgState{}}}
	q := w.RebuildStandard(r)
	if err := ValidateMasterGraph(q, w.P.Nodes); err != nil {
		t.Fatalf("組み直したワークフローが、点検を通りません: %v", err)
	}
	for _, nd := range q {
		if nd["class_type"] == "LLMPromptPair" {
			t.Fatal("他人のカスタムノードが、残っています")
		}
	}
}
