package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ツールの置き場所（実行ファイルのあるフォルダ。go run のときは作業フォルダ）
func toolDir() string {
	if d := os.Getenv("LORASTUDIO_HOME"); d != "" {
		return d
	}
	// 実行ファイルのあるフォルダ（go run のときは作業フォルダ）
	if exe, err := os.Executable(); err == nil {
		d := filepath.Dir(exe)
		if _, err := os.Stat(filepath.Join(d, "helpers")); err == nil {
			return d
		}
	}
	wd, _ := os.Getwd()
	return wd
}

const (
	wdModelURL = "https://huggingface.co/SmilingWolf/wd-swinv2-tagger-v3/resolve/main/model.onnx"
	cascadeURL = "https://raw.githubusercontent.com/nagadomi/lbpcascade_animeface/master/lbpcascade_animeface.xml"
	wdTagsURL  = "https://huggingface.co/SmilingWolf/wd-swinv2-tagger-v3/resolve/main/selected_tags.csv"
)

type TaggerEnv struct{ Dir string }

func NewTaggerEnv() *TaggerEnv { return &TaggerEnv{Dir: filepath.Join(toolDir(), "tagger_env")} }

func (t *TaggerEnv) Python() string  { return filepath.Join(t.Dir, "venv", "Scripts", "python.exe") }
func (t *TaggerEnv) Model() string   { return filepath.Join(t.Dir, "model.onnx") }
func (t *TaggerEnv) Tags() string    { return filepath.Join(t.Dir, "selected_tags.csv") }
func (t *TaggerEnv) Cascade() string { return filepath.Join(t.Dir, "lbpcascade_animeface.xml") }

func fileOK(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Size() > 0
}

func (t *TaggerEnv) HasVenv() bool { return fileOK(t.Python()) }
func (t *TaggerEnv) HasOrt() bool {
	if !t.HasVenv() {
		return false
	}
	return hidden(exec.Command(t.Python(), "-c", "import onnxruntime, PIL, numpy, cv2")).Run() == nil
}
func (t *TaggerEnv) HasModel() bool {
	return fileOK(t.Model()) && fileOK(t.Tags()) && fileOK(t.Cascade())
}
func (t *TaggerEnv) Ready() bool { return t.HasOrt() && t.HasModel() }

func findSystemPython() string {
	for _, c := range [][]string{{"py", "-3.12"}, {"py", "-3.13"}, {"py", "-3.11"}, {"py", "-3.10"}, {"python"}} {
		cmd := hidden(exec.Command(c[0], append(c[1:], "-c", "import sys;print(sys.executable)")...))
		if out, err := cmd.Output(); err == nil && len(out) > 3 {
			return strings.TrimSpace(string(out))
		}
	}
	return ""
}

// Install: 専用の Python 環境（ai-toolkit の環境は触らない）と WD モデルを導入する
func (t *TaggerEnv) Install(log func(string)) error {
	if err := os.MkdirAll(t.Dir, 0o755); err != nil {
		return err
	}
	if !t.HasVenv() {
		py := findSystemPython()
		if py == "" {
			return Te("Python 3.10〜3.13 が見つかりません。先に Python を入れてください")
		}
		log(Tf("専用の Python 環境を作成: %s", t.Dir))
		if err := runLogged(log, py, "-m", "venv", filepath.Join(t.Dir, "venv")); err != nil {
			return err
		}
	}
	if !t.HasOrt() {
		log("onnxruntime などを導入しています（数分かかります）")
		if err := runLogged(log, t.Python(), "-m", "pip", "install", "--disable-pip-version-check", "--only-binary=:all:", "onnxruntime", "pillow", "numpy", "opencv-python-headless>=4.9,<5"); err != nil {
			return err
		}
	}
	for _, f := range [][2]string{{wdTagsURL, t.Tags()}, {cascadeURL, t.Cascade()}, {wdModelURL, t.Model()}} {
		if fileOK(f[1]) {
			continue
		}
		log(Tf("ダウンロード: %s", f[0]))
		if err := download(f[0], f[1], log); err != nil {
			return err
		}
	}
	return nil
}

func download(u, dest string, log func(string)) error {
	r, err := bigDownloadClient.Get(u)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return Te("%s: %d", u, r.StatusCode)
	}
	tmp := dest + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	var done int64
	buf := make([]byte, 1<<20)
	last := time.Now()
	for {
		n, err := r.Body.Read(buf)
		if n > 0 {
			f.Write(buf[:n])
			done += int64(n)
			if time.Since(last) > 3*time.Second {
				log(Tf("  %.0f / %.0f MB", float64(done)/1e6, float64(r.ContentLength)/1e6))
				last = time.Now()
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			f.Close()
			return err
		}
	}
	f.Close()
	return os.Rename(tmp, dest)
}

func runLogged(log func(string), name string, args ...string) error {
	cmd := exec.Command(name, args...)
	hideWindow(cmd)
	out, _ := cmd.StdoutPipe()
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return err
	}
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		log(sc.Text())
	}
	return cmd.Wait()
}

// Tag: 画像のパスの一覧を渡し、{パス: {タグ: 確信度}} を受け取る
func (t *TaggerEnv) Tag(paths []string, gpu bool, progress func(done, total int)) (map[string]map[string]float64, error) {
	tmp, _ := os.MkdirTemp("", "tagger")
	defer os.RemoveAll(tmp)
	in := filepath.Join(tmp, "in.json")
	outp := filepath.Join(tmp, "out.json")
	b, _ := json.Marshal(paths)
	if err := os.WriteFile(in, b, 0o644); err != nil {
		return nil, err
	}
	args := []string{"-X", "utf8", filepath.Join(toolDir(), "helpers", "tagger.py"), "--model", t.Model(), "--tags", t.Tags(), "--list", in, "--out", outp, "--cascade", t.Cascade()}
	if gpu {
		args = append(args, "--gpu")
	}
	cmd := exec.Command(t.Python(), args...)
	hideWindow(cmd)
	so, _ := cmd.StdoutPipe()
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	sc := bufio.NewScanner(so)
	for sc.Scan() {
		var d, n int
		if _, err := fmt.Sscanf(sc.Text(), "PROGRESS %d/%d", &d, &n); err == nil && progress != nil {
			progress(d, n)
		}
	}
	if err := cmd.Wait(); err != nil {
		return nil, Te("タガーが失敗: %v %s", err, stderr.String())
	}
	var res map[string]map[string]float64
	rb, err := os.ReadFile(outp)
	if err != nil {
		return nil, err
	}
	if len(rb) > 512<<20 {
		return nil, Te("タガーの出力が大きすぎます")
	}
	if err := json.Unmarshal([]byte(fixPythonJSON(string(rb))), &res); err != nil {
		return nil, err
	}
	return res, nil
}
