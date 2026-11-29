package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const colabRunnerPy = `import json
import os
import pathlib
import shutil
import signal
import subprocess
import sys
import time
import zipfile

JOB_DIR = pathlib.Path(__file__).resolve().parent
LOG_PATH = JOB_DIR / "train.log"
STATUS_PATH = JOB_DIR / "status.json"
PID_PATH = JOB_DIR / "train.pid"
STOP_FLAG = JOB_DIR / "stop.flag"
HF_TOKEN_FILE = JOB_DIR / ".hf_token"
DATASET_ZIP = JOB_DIR / "dataset.zip"
DATASET_DIR = JOB_DIR / "dataset"
OUTPUT_DIR = JOB_DIR / "output"
AI_DIR = pathlib.Path("/content/ai-toolkit")
DEPS_MARKER = AI_DIR / ".lorastudio_deps_ok"

stop_requested = False

def handle_sig(signum, frame):
    global stop_requested
    stop_requested = True

signal.signal(signal.SIGTERM, handle_sig)
signal.signal(signal.SIGINT, handle_sig)

def append_log(msg):
    ts = time.strftime("%H:%M:%S")
    line = f"[{ts}] {msg}\n".encode("utf-8", errors="replace")
    with open(LOG_PATH, "ab") as f:
        f.write(line)
        f.flush()

def write_status(phase, err="", outputs=None, code=None):
    st = {
        "phase": phase,
        "error": err,
        "outputs": outputs or [],
        "exit_code": code,
        "updated_at": time.time(),
    }
    tmp = str(STATUS_PATH) + ".tmp"
    with open(tmp, "w", encoding="utf-8") as f:
        json.dump(st, f, ensure_ascii=False)
    os.replace(tmp, STATUS_PATH)

def collect_outputs():
    out = []
    if not OUTPUT_DIR.exists():
        return out
    for p in sorted(OUTPUT_DIR.rglob("*.safetensors")):
        if p.is_file():
            out.append(p.relative_to(JOB_DIR).as_posix())
    return out

def safe_extract_zip(zip_path, dst_dir):
    dst_real = os.path.realpath(str(dst_dir))
    os.makedirs(dst_real, exist_ok=True)
    with zipfile.ZipFile(str(zip_path), "r") as zf:
        for info in zf.infolist():
            if info.is_dir():
                continue
            rel = info.filename.replace("\\", "/")
            if rel.startswith("/") or ".." in pathlib.PurePosixPath(rel).parts:
                raise RuntimeError(f"Unsafe zip entry: {info.filename}")
            target = os.path.realpath(os.path.join(dst_real, rel))
            if not (target == dst_real or target.startswith(dst_real + os.sep)):
                raise RuntimeError(f"Zip slip blocked: {info.filename}")
            os.makedirs(os.path.dirname(target), exist_ok=True)
            with zf.open(info, "r") as src, open(target, "wb") as dst:
                shutil.copyfileobj(src, dst)

def run_logged(cmd, cwd=None, env=None):
    with open(LOG_PATH, "ab") as lf:
        p = subprocess.Popen(cmd, cwd=cwd, env=env, stdout=lf, stderr=subprocess.STDOUT)
        while p.poll() is None:
            if STOP_FLAG.exists() or stop_requested:
                p.terminate()
                try:
                    p.wait(timeout=5)
                except Exception:
                    p.kill()
                raise InterruptedError("Stopped by user")
            time.sleep(1)
        if p.returncode != 0:
            raise RuntimeError(f"Command failed ({p.returncode}): {' '.join(cmd)}")

def expand_requirements(req_path, skip_pkgs, seen=None):
    if seen is None:
        seen = set()
    rp = req_path.resolve()
    if rp in seen or not rp.exists():
        return []
    seen.add(rp)
    out = []
    for raw in rp.read_text(encoding="utf-8", errors="ignore").splitlines():
        s = raw.strip()
        if not s or s.startswith("#"):
            continue
        if s.startswith("-r ") or s.startswith("--requirement "):
            sub = s.split(None, 1)[1].strip()
            out.extend(expand_requirements(rp.parent / sub, skip_pkgs, seen))
            continue
        pkg = s.split("==")[0].split(">=")[0].split("<=")[0].split("~=")[0].split("[")[0].strip().lower()
        if pkg in skip_pkgs:
            continue
        out.append(s)
    return out

def setup_ai_toolkit(env):
    write_status("installing")
    if not (AI_DIR / "run.py").exists():
        append_log("Cloning ostris/ai-toolkit into /content/ai-toolkit ...")
        run_logged(["git", "clone", "--depth", "1", "https://github.com/ostris/ai-toolkit.git", str(AI_DIR)], env=env)
    if not DEPS_MARKER.exists():
        req_src = AI_DIR / "requirements.txt"
        req_flt = JOB_DIR / "requirements_colab.txt"
        skip_torch = {"torch", "torchvision", "torchaudio", "xformers"}
        lines = expand_requirements(req_src, skip_torch)
        req_flt.write_text("\n".join(lines) + "\n", encoding="utf-8")
        append_log(f"Installing ai-toolkit dependencies ({len(lines)} packages, preserving Colab CUDA PyTorch)...")
        try:
            if lines:
                run_logged([sys.executable, "-m", "pip", "install", "-q", "--no-input", "-r", str(req_flt)], cwd=str(AI_DIR), env=env)
        except RuntimeError as e:
            append_log(f"Full requirements install failed ({e}); retrying without optional UI/media packages...")
            skip_opt = skip_torch | {"gradio", "fastapi", "uvicorn", "torchcodec", "av", "librosa", "mutagen"}
            lines2 = expand_requirements(req_src, skip_opt)
            req_flt.write_text("\n".join(lines2) + "\n", encoding="utf-8")
            run_logged([sys.executable, "-m", "pip", "install", "-q", "--no-input", "-r", str(req_flt)], cwd=str(AI_DIR), env=env)
        DEPS_MARKER.write_text("ok\n", encoding="utf-8")

def main():
    try:
        write_status("preparing")
        append_log("LoRA Studio Colab runner started.")
        env = os.environ.copy()
        env["PYTHONUNBUFFERED"] = "1"
        env["PYTHONUTF8"] = "1"
        env["HF_HUB_ENABLE_HF_TRANSFER"] = "1"
        if HF_TOKEN_FILE.exists():
            tok = HF_TOKEN_FILE.read_text(encoding="utf-8").strip()
            try:
                HF_TOKEN_FILE.unlink()
            except Exception:
                pass
            if tok:
                env["HF_TOKEN"] = tok
                env["HUGGING_FACE_HUB_TOKEN"] = tok

        try:
            gpu_info = subprocess.check_output(["nvidia-smi", "--query-gpu=name,memory.total", "--format=csv,noheader"], text=True).strip()
            append_log(f"GPU: {gpu_info}")
        except Exception:
            append_log("GPU: nvidia-smi unavailable (CPU runtime or restricted).")

        if DATASET_DIR.exists():
            shutil.rmtree(DATASET_DIR, ignore_errors=True)
        safe_extract_zip(DATASET_ZIP, DATASET_DIR)
        file_cnt = sum(1 for p in DATASET_DIR.rglob("*") if p.is_file())
        append_log(f"Dataset extracted: {file_cnt} files.")

        OUTPUT_DIR.mkdir(parents=True, exist_ok=True)
        raw_yaml = (JOB_DIR / "train.yaml").read_text(encoding="utf-8")
        run_yaml_txt = raw_yaml.replace("__LORASTUDIO_DATASET__", str(DATASET_DIR)).replace("__LORASTUDIO_OUTPUT__", str(OUTPUT_DIR))
        run_yaml = JOB_DIR / "run_train.yaml"
        run_yaml.write_text(run_yaml_txt, encoding="utf-8")

        setup_ai_toolkit(env)
        if STOP_FLAG.exists() or stop_requested:
            write_status("stopped", outputs=collect_outputs(), code=0)
            append_log("Stopped before training started.")
            return

        write_status("training")
        append_log("Starting ai-toolkit training...")
        with open(LOG_PATH, "ab") as lf:
            proc = subprocess.Popen(
                [sys.executable, "-u", str(AI_DIR / "run.py"), str(run_yaml)],
                cwd=str(AI_DIR),
                env=env,
                stdout=lf,
                stderr=subprocess.STDOUT,
                start_new_session=True,
            )
            PID_PATH.write_text(str(proc.pid), encoding="utf-8")
            while proc.poll() is None:
                if STOP_FLAG.exists() or stop_requested:
                    append_log("Stop signal detected. Terminating training process...")
                    try:
                        os.killpg(os.getpgid(proc.pid), signal.SIGTERM)
                    except Exception:
                        proc.terminate()
                    for _ in range(15):
                        if proc.poll() is not None:
                            break
                        time.sleep(1)
                    if proc.poll() is None:
                        try:
                            os.killpg(os.getpgid(proc.pid), signal.SIGKILL)
                        except Exception:
                            proc.kill()
                        proc.wait(timeout=5)
                    outs = collect_outputs()
                    write_status("stopped", outputs=outs, code=proc.returncode)
                    append_log(f"Training stopped. Saved safetensors: {len(outs)}")
                    return
                time.sleep(2)

            rc = proc.returncode
        outs = collect_outputs()
        if rc == 0:
            write_status("done", outputs=outs, code=0)
            append_log(f"Training completed. Saved safetensors: {len(outs)}")
        else:
            write_status("error", err=f"ai-toolkit exited with code {rc}", outputs=outs, code=rc)
            append_log(f"Training failed with exit code {rc}.")
    except InterruptedError:
        outs = collect_outputs()
        write_status("stopped", outputs=outs, code=0)
        append_log("Stopped by user during setup.")
    except Exception as e:
        outs = collect_outputs()
        write_status("error", err=str(e), outputs=outs, code=1)
        append_log(f"Runner error: {e}")

if __name__ == "__main__":
    main()
`

func colabActivePath() string {
	return filepath.Join(colabAppDir(), "colab_active.json")
}

func colabGlobalLogPath() string {
	return filepath.Join(colabAppDir(), "colab.log")
}

// ColabActiveRecord: アプリ再起動後も未終了ランタイムを把握・手動終了できるようにする永続記録
type ColabActiveRecord struct {
	RuntimeName string           `json:"runtime_name"`
	Conn        ColabConnInfo    `json:"conn"`
	ProjectDir  string           `json:"project_dir"`
	JobName     string           `json:"job_name"`
	GPU         string           `json:"gpu"`
	Shape       string           `json:"shape"`
	StartedAt   time.Time        `json:"started_at"`
	Phase       string           `json:"phase"`
	LastTerm    *ColabTermReport `json:"last_term,omitempty"`
}

func loadColabActiveRecord() (*ColabActiveRecord, error) {
	var rec ColabActiveRecord
	err := readJSONFile(colabActivePath(), &rec)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if rec.RuntimeName == "" && rec.LastTerm == nil {
		return nil, nil
	}
	return &rec, nil
}

func saveColabActiveRecord(rec *ColabActiveRecord) error {
	p := colabActivePath()
	if rec == nil {
		err := os.Remove(p)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func zipDatasetDir(srcDir, dstZip string) (int, error) {
	ents, err := os.ReadDir(srcDir)
	if err != nil {
		return 0, err
	}
	f, err := os.Create(dstZip)
	if err != nil {
		return 0, err
	}
	zw := zip.NewWriter(f)
	count := 0
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		ext := strings.ToLower(filepath.Ext(name))
		switch ext {
		case ".png", ".jpg", ".jpeg", ".webp", ".txt":
		default:
			continue
		}
		full := filepath.Join(srcDir, name)
		src, err := os.Open(full)
		if err != nil {
			zw.Close()
			f.Close()
			_ = os.Remove(dstZip)
			return 0, err
		}
		w, err := zw.Create(filepath.ToSlash(name))
		if err != nil {
			src.Close()
			zw.Close()
			f.Close()
			_ = os.Remove(dstZip)
			return 0, err
		}
		_, err = io.Copy(w, src)
		src.Close()
		if err != nil {
			zw.Close()
			f.Close()
			_ = os.Remove(dstZip)
			return 0, err
		}
		count++
	}
	if err := zw.Close(); err != nil {
		f.Close()
		_ = os.Remove(dstZip)
		return 0, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(dstZip)
		return 0, err
	}
	return count, nil
}

type colabRemoteStatus struct {
	Phase   string   `json:"phase"`
	Error   string   `json:"error"`
	Outputs []string `json:"outputs"`
	Code    *int     `json:"exit_code"`
}

// ColabSnapshot: UI 描画用にロック下で複製される状態スナップショット
type ColabSnapshot struct {
	Running         bool
	Terminating     bool
	JobName         string
	Stage           int
	Phase           string
	RuntimeName     string
	GPU             string
	Shape           string
	ConnExpireAt    time.Time
	StartedAt       time.Time
	Err             string
	Msg             string
	Subscription    string
	Specs           []ColabRuntimeSpec
	RemoteRuntimes  []ColabRuntime
	LastTerm        *ColabTermReport
	UnverifiedAlert bool
	JobLogPath      string
}

// ColabManager: Google Colab での LoRA 学習・ログ監視・3重終了チェック・手動終了を統合管理する
type ColabManager struct {
	Auth         *ColabAuthenticator
	ColabBaseURL string
	ColabHTTP    *http.Client
	RetryWait    time.Duration
	PollInterval time.Duration

	set      *Settings
	onChange func()

	mu              sync.Mutex
	running         bool
	terminating     bool
	jobName         string
	stage           int
	phase           string
	runtimeName     string
	conn            ColabConnInfo
	gpu             string
	shape           string
	startedAt       time.Time
	errMsg          string
	infoMsg         string
	subscription    string
	specs           []ColabRuntimeSpec
	remoteRuntimes  []ColabRuntime
	lastTerm        *ColabTermReport
	unverifiedAlert bool
	activeWS        *Workspace
	jobLogPath      string

	cancelFn       context.CancelFunc
	stopRequested  bool
	forceStop      bool
	activeProxyTok string

	logs []string
}

func NewColabManager(set *Settings, onChange func()) *ColabManager {
	mode := "oauth"
	if set != nil && set.ColabAuthMode == "adc" {
		mode = "adc"
	}
	m := &ColabManager{
		Auth:     &ColabAuthenticator{Mode: mode},
		set:      set,
		onChange: onChange,
	}
	if rec, err := loadColabActiveRecord(); err == nil && rec != nil {
		m.runtimeName = rec.RuntimeName
		m.conn = rec.Conn
		m.gpu = rec.GPU
		m.shape = rec.Shape
		m.startedAt = rec.StartedAt
		m.phase = rec.Phase
		m.lastTerm = rec.LastTerm
		if rec.LastTerm == nil || !rec.LastTerm.AllOK {
			m.unverifiedAlert = true
			m.Logf("警告: 前回未終了または終了未確認の Colab ランタイム記録が見つかりました (%s)。「Colab・ログ」画面から状態確認・手動終了を行ってください。", rec.RuntimeName)
		}
	}
	return m
}

func (m *ColabManager) notify() {
	if m.onChange != nil {
		m.onChange()
	}
}

func (m *ColabManager) client() *ColabClient {
	mode := "oauth"
	proj := ""
	if m.set != nil {
		if m.set.ColabAuthMode == "adc" {
			mode = "adc"
		}
		proj = m.set.ColabProjectID
	}
	m.Auth.SetMode(mode)
	return &ColabClient{
		HTTP:      m.ColabHTTP,
		BaseURL:   m.ColabBaseURL,
		TokenFn:   m.Auth.Token,
		ProjectID: proj,
		RetryWait: m.RetryWait,
	}
}

func (m *ColabManager) pollInterval() time.Duration {
	if m.PollInterval > 0 {
		return m.PollInterval
	}
	return 3 * time.Second
}

func (m *ColabManager) Logf(format string, args ...any) {
	msg := Tf(format, args...)
	m.mu.Lock()
	secrets := m.Auth.SecretsForMask()
	if m.activeProxyTok != "" {
		secrets = append(secrets, m.activeProxyTok)
	}
	ws := m.activeWS
	jlog := m.jobLogPath
	m.mu.Unlock()

	safe := MaskSecrets(msg, secrets...)
	line := time.Now().Format("15:04:05 ") + safe

	m.mu.Lock()
	m.logs = append(m.logs, line)
	if len(m.logs) > 2000 {
		m.logs = m.logs[len(m.logs)-2000:]
	}
	m.mu.Unlock()

	gp := colabGlobalLogPath()
	_ = os.MkdirAll(filepath.Dir(gp), 0o755)
	if st, err := os.Stat(gp); err == nil && st.Size() > 4<<20 {
		_ = os.Rename(gp, gp+".old")
	}
	if f, err := os.OpenFile(gp, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		_, _ = f.WriteString(line + "\n")
		f.Close()
	}
	if jlog != "" {
		if f, err := os.OpenFile(jlog, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			_, _ = f.WriteString(line + "\n")
			f.Close()
		}
	}
	if ws != nil {
		ws.Logf("[Colab] %s", safe)
	}
	m.notify()
}

func (m *ColabManager) Snapshot() ColabSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	var termCopy *ColabTermReport
	if m.lastTerm != nil {
		cp := *m.lastTerm
		termCopy = &cp
	}
	return ColabSnapshot{
		Running:         m.running,
		Terminating:     m.terminating,
		JobName:         m.jobName,
		Stage:           m.stage,
		Phase:           m.phase,
		RuntimeName:     m.runtimeName,
		GPU:             m.gpu,
		Shape:           m.shape,
		ConnExpireAt:    m.conn.ExpireAt(),
		StartedAt:       m.startedAt,
		Err:             m.errMsg,
		Msg:             m.infoMsg,
		Subscription:    m.subscription,
		Specs:           append([]ColabRuntimeSpec(nil), m.specs...),
		RemoteRuntimes:  append([]ColabRuntime(nil), m.remoteRuntimes...),
		LastTerm:        termCopy,
		UnverifiedAlert: m.unverifiedAlert,
		JobLogPath:      m.jobLogPath,
	}
}

func (m *ColabManager) LogsText() string {
	m.mu.Lock()
	lines := append([]string(nil), m.logs...)
	m.mu.Unlock()
	if len(lines) == 0 {
		if s, err := readTail(colabGlobalLogPath(), 128<<10); err == nil && s != "" {
			return s
		}
		return ""
	}
	return strings.Join(lines, "\n")
}

func (m *ColabManager) IsJobRunning(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running && m.jobName == name
}

func (m *ColabManager) HasUnverifiedRuntime() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.unverifiedAlert
}

func (m *ColabManager) RefreshSpecsAndSub() {
	go func() {
		defer handlePanic()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cl := m.client()
		sub, serr := cl.GetSubscription(ctx)
		specs, rerr := cl.ListRuntimeSpecs(ctx)
		rts, lerr := cl.ListRuntimes(ctx)

		m.mu.Lock()
		if serr == nil {
			m.subscription = FormatSubscriptionTier(sub.Tier)
		}
		if rerr == nil {
			m.specs = specs
		}
		if lerr == nil {
			m.remoteRuntimes = rts
		}
		m.mu.Unlock()

		if serr != nil {
			m.Logf("サブスクリプション取得エラー: %v", serr)
		} else {
			m.Logf("Colab 接続確認 OK (%s / 利用可能スペック %d 件 / 稼働ランタイム %d 件)", FormatSubscriptionTier(sub.Tier), len(specs), len(rts))
		}
		if rerr != nil {
			m.Logf("スペック一覧取得エラー: %v", rerr)
		}
		if lerr != nil {
			m.Logf("ランタイム一覧取得エラー: %v", lerr)
		}
		m.notify()
	}()
}

func (m *ColabManager) RefreshRuntimes() {
	go func() {
		defer handlePanic()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		rts, err := m.client().ListRuntimes(ctx)
		if err != nil {
			m.Logf("稼働ランタイム一覧の取得に失敗: %v", err)
			return
		}
		m.mu.Lock()
		m.remoteRuntimes = rts
		m.mu.Unlock()
		m.Logf("稼働中の Colab ランタイム: %d 件", len(rts))
		m.notify()
	}()
}

func (m *ColabManager) StartJob(w *Workspace, name string, stage, steps int, gpu, shape string) error {
	if w == nil {
		return Te("プロジェクトが開かれていません")
	}
	m.mu.Lock()
	if m.running {
		cur := m.jobName
		m.mu.Unlock()
		return Te("別の Colab 学習ジョブが実行中です (%s)", cur)
	}
	m.mu.Unlock()

	// 認証トークンが取得できるか先に確認（未ログインで準備処理を始めない）
	authCtx, authCancel := context.WithTimeout(context.Background(), 20*time.Second)
	_, err := m.client().TokenFn(authCtx)
	authCancel()
	if err != nil {
		return err
	}

	files := collectTrainFiles(w, stage)
	if err := w.ValidateDataset(files); err != nil {
		return err
	}
	if old, err := w.ArchiveOldOutput(name); err != nil {
		return err
	} else if old != "" {
		w.Logf("以前の学習の出力を、別の名前に移しました: %s", filepath.Base(old))
	}

	dsDir, n, err := w.BuildDataset(stage, files)
	if err != nil {
		return err
	}
	zipPath := w.path("logs", name+"_dataset.zip")
	if _, err := zipDatasetDir(dsDir, zipPath); err != nil {
		return Te("データセット ZIP 作成に失敗: %v", err)
	}

	yml := w.TrainYAMLFor(name, "__LORASTUDIO_DATASET__", "__LORASTUDIO_OUTPUT__", steps, true, gpu)
	if err := os.WriteFile(w.path("logs", name+".yaml"), []byte(yml), 0o644); err != nil {
		_ = os.Remove(zipPath)
		return err
	}
	trainLogPath := w.path("logs", "train_"+name+".log")
	if err := os.WriteFile(trainLogPath, nil, 0o644); err != nil {
		_ = os.Remove(zipPath)
		return err
	}
	colabLogPath := w.path("logs", "colab_"+name+".log")
	_ = os.WriteFile(colabLogPath, nil, 0o644)

	ctx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	m.running = true
	m.terminating = false
	m.jobName = name
	m.stage = stage
	m.phase = "creating_runtime"
	m.runtimeName = ""
	m.conn = ColabConnInfo{}
	m.gpu = gpu
	m.shape = shape
	m.startedAt = time.Now()
	m.errMsg = ""
	m.infoMsg = ""
	m.lastTerm = nil
	m.unverifiedAlert = false
	m.activeWS = w
	m.jobLogPath = colabLogPath
	m.cancelFn = cancel
	m.stopRequested = false
	m.forceStop = false
	m.activeProxyTok = ""
	m.mu.Unlock()

	m.Logf("Colab 学習を開始します: %s (モデル: %s / 画像 %d 枚 / %d ステップ / GPU: %s %s)", name, w.P.Train.BaseModel, n, steps, gpu, shape)

	go func() {
		defer handlePanic()
		defer os.Remove(zipPath)
		m.runJob(ctx, cancel, w, name, stage, steps, gpu, shape, zipPath, yml, trainLogPath)
	}()
	return nil
}

func collectTrainFiles(w *Workspace, stage int) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for _, im := range w.S.Images {
		if im.Status != StAccepted || im.Caption == "" {
			continue
		}
		if stage == 1 && im.Stage != 1 {
			continue
		}
		if p := w.relPath(im.Rel); p != "" {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func (m *ColabManager) setPhase(phase, info string) {
	m.mu.Lock()
	m.phase = phase
	if info != "" {
		m.infoMsg = info
	}
	m.mu.Unlock()
	m.notify()
}

func (m *ColabManager) runJob(
	ctx context.Context,
	cancel context.CancelFunc,
	w *Workspace,
	name string,
	stage, steps int,
	gpu, shape, zipPath, yml, trainLogPath string,
) {
	defer cancel()
	cl := m.client()

	var rt ColabRuntime
	var created bool
	var termDone bool
	termReason := "学習完了"

	// いかなる異常終了・パニック・キャンセルでも必ず 3重終了チェックを実行する
	defer func() {
		if r := recover(); r != nil {
			logCrash(r)
			m.mu.Lock()
			m.errMsg = Tf("内部エラーが発生しました: %v", r)
			m.mu.Unlock()
			termReason = "異常終了後クリーンアップ"
		}
		if created && !termDone && rt.Name != "" {
			m.finalizeRuntime(cl, rt.Name, m.currentConn(rt.ConnectionInfo), w, name, gpu, shape, termReason)
		}
		m.mu.Lock()
		m.running = false
		m.cancelFn = nil
		m.activeProxyTok = ""
		m.mu.Unlock()
		m.notify()
	}()

	// 1. ランタイム作成
	spec := RuntimeSpecFromSelection(gpu, shape)
	m.Logf("Colab ランタイムを要求しています (%s / %s / %s)...", spec.Variant, spec.Accelerator, spec.Shape)
	var err error
	rt, err = cl.CreateRuntime(ctx, spec, "")
	if err != nil {
		m.mu.Lock()
		m.phase = "error"
		m.errMsg = err.Error()
		m.mu.Unlock()
		m.Logf("エラー: ランタイムの作成に失敗しました: %v", err)
		termReason = "ランタイム作成失敗"
		return
	}
	created = true
	m.mu.Lock()
	m.runtimeName = rt.Name
	m.conn = rt.ConnectionInfo
	m.activeProxyTok = rt.ConnectionInfo.Token
	m.phase = "uploading"
	m.mu.Unlock()
	_ = saveColabActiveRecord(&ColabActiveRecord{
		RuntimeName: rt.Name,
		Conn:        rt.ConnectionInfo,
		ProjectDir:  w.Dir,
		JobName:     name,
		GPU:         gpu,
		Shape:       shape,
		StartedAt:   m.startedAt,
		Phase:       "uploading",
	})
	m.Logf("Colab ランタイムを確保しました: %s", rt.Name)

	jc := &JupyterClient{BaseURL: rt.ConnectionInfo.URL, Token: rt.ConnectionInfo.Token, HTTP: m.ColabHTTP}

	// 2. データセット・設定・ランナーアップロード
	m.setPhase("uploading", "データセットと設定を転送中...")
	if err := jc.CreateDir(ctx, "lorastudio_job"); err != nil {
		m.failJob(&termReason, "作業フォルダ作成失敗: %v", err)
		return
	}
	_ = jc.CreateDir(ctx, "lorastudio_job/output")
	if err := jc.UploadText(ctx, "lorastudio_job/train.yaml", yml); err != nil {
		m.failJob(&termReason, "train.yaml アップロード失敗: %v", err)
		return
	}
	if err := jc.UploadText(ctx, "lorastudio_job/runner.py", colabRunnerPy); err != nil {
		m.failJob(&termReason, "runner.py アップロード失敗: %v", err)
		return
	}
	if st, serr := LoadColabAuth(); serr == nil && strings.TrimSpace(st.HFToken) != "" {
		if err := jc.UploadText(ctx, "lorastudio_job/.hf_token", strings.TrimSpace(st.HFToken)); err != nil {
			m.failJob(&termReason, "HF トークン配置失敗: %v", err)
			return
		}
	}
	lastLogPct := -10
	if err := jc.UploadFileChunked(ctx, "lorastudio_job/dataset.zip", zipPath, func(sent, total int64) {
		if total <= 0 {
			return
		}
		pct := int(sent * 100 / total)
		if pct >= lastLogPct+25 || sent == total {
			lastLogPct = pct
			m.Logf("データセット転送: %d%% (%d / %d KB)", pct, sent/1024, total/1024)
		}
	}); err != nil {
		m.failJob(&termReason, "dataset.zip アップロード失敗: %v", err)
		return
	}

	// 3. カーネル経由で runner.py を非同期バックグラウンド起動
	m.setPhase("starting", "Colab 上で学習ランナーを起動中...")
	k, err := jc.StartKernel(ctx)
	if err != nil {
		m.failJob(&termReason, "Jupyter カーネル起動失敗: %v", err)
		return
	}
	bootPy := `import os, subprocess, sys, pathlib
p = pathlib.Path("/content/lorastudio_job/runner.py")
if not p.exists():
    p = pathlib.Path("lorastudio_job/runner.py")
subprocess.Popen([sys.executable, "-u", str(p)], cwd=str(p.parent), start_new_session=True)
print("RUNNER_LAUNCHED")`
	if out, err := jc.ExecKernelCode(ctx, k.ID, bootPy); err != nil {
		m.failJob(&termReason, "ランナー起動コマンド失敗: %v", err)
		return
	} else if !strings.Contains(out, "RUNNER_LAUNCHED") {
		m.Logf("ランナー起動応答: %s", strings.TrimSpace(out))
	}
	_ = jc.DeleteKernel(ctx, k.ID)

	w.S.Stage = Tf("train%d", stage)
	_ = w.Save()
	m.setPhase("preparing", "Colab 上で環境準備・学習を開始しています...")
	m.Logf("Colab 学習ランナーを起動しました（ログを自動監視します）")

	// 4. ログ差分＆ステータス監視ループ
	var logOffset int64
	var tailCarry string
	var remoteOutputs []string
	var remoteErr string
	var stopFlagSent bool
	var stopSentAt time.Time

	for {
		m.mu.Lock()
		wantStop := m.stopRequested
		wantForce := m.forceStop
		curConn := m.conn
		m.mu.Unlock()

		if wantForce {
			termReason = "手動強制終了"
			m.Logf("即時強制終了が要求されたため、監視を打ち切り終了処理へ進みます")
			break
		}
		if wantStop && !stopFlagSent {
			stopFlagSent = true
			stopSentAt = time.Now()
			m.Logf("手動終了要求を受信: Colab 側へ stop.flag を送信しています...")
			_ = jc.UploadText(ctx, "lorastudio_job/stop.flag", "stop\n")
		}
		if stopFlagSent && time.Since(stopSentAt) > 25*time.Second {
			termReason = "手動終了（タイムアウト後に強制終了）"
			m.Logf("Colab 側プロセス停止応答が時間切れとなったため、API 終了処理へ進みます")
			break
		}

		// トークン失効 10 分前に自動リフレッシュ
		if exp := curConn.ExpireAt(); !exp.IsZero() && time.Until(exp) < 10*time.Minute {
			if nrt, rerr := cl.GetRuntime(ctx, rt.Name); rerr == nil && nrt.ConnectionInfo.Token != "" {
				curConn = nrt.ConnectionInfo
				jc.BaseURL, jc.Token = curConn.URL, curConn.Token
				m.mu.Lock()
				m.conn = curConn
				m.activeProxyTok = curConn.Token
				m.mu.Unlock()
				m.Logf("Colab プロキシトークンを更新しました")
			}
		}

		// ログ差分取得
		chunk, nextOff, reset, lerr := jc.ReadFileRange(ctx, "lorastudio_job/train.log", logOffset)
		if lerr != nil {
			if isTokenAuthErr(lerr) {
				if nrt, rerr := cl.GetRuntime(ctx, rt.Name); rerr == nil && nrt.ConnectionInfo.Token != "" {
					curConn = nrt.ConnectionInfo
					jc.BaseURL, jc.Token = curConn.URL, curConn.Token
					m.mu.Lock()
					m.conn = curConn
					m.activeProxyTok = curConn.Token
					m.mu.Unlock()
				}
			}
		} else if reset || len(chunk) > 0 {
			if reset {
				_ = os.WriteFile(trainLogPath, chunk, 0o644)
				tailCarry = ""
			} else if len(chunk) > 0 {
				if f, ferr := os.OpenFile(trainLogPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); ferr == nil {
					_, _ = f.Write(chunk)
					f.Close()
				}
			}
			logOffset = nextOff
			tailCarry = m.emitTrainChunkLines(tailCarry + string(chunk))
		}

		// status.json 確認
		sb, _, _, serr := jc.ReadFileRange(ctx, "lorastudio_job/status.json", 0)
		if serr == nil && len(sb) > 0 {
			var st colabRemoteStatus
			if json.Unmarshal(sb, &st) == nil && st.Phase != "" {
				m.setPhase(st.Phase, "")
				remoteOutputs = st.Outputs
				remoteErr = st.Error
				if st.Phase == "done" || st.Phase == "stopped" || st.Phase == "error" {
					switch st.Phase {
					case "done":
						termReason = "学習完了"
					case "stopped":
						termReason = "手動停止（保存済み回収）"
					case "error":
						termReason = "学習エラー終了"
					}
					break
				}
			}
		}

		select {
		case <-ctx.Done():
			termReason = "キャンセル"
			goto finish
		case <-time.After(m.pollInterval()):
		}
	}

finish:
	// 最終ログを一回だけ追従回収
	if !m.isForceStopped() {
		if chunk, _, _, lerr := jc.ReadFileRange(ctx, "lorastudio_job/train.log", logOffset); lerr == nil && len(chunk) > 0 {
			if f, ferr := os.OpenFile(trainLogPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); ferr == nil {
				_, _ = f.Write(chunk)
				f.Close()
			}
			m.emitTrainChunkLines(tailCarry + string(chunk))
		}
	}

	if remoteErr != "" {
		m.mu.Lock()
		m.errMsg = remoteErr
		m.mu.Unlock()
		m.Logf("エラー: Colab 学習側でエラーが発生しました: %s", remoteErr)
	}

	// 5. 成果物（.safetensors）の回収（即時強制終了でない場合）
	if !m.isForceStopped() {
		m.downloadOutputs(ctx, jc, w, name, remoteOutputs)
	}

	// 6. 必ず 3重終了チェックを実行
	termDone = true
	m.finalizeRuntime(cl, rt.Name, m.currentConn(rt.ConnectionInfo), w, name, gpu, shape, termReason)
}

func isTokenAuthErr(err error) bool {
	if err == nil {
		return false
	}
	if he, ok := err.(*colabHTTPError); ok {
		return he.StatusCode == http.StatusUnauthorized || he.StatusCode == http.StatusForbidden
	}
	return false
}

func (m *ColabManager) isForceStopped() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.forceStop
}

func (m *ColabManager) currentConn(fallback ColabConnInfo) ColabConnInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.conn.URL != "" {
		return m.conn
	}
	return fallback
}

func (m *ColabManager) failJob(termReason *string, format string, args ...any) {
	msg := Tf(format, args...)
	m.mu.Lock()
	m.phase = "error"
	m.errMsg = msg
	m.mu.Unlock()
	*termReason = "エラー中断"
	m.Logf("エラー: %s", msg)
}

func (m *ColabManager) emitTrainChunkLines(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	parts := strings.Split(text, "\n")
	carry := parts[len(parts)-1]
	for _, ln := range parts[:len(parts)-1] {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		if strings.Contains(ln, "it/s") || strings.Contains(ln, "s/it") ||
			strings.Contains(ln, "GPU:") || strings.Contains(ln, "Dataset") ||
			strings.Contains(ln, "Training") || strings.Contains(ln, "Cloning") ||
			strings.Contains(ln, "Installing") || strings.Contains(ln, "Error") ||
			strings.Contains(ln, "Traceback") || strings.Contains(ln, "Saved") {
			m.Logf("[train] %s", ln)
		}
	}
	return carry
}

func (m *ColabManager) downloadOutputs(ctx context.Context, jc *JupyterClient, w *Workspace, name string, listed []string) {
	m.setPhase("downloading", "学習済み LoRA (.safetensors) をダウンロード中...")
	seen := map[string]bool{}
	var targets []string
	addTarget := func(p string) {
		p = strings.TrimLeft(filepath.ToSlash(p), "/")
		if p == "" || !strings.HasSuffix(strings.ToLower(p), ".safetensors") {
			return
		}
		if !strings.HasPrefix(p, "lorastudio_job/") {
			p = "lorastudio_job/" + p
		}
		if !seen[p] {
			seen[p] = true
			targets = append(targets, p)
		}
	}
	for _, o := range listed {
		addTarget(o)
	}
	if ents, err := jc.ListDir(ctx, "lorastudio_job/output/"+name); err == nil {
		for _, e := range ents {
			if e.Type != "directory" {
				addTarget(e.Path)
			}
		}
	}
	if len(targets) == 0 {
		m.Logf("ダウンロード対象の .safetensors はありませんでした")
		return
	}
	outDir := filepath.Join(w.path("loras", "_train"), name)
	_ = os.MkdirAll(outDir, 0o755)
	savedCount := 0
	for _, rp := range targets {
		base := filepath.Base(rp)
		if !plainFileName(base) {
			continue
		}
		dst := filepath.Join(outDir, base)
		dlCtx, dc := context.WithTimeout(context.Background(), 15*time.Minute)
		err := jc.DownloadFile(dlCtx, rp, dst)
		dc()
		if err != nil {
			m.Logf("エラー: LoRA ダウンロード失敗 (%s): %v", base, err)
			continue
		}
		savedCount++
		m.Logf("LoRA を保存しました: %s", dst)
		if pl := w.P.BlockPlan(); pl.NeedRemap && pl.Possible {
			if cf, info, cerr := w.ConvertForTarget(dst); cerr != nil {
				m.Logf("注意: 選択した生成モデル (%d ブロック) 向けの自動変換をスキップしました: %v", pl.Target, cerr)
			} else if cf != dst {
				m.Logf("利用予定の生成モデルに合わせて LoRA 構造を自動変換しました: %s", info)
			}
		}
	}
	w.invalidateCache("saved:" + name)
	if savedCount > 0 {
		m.Logf("学習成果物の回収が完了しました (%d 個)", savedCount)
		beep()
	}
}

func (m *ColabManager) finalizeRuntime(
	cl *ColabClient,
	runtimeName string,
	conn ColabConnInfo,
	w *Workspace,
	jobName, gpu, shape, reason string,
) {
	m.mu.Lock()
	m.terminating = true
	m.phase = "terminating"
	m.mu.Unlock()
	m.notify()

	termCtx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	rep := TerminateRuntimeTripleCheck(termCtx, cl, runtimeName, conn, reason, func(r ColabTermReport) {
		m.mu.Lock()
		cp := r
		m.lastTerm = &cp
		m.mu.Unlock()
		m.notify()
	}, m.Logf)

	m.mu.Lock()
	cp := rep
	m.lastTerm = &cp
	m.terminating = false
	if rep.AllOK {
		m.phase = "terminated"
		m.unverifiedAlert = false
		m.runtimeName = ""
		m.conn = ColabConnInfo{}
	} else {
		m.phase = "terminate_failed"
		m.unverifiedAlert = true
		if m.errMsg == "" {
			m.errMsg = "Colab 終了の 3重チェックに未合格の項目があります。手動終了を再実行してください"
		}
	}
	m.mu.Unlock()

	if rep.AllOK {
		_ = saveColabActiveRecord(nil)
	} else {
		projDir := ""
		if w != nil {
			projDir = w.Dir
		}
		_ = saveColabActiveRecord(&ColabActiveRecord{
			RuntimeName: runtimeName,
			Conn:        conn,
			ProjectDir:  projDir,
			JobName:     jobName,
			GPU:         gpu,
			Shape:       shape,
			StartedAt:   m.startedAt,
			Phase:       "terminate_failed",
			LastTerm:    &cp,
		})
		beep()
	}
	m.notify()
}

// ManualStopJob: 実行中の Colab ジョブを手動停止し、必ず 3重終了チェックを実行する
func (m *ColabManager) ManualStopJob(downloadSaved bool) {
	m.mu.Lock()
	running := m.running
	rt := m.runtimeName
	conn := m.conn
	if running {
		m.stopRequested = true
		if !downloadSaved {
			m.forceStop = true
		}
	}
	cancel := m.cancelFn
	m.mu.Unlock()

	if running {
		if downloadSaved {
			m.Logf("手動停止コマンド（保存済み回収後に終了）を受け付けました")
		} else {
			m.Logf("手動強制終了コマンドを受け付けました（即時終了へ移行）")
			if cancel != nil {
				cancel()
			}
		}
		m.notify()
		return
	}
	if rt != "" {
		m.ManualTerminateRuntime(rt, conn, "手動終了コマンド")
	} else {
		m.Logf("停止対象の稼働中ジョブはありません。必要なら「稼働中ランタイム一覧を取得」から終了してください")
	}
}

// ManualTerminateRuntime: 任意のランタイムへ手動終了コマンド＋3重終了チェックを実行する
func (m *ColabManager) ManualTerminateRuntime(runtimeName string, conn ColabConnInfo, reason string) {
	rn := normalizeRuntimeName(runtimeName)
	if rn == "" {
		m.Logf("エラー: 終了するランタイム ID が空です")
		return
	}
	go func() {
		defer handlePanic()
		m.mu.Lock()
		if m.terminating {
			m.mu.Unlock()
			m.Logf("別の手動終了処理が進行中です。完了までお待ちください")
			return
		}
		m.terminating = true
		m.mu.Unlock()
		m.notify()

		cl := m.client()
		m.finalizeRuntime(cl, rn, conn, m.activeWS, m.jobName, m.gpu, m.shape, reason)

		lctx, lcancel := context.WithTimeout(context.Background(), 30*time.Second)
		rts, err := cl.ListRuntimes(lctx)
		lcancel()
		if err == nil {
			m.mu.Lock()
			m.remoteRuntimes = rts
			m.mu.Unlock()
			m.notify()
		}
	}()
}

// ManualTerminateAll: アカウント上のすべての稼働ランタイムへ 3重終了チェック付き手動終了を実行する
func (m *ColabManager) ManualTerminateAll() {
	go func() {
		defer handlePanic()
		m.mu.Lock()
		if m.terminating {
			m.mu.Unlock()
			return
		}
		if m.running {
			m.stopRequested = true
			m.forceStop = true
			if m.cancelFn != nil {
				m.cancelFn()
			}
		}
		m.terminating = true
		m.mu.Unlock()
		m.notify()

		cl := m.client()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()

		rts, err := cl.ListRuntimes(ctx)
		if err != nil {
			m.mu.Lock()
			m.terminating = false
			m.errMsg = err.Error()
			m.mu.Unlock()
			m.Logf("エラー: ランタイム一覧の取得に失敗しました: %v", err)
			m.notify()
			return
		}
		m.Logf("全ランタイム手動終了を実行します（対象: %d 件）", len(rts))
		allOK := true
		var last *ColabTermReport
		for _, rt := range rts {
			rep := TerminateRuntimeTripleCheck(ctx, cl, rt.Name, rt.ConnectionInfo, "全ランタイム手動終了", func(r ColabTermReport) {
				m.mu.Lock()
				cp := r
				m.lastTerm = &cp
				m.mu.Unlock()
				m.notify()
			}, m.Logf)
			cp := rep
			last = &cp
			if !rep.AllOK {
				allOK = false
			}
		}
		rem, _ := cl.ListRuntimes(ctx)

		m.mu.Lock()
		m.terminating = false
		m.remoteRuntimes = rem
		if last != nil {
			m.lastTerm = last
		}
		if allOK && len(rem) == 0 {
			m.unverifiedAlert = false
			m.runtimeName = ""
			m.conn = ColabConnInfo{}
			m.phase = "terminated"
		} else {
			m.unverifiedAlert = len(rem) > 0 || !allOK
			m.phase = "terminate_failed"
			beep()
		}
		m.mu.Unlock()

		if allOK && len(rem) == 0 {
			_ = saveColabActiveRecord(nil)
			m.Logf("全ランタイムの終了と 3重終了チェックが完了しました")
		}
		m.notify()
	}()
}

// colabCLI: コマンドラインから Colab ランタイム一覧取得・3重チェック付き手動終了を行う
func colabCLI(args []string, stopMode bool) int {
	set := LoadSettings()
	SetLang(set.Lang)
	mgr := NewColabManager(&set, nil)
	cl := mgr.client()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	if !stopMode {
		rts, err := cl.ListRuntimes(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if len(rts) == 0 {
			fmt.Println("稼働中の Colab ランタイムはありません。")
			return 0
		}
		for _, rt := range rts {
			fmt.Printf("%s\t%s\t%s\t%s\n", rt.Name, rt.RuntimeSpec.Accelerator, rt.RuntimeSpec.Shape, rt.ConnectionInfo.ExpireTime)
		}
		return 0
	}

	target := ""
	if len(args) > 0 {
		target = strings.TrimSpace(args[0])
	}
	var targets []ColabRuntime
	switch target {
	case "", "all":
		rts, err := cl.ListRuntimes(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		targets = rts
	default:
		targets = []ColabRuntime{{Name: normalizeRuntimeName(target)}}
	}
	if len(targets) == 0 {
		fmt.Println("終了対象の Colab ランタイムはありません。")
		_ = saveColabActiveRecord(nil)
		return 0
	}
	failed := false
	for _, rt := range targets {
		rep := TerminateRuntimeTripleCheck(ctx, cl, rt.Name, rt.ConnectionInfo, "CLI 手動終了", nil, func(f string, a ...any) {
			fmt.Println(Tf(f, a...))
		})
		if !rep.AllOK {
			failed = true
		}
	}
	if failed {
		return 1
	}
	_ = saveColabActiveRecord(nil)
	return 0
}
