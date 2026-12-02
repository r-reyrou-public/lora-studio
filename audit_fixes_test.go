package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 入力欄からの NaN で、保存が毎回失敗しないこと
func TestSaveSurvivesNaN(t *testing.T) {
	w, err := CreateWorkspace(t.TempDir(), "nan_tmp", "trg")
	if err != nil {
		t.Fatal(err)
	}
	w.P.Gen.CFG = math.NaN()
	w.P.Train.LR = math.Inf(1)
	w.P.Gen.Loras = []LoraSel{{Name: "x", Strength: math.NaN()}}
	if err := w.Save(); err != nil {
		t.Fatalf("NaN で、保存に失敗します: %v", err)
	}
	if w.P.Gen.Loras[0].Strength != 1 || w.P.Train.LR != 2e-4 {
		t.Fatal("NaN を直していません")
	}
	w.P.Train.Resolution = []int{0, -1, 100000}
	w.P.Sanitize()
	if len(w.P.Train.Resolution) == 0 || w.P.Train.Resolution[0] < 64 {
		t.Fatalf("解像度: %v", w.P.Train.Resolution)
	}
}

// 「stage1/../project.json」のような、設定ファイルを指す相対パスを、開いたときに取り除く
func TestSanitizeStateRejectsDotDot(t *testing.T) {
	w, err := CreateWorkspace(t.TempDir(), "dd_tmp", "trg")
	if err != nil {
		t.Fatal(err)
	}
	w.S.Images["a.png"] = &ImgState{File: "a.png", Rel: "stage1/../project.json"}
	w.S.Images["b.png"] = &ImgState{File: "b.png", Rel: "stage1/images/b.png"}
	w.S.Images["c.png"] = &ImgState{File: "c.png", Rel: "stage2/generated/c.png:evil"}
	if n := w.sanitizeState(); n != 2 {
		t.Fatalf("取り除いた数: %d（2 のはず）", n)
	}
	if w.S.Images["b.png"] == nil {
		t.Fatal("正しい項目まで消しました")
	}
}

func TestNextRuleIDUnique(t *testing.T) {
	rs := []Rule{{ID: "user_1"}, {ID: "user_3"}}
	if id := nextRuleID(rs); id == "user_1" || id == "user_3" {
		t.Fatalf("重複: %s", id)
	}
}

func TestTrainErrorDetection(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte(s), 0o644)
		return p
	}
	prog := "char:  50%|#####     | 1250/2500 [2:00:00<2:00:00,  5.76s/it, lr: 2.0e-04 loss: 4.5e-02]\n"
	tb := "Traceback (most recent call last):\n  File x\nValueError: boom\n"
	if tp := ReadTrainProgress(write("a.log", tb)); tp.Err == "" {
		t.Fatal("進み具合が出る前に落ちたのを、見つけられません")
	}
	if tp := ReadTrainProgress(write("b.log", tb+prog)); tp.Err != "" {
		t.Fatalf("途中の無害な警告を、エラーにしました: %s", tp.Err)
	}
	if tp := ReadTrainProgress(write("c.log", prog+tb)); tp.Err == "" {
		t.Fatal("進み具合のあとのエラーを、見つけられません")
	}
}

func TestLossSeriesDownsample(t *testing.T) {
	var sb strings.Builder
	for i := 1; i <= 199; i++ {
		fmt.Fprintf(&sb, "char:  50%%|#####     | %d/2500 [2:00:00<2:00:00,  5.76s/it, lr: 2.0e-04 loss: 4.5e-02]\n", i)
	}
	p := filepath.Join(t.TempDir(), "l.log")
	os.WriteFile(p, []byte(sb.String()), 0o644)
	if got := ReadLossSeries(p, 100); len(got) > 100 || len(got) == 0 {
		t.Fatalf("点の数: %d（100 以下のはず）", len(got))
	}
}
