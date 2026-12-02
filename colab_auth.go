package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	colabOAuthAuthURL  = "https://accounts.google.com/o/oauth2/v2/auth"
	colabOAuthTokenURL = "https://oauth2.googleapis.com/token"
	colabOAuthScope    = "https://www.googleapis.com/auth/colaboratory"
)

// テスト時に保存先を差し替えるためのフック（通常時は空）
var colabAppDirOverride string

func colabAppDir() string {
	if colabAppDirOverride != "" {
		return colabAppDirOverride
	}
	d := os.Getenv("APPDATA")
	if d == "" {
		d = toolDir()
	}
	return filepath.Join(d, "LoRAStudio")
}

func colabAuthPath() string {
	return filepath.Join(colabAppDir(), "colab_auth.json")
}

// ColabAuthStore: OAuth クライアント情報・トークン・任意 HF トークンの専用保存構造体
// （project.json / settings.ini には一切含めない）
type ColabAuthStore struct {
	ClientID     string    `json:"client_id"`
	ClientSecret string    `json:"client_secret"`
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	Expiry       time.Time `json:"expiry"`
	HFToken      string    `json:"hf_token,omitempty"`
}

func LoadColabAuth() (ColabAuthStore, error) {
	var st ColabAuthStore
	err := readJSONFile(colabAuthPath(), &st)
	if os.IsNotExist(err) {
		return st, nil
	}
	return st, err
}

var colabAuthFileMu sync.Mutex

func SaveColabAuth(st ColabAuthStore) error {
	p := colabAuthPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	colabAuthFileMu.Lock() // 同時の保存で、一時ファイルの名前が衝突しないように
	defer colabAuthFileMu.Unlock()
	tf, err := os.CreateTemp(filepath.Dir(p), "auth-*.tmp")
	if err != nil {
		return err
	}
	tmp := tf.Name()
	if _, err := tf.Write(b); err != nil {
		tf.Close()
		os.Remove(tmp)
		return err
	}
	if err := tf.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

func ClearColabTokens() error {
	st, err := LoadColabAuth()
	if err != nil {
		st = ColabAuthStore{}
	}
	st.AccessToken = ""
	st.RefreshToken = ""
	st.Expiry = time.Time{}
	return SaveColabAuth(st)
}

// ImportGoogleClientSecretJSON: Google Cloud Console でダウンロードした client_secret JSON から ID / Secret を取り出す
func ImportGoogleClientSecretJSON(path string) (clientID, clientSecret string, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	type cred struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
	}
	var root struct {
		Installed    *cred  `json:"installed"`
		Web          *cred  `json:"web"`
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
	}
	if err := json.Unmarshal(b, &root); err != nil {
		return "", "", Te("JSON を解釈できません: %v", err)
	}
	switch {
	case root.Installed != nil && root.Installed.ClientID != "":
		clientID, clientSecret = strings.TrimSpace(root.Installed.ClientID), strings.TrimSpace(root.Installed.ClientSecret)
	case root.Web != nil && root.Web.ClientID != "":
		clientID, clientSecret = strings.TrimSpace(root.Web.ClientID), strings.TrimSpace(root.Web.ClientSecret)
	default:
		clientID, clientSecret = strings.TrimSpace(root.ClientID), strings.TrimSpace(root.ClientSecret)
	}
	if clientID == "" {
		return "", "", Te("client_id が見つかりません（Google Cloud の OAuth クライアント JSON を選んでください）")
	}
	return clientID, clientSecret, nil
}

// ColabAuthenticator: OAuth 2.0 / gcloud ADC のアクセストークンを供給する
type ColabAuthenticator struct {
	Mode          string // "oauth" | "adc"
	OAuthTokenURL string
	HTTP          *http.Client

	mu        sync.Mutex
	refreshMu sync.Mutex // トークンの更新（通信を含む）を 1 つずつにする。mu は短い読み書きだけに使う
	adcToken  string
	adcExpiry time.Time
}

func (a *ColabAuthenticator) tokenEndpoint() string {
	if a != nil && a.OAuthTokenURL != "" {
		return a.OAuthTokenURL
	}
	return colabOAuthTokenURL
}

func (a *ColabAuthenticator) httpClient() *http.Client {
	if a != nil && a.HTTP != nil {
		return a.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func (a *ColabAuthenticator) Token(ctx context.Context) (string, error) {
	a.mu.Lock()
	mode := a.Mode
	a.mu.Unlock()
	if mode == "adc" {
		return a.tokenADC(ctx)
	}
	return a.tokenOAuth(ctx)
}

func (a *ColabAuthenticator) SetMode(mode string) {
	a.mu.Lock()
	if mode != "adc" {
		mode = "oauth"
	}
	a.Mode = mode
	a.mu.Unlock()
}

func (a *ColabAuthenticator) tokenADC(ctx context.Context) (string, error) {
	a.mu.Lock()
	if a.adcToken != "" && a.adcExpiry.After(time.Now().Add(2*time.Minute)) {
		tok := a.adcToken
		a.mu.Unlock()
		return tok, nil
	}
	a.mu.Unlock()

	cmd := exec.CommandContext(ctx, "gcloud", "auth", "application-default", "print-access-token")
	hideWindow(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr // 警告（標準エラー）が、トークンに混ざらないように分ける
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(string(out))
		}
		if msg == "" {
			msg = err.Error()
		}
		return "", Te("gcloud ADC からトークンを取得できません（事前に `gcloud auth application-default login` を実行するか、OAuth 2.0 ログインを使ってください）: %s", msg)
	}
	tok := ""
	for _, ln := range strings.Split(string(out), "\n") { // 最後の空でない行がトークン
		if l := strings.TrimSpace(ln); l != "" {
			tok = l
		}
	}
	if tok == "" {
		return "", Te("gcloud ADC が空のトークンを返しました")
	}
	a.mu.Lock()
	a.adcToken = tok
	a.adcExpiry = time.Now().Add(45 * time.Minute)
	a.mu.Unlock()
	return tok, nil
}

func (a *ColabAuthenticator) tokenOAuth(ctx context.Context) (string, error) {
	a.refreshMu.Lock()
	defer a.refreshMu.Unlock()

	st, err := LoadColabAuth()
	if err != nil {
		return "", Te("認証設定を読み込めません: %v", err)
	}
	if st.AccessToken != "" && st.Expiry.After(time.Now().Add(2*time.Minute)) {
		return st.AccessToken, nil
	}
	if st.RefreshToken == "" || st.ClientID == "" {
		return "", Te("Google Colab に未ログインです。「Colab・ログ」画面で Google ログインを行ってください")
	}
	if err := refreshOAuthToken(ctx, a.httpClient(), a.tokenEndpoint(), &st); err != nil {
		return "", err
	}
	if err := SaveColabAuth(st); err != nil {
		return "", Te("更新した認証トークンの保存に失敗しました: %v", err)
	}
	return st.AccessToken, nil
}

func (a *ColabAuthenticator) SecretsForMask() []string {
	var out []string
	if st, err := LoadColabAuth(); err == nil {
		for _, v := range []string{st.ClientSecret, st.AccessToken, st.RefreshToken, st.HFToken} {
			if v != "" {
				out = append(out, v)
			}
		}
	}
	a.mu.Lock()
	if a.adcToken != "" {
		out = append(out, a.adcToken)
	}
	a.mu.Unlock()
	return out
}

type oauthTokenResp struct {
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	ExpiresIn        int    `json:"expires_in"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

func exchangeTokenForm(ctx context.Context, hc *http.Client, tokenURL string, form url.Values) (oauthTokenResp, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return oauthTokenResp{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := hc.Do(req)
	if err != nil {
		return oauthTokenResp{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return oauthTokenResp{}, err
	}
	var tr oauthTokenResp
	_ = json.Unmarshal(body, &tr)
	if resp.StatusCode != 200 || tr.Error != "" || tr.AccessToken == "" {
		desc := tr.ErrorDescription
		if desc == "" {
			desc = tr.Error
		}
		if desc == "" {
			desc = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return tr, Te("OAuth トークン取得に失敗しました: %s", desc)
	}
	return tr, nil
}

func refreshOAuthToken(ctx context.Context, hc *http.Client, tokenURL string, st *ColabAuthStore) error {
	form := url.Values{
		"client_id":     {st.ClientID},
		"refresh_token": {st.RefreshToken},
		"grant_type":    {"refresh_token"},
	}
	if st.ClientSecret != "" {
		form.Set("client_secret", st.ClientSecret)
	}
	tr, err := exchangeTokenForm(ctx, hc, tokenURL, form)
	if err != nil {
		return err
	}
	st.AccessToken = tr.AccessToken
	if tr.RefreshToken != "" {
		st.RefreshToken = tr.RefreshToken
	}
	exp := tr.ExpiresIn
	if exp <= 0 {
		exp = 3600
	}
	st.Expiry = time.Now().Add(time.Duration(exp) * time.Second)
	return nil
}

func randBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, nil
}

func openAuthURLInBrowser(u string) error {
	if !strings.HasPrefix(u, colabOAuthAuthURL+"?") {
		return Te("不正な認可 URL のためブラウザ起動を中止しました")
	}
	return openURLInBrowser(u)
}

// OAuthLoginHooks: OAuth ブラウザログイン時の状態通知・手動入力・ログ出力フック
type OAuthLoginHooks struct {
	OpenBrowser  func(string) error
	OnAuthURL    func(authURL, redirectURI string)
	ManualCodeCh <-chan string
	Logf         func(string, ...any)
}

// ParseOAuthManualInput: 手動で貼り付けられたコールバック URL または認可コードを解析する
func ParseOAuthManualInput(input, expectedState string) (string, error) {
	s := strings.TrimSpace(input)
	if s == "" {
		return "", Te("認可コードまたはコールバック URL が空です")
	}
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		u, err := url.Parse(s)
		if err != nil {
			return "", Te("URL の形式が不正です: %v", err)
		}
		q := u.Query()
		if e := q.Get("error"); e != "" {
			return "", Te("Google ログインエラー: %s", e)
		}
		if st := q.Get("state"); st != "" && expectedState != "" && st != expectedState {
			return "", Te("OAuth state が一致しませんでした")
		}
		code := strings.TrimSpace(q.Get("code"))
		if code == "" {
			return "", Te("コールバック URL に code パラメータが見つかりません")
		}
		return code, nil
	}
	for _, r := range s {
		if r <= 0x20 || r == 0x7f {
			return "", Te("認可コードの形式が不正です（スペースや改行を含まないでください）")
		}
	}
	return s, nil
}

// StartOAuthBrowserLogin: ループバック HTTP + PKCE でブラウザログインし、トークンを保存する
func StartOAuthBrowserLogin(ctx context.Context, clientID, clientSecret, tokenURL string, openBrowser func(string) error) (ColabAuthStore, error) {
	return StartOAuthBrowserLoginWithHooks(ctx, clientID, clientSecret, tokenURL, OAuthLoginHooks{
		OpenBrowser: openBrowser,
	})
}

// StartOAuthBrowserLoginWithHooks: UI/ログ通知・手動フォールバック付き OAuth PKCE ログイン
func StartOAuthBrowserLoginWithHooks(ctx context.Context, clientID, clientSecret, tokenURL string, hooks OAuthLoginHooks) (ColabAuthStore, error) {
	clientID = strings.TrimSpace(clientID)
	clientSecret = strings.TrimSpace(clientSecret)
	if clientID == "" {
		return ColabAuthStore{}, Te("OAuth クライアント ID が空です")
	}
	if tokenURL == "" {
		tokenURL = colabOAuthTokenURL
	}
	openBrowser := hooks.OpenBrowser
	if openBrowser == nil {
		openBrowser = openAuthURLInBrowser
	}
	logf := func(f string, a ...any) {
		if hooks.Logf != nil {
			hooks.Logf(f, a...)
		}
	}

	verBytes, err := randBytes(32)
	if err != nil {
		return ColabAuthStore{}, err
	}
	verifier := base64.RawURLEncoding.EncodeToString(verBytes)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	stBytes, err := randBytes(16)
	if err != nil {
		return ColabAuthStore{}, err
	}
	state := hex.EncodeToString(stBytes)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return ColabAuthStore{}, Te("認証コールバック用ポートを開けません: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d/callback", port)
	logf("ローカル認証コールバック待受を開始しました (127.0.0.1:%d)", port)

	type cbResult struct {
		code string
		err  error
	}
	ch := make(chan cbResult, 1)

	handleCB := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/callback" && r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		if q.Get("state") != state {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("<html><body><h3>認証エラー: state が一致しません</h3></body></html>"))
			return // 無関係なアクセスで、ログイン全体を失敗させない（正しい応答を待ち続ける）
		}
		if e := q.Get("error"); e != "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, "<html><body><h3>ログインがキャンセルまたは失敗しました: %s</h3></body></html>", e)
			select {
			case ch <- cbResult{err: Te("Google ログインエラー: %s", e)}:
			default:
			}
			return
		}
		code := q.Get("code")
		if code == "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("<html><body><h3>認可コードが空です</h3></body></html>"))
			select {
			case ch <- cbResult{err: Te("認可コードを受け取れませんでした")}:
			default:
			}
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<!DOCTYPE html><html><meta charset='utf-8'><body><h2>Google Colab 認証が完了しました</h2><p>このタブを閉じて LoRA Studio に戻ってください。</p></body></html>"))
		select {
		case ch <- cbResult{code: code}:
		default:
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/callback", handleCB)
	mux.HandleFunc("/", handleCB)

	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	q := url.Values{
		"client_id":             {clientID},
		"redirect_uri":          {redirectURI},
		"response_type":         {"code"},
		"scope":                 {colabOAuthScope},
		"state":                 {state},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"access_type":           {"offline"},
		"prompt":                {"consent"},
	}
	authURL := colabOAuthAuthURL + "?" + q.Encode()
	if !strings.HasPrefix(authURL, colabOAuthAuthURL+"?") {
		return ColabAuthStore{}, Te("認可 URL の検証に失敗しました")
	}
	if hooks.OnAuthURL != nil {
		hooks.OnAuthURL(authURL, redirectURI)
	}
	logf("ブラウザで Google 認証ページを開いています...")
	if err := openBrowser(authURL); err != nil {
		logf("警告: ブラウザの自動起動に失敗しました (%v)。画面に表示された認可 URL をコピーしてブラウザで開き、完了後の URL またはコードを貼り付けてください。", err)
	}

	waitCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()

	manualCh := hooks.ManualCodeCh
	var code string
	for code == "" {
		select {
		case res := <-ch:
			if res.err != nil {
				return ColabAuthStore{}, res.err
			}
			code = res.code
		case raw, ok := <-manualCh:
			if !ok {
				manualCh = nil
				continue
			}
			parsed, perr := ParseOAuthManualInput(raw, state)
			if perr != nil {
				logf("警告: 手動入力を解析できませんでした (%v)", perr)
				continue
			}
			code = parsed
		case <-waitCtx.Done():
			return ColabAuthStore{}, Te("Google ログインがタイムアウトまたはキャンセルされました")
		}
	}

	logf("認可コードを受信しました。アクセストークンと交換しています...")
	form := url.Values{
		"code":          {code},
		"client_id":     {clientID},
		"redirect_uri":  {redirectURI},
		"grant_type":    {"authorization_code"},
		"code_verifier": {verifier},
	}
	if clientSecret != "" {
		form.Set("client_secret", clientSecret)
	}
	hc := &http.Client{Timeout: 30 * time.Second}
	tr, err := exchangeTokenForm(ctx, hc, tokenURL, form)
	if err != nil {
		return ColabAuthStore{}, err
	}

	cur, _ := LoadColabAuth()
	cur.ClientID = clientID
	cur.ClientSecret = clientSecret
	cur.AccessToken = tr.AccessToken
	if tr.RefreshToken != "" {
		cur.RefreshToken = tr.RefreshToken
	}
	exp := tr.ExpiresIn
	if exp <= 0 {
		exp = 3600
	}
	cur.Expiry = time.Now().Add(time.Duration(exp) * time.Second)
	if err := SaveColabAuth(cur); err != nil {
		return ColabAuthStore{}, err
	}
	logf("OAuth 認証トークンを保存しました")
	return cur, nil
}

// MaskSecrets: ログ出力にトークンやシークレットが漏れないよう置換する
func MaskSecrets(s string, secrets ...string) string {
	var clean []string
	seen := map[string]bool{}
	for _, sec := range secrets {
		sec = strings.TrimSpace(sec)
		if len(sec) < 4 || seen[sec] {
			continue
		}
		seen[sec] = true
		clean = append(clean, sec)
	}
	sort.Slice(clean, func(i, j int) bool { return len(clean[i]) > len(clean[j]) })
	for _, sec := range clean {
		s = strings.ReplaceAll(s, sec, "***")
	}
	return s
}
