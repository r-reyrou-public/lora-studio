package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

func makeTestPNGFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	img.Set(1, 1, color.NRGBA{R: 120, G: 200, B: 255, A: 255})
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()
}

func TestTrainModelPresetsAndYAML(t *testing.T) {
	presets := TrainModelPresets()
	if len(presets) < 5 {
		t.Fatalf("プリセット数が少なすぎます: %d", len(presets))
	}
	for _, pr := range presets {
		if pr.ID == "" || pr.Label == "" {
			t.Fatalf("プリセット ID または Label が空です: %+v", pr)
		}
	}

	w, err := CreateWorkspace(t.TempDir(), "ymtest", "ymchar")
	if err != nil {
		t.Fatal(err)
	}
	ds := "/tmp/ds"

	// Anima は従来の TrainYAML と完全一致
	gotLegacy := w.TrainYAML("ymtest_anima", ds, 1200)
	gotNew := w.TrainYAMLFor("ymtest_anima", ds, w.path("loras", "_train"), 1200, false, "")
	if gotLegacy != gotNew {
		t.Fatalf("Anima YAML の互換性が崩れています\n--- legacy ---\n%s\n--- new ---\n%s", gotLegacy, gotNew)
	}

	// 各モデルの YAML 検証
	cases := []struct {
		presetID string
		gpu      string
		wants    []string
	}{
		{"anima_base", "L4", []string{`arch: "anima"`, `skip_first_sample: true`, `disable_sampling: true`}},
		{"flux_dev", "L4", []string{`arch: "flux"`, `name_or_path: "black-forest-labs/FLUX.1-dev"`, `noise_scheduler: "flowmatch"`, `quantize: true`, `disable_sampling: true`}},
		{"flux_schnell", "A100", []string{`arch: "flux"`, `name_or_path: "black-forest-labs/FLUX.1-schnell"`, `assistant_lora_path: "ostris/FLUX.1-schnell-training-adapter"`}},
		{"sdxl_base", "T4", []string{`arch: "sdxl"`, `is_xl: true`, `dtype: fp16`, `noise_scheduler: "ddpm"`, `sampler: "euler"`}},
		{"qwen_image", "L4", []string{`arch: "qwen_image"`, `cache_text_embeddings: true`, `qwen_image_torchao_uint3.safetensors`}},
		{"qwen_image", "A100", []string{`arch: "qwen_image"`, `cache_text_embeddings: true`, `qtype: "qfloat8"`, `name_or_path: "Qwen/Qwen-Image"`}},
	}
	if pr, ok := FindTrainModelPreset("flux_schnell"); !ok || !pr.NeedHFToken {
		t.Errorf("flux_schnell は gated モデルのため NeedHFToken=true であるべきです")
	}
	if !strings.Contains(colabRunnerPy, "def expand_requirements(") {
		t.Errorf("colabRunnerPy に -r 再帰展開処理が含まれていません")
	}
	for _, tc := range cases {
		pr, ok := FindTrainModelPreset(tc.presetID)
		if !ok {
			t.Fatalf("プリセットが見つかりません: %s", tc.presetID)
		}
		w.P.Train.ModelPreset = pr.ID
		w.P.Train.ModelArch = pr.Arch
		w.P.Train.BaseModel = pr.BaseModel
		w.P.Train.Resolution = append([]int(nil), pr.Resolution...)
		y := w.TrainYAMLFor("job1", "/content/ds", "/content/out", 1000, true, tc.gpu)
		for _, want := range tc.wants {
			if !strings.Contains(y, want) {
				t.Errorf("[%s] YAML に %q が含まれていません:\n%s", tc.presetID, want, y)
			}
		}
	}

	// yamlEsc 耐性
	w.P.Train.ModelPreset = "custom"
	w.P.Train.ModelArch = "flux"
	w.P.Train.BaseModel = "evil/repo\"injected\n  bad: 1"
	escaped := w.TrainYAMLFor("job2", "/ds", "/out", 500, true, "L4")
	if strings.Contains(escaped, "\n  bad: 1") {
		t.Fatalf("YAML エスケープが効いていません:\n%s", escaped)
	}
}

func TestColabRESTClient(t *testing.T) {
	var mu sync.Mutex
	createCalls := 0
	var seenReqIDs []string
	var seenBody map[string]any
	deleted := false

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-access-tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Header.Get("x-goog-user-project") != "proj-123" {
			http.Error(w, "missing quota project header", http.StatusBadRequest)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/subscription":
			_ = json.NewEncoder(w).Encode(ColabSubscription{Name: "subscription", Tier: "SUBSCRIPTION_TIER_PRO"})
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/runtimespecs":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"runtimeSpecs": []ColabRuntimeSpec{
					{Key: ColabRuntimeKey{Variant: "VARIANT_GPU", Accelerator: "T4", Shape: "SHAPE_STANDARD"}, Eligible: true},
					{Key: ColabRuntimeKey{Variant: "VARIANT_GPU", Accelerator: "L4", Shape: "SHAPE_HIGHMEM"}, Eligible: true},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1beta/runtimes":
			mu.Lock()
			createCalls++
			callNum := createCalls
			seenReqIDs = append(seenReqIDs, r.URL.Query().Get("requestId"))
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &seenBody)
			mu.Unlock()

			// 1回目は 504 を返し、同一 requestId リトライを検証する
			if callNum == 1 {
				http.Error(w, "deadline exceeded", http.StatusGatewayTimeout)
				return
			}
			// テスト用に H100 指定なら FAILED_PRECONDITION を返す
			if specMap, _ := seenBody["runtimeSpec"].(map[string]any); specMap != nil && specMap["accelerator"] == "H100" {
				_ = json.NewEncoder(w).Encode(ColabOperation{
					Name: "operations/op-err",
					Done: true,
					Error: &ColabRPCStatus{
						Code:    9,
						Message: "capacity exhausted",
						Details: []map[string]any{{"reason": "ACCELERATOR_UNAVAILABLE"}},
					},
				})
				return
			}
			rt := ColabRuntime{
				Name:        "runtimes/rt-abc",
				RuntimeSpec: ColabRuntimeKey{Variant: "VARIANT_GPU", Accelerator: "L4", Shape: "SHAPE_STANDARD"},
				ConnectionInfo: ColabConnInfo{
					URL:        "https://proxy.example.invalid",
					Token:      "proxy-tok",
					ExpireTime: time.Now().Add(1 * time.Hour).UTC().Format(time.RFC3339),
				},
			}
			rb, _ := json.Marshal(rt)
			_ = json.NewEncoder(w).Encode(ColabOperation{Name: "operations/op-1", Done: true, Response: rb})
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/runtimes":
			if deleted {
				_ = json.NewEncoder(w).Encode(map[string]any{"runtimes": []ColabRuntime{}})
			} else {
				_ = json.NewEncoder(w).Encode(map[string]any{"runtimes": []ColabRuntime{{Name: "runtimes/rt-abc"}}})
			}
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/runtimes/rt-abc":
			if deleted {
				http.Error(w, `{"error":{"code":404,"message":"not found"}}`, http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(ColabRuntime{Name: "runtimes/rt-abc"})
		case r.Method == http.MethodDelete && r.URL.Path == "/v1beta/runtimes/rt-abc":
			deleted = true
			_, _ = w.Write([]byte("{}"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := &ColabClient{
		BaseURL:   srv.URL,
		ProjectID: "proj-123",
		RetryWait: 10 * time.Millisecond,
		TokenFn:   func(context.Context) (string, error) { return "test-access-tok", nil },
	}
	ctx := context.Background()

	sub, err := cl.GetSubscription(ctx)
	if err != nil || sub.Tier != "SUBSCRIPTION_TIER_PRO" {
		t.Fatalf("GetSubscription 失敗: %v %+v", err, sub)
	}
	specs, err := cl.ListRuntimeSpecs(ctx)
	if err != nil || len(specs) != 2 {
		t.Fatalf("ListRuntimeSpecs 失敗: %v %d", err, len(specs))
	}
	rt, err := cl.CreateRuntime(ctx, RuntimeSpecFromSelection("L4", "SHAPE_STANDARD"), "")
	if err != nil || rt.Name != "runtimes/rt-abc" {
		t.Fatalf("CreateRuntime 失敗: %v %+v", err, rt)
	}
	if createCalls != 2 || len(seenReqIDs) != 2 || seenReqIDs[0] == "" || seenReqIDs[0] != seenReqIDs[1] {
		t.Fatalf("504 リトライ時の requestId が一致していません: %v", seenReqIDs)
	}
	if _, hasWrapper := seenBody["runtime"]; hasWrapper {
		t.Fatalf("CreateRuntime ボディに不要な runtime ラッパーが含まれています: %+v", seenBody)
	}
	if _, hasSpec := seenBody["runtimeSpec"]; !hasSpec {
		t.Fatalf("CreateRuntime ボディに runtimeSpec がありません: %+v", seenBody)
	}
	if _, hasConn := seenBody["connectionInfo"]; hasConn { // 空の expireTime で 400 INVALID_ARGUMENT になる
		t.Fatalf("CreateRuntime ボディに connectionInfo を送っています: %+v", seenBody)
	}

	// FAILED_PRECONDITION エラー処理
	if _, err := cl.CreateRuntime(ctx, RuntimeSpecFromSelection("H100", "SHAPE_STANDARD"), ""); err == nil || !strings.Contains(err.Error(), "ACCELERATOR_UNAVAILABLE") {
		t.Fatalf("FAILED_PRECONDITION のエラー整形が不正です: %v", err)
	}

	rts, err := cl.ListRuntimes(ctx)
	if err != nil || len(rts) != 1 {
		t.Fatalf("ListRuntimes 失敗: %v", err)
	}
	if err := cl.DeleteRuntime(ctx, "runtimes/rt-abc"); err != nil {
		t.Fatalf("DeleteRuntime 失敗: %v", err)
	}
	if _, err := cl.GetRuntime(ctx, "runtimes/rt-abc"); !IsNotFoundErr(err) {
		t.Fatalf("削除後の GetRuntime で 404 を検出すべきです: %v", err)
	}
}

func TestJupyterClientChunkUploadAndExec(t *testing.T) {
	var mu sync.Mutex
	var uploaded []byte
	var seenChunks []int
	logBytes := []byte("line1\nline2\n")

	mux := http.NewServeMux()
	mux.HandleFunc("/api/contents/lorastudio_job/big.bin", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Colab-Runtime-Proxy-Token") != "jtok" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var req struct {
			Type    string `json:"type"`
			Format  string `json:"format"`
			Content string `json:"content"`
			Chunk   int    `json:"chunk"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		dec, err := base64.StdEncoding.DecodeString(req.Content)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		seenChunks = append(seenChunks, req.Chunk)
		uploaded = append(uploaded, dec...)
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{}`))
	})
	mux.HandleFunc("/files/lorastudio_job/train.log", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Colab-Runtime-Proxy-Token") != "jtok" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		mu.Lock()
		cur := append([]byte(nil), logBytes...)
		mu.Unlock()

		rng := strings.TrimPrefix(r.Header.Get("Range"), "bytes=")
		offStr := strings.TrimSuffix(rng, "-")
		off, _ := strconv.ParseInt(offStr, 10, 64)
		if off >= int64(len(cur)) {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(cur)))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, len(cur)-1, len(cur)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(cur[off:])
	})
	mux.Handle("/api/kernels/k1/channels", websocket.Handler(func(ws *websocket.Conn) {
		if ws.Request().Header.Get("X-Colab-Runtime-Proxy-Token") != "jtok" {
			return
		}
		var req struct {
			Header struct {
				MsgID string `json:"msg_id"`
			} `json:"header"`
		}
		if err := websocket.JSON.Receive(ws, &req); err != nil {
			return
		}
		_ = websocket.JSON.Send(ws, map[string]any{
			"msg_type":      "stream",
			"parent_header": map[string]any{"msg_id": req.Header.MsgID},
			"content":       map[string]any{"name": "stdout", "text": "RUNNER_LAUNCHED\n"},
		})
		_ = websocket.JSON.Send(ws, map[string]any{
			"msg_type":      "execute_reply",
			"parent_header": map[string]any{"msg_id": req.Header.MsgID},
			"content":       map[string]any{"status": "ok"},
		})
		_ = websocket.JSON.Send(ws, map[string]any{
			"msg_type":      "status",
			"parent_header": map[string]any{"msg_id": req.Header.MsgID},
			"content":       map[string]any{"execution_state": "idle"},
		})
	}))

	srv := httptest.NewServer(mux)
	defer srv.Close()

	jc := &JupyterClient{BaseURL: srv.URL, Token: "jtok"}
	ctx := context.Background()

	// チャンクアップロード (2600 bytes / 1024 = 3 chunks: 1, 2, -1)
	orig := bytes.Repeat([]byte("ABCDEF1234"), 260)
	lp := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(lp, orig, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := jc.uploadFileWithChunkSize(ctx, "lorastudio_job/big.bin", lp, 1024, nil); err != nil {
		t.Fatalf("uploadFileWithChunkSize 失敗: %v", err)
	}
	if !bytes.Equal(uploaded, orig) {
		t.Fatalf("結合後のデータが一致しません: got %d want %d", len(uploaded), len(orig))
	}
	if fmt.Sprint(seenChunks) != "[1 2 -1]" {
		t.Fatalf("チャンク番号の列が不正です: %v", seenChunks)
	}

	// Range 差分ログ読み取り (206 -> 416 -> 追記後 206 -> 縮小後 416 reset)
	d1, off, reset, err := jc.ReadFileRange(ctx, "lorastudio_job/train.log", 0)
	if err != nil || reset || string(d1) != "line1\nline2\n" || off != 12 {
		t.Fatalf("初回読込不正: %q off=%d reset=%v err=%v", d1, off, reset, err)
	}
	d2, off2, reset2, err := jc.ReadFileRange(ctx, "lorastudio_job/train.log", off)
	if err != nil || reset2 || len(d2) != 0 || off2 != off {
		t.Fatalf("EOF 読込不正: len=%d off=%d reset=%v err=%v", len(d2), off2, reset2, err)
	}
	mu.Lock()
	logBytes = append(logBytes, []byte("line3\n")...)
	mu.Unlock()
	d3, off3, reset3, err := jc.ReadFileRange(ctx, "lorastudio_job/train.log", off2)
	if err != nil || reset3 || string(d3) != "line3\n" || off3 != 18 {
		t.Fatalf("追記読込不正: %q off=%d reset=%v err=%v", d3, off3, reset3, err)
	}
	mu.Lock()
	logBytes = []byte("new\n")
	mu.Unlock()
	_, off4, reset4, err := jc.ReadFileRange(ctx, "lorastudio_job/train.log", off3)
	if err != nil || !reset4 || off4 != 0 {
		t.Fatalf("縮小検出不正: off=%d reset=%v err=%v", off4, reset4, err)
	}

	// WebSocket コード実行
	out, err := jc.ExecKernelCode(ctx, "k1", "print('RUNNER_LAUNCHED')")
	if err != nil || !strings.Contains(out, "RUNNER_LAUNCHED") {
		t.Fatalf("ExecKernelCode 失敗: out=%q err=%v", out, err)
	}
}

func TestTripleTerminationCheckSuccess(t *testing.T) {
	var mu sync.Mutex
	kernels := []JupyterKernel{{ID: "k-run", Name: "python3"}}
	deleted := false
	stopFlagUploaded := false

	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		isDel := deleted
		mu.Unlock()
		if isDel {
			http.NotFound(w, r)
			return
		}
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/api/contents/lorastudio_job/stop.flag":
			mu.Lock()
			stopFlagUploaded = true
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodGet && r.URL.Path == "/api/kernels":
			mu.Lock()
			ks := append([]JupyterKernel(nil), kernels...)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(ks)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/interrupt"):
			_, _ = w.Write([]byte("{}"))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/kernels/"):
			mu.Lock()
			kernels = nil
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/api/status":
			_, _ = w.Write([]byte(`{"started":"ok"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer proxySrv.Close()

	colabSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		isDel := deleted
		mu.Unlock()
		switch {
		case r.Method == http.MethodDelete && r.URL.Path == "/v1beta/runtimes/rt-ok":
			mu.Lock()
			deleted = true
			mu.Unlock()
			_, _ = w.Write([]byte("{}"))
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/runtimes/rt-ok":
			if isDel {
				http.Error(w, `{"error":{"code":404,"message":"not found"}}`, http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(ColabRuntime{Name: "runtimes/rt-ok"})
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/runtimes":
			if isDel {
				_ = json.NewEncoder(w).Encode(map[string]any{"runtimes": []ColabRuntime{}})
			} else {
				_ = json.NewEncoder(w).Encode(map[string]any{"runtimes": []ColabRuntime{{Name: "runtimes/rt-ok"}}})
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer colabSrv.Close()

	cl := &ColabClient{
		BaseURL:   colabSrv.URL,
		RetryWait: 5 * time.Millisecond,
		TokenFn:   func(context.Context) (string, error) { return "tok", nil },
	}
	rep := TerminateRuntimeTripleCheck(
		context.Background(),
		cl,
		"runtimes/rt-ok",
		ColabConnInfo{URL: proxySrv.URL, Token: "ptok"},
		"テスト終了",
		nil,
		nil,
	)
	if !stopFlagUploaded {
		t.Errorf("チェック 1/3 で stop.flag が配置されていません")
	}
	if !rep.AllOK {
		t.Fatalf("3重終了チェックが合格しませんでした: %+v", rep)
	}
	for i, s := range rep.Steps {
		if s.Status != "ok" {
			t.Errorf("ステップ %d が ok ではありません: %+v", i+1, s)
		}
	}
}

func TestTripleTerminationCheckRetryAndFailure(t *testing.T) {
	// Case A: 1 回目の GetRuntime は 200 を返し、再 DELETE 後に 404 になるリトライ成功ケース
	var mu sync.Mutex
	getCalls := 0
	proxyDown := true

	srvRetry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodDelete && r.URL.Path == "/v1beta/runtimes/rt-retry":
			_, _ = w.Write([]byte("{}"))
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/runtimes/rt-retry":
			getCalls++
			if getCalls == 1 {
				_ = json.NewEncoder(w).Encode(ColabRuntime{Name: "runtimes/rt-retry"})
				return
			}
			http.Error(w, "not found", http.StatusNotFound)
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/runtimes":
			_ = json.NewEncoder(w).Encode(map[string]any{"runtimes": []ColabRuntime{}})
		case r.URL.Path == "/api/status" && proxyDown:
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srvRetry.Close()

	clRetry := &ColabClient{
		BaseURL:   srvRetry.URL,
		RetryWait: 5 * time.Millisecond,
		TokenFn:   func(context.Context) (string, error) { return "tok", nil },
	}
	repA := TerminateRuntimeTripleCheck(context.Background(), clRetry, "runtimes/rt-retry", ColabConnInfo{URL: srvRetry.URL, Token: "p"}, "リトライ確認", nil, nil)
	if !repA.AllOK || getCalls < 2 {
		t.Fatalf("リトライ後に合格すべきです (getCalls=%d): %+v", getCalls, repA)
	}

	// Case B: ListRuntimes にランタイムが居残り続ける場合は必ず fail を返す
	srvStuck := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodDelete && r.URL.Path == "/v1beta/runtimes/rt-stuck":
			_, _ = w.Write([]byte("{}"))
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/runtimes/rt-stuck":
			http.Error(w, "not found", http.StatusNotFound)
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/runtimes":
			// 一覧にずっと残存する異常状態
			_ = json.NewEncoder(w).Encode(map[string]any{"runtimes": []ColabRuntime{{Name: "runtimes/rt-stuck"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srvStuck.Close()

	clStuck := &ColabClient{
		BaseURL:   srvStuck.URL,
		RetryWait: 5 * time.Millisecond,
		TokenFn:   func(context.Context) (string, error) { return "tok", nil },
	}
	repB := TerminateRuntimeTripleCheck(context.Background(), clStuck, "runtimes/rt-stuck", ColabConnInfo{}, "残存検知確認", nil, nil)
	if repB.AllOK || repB.Steps[2].Status != "fail" {
		t.Fatalf("ListRuntimes 残存時はチェック 3/3 が fail になるべきです: %+v", repB)
	}
}

func TestColabEndToEndJob(t *testing.T) {
	oldDir := colabAppDirOverride
	colabAppDirOverride = t.TempDir()
	defer func() { colabAppDirOverride = oldDir }()

	const (
		secretAccess = "super-secret-access-token-999"
		secretHF     = "hf_super_secret_token_888"
		secretProxy  = "proxy-secret-xyz-777"
	)

	if err := SaveColabAuth(ColabAuthStore{
		ClientID:     "cid-test",
		ClientSecret: "csec-super-secret",
		AccessToken:  secretAccess,
		RefreshToken: "rtok-super-secret",
		Expiry:       time.Now().Add(1 * time.Hour),
		HFToken:      secretHF,
	}); err != nil {
		t.Fatal(err)
	}

	ws, err := CreateWorkspace(t.TempDir(), "e2e", "e2echar")
	if err != nil {
		t.Fatal(err)
	}
	ws.P.Train.Backend = "colab"
	ws.P.Train.ModelPreset = "anima_base"
	ws.P.Train.ModelArch = "anima"
	for i := 0; i < 5; i++ {
		fn := fmt.Sprintf("img_%02d.png", i)
		rel := "stage2/accepted/" + fn
		makeTestPNGFile(t, filepath.Join(ws.Dir, filepath.FromSlash(rel)))
		ws.S.Images[fn] = &ImgState{
			File:    fn,
			Status:  StAccepted,
			Stage:   2,
			Rel:     rel,
			Caption: "e2echar, 1girl, solo",
		}
	}
	if err := ws.Save(); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	deleted := false
	statusPoll := 0
	var zipUploadedBytes []byte
	var gotHFToken string
	fakeSafetensors := []byte("SAFETENSORS_MOCK_WEIGHTS")

	proxyMux := http.NewServeMux()
	proxyMux.HandleFunc("/api/contents/", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		isDel := deleted
		mu.Unlock()
		if isDel {
			http.NotFound(w, r)
			return
		}
		p := strings.TrimPrefix(r.URL.Path, "/api/contents/")
		if r.Method == http.MethodGet && p == "lorastudio_job/output/e2e_anima" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"content": []JupyterContentItem{
					{Name: "e2e_anima_000000100.safetensors", Path: "lorastudio_job/output/e2e_anima/e2e_anima_000000100.safetensors", Type: "file"},
				},
			})
			return
		}
		var req struct {
			Type    string `json:"type"`
			Format  string `json:"format"`
			Content string `json:"content"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if p == "lorastudio_job/dataset.zip" && req.Format == "base64" {
			b, _ := base64.StdEncoding.DecodeString(req.Content)
			mu.Lock()
			zipUploadedBytes = append(zipUploadedBytes, b...)
			mu.Unlock()
		}
		if p == "lorastudio_job/.hf_token" {
			mu.Lock()
			gotHFToken = req.Content
			mu.Unlock()
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{}`))
	})
	proxyMux.HandleFunc("/api/kernels", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		isDel := deleted
		mu.Unlock()
		if isDel {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPost {
			_ = json.NewEncoder(w).Encode(JupyterKernel{ID: "k-e2e"})
			return
		}
		_ = json.NewEncoder(w).Encode([]JupyterKernel{})
	})
	proxyMux.HandleFunc("/api/kernels/k-e2e", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	proxyMux.Handle("/api/kernels/k-e2e/channels", websocket.Handler(func(ws *websocket.Conn) {
		var req struct {
			Header struct {
				MsgID string `json:"msg_id"`
			} `json:"header"`
		}
		_ = websocket.JSON.Receive(ws, &req)
		_ = websocket.JSON.Send(ws, map[string]any{
			"msg_type":      "stream",
			"parent_header": map[string]any{"msg_id": req.Header.MsgID},
			"content":       map[string]any{"name": "stdout", "text": "RUNNER_LAUNCHED /content/lorastudio_job\n"},
		})
		_ = websocket.JSON.Send(ws, map[string]any{
			"msg_type":      "execute_reply",
			"parent_header": map[string]any{"msg_id": req.Header.MsgID},
			"content":       map[string]any{"status": "ok"},
		})
		_ = websocket.JSON.Send(ws, map[string]any{
			"msg_type":      "status",
			"parent_header": map[string]any{"msg_id": req.Header.MsgID},
			"content":       map[string]any{"execution_state": "idle"},
		})
	}))
	proxyMux.HandleFunc("/files/lorastudio_job/train.log", func(w http.ResponseWriter, r *http.Request) {
		logData := []byte("100/100 [00:10<00:00, 10.0it/s, lr: 2.0e-4 loss: 0.0321]\n")
		offStr := strings.TrimSuffix(strings.TrimPrefix(r.Header.Get("Range"), "bytes="), "-")
		off, _ := strconv.ParseInt(offStr, 10, 64)
		if off >= int64(len(logData)) {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(logData)))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, len(logData)-1, len(logData)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(logData[off:])
	})
	proxyMux.HandleFunc("/files/lorastudio_job/status.json", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		statusPoll++
		n := statusPoll
		mu.Unlock()
		st := colabRemoteStatus{Phase: "training"}
		if n >= 2 {
			st = colabRemoteStatus{
				Phase:   "done",
				Outputs: []string{"output/e2e_anima/e2e_anima_000000100.safetensors"},
			}
		}
		b, _ := json.Marshal(st)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(b)
	})
	proxyMux.HandleFunc("/files/lorastudio_job/output/e2e_anima/e2e_anima_000000100.safetensors", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(fakeSafetensors)
	})
	proxyMux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		isDel := deleted
		mu.Unlock()
		if isDel {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"started":"ok"}`))
	})

	proxySrv := httptest.NewServer(proxyMux)
	defer proxySrv.Close()

	colabSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		isDel := deleted
		mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1beta/runtimes":
			rt := ColabRuntime{
				Name:        "runtimes/rt-e2e",
				RuntimeSpec: RuntimeSpecFromSelection("L4", "SHAPE_STANDARD"),
				ConnectionInfo: ColabConnInfo{
					URL:        proxySrv.URL,
					Token:      secretProxy,
					ExpireTime: time.Now().Add(1 * time.Hour).UTC().Format(time.RFC3339),
				},
			}
			rb, _ := json.Marshal(rt)
			_ = json.NewEncoder(w).Encode(ColabOperation{Name: "operations/e2e", Done: true, Response: rb})
		case r.Method == http.MethodDelete && r.URL.Path == "/v1beta/runtimes/rt-e2e":
			mu.Lock()
			deleted = true
			mu.Unlock()
			_, _ = w.Write([]byte("{}"))
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/runtimes/rt-e2e":
			if isDel {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(ColabRuntime{Name: "runtimes/rt-e2e"})
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/runtimes":
			if isDel {
				_ = json.NewEncoder(w).Encode(map[string]any{"runtimes": []ColabRuntime{}})
			} else {
				_ = json.NewEncoder(w).Encode(map[string]any{"runtimes": []ColabRuntime{{Name: "runtimes/rt-e2e"}}})
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer colabSrv.Close()

	set := DefaultSettings()
	mgr := NewColabManager(&set, nil)
	mgr.ColabBaseURL = colabSrv.URL
	mgr.RetryWait = 5 * time.Millisecond
	mgr.PollInterval = 15 * time.Millisecond

	if err := mgr.StartJob(ws, "e2e_anima", 2, 100, "L4", "SHAPE_STANDARD"); err != nil {
		t.Fatalf("StartJob 失敗: %v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		sp := mgr.Snapshot()
		if !sp.Running && !sp.Terminating {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	sp := mgr.Snapshot()
	if sp.Running || sp.Terminating {
		t.Fatalf("ジョブが完了しませんでした: %+v", sp)
	}
	if sp.LastTerm == nil || !sp.LastTerm.AllOK {
		t.Fatalf("終了時 3重終了チェックが合格していません: %+v", sp.LastTerm)
	}
	if sp.UnverifiedAlert {
		t.Errorf("終了完了後に UnverifiedAlert が残っています")
	}

	// アップロードされた dataset.zip に 5 枚の画像 + 5 個の txt = 10 ファイルが入っていること
	zr, err := zip.NewReader(bytes.NewReader(zipUploadedBytes), int64(len(zipUploadedBytes)))
	if err != nil || len(zr.File) != 10 {
		t.Fatalf("アップロードされた dataset.zip が不正です: err=%v files=%d", err, len(zr.File))
	}
	if gotHFToken != secretHF {
		t.Errorf("HF トークンが渡っていません")
	}

	// .safetensors がローカルに回収されていること
	savedPath := filepath.Join(ws.path("loras", "_train"), "e2e_anima", "e2e_anima_000000100.safetensors")
	gotWeights, err := os.ReadFile(savedPath)
	if err != nil || !bytes.Equal(gotWeights, fakeSafetensors) {
		t.Fatalf("学習済み LoRA の保存に失敗: err=%v len=%d", err, len(gotWeights))
	}

	// train_e2e_anima.log から進捗・Loss が読めること
	tp := ReadTrainProgress(ws.path("logs", "train_e2e_anima.log"))
	if !tp.Done || tp.Step != 100 || tp.Total != 100 || tp.Loss < 0.03 || tp.Loss > 0.04 {
		t.Fatalf("ローカルログ進捗の解析が不正です: %+v", tp)
	}

	// active レコードが消去されていること
	if rec, err := loadColabActiveRecord(); err != nil || rec != nil {
		t.Fatalf("終了後に active レコードが残っています: rec=%+v err=%v", rec, err)
	}

	// ログにシークレット文字列が含まれないこと
	logs := mgr.LogsText()
	for _, sec := range []string{secretAccess, secretHF, secretProxy, "csec-super-secret", "rtok-super-secret"} {
		if strings.Contains(logs, sec) {
			t.Errorf("ログに機密情報が平文で出力されています: %s", sec)
		}
	}
}

func TestColabSecurityAndMasking(t *testing.T) {
	oldDir := colabAppDirOverride
	colabAppDirOverride = t.TempDir()
	defer func() { colabAppDirOverride = oldDir }()

	// MaskSecrets
	masked := MaskSecrets("Authorization: Bearer tok_12345678, hf=hf_abcdefg, short=ab", "tok_12345678", "hf_abcdefg", "ab")
	if strings.Contains(masked, "tok_12345678") || strings.Contains(masked, "hf_abcdefg") {
		t.Fatalf("MaskSecrets がトークンを隠せていません: %s", masked)
	}
	if !strings.Contains(masked, "short=ab") {
		t.Fatalf("4文字未満の誤爆マスクが起きています: %s", masked)
	}

	// ImportGoogleClientSecretJSON
	jsonPath := filepath.Join(t.TempDir(), "client_secret.json")
	_ = os.WriteFile(jsonPath, []byte(`{"installed":{"client_id":"123.apps.googleusercontent.com","client_secret":"GOCSPX-secret"}}`), 0o600)
	cid, csec, err := ImportGoogleClientSecretJSON(jsonPath)
	if err != nil || cid != "123.apps.googleusercontent.com" || csec != "GOCSPX-secret" {
		t.Fatalf("client_secret.json 読み込み失敗: cid=%q csec=%q err=%v", cid, csec, err)
	}

	// project.json に不正な Colab フィールドを入れても harden() が正規化すること
	ws, err := CreateWorkspace(t.TempDir(), "sec2", "secchar2")
	if err != nil {
		t.Fatal(err)
	}
	var pj map[string]any
	b, _ := os.ReadFile(ws.path("project.json"))
	_ = json.Unmarshal(b, &pj)
	tr := pj["train"].(map[string]any)
	tr["backend"] = "evil_shell"
	tr["model_arch"] = "arbitrary_exec"
	tr["model_preset"] = "unknown_preset"
	tr["colab_gpu"] = "RTX9999"
	tr["colab_shape"] = "HUGE_MEM"
	nb, _ := json.Marshal(pj)
	_ = os.WriteFile(ws.path("project.json"), nb, 0o644)

	ws2, err := OpenWorkspace(ws.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if ws2.P.Train.Backend != "local" || ws2.P.Train.ModelArch != "anima" || ws2.P.Train.ModelPreset != "custom" ||
		ws2.P.Train.ColabGPU != "L4" || ws2.P.Train.ColabShape != "SHAPE_STANDARD" {
		t.Fatalf("harden() による Colab フィールド正規化が不正です: %+v", ws2.P.Train)
	}
}

func TestOpenURLInBrowserRejectsBadURL(t *testing.T) {
	badURLs := []string{
		"http://accounts.google.com/o/oauth2/v2/auth?client_id=x",
		"file:///C:/Windows/win.ini",
		"javascript:alert(1)",
		"https://accounts.google.com/o/oauth2/v2/auth?a=1 b=2",
		"https://accounts.google.com/o/oauth2/v2/auth?a=1\n",
		`https://accounts.google.com/o/oauth2/v2/auth?a="1"`,
	}
	for _, u := range badURLs {
		if err := openURLInBrowser(u); err == nil {
			t.Errorf("危険・不正な URL を拒否すべきです: %q", u)
		}
	}
	// openAuthURLInBrowser も Colab 認可エンドポイント以外は拒否する
	if err := openAuthURLInBrowser("https://evil.example.com/auth?a=1"); err == nil {
		t.Errorf("許可外の OAuth URL を拒否すべきです")
	}
}

func TestParseOAuthManualInput(t *testing.T) {
	// 1. フルコールバック URL
	code, err := ParseOAuthManualInput("http://127.0.0.1:54321/callback?state=st123&code=4/0AbC_xyz", "st123")
	if err != nil || code != "4/0AbC_xyz" {
		t.Fatalf("コールバック URL 解析失敗: code=%q err=%v", code, err)
	}
	// 2. 生の認可コード
	code, err = ParseOAuthManualInput("  4/0RawCodeOnly  ", "st123")
	if err != nil || code != "4/0RawCodeOnly" {
		t.Fatalf("生認可コード解析失敗: code=%q err=%v", code, err)
	}
	// 3. state 不一致
	if _, err := ParseOAuthManualInput("http://127.0.0.1:54321/callback?state=wrong&code=abc", "st123"); err == nil {
		t.Errorf("state 不一致はエラーになるべきです")
	}
	// 4. error=access_denied
	if _, err := ParseOAuthManualInput("http://127.0.0.1:54321/callback?error=access_denied&state=st123", "st123"); err == nil || !strings.Contains(err.Error(), "access_denied") {
		t.Errorf("access_denied エラーが検出されませんでした: %v", err)
	}
}

func TestStartOAuthBrowserLoginLoopback(t *testing.T) {
	oldDir := colabAppDirOverride
	colabAppDirOverride = t.TempDir()
	defer func() { colabAppDirOverride = oldDir }()

	var seenChallenge string
	tokSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		ver := r.Form.Get("code_verifier")
		sum := sha256.Sum256([]byte(ver))
		gotChal := base64.RawURLEncoding.EncodeToString(sum[:])
		if seenChallenge == "" || gotChal != seenChallenge {
			http.Error(w, `{"error":"invalid_grant","error_description":"pkce mismatch"}`, http.StatusBadRequest)
			return
		}
		if r.Form.Get("code") != "code-loopback-ok" {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "acc-loopback-1",
			"refresh_token": "ref-loopback-1",
			"expires_in":    3600,
		})
	}))
	defer tokSrv.Close()

	authURLCh := make(chan string, 1)
	hooks := OAuthLoginHooks{
		OnAuthURL: func(authURL, redirectURI string) {
			u, err := url.Parse(authURL)
			if err == nil {
				seenChallenge = u.Query().Get("code_challenge")
			}
			authURLCh <- authURL
		},
		OpenBrowser: func(authURL string) error {
			// 実ブラウザは起動せず別 goroutine からループバックへコールバックを返す
			go func() {
				u, _ := url.Parse(authURL)
				q := u.Query()
				cb := q.Get("redirect_uri") + "?code=code-loopback-ok&state=" + url.QueryEscape(q.Get("state"))
				resp, err := http.Get(cb)
				if err == nil {
					resp.Body.Close()
				}
			}()
			return nil
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, err := StartOAuthBrowserLoginWithHooks(ctx, "cid-loop", "csec-loop", tokSrv.URL, hooks)
	if err != nil {
		t.Fatalf("ループバック OAuth ログイン失敗: %v", err)
	}
	if st.AccessToken != "acc-loopback-1" || st.RefreshToken != "ref-loopback-1" {
		t.Fatalf("取得トークン不正: %+v", st)
	}
	loaded, err := LoadColabAuth()
	if err != nil || loaded.AccessToken != "acc-loopback-1" {
		t.Fatalf("保存トークンの再読込失敗: %+v err=%v", loaded, err)
	}
	select {
	case <-authURLCh:
	default:
		t.Errorf("OnAuthURL が呼ばれていません")
	}
}

func TestStartOAuthBrowserLoginManualFallback(t *testing.T) {
	oldDir := colabAppDirOverride
	colabAppDirOverride = t.TempDir()
	defer func() { colabAppDirOverride = oldDir }()

	tokSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("code") != "manual-code-777" {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "acc-manual-1",
			"refresh_token": "ref-manual-1",
			"expires_in":    3600,
		})
	}))
	defer tokSrv.Close()

	manualCh := make(chan string, 1)
	hooks := OAuthLoginHooks{
		OpenBrowser: func(string) error {
			return fmt.Errorf("mock browser launch blocked")
		},
		OnAuthURL: func(authURL, _ string) {
			u, _ := url.Parse(authURL)
			st := u.Query().Get("state")
			ruri := u.Query().Get("redirect_uri")
			manualCh <- ruri + "?code=manual-code-777&state=" + url.QueryEscape(st)
		},
		ManualCodeCh: manualCh,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, err := StartOAuthBrowserLoginWithHooks(ctx, "cid-man", "csec-man", tokSrv.URL, hooks)
	if err != nil {
		t.Fatalf("ブラウザ起動失敗時の手動フォールバックに失敗: %v", err)
	}
	if st.AccessToken != "acc-manual-1" {
		t.Fatalf("取得トークン不正: %+v", st)
	}
}

func TestStartOAuthBrowserLoginCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	hooks := OAuthLoginHooks{
		OpenBrowser: func(string) error {
			cancel()
			return nil
		},
	}
	t0 := time.Now()
	_, err := StartOAuthBrowserLoginWithHooks(ctx, "cid-cancel", "csec-cancel", "http://127.0.0.1:1/unused", hooks)
	if err == nil {
		t.Fatalf("キャンセル時にエラーを返すべきです")
	}
	if time.Since(t0) > 2*time.Second {
		t.Fatalf("キャンセルが即座に反映されませんでした: %v", time.Since(t0))
	}
}

// 公式の使い方: 作成は 1 回だけ送り、v1/operations/{id}:wait で終わるまで待つ（v1beta/operations は無い）
func TestCreateRuntimeWaitsForOperation(t *testing.T) {
	posts, waits := 0, 0
	rid := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1beta/runtimes":
			posts++
			rid = r.URL.Query().Get("runtimeId")
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "operations/op-1", "done": false})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/operations/op-1:wait":
			waits++
			if r.URL.Query().Get("timeout") == "" {
				t.Errorf(":wait に timeout がありません")
			}
			if waits < 3 {
				_ = json.NewEncoder(w).Encode(map[string]any{"name": "operations/op-1", "done": false})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "operations/op-1", "done": true,
				"response": map[string]any{"name": "runtimes/" + rid, "connectionInfo": map[string]any{"url": "https://x", "token": "t"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cl := &ColabClient{BaseURL: srv.URL, ProjectID: "p", RetryWait: time.Millisecond,
		TokenFn: func(context.Context) (string, error) { return "tok", nil }}
	rt, err := cl.CreateRuntime(context.Background(), RuntimeSpecFromSelection("L4", "SHAPE_STANDARD"), "")
	if err != nil || rt.ConnectionInfo.URL != "https://x" {
		t.Fatalf("作成の完了を待てていません: %v %+v", err, rt)
	}
	if posts != 1 || waits != 3 {
		t.Fatalf("作成 %d 回（1 回のはず）、待ち %d 回（3 回のはず）", posts, waits)
	}
}

// 操作が、割り当てのエラーで終わったら、その理由を返す
func TestCreateRuntimeOperationError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "operations/op-2", "done": false})
		case r.URL.Path == "/v1/operations/op-2:wait":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "operations/op-2", "done": true,
				"error": map[string]any{"code": 9, "message": "no capacity", "details": []map[string]any{{"reason": "NO_RUNTIMES"}}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cl := &ColabClient{BaseURL: srv.URL, ProjectID: "p", RetryWait: time.Millisecond,
		TokenFn: func(context.Context) (string, error) { return "tok", nil }}
	if _, err := cl.CreateRuntime(context.Background(), RuntimeSpecFromSelection("T4", "SHAPE_STANDARD"), ""); err == nil || !isNoRuntimesErr(err) {
		t.Fatalf("割り当てのエラーを返していません: %v", err)
	}
}

func TestHTMLErrorSummary(t *testing.T) {
	h := "<!DOCTYPE html><html><style>*{margin:0}</style><p><b>404.</b> <ins>That’s an error.</ins><p>The requested URL <code>/v1beta/x</code> was not found on this server. <ins>That’s all we know.</ins>"
	got := htmlErrorSummary(h)
	if strings.Contains(got, "<") || strings.Contains(got, "margin") || !strings.Contains(got, "/v1beta/x") {
		t.Fatalf("要約が不正: %q", got)
	}
}

// 空きが無いときは、同じ GPU の別のメモリの種類だけを候補にする
func TestAlternativeShapes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"runtimeSpecs": []ColabRuntimeSpec{
			{Key: ColabRuntimeKey{"VARIANT_GPU", "T4", "SHAPE_STANDARD"}, Eligible: true},
			{Key: ColabRuntimeKey{"VARIANT_GPU", "T4", "SHAPE_HIGHMEM"}, Eligible: true},
			{Key: ColabRuntimeKey{"VARIANT_GPU", "A100", "SHAPE_HIGHMEM"}, Eligible: true},
			{Key: ColabRuntimeKey{"VARIANT_GPU", "H100", "SHAPE_HIGHMEM"}, Eligible: false},
		}})
	}))
	defer srv.Close()
	cl := &ColabClient{BaseURL: srv.URL, ProjectID: "p", TokenFn: func(context.Context) (string, error) { return "tok", nil }}
	alts := alternativeShapes(context.Background(), cl, RuntimeSpecFromSelection("T4", "SHAPE_STANDARD"))
	if len(alts) != 1 || alts[0].Shape != "SHAPE_HIGHMEM" || alts[0].Accelerator != "T4" {
		t.Fatalf("候補が不正: %+v", alts)
	}
	if !isNoRuntimesErr(Te("x (NO_RUNTIMES: CreateAssignment: generic::resource_exhausted)")) || isNoRuntimesErr(Te("permission denied")) {
		t.Fatal("NO_RUNTIMES の判定が不正")
	}
}

// 使えない組み合わせ（L4 のハイメモリ）は、同じ GPU の使える種類に直す。GPU 自体が使えなければ、止める
func TestFitEligibleSpec(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"runtimeSpecs": []ColabRuntimeSpec{
			{Key: ColabRuntimeKey{"VARIANT_GPU", "L4", "SHAPE_STANDARD"}, Eligible: true},
			{Key: ColabRuntimeKey{"VARIANT_GPU", "H100", "SHAPE_STANDARD"}, Eligible: false},
		}})
	}))
	defer srv.Close()
	cl := &ColabClient{BaseURL: srv.URL, ProjectID: "p", TokenFn: func(context.Context) (string, error) { return "tok", nil }}
	ctx := context.Background()
	if got, ok, _ := fitEligibleSpec(ctx, cl, RuntimeSpecFromSelection("L4", "SHAPE_HIGHMEM")); !ok || got.Shape != "SHAPE_STANDARD" {
		t.Fatalf("L4 のハイメモリを、標準に直していません: %+v", got)
	}
	if _, ok, note := fitEligibleSpec(ctx, cl, RuntimeSpecFromSelection("H100", "SHAPE_STANDARD")); ok || note == "" {
		t.Fatal("使えない GPU で、止めていません")
	}
}

// 待っている途中で中止したら、あとからランタイムができて計算単位を使い続けないよう、削除を要求する。
// 空きが無いと断られたときは、何も作られていないので、削除は要求しない
func TestCreateRuntimeCancelDeletesPending(t *testing.T) {
	var mu sync.Mutex
	deleted := ""
	started := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1beta/runtimes":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "operations/op-9", "done": false})
		case r.URL.Path == "/v1/operations/op-9:wait":
			select {
			case started <- struct{}{}:
			default:
			}
			select { // 完了しないまま待たせる
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		case r.Method == http.MethodDelete:
			mu.Lock()
			deleted = r.URL.Path
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cl := &ColabClient{BaseURL: srv.URL, ProjectID: "p", RetryWait: time.Millisecond,
		TokenFn: func(context.Context) (string, error) { return "tok", nil }}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-started; cancel() }()
	if _, err := cl.CreateRuntimeProgress(ctx, RuntimeSpecFromSelection("L4", "SHAPE_STANDARD"), "rt-cancel-1", nil); err == nil {
		t.Fatal("中止したのに、成功しました")
	}
	mu.Lock()
	got := deleted
	mu.Unlock()
	if got != "/v1beta/runtimes/rt-cancel-1" {
		t.Fatalf("中止のあと、作成中のランタイムの削除を要求していません: %q", got)
	}

	// 空きなし（断られた）なら、削除しない
	deleted = ""
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "operations/op-10", "done": false})
		case r.URL.Path == "/v1/operations/op-10:wait":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "operations/op-10", "done": true,
				"error": map[string]any{"code": 9, "message": "no capacity", "details": []map[string]any{{"reason": "NO_RUNTIMES"}}}})
		case r.Method == http.MethodDelete:
			mu.Lock()
			deleted = r.URL.Path
			mu.Unlock()
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv2.Close()
	cl.BaseURL = srv2.URL
	if _, err := cl.CreateRuntime(context.Background(), RuntimeSpecFromSelection("L4", "SHAPE_STANDARD"), "rt-busy-1"); err == nil || !isNoRuntimesErr(err) {
		t.Fatalf("空きなしのエラーを返していません: %v", err)
	}
	mu.Lock()
	got = deleted
	mu.Unlock()
	if got != "" {
		t.Fatalf("断られたのに、削除を要求しています: %q", got)
	}
}
