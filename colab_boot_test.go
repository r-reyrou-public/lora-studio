package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseBootOutput(t *testing.T) {
	if d, e := parseBootOutput("RUNNER_LAUNCHED /content/lorastudio_job\n"); d != "/content/lorastudio_job" || e != "" {
		t.Fatalf("launched: %q %q", d, e)
	}
	if d, e := parseBootOutput("RUNNER_FAILED exit=1 Traceback boom"); d != "" || !strings.Contains(e, "boom") {
		t.Fatalf("failed: %q %q", d, e)
	}
	if _, e := parseBootOutput(""); e == "" {
		t.Fatal("empty output must be an error")
	}
}

// 起動用・生存確認用の Python が、文法として正しいこと
func TestColabPythonSnippetsCompile(t *testing.T) {
	py, err := exec.LookPath("python")
	if err != nil {
		t.Skip("python がありません")
	}
	dir := t.TempDir()
	for name, code := range map[string]string{"boot.py": colabBootPy, "keep.py": colabKeepAliveCode("/content/lorastudio_job"), "runner.py": colabRunnerPy} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(code), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(py, "-I", "-m", "py_compile", p).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", name, err, out)
		}
	}
}
