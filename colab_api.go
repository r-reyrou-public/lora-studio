package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/websocket"
)

const defaultColabBaseURL = "https://colaboratory.googleapis.com"

type colabHTTPError struct {
	StatusCode int
	Message    string
	Reason     string
}

func (e *colabHTTPError) Error() string {
	if e.Reason != "" {
		return Tf("Colab API エラー (HTTP %d / %s): %s", e.StatusCode, e.Reason, e.Message)
	}
	return Tf("Colab API エラー (HTTP %d): %s", e.StatusCode, e.Message)
}

func IsNotFoundErr(err error) bool {
	var he *colabHTTPError
	return errors.As(err, &he) && he.StatusCode == http.StatusNotFound
}

// Discovery Document (colaboratory:v1beta) 準拠の型定義

type ColabRuntimeKey struct {
	Variant     string `json:"variant"`
	Accelerator string `json:"accelerator"`
	Shape       string `json:"shape"`
}

type ColabRuntimeSpec struct {
	Key      ColabRuntimeKey `json:"key"`
	Eligible bool            `json:"eligible"`
}

type ColabConnInfo struct {
	URL        string `json:"url"`
	Token      string `json:"token"`
	ExpireTime string `json:"expireTime"`
}

type ColabRuntime struct {
	Name           string          `json:"name,omitempty"`
	RuntimeSpec    ColabRuntimeKey `json:"runtimeSpec"`
	ConnectionInfo ColabConnInfo   `json:"connectionInfo,omitempty"`
	Version        string          `json:"version,omitempty"`
}

type ColabSubscription struct {
	Name string `json:"name"`
	Tier string `json:"tier"`
}

type ColabRPCStatus struct {
	Code    int              `json:"code"`
	Message string           `json:"message"`
	Details []map[string]any `json:"details"`
}

type ColabOperation struct {
	Name     string          `json:"name"`
	Done     bool            `json:"done"`
	Response json.RawMessage `json:"response"`
	Error    *ColabRPCStatus `json:"error"`
}

func (c ColabConnInfo) ExpireAt() time.Time {
	if c.ExpireTime == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, c.ExpireTime)
	if err != nil {
		return time.Time{}
	}
	return t
}

func FormatSubscriptionTier(tier string) string {
	switch tier {
	case "SUBSCRIPTION_TIER_FREE":
		return "無料枠 (Free)"
	case "SUBSCRIPTION_TIER_PRO":
		return "Colab Pro"
	case "SUBSCRIPTION_TIER_PRO_PLUS":
		return "Colab Pro+"
	case "":
		return "不明"
	default:
		return tier
	}
}

// ColabClient: Google Colab 公式 REST API クライアント
type ColabClient struct {
	HTTP      *http.Client
	BaseURL   string
	TokenFn   func(context.Context) (string, error)
	ProjectID string
	RetryWait time.Duration
}

func (c *ColabClient) baseURL() string {
	if c != nil && c.BaseURL != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	return defaultColabBaseURL
}

func (c *ColabClient) httpClient() *http.Client {
	if c != nil && c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 60 * time.Second}
}

func (c *ColabClient) waitInterval() time.Duration {
	if c != nil && c.RetryWait > 0 {
		return c.RetryWait
	}
	return 2 * time.Second
}

func (c *ColabClient) sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (c *ColabClient) doJSON(ctx context.Context, method, path string, reqBody, respOut any) error {
	if c == nil || c.TokenFn == nil {
		return Te("Colab 認証関数が設定されていません")
	}
	tok, err := c.TokenFn(ctx)
	if err != nil {
		return err
	}
	var bodyReader io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(b)
	}
	fullURL := c.baseURL() + "/" + strings.TrimLeft(path, "/")
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if strings.TrimSpace(c.ProjectID) != "" {
		req.Header.Set("x-goog-user-project", strings.TrimSpace(c.ProjectID))
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return parseGoogleHTTPError(resp.StatusCode, raw)
	}
	if respOut != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, respOut); err != nil {
			return Te("Colab API 応答の解釈に失敗しました: %v", err)
		}
	}
	return nil
}

func parseGoogleHTTPError(code int, raw []byte) error {
	var env struct {
		Error struct {
			Code    int              `json:"code"`
			Message string           `json:"message"`
			Status  string           `json:"status"`
			Details []map[string]any `json:"details"`
		} `json:"error"`
	}
	msg := strings.TrimSpace(string(raw))
	reason := ""
	if json.Unmarshal(raw, &env) == nil && env.Error.Message != "" {
		msg = env.Error.Message
		reason = extractErrorReason(env.Error.Details)
		if reason == "" {
			reason = env.Error.Status
		}
	}
	switch code {
	case http.StatusUnauthorized:
		msg = "認証が無効または期限切れです。再ログインしてください (" + msg + ")"
	case http.StatusForbidden:
		msg = "権限不足または GCP プロジェクトで Colab API が未有効です (" + msg + ")"
	case http.StatusTooManyRequests:
		msg = "リクエスト頻度制限に達しました。少し待ってから再試行してください (" + msg + ")"
	}
	return &colabHTTPError{StatusCode: code, Message: msg, Reason: reason}
}

func extractErrorReason(details []map[string]any) string {
	for _, d := range details {
		if r, ok := d["reason"].(string); ok && r != "" {
			return r
		}
	}
	return ""
}

func newUUIDv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func normalizeRuntimeName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.TrimLeft(name, "/")
	if name == "" {
		return ""
	}
	if !strings.HasPrefix(name, "runtimes/") {
		return "runtimes/" + name
	}
	return name
}

func (c *ColabClient) GetSubscription(ctx context.Context) (ColabSubscription, error) {
	var out ColabSubscription
	err := c.doJSON(ctx, http.MethodGet, "v1beta/subscription", nil, &out)
	return out, err
}

func (c *ColabClient) ListRuntimeSpecs(ctx context.Context) ([]ColabRuntimeSpec, error) {
	var out struct {
		RuntimeSpecs []ColabRuntimeSpec `json:"runtimeSpecs"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "v1beta/runtimespecs", nil, &out); err != nil {
		return nil, err
	}
	return out.RuntimeSpecs, nil
}

func (c *ColabClient) ListRuntimes(ctx context.Context) ([]ColabRuntime, error) {
	var out struct {
		Runtimes []ColabRuntime `json:"runtimes"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "v1beta/runtimes", nil, &out); err != nil {
		return nil, err
	}
	return out.Runtimes, nil
}

func (c *ColabClient) GetRuntime(ctx context.Context, name string) (ColabRuntime, error) {
	rn := normalizeRuntimeName(name)
	if rn == "" {
		return ColabRuntime{}, Te("ランタイム名が空です")
	}
	var out ColabRuntime
	err := c.doJSON(ctx, http.MethodGet, "v1beta/"+rn, nil, &out)
	return out, err
}

func (c *ColabClient) DeleteRuntime(ctx context.Context, name string) error {
	rn := normalizeRuntimeName(name)
	if rn == "" {
		return Te("ランタイム名が空です")
	}
	return c.doJSON(ctx, http.MethodDelete, "v1beta/"+rn+"?allowMissing=true", nil, nil)
}

func RuntimeSpecFromSelection(gpu, shape string) ColabRuntimeKey {
	gpu = strings.ToUpper(strings.TrimSpace(gpu))
	if shape != "SHAPE_HIGHMEM" {
		shape = "SHAPE_STANDARD"
	}
	if gpu == "" {
		gpu = "L4"
	}
	if gpu == "CPU" || gpu == "NONE" {
		return ColabRuntimeKey{
			Variant:     "VARIANT_CPU",
			Accelerator: "NONE",
			Shape:       shape,
		}
	}
	if strings.HasPrefix(gpu, "V") { // TPU 例: V5E1, V6E1
		return ColabRuntimeKey{
			Variant:     "VARIANT_TPU",
			Accelerator: gpu,
			Shape:       shape,
		}
	}
	return ColabRuntimeKey{
		Variant:     "VARIANT_GPU",
		Accelerator: gpu,
		Shape:       shape,
	}
}

func (c *ColabClient) CreateRuntime(ctx context.Context, spec ColabRuntimeKey, runtimeID string) (ColabRuntime, error) {
	reqID := newUUIDv4()
	q := url.Values{"requestId": {reqID}}
	if strings.TrimSpace(runtimeID) != "" {
		q.Set("runtimeId", strings.TrimSpace(runtimeID))
	}
	path := "v1beta/runtimes?" + q.Encode()
	// 注意: Colab REST API の create ボディは Runtime 直下（runtime ラッパーなし）
	payload := ColabRuntime{RuntimeSpec: spec}

	const maxAttempts = 6
	for attempt := 0; attempt < maxAttempts; attempt++ {
		var op ColabOperation
		err := c.doJSON(ctx, http.MethodPost, path, payload, &op)
		if err != nil {
			var he *colabHTTPError
			if errors.As(err, &he) && (he.StatusCode == http.StatusGatewayTimeout || he.StatusCode == http.StatusServiceUnavailable) {
				if attempt+1 < maxAttempts {
					if serr := c.sleepCtx(ctx, c.waitInterval()); serr != nil {
						return ColabRuntime{}, serr
					}
					continue
				}
			}
			return ColabRuntime{}, err
		}
		if op.Error != nil {
			reason := extractErrorReason(op.Error.Details)
			if op.Error.Code == 9 { // FAILED_PRECONDITION
				return ColabRuntime{}, Te("選択した GPU/TPU (%s) の割り当てに空きがないか権限がありません (%s: %s)", spec.Accelerator, reason, op.Error.Message)
			}
			return ColabRuntime{}, Te("ランタイム作成エラー (code %d / %s): %s", op.Error.Code, reason, op.Error.Message)
		}
		if op.Done && len(bytes.TrimSpace(op.Response)) > 0 {
			var rt ColabRuntime
			if err := json.Unmarshal(op.Response, &rt); err != nil {
				return ColabRuntime{}, Te("作成されたランタイム応答の解釈に失敗しました: %v", err)
			}
			return rt, nil
		}
		if runtimeID != "" {
			if rt, gerr := c.GetRuntime(ctx, "runtimes/"+runtimeID); gerr == nil && rt.ConnectionInfo.URL != "" {
				return rt, nil
			}
		}
		if attempt+1 < maxAttempts {
			if serr := c.sleepCtx(ctx, c.waitInterval()); serr != nil {
				return ColabRuntime{}, serr
			}
		}
	}
	return ColabRuntime{}, Te("ランタイムの作成が完了しませんでした（時間切れまたは未完了）")
}

// ---------- Jupyter Server REST / WebSocket クライアント ----------

type JupyterClient struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

type JupyterContentItem struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Type string `json:"type"`
	Size int64  `json:"size"`
}

type JupyterKernel struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	ExecutionState string `json:"execution_state"`
}

func (j *JupyterClient) httpClient() *http.Client {
	if j != nil && j.HTTP != nil {
		return j.HTTP
	}
	return &http.Client{Timeout: 60 * time.Second}
}

func escapeJupyterPath(p string) string {
	p = strings.TrimLeft(filepath.ToSlash(p), "/")
	if p == "" {
		return ""
	}
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

func (j *JupyterClient) urlFor(prefix, remotePath string) string {
	base := strings.TrimRight(j.BaseURL, "/")
	ep := escapeJupyterPath(remotePath)
	if ep == "" {
		return base + "/" + strings.Trim(prefix, "/")
	}
	return base + "/" + strings.Trim(prefix, "/") + "/" + ep
}

func (j *JupyterClient) newReq(ctx context.Context, method, fullURL string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, fullURL, body)
	if err != nil {
		return nil, err
	}
	if j.Token != "" {
		req.Header.Set("X-Colab-Runtime-Proxy-Token", j.Token)
	}
	return req, nil
}

func (j *JupyterClient) doJSON(ctx context.Context, method, fullURL string, reqBody, respOut any) (int, error) {
	var bodyReader io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return 0, err
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := j.newReq(ctx, method, fullURL, bodyReader)
	if err != nil {
		return 0, err
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := j.httpClient().Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return resp.StatusCode, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, &colabHTTPError{StatusCode: resp.StatusCode, Message: strings.TrimSpace(string(raw))}
	}
	if respOut != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, respOut); err != nil {
			return resp.StatusCode, err
		}
	}
	return resp.StatusCode, nil
}

func (j *JupyterClient) CheckStatus(ctx context.Context) (int, error) {
	u := strings.TrimRight(j.BaseURL, "/") + "/api/status"
	req, err := j.newReq(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, err
	}
	resp, err := j.httpClient().Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, &colabHTTPError{StatusCode: resp.StatusCode, Message: resp.Status}
	}
	return resp.StatusCode, nil
}

func (j *JupyterClient) CreateDir(ctx context.Context, remotePath string) error {
	_, err := j.doJSON(ctx, http.MethodPut, j.urlFor("api/contents", remotePath), map[string]any{
		"type": "directory",
	}, nil)
	return err
}

func (j *JupyterClient) UploadText(ctx context.Context, remotePath, text string) error {
	_, err := j.doJSON(ctx, http.MethodPut, j.urlFor("api/contents", remotePath), map[string]any{
		"type":    "file",
		"format":  "text",
		"content": text,
	}, nil)
	return err
}

const colabUploadChunkBytes = 2 << 20 // 2MB ごとに分割アップロード

func (j *JupyterClient) UploadFileChunked(ctx context.Context, remotePath, localPath string, progress func(sent, total int64)) error {
	return j.uploadFileWithChunkSize(ctx, remotePath, localPath, colabUploadChunkBytes, progress)
}

func (j *JupyterClient) uploadFileWithChunkSize(ctx context.Context, remotePath, localPath string, chunkSize int, progress func(sent, total int64)) error {
	st, err := os.Stat(localPath)
	if err != nil {
		return err
	}
	total := st.Size()
	f, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer f.Close()

	u := j.urlFor("api/contents", remotePath)
	if total <= int64(chunkSize) {
		b, err := io.ReadAll(f)
		if err != nil {
			return err
		}
		_, err = j.doJSON(ctx, http.MethodPut, u, map[string]any{
			"type":    "file",
			"format":  "base64",
			"content": base64.StdEncoding.EncodeToString(b),
		}, nil)
		if err == nil && progress != nil {
			progress(total, total)
		}
		return err
	}

	buf := make([]byte, chunkSize)
	var sent int64
	chunkIdx := 1
	for {
		n, rerr := io.ReadFull(f, buf)
		if rerr == io.EOF {
			break
		}
		if rerr != nil && rerr != io.ErrUnexpectedEOF {
			return rerr
		}
		sent += int64(n)
		cnum := chunkIdx
		if sent >= total || rerr == io.ErrUnexpectedEOF {
			cnum = -1
		}
		payload := map[string]any{
			"type":    "file",
			"format":  "base64",
			"content": base64.StdEncoding.EncodeToString(buf[:n]),
			"chunk":   cnum,
		}
		if _, err := j.doJSON(ctx, http.MethodPut, u, payload, nil); err != nil {
			return err
		}
		if progress != nil {
			progress(sent, total)
		}
		if cnum == -1 {
			break
		}
		chunkIdx++
	}
	return nil
}

func (j *JupyterClient) ListDir(ctx context.Context, remotePath string) ([]JupyterContentItem, error) {
	u := j.urlFor("api/contents", remotePath) + "?content=1"
	var out struct {
		Content []JupyterContentItem `json:"content"`
	}
	_, err := j.doJSON(ctx, http.MethodGet, u, nil, &out)
	return out.Content, err
}

func (j *JupyterClient) DownloadFile(ctx context.Context, remotePath, localPath string) error {
	if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
		return err
	}
	req, err := j.newReq(ctx, http.MethodGet, j.urlFor("files", remotePath), nil)
	if err != nil {
		return err
	}
	resp, err := j.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &colabHTTPError{StatusCode: resp.StatusCode, Message: resp.Status}
	}
	tmp := localPath + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	const maxColabDownload = 8 << 30 // 8GB 上限
	n, err := io.Copy(f, io.LimitReader(resp.Body, maxColabDownload+1))
	f.Close()
	if err == nil && n > maxColabDownload {
		err = Te("ダウンロードファイルが大きすぎます")
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, localPath)
}

func (j *JupyterClient) ReadFileRange(ctx context.Context, remotePath string, offset int64) (data []byte, nextOffset int64, reset bool, err error) {
	req, err := j.newReq(ctx, http.MethodGet, j.urlFor("files", remotePath), nil)
	if err != nil {
		return nil, offset, false, err
	}
	if offset < 0 {
		offset = 0
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	resp, err := j.httpClient().Do(req)
	if err != nil {
		return nil, offset, false, err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusPartialContent:
		b, rerr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		if rerr != nil {
			return nil, offset, false, rerr
		}
		return b, offset + int64(len(b)), false, nil
	case http.StatusOK:
		b, rerr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		if rerr != nil {
			return nil, offset, false, rerr
		}
		if offset > 0 {
			if int64(len(b)) >= offset {
				return b[offset:], int64(len(b)), false, nil
			}
			return b, int64(len(b)), true, nil
		}
		return b, int64(len(b)), false, nil
	case http.StatusRequestedRangeNotSatisfiable:
		cr := resp.Header.Get("Content-Range")
		if idx := strings.LastIndex(cr, "/"); idx >= 0 {
			if total, perr := strconv.ParseInt(strings.TrimSpace(cr[idx+1:]), 10, 64); perr == nil && total < offset {
				return nil, 0, true, nil
			}
		}
		return nil, offset, false, nil
	default:
		return nil, offset, false, &colabHTTPError{StatusCode: resp.StatusCode, Message: resp.Status}
	}
}

func (j *JupyterClient) ListKernels(ctx context.Context) ([]JupyterKernel, error) {
	var out []JupyterKernel
	_, err := j.doJSON(ctx, http.MethodGet, strings.TrimRight(j.BaseURL, "/")+"/api/kernels", nil, &out)
	return out, err
}

func (j *JupyterClient) StartKernel(ctx context.Context) (JupyterKernel, error) {
	var out JupyterKernel
	_, err := j.doJSON(ctx, http.MethodPost, strings.TrimRight(j.BaseURL, "/")+"/api/kernels", map[string]any{}, &out)
	return out, err
}

func (j *JupyterClient) InterruptKernel(ctx context.Context, kernelID string) error {
	u := strings.TrimRight(j.BaseURL, "/") + "/api/kernels/" + url.PathEscape(kernelID) + "/interrupt"
	_, err := j.doJSON(ctx, http.MethodPost, u, map[string]any{}, nil)
	return err
}

func (j *JupyterClient) DeleteKernel(ctx context.Context, kernelID string) error {
	u := strings.TrimRight(j.BaseURL, "/") + "/api/kernels/" + url.PathEscape(kernelID)
	_, err := j.doJSON(ctx, http.MethodDelete, u, nil, nil)
	return err
}

func (j *JupyterClient) ExecKernelCode(ctx context.Context, kernelID, code string) (string, error) {
	base := strings.TrimRight(j.BaseURL, "/")
	wsBase := base
	switch {
	case strings.HasPrefix(wsBase, "https://"):
		wsBase = "wss://" + strings.TrimPrefix(wsBase, "https://")
	case strings.HasPrefix(wsBase, "http://"):
		wsBase = "ws://" + strings.TrimPrefix(wsBase, "http://")
	default:
		return "", Te("不正な Jupyter URL です: %s", base)
	}
	sessID := newUUIDv4()
	wsURL := fmt.Sprintf("%s/api/kernels/%s/channels?session_id=%s", wsBase, url.PathEscape(kernelID), url.QueryEscape(sessID))
	cfg, err := websocket.NewConfig(wsURL, base)
	if err != nil {
		return "", err
	}
	if j.Token != "" {
		cfg.Header.Set("X-Colab-Runtime-Proxy-Token", j.Token)
	}
	ws, err := websocket.DialConfig(cfg)
	if err != nil {
		return "", err
	}
	defer ws.Close()

	if dl, ok := ctx.Deadline(); ok {
		_ = ws.SetDeadline(dl)
	} else {
		_ = ws.SetDeadline(time.Now().Add(60 * time.Second))
	}

	msgID := newUUIDv4()
	reqMsg := map[string]any{
		"header": map[string]any{
			"msg_id":   msgID,
			"username": "lorastudio",
			"session":  sessID,
			"msg_type": "execute_request",
			"version":  "5.3",
		},
		"parent_header": map[string]any{},
		"metadata":      map[string]any{},
		"channel":       "shell",
		"content": map[string]any{
			"code":             code,
			"silent":           false,
			"store_history":    false,
			"user_expressions": map[string]any{},
			"allow_stdin":      false,
			"stop_on_error":    true,
		},
	}
	if err := websocket.JSON.Send(ws, reqMsg); err != nil {
		return "", err
	}

	var out strings.Builder
	var execErr string
	gotReply := false
	gotIdle := false
	for {
		var msg struct {
			MsgType string `json:"msg_type"`
			Header  struct {
				MsgType string `json:"msg_type"`
			} `json:"header"`
			ParentHeader struct {
				MsgID string `json:"msg_id"`
			} `json:"parent_header"`
			Content map[string]any `json:"content"`
		}
		if err := websocket.JSON.Receive(ws, &msg); err != nil {
			if gotReply && execErr == "" {
				return out.String(), nil
			}
			if execErr != "" {
				return out.String(), errors.New(execErr)
			}
			return out.String(), err
		}
		if msg.ParentHeader.MsgID != msgID {
			continue
		}
		mt := msg.MsgType
		if mt == "" {
			mt = msg.Header.MsgType
		}
		switch mt {
		case "stream":
			if txt, ok := msg.Content["text"].(string); ok {
				out.WriteString(txt)
			}
		case "execute_result":
			if data, ok := msg.Content["data"].(map[string]any); ok {
				if txt, ok := data["text/plain"].(string); ok {
					out.WriteString(txt)
				}
			}
		case "error":
			ename, _ := msg.Content["ename"].(string)
			evalue, _ := msg.Content["evalue"].(string)
			execErr = strings.TrimSpace(ename + ": " + evalue)
		case "status":
			if st, _ := msg.Content["execution_state"].(string); st == "idle" {
				gotIdle = true
			}
		case "execute_reply":
			gotReply = true
			if st, _ := msg.Content["status"].(string); st == "error" && execErr == "" {
				ename, _ := msg.Content["ename"].(string)
				evalue, _ := msg.Content["evalue"].(string)
				execErr = strings.TrimSpace(ename + ": " + evalue)
			}
		}
		if gotReply && gotIdle {
			break
		}
		if gotReply && !gotIdle {
			_ = ws.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		}
	}
	if execErr != "" {
		return out.String(), errors.New(execErr)
	}
	return out.String(), nil
}

// ---------- 終了時の 3 重終了チェック (Triple Termination Check) ----------

type ColabCheckStep struct {
	Step   int       `json:"step"`
	Name   string    `json:"name"`
	Status string    `json:"status"` // pending / running / ok / fail
	Detail string    `json:"detail"`
	At     time.Time `json:"at,omitempty"`
}

type ColabTermReport struct {
	RuntimeName string            `json:"runtime_name"`
	Reason      string            `json:"reason"`
	StartedAt   time.Time         `json:"started_at"`
	FinishedAt  time.Time         `json:"finished_at,omitempty"`
	Steps       [3]ColabCheckStep `json:"steps"`
	AllOK       bool              `json:"all_ok"`
}

func newColabTermReport(runtimeName, reason string) ColabTermReport {
	return ColabTermReport{
		RuntimeName: normalizeRuntimeName(runtimeName),
		Reason:      reason,
		StartedAt:   time.Now(),
		Steps: [3]ColabCheckStep{
			{Step: 1, Name: "チェック 1/3: ランタイム内プロセス・カーネル停止確認", Status: "pending"},
			{Step: 2, Name: "チェック 2/3: API 削除 & 個別不在 (404) 確認", Status: "pending"},
			{Step: 3, Name: "チェック 3/3: 全一覧不在 & 旧プロキシ疎通断絶確認", Status: "pending"},
		},
	}
}

func emitTermUpdate(rep ColabTermReport, onUpdate func(ColabTermReport)) {
	if onUpdate != nil {
		onUpdate(rep)
	}
}

func isGoneOrUnreachable(err error) bool {
	if err == nil {
		return false
	}
	var he *colabHTTPError
	if errors.As(err, &he) {
		return he.StatusCode == http.StatusNotFound ||
			he.StatusCode == http.StatusUnauthorized ||
			he.StatusCode == http.StatusGone ||
			he.StatusCode == http.StatusBadGateway ||
			he.StatusCode == http.StatusServiceUnavailable
	}
	// 接続拒否・タイムアウト・EOF 等は到達不能とみなす
	return true
}

// TerminateRuntimeTripleCheck:
// Colab ランタイムを終了し、3つの独立した視点から確実に終了したことを検証する。
// 途中のステップが失敗しても、後続の削除・検証ステップをスキップせず最後まで実行する。
func TerminateRuntimeTripleCheck(
	ctx context.Context,
	client *ColabClient,
	runtimeName string,
	conn ColabConnInfo,
	reason string,
	onUpdate func(ColabTermReport),
	logf func(string, ...any),
) ColabTermReport {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
	}
	rn := normalizeRuntimeName(runtimeName)
	rep := newColabTermReport(rn, reason)
	logMsg := func(f string, a ...any) {
		if logf != nil {
			logf(f, a...)
		}
	}
	logMsg("Colab 3重終了チェックを開始します (%s / 理由: %s)", rn, reason)
	emitTermUpdate(rep, onUpdate)

	// ---- チェック 1/3: ランタイム内プロセス・カーネル停止確認 ----
	rep.Steps[0].Status = "running"
	rep.Steps[0].At = time.Now()
	emitTermUpdate(rep, onUpdate)

	if conn.URL == "" && rn != "" && client != nil {
		if rt, err := client.GetRuntime(ctx, rn); err == nil {
			conn = rt.ConnectionInfo
		} else if IsNotFoundErr(err) {
			rep.Steps[0].Status = "ok"
			rep.Steps[0].Detail = "対象ランタイムが既に API 上に存在しないため停止済みと確認しました"
			rep.Steps[0].At = time.Now()
			logMsg("[チェック 1/3 OK] %s", rep.Steps[0].Detail)
			emitTermUpdate(rep, onUpdate)
		}
	}

	if rep.Steps[0].Status == "running" {
		if conn.URL == "" || conn.Token == "" {
			rep.Steps[0].Status = "ok"
			rep.Steps[0].Detail = "プロキシ接続情報がないため、直接 API 削除へ進みます"
			rep.Steps[0].At = time.Now()
			logMsg("[チェック 1/3 OK] %s", rep.Steps[0].Detail)
		} else {
			jc := &JupyterClient{BaseURL: conn.URL, Token: conn.Token, HTTP: &http.Client{Timeout: 8 * time.Second}}
			stepCtx, sc := context.WithTimeout(ctx, 18*time.Second)
			_ = jc.UploadText(stepCtx, "lorastudio_job/stop.flag", "manual_stop "+time.Now().Format(time.RFC3339)+"\n")
			kernels, kerr := jc.ListKernels(stepCtx)
			if kerr != nil && isGoneOrUnreachable(kerr) {
				rep.Steps[0].Status = "ok"
				rep.Steps[0].Detail = "ランタイムの Jupyter サーバーは既に停止・疎通不可です"
			} else {
				// 学習サブプロセス停止と全カーネル停止・削除を試みる
				if len(kernels) > 0 {
					killPy := `import os, signal, pathlib
p = pathlib.Path("/content/lorastudio_job/train.pid")
if not p.exists():
    p = pathlib.Path("lorastudio_job/train.pid")
if p.exists():
    try:
        pid = int(p.read_text().strip())
        os.killpg(os.getpgid(pid), signal.SIGTERM)
    except Exception:
        pass`
					execCtx, ec := context.WithTimeout(stepCtx, 4*time.Second)
					_, _ = jc.ExecKernelCode(execCtx, kernels[0].ID, killPy)
					ec()
				}
				for attempt := 0; attempt < 2; attempt++ {
					for _, k := range kernels {
						_ = jc.InterruptKernel(stepCtx, k.ID)
						_ = jc.DeleteKernel(stepCtx, k.ID)
					}
					kernels, kerr = jc.ListKernels(stepCtx)
					if (kerr != nil && isGoneOrUnreachable(kerr)) || len(kernels) == 0 {
						break
					}
					_ = client.sleepCtx(stepCtx, 400*time.Millisecond)
				}
				if (kerr != nil && isGoneOrUnreachable(kerr)) || len(kernels) == 0 {
					rep.Steps[0].Status = "ok"
					rep.Steps[0].Detail = "稼働中の全カーネル・学習プロセスの停止を確認しました"
				} else {
					rep.Steps[0].Status = "fail"
					rep.Steps[0].Detail = Tf("カーネル %d 個がまだ残っています（API 削除へ続行）", len(kernels))
				}
			}
			sc()
			rep.Steps[0].At = time.Now()
			logMsg("[チェック 1/3 %s] %s", strings.ToUpper(rep.Steps[0].Status), rep.Steps[0].Detail)
		}
		emitTermUpdate(rep, onUpdate)
	}

	// ---- チェック 2/3: API 削除 & 個別不在 (404) 確認 ----
	rep.Steps[1].Status = "running"
	rep.Steps[1].At = time.Now()
	emitTermUpdate(rep, onUpdate)

	if client == nil || rn == "" {
		rep.Steps[1].Status = "fail"
		rep.Steps[1].Detail = "Colab API クライアントまたはランタイム ID が不足しています"
	} else {
		var lastErr error
		confirmed404 := false
		for attempt := 1; attempt <= 3; attempt++ {
			if derr := client.DeleteRuntime(ctx, rn); derr != nil && !IsNotFoundErr(derr) {
				lastErr = derr
				logMsg("[チェック 2/3] DELETE 試行 %d/3 エラー: %v", attempt, derr)
			}
			if serr := client.sleepCtx(ctx, client.waitInterval()); serr != nil {
				lastErr = serr
				break
			}
			_, gerr := client.GetRuntime(ctx, rn)
			if IsNotFoundErr(gerr) {
				confirmed404 = true
				break
			}
			if gerr == nil {
				lastErr = Te("GetRuntime がまだ 200 (生存) を返しました")
			} else {
				lastErr = gerr
			}
			logMsg("[チェック 2/3] GetRuntime 確認 %d/3 未消去: %v", attempt, lastErr)
		}
		if confirmed404 {
			rep.Steps[1].Status = "ok"
			rep.Steps[1].Detail = "DELETE 実行後、GetRuntime で HTTP 404 (不在) を確認しました"
		} else {
			rep.Steps[1].Status = "fail"
			rep.Steps[1].Detail = Tf("API 削除後の不在確認に失敗しました: %v", lastErr)
		}
	}
	rep.Steps[1].At = time.Now()
	logMsg("[チェック 2/3 %s] %s", strings.ToUpper(rep.Steps[1].Status), rep.Steps[1].Detail)
	emitTermUpdate(rep, onUpdate)

	// ---- チェック 3/3: ListRuntimes 全一覧不在 & 旧プロキシ疎通断絶確認 ----
	rep.Steps[2].Status = "running"
	rep.Steps[2].At = time.Now()
	emitTermUpdate(rep, onUpdate)

	if client == nil || rn == "" {
		rep.Steps[2].Status = "fail"
		rep.Steps[2].Detail = "Colab API クライアントまたはランタイム ID が不足しています"
	} else {
		_ = client.sleepCtx(ctx, client.waitInterval())
		listCleared := false
		var listErr error
		for attempt := 1; attempt <= 3; attempt++ {
			rts, lerr := client.ListRuntimes(ctx)
			if lerr != nil {
				listErr = lerr
				logMsg("[チェック 3/3] ListRuntimes 試行 %d/3 エラー: %v", attempt, lerr)
				_ = client.sleepCtx(ctx, client.waitInterval())
				continue
			}
			found := false
			for _, rt := range rts {
				if normalizeRuntimeName(rt.Name) == rn {
					found = true
					break
				}
			}
			if !found {
				listCleared = true
				break
			}
			listErr = Te("ListRuntimes の一覧に %s がまだ残存しています", rn)
			logMsg("[チェック 3/3] 残存検知 (%d/3) のため再削除します: %s", attempt, rn)
			_ = client.DeleteRuntime(ctx, rn)
			_ = client.sleepCtx(ctx, client.waitInterval())
		}

		proxyDown := true
		proxyMsg := ""
		if conn.URL != "" {
			pctx, pc := context.WithTimeout(ctx, 5*time.Second)
			pj := &JupyterClient{BaseURL: conn.URL, Token: conn.Token, HTTP: &http.Client{Timeout: 5 * time.Second}}
			code, perr := pj.CheckStatus(pctx)
			pc()
			if perr == nil && code == http.StatusOK {
				proxyDown = false
				proxyMsg = "旧プロキシ URL がまだ HTTP 200 を返しています"
			} else {
				proxyMsg = "旧プロキシ疎通断絶を確認"
			}
		} else {
			proxyMsg = "旧プロキシ URL なし"
		}

		if listCleared && proxyDown {
			rep.Steps[2].Status = "ok"
			rep.Steps[2].Detail = Tf("ListRuntimes 一覧に不在・%s", proxyMsg)
		} else if !listCleared {
			rep.Steps[2].Status = "fail"
			rep.Steps[2].Detail = Tf("ListRuntimes 確認失敗: %v", listErr)
		} else {
			rep.Steps[2].Status = "fail"
			rep.Steps[2].Detail = proxyMsg
		}
	}
	rep.Steps[2].At = time.Now()
	logMsg("[チェック 3/3 %s] %s", strings.ToUpper(rep.Steps[2].Status), rep.Steps[2].Detail)

	rep.FinishedAt = time.Now()
	rep.AllOK = rep.Steps[0].Status == "ok" && rep.Steps[1].Status == "ok" && rep.Steps[2].Status == "ok"
	if rep.AllOK {
		logMsg("Colab 3重終了チェック すべて合格しました (%s)", rn)
	} else {
		logMsg("エラー: Colab 3重終了チェックで未確認の項目があります (%s)。手動終了を確認してください", rn)
	}
	emitTermUpdate(rep, onUpdate)
	return rep
}
