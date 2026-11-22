package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// selfTest: 画面なしで、ロジックを実物のファイルで確かめる
func selfTest(args []string) int {
	fail := 0
	ok := func(c bool, f string, a ...any) {
		mark := "OK  "
		if !c {
			mark, fail = "FAIL", fail+1
		}
		fmt.Printf("[%s] %s\n", mark, fmt.Sprintf(f, a...))
	}
	// 1. トリガーワード
	ok(ValidateTrigger("mychar01") == nil, "トリガー mychar01 は有効")
	ok(ValidateTrigger("char 02") != nil, "スペースは不可")
	ok(ValidateTrigger("char,02") != nil, "カンマは不可")
	ok(len(CheckTrigger("girl", nil, nil)) > 0, "一般的な英単語は警告")
	ok(len(CheckTrigger("mychar01", map[string]bool{"hatsune miku": true}, []string{"mychar01"})) > 0, "他プロジェクトと重複は警告")
	// 2. マスター画像
	master := os.Getenv("LORASTUDIO_TEST_MASTER") // ComfyUI で作った PNG（プロンプト埋め込み）
	cp, err := ExtractPrompt(master)
	if master == "" {
		fmt.Println("     （LORASTUDIO_TEST_MASTER が未設定のため、マスター画像の試験を省きます）")
		err = nil
		cp = nil
	}
	ok(err == nil, "マスターの埋め込みプロンプトを取り出せる: %v", err)
	if err == nil && cp != nil {
		mi := ReadMasterInfo(cp, DefaultNodes())
		ok(mi.Checkpoint != "" && mi.Steps > 0, "チェックポイント=%s steps=%d cfg=%.1f LoRA=%d個", mi.Checkpoint, mi.Steps, mi.CFG, len(mi.Loras))
		f := splitFeatures(mi.Features, Features{})
		fmt.Printf("     髪=[%s]\n     瞳=[%s]\n     体型=[%s]\n     顔=[%s]\n     肌=[%s]\n     他=[%s]\n", f.Hair, f.Eyes, f.Body, f.Face, f.Skin, f.Free)
		p := NewProject("selftest", "char99")
		p.Features = f
		p.Style = "anime illustration"
		p.Outfits = []Outfit{{Name: "qipao", Prompt: "red qipao", Active: true}}
		q := BuildPrompt(cp, p, GenJob{Outfit: "qipao", OutfitText: "red qipao", Pose: "standing", Background: "white background", Seed: 1, Prefix: "x/y"})
		txt := q.GetString("7", "value")
		ok(len(txt) > 20 && txt[:8] == "char99, ", "生成プロンプトの先頭に、トリガー＋カンマ＋スペース: %.60s", txt)
		lo := q.inputs("25")["loras"]
		_, wrapped := lo.(map[string]any)
		ok(wrapped, "LoRA ローダーの loras は {__value__: [...]} で包まれる")
	}
	// 3. 衣装の偏り上限
	plan := OutfitPlan([]Outfit{{Name: "a", Prompt: "x", Active: true}, {Name: "b", Prompt: "x", Active: true}, {Name: "c", Prompt: "x", Active: true}, {Name: "d", Prompt: "x", Active: true}}, 40, 30)
	mx := 0
	tot := 0
	for _, v := range plan {
		tot += v
		if v > mx {
			mx = v
		}
	}
	ok(tot == 40 && mx <= 12, "衣装4つ・40枚・上限30%% → 最大%d枚（合計%d）", mx, tot)
	// 4. 学習ログの読み取り
	lp := os.Getenv("LORASTUDIO_TEST_TRAINLOG") // ai-toolkit の学習ログ
	tp := ReadTrainProgress(lp)
	if lp != "" {
		ok(tp.Total > 0 && tp.Step > 0, "ログから進捗を読む: %d/%d 経過%s 残り%s %.1fs/it loss=%.4f", tp.Step, tp.Total, tp.Elapsed, tp.Remain, tp.SecPerIt, tp.Loss)
		ser := ReadLossSeries(lp, 100)
		ok(len(ser) > 10, "loss の履歴 %d 点", len(ser))
	}
	// 5. 測定・ルール（過去に生成した画像で）
	p := NewProject("selftest", "char99")
	p.EyeHue = 218
	var dirs []string // 試験用の画像のフォルダ（引数）
	if len(args) > 0 {
		dirs = args
	}
	var files []string
	for _, d := range dirs {
		g, _ := filepath.Glob(filepath.Join(d, "*.png"))
		files = append(files, g...)
	}
	sort.Strings(files)
	tgr := NewTaggerEnv()
	if len(files) > 0 && tgr.Ready() {
		res, err := tgr.Tag(files, false, nil)
		ok(err == nil, "タガー（顔検出つき）が動く: %v", err)
		auto, review, pass, face, eyes := 0, 0, 0, 0, 0
		for _, f := range files {
			tg := res[f]
			if tg["face:w"] > 0 {
				face++
			}
			m, _ := Analyze(f, p, tg)
			if m != nil && m.EyesFound {
				eyes++
			}
			switch Evaluate(p, tg, m).Status {
			case StAutoRejected:
				auto++
			case StReview:
				review++
			default:
				pass++
			}
		}
		fmt.Printf("     目視で合格した %d 枚 → 顔検出 %d / 瞳検出 %d / 自動除外 %d / 要確認 %d / 通過 %d\n", len(files), face, eyes, auto, review, pass)
		ok(face >= len(files)*9/10, "顔の検出率 90%% 以上")
		ok(auto <= len(files)/5, "目視で合格した画像を、自動除外しすぎない（20%% 以下）")
	}
	// 6. キャプション
	p.Features = Features{Hair: "black hair, very long hair, straight hair, blunt bangs", Eyes: "(sapphire blue eyes:1.3), (both eyes the same color:1.4)", UseHair: true, UseEyes: true}
	tags := map[string]float64{"red_dress": 0.9, "standing": 0.8, "black_hair": 0.99, "blue_eyes": 0.9, "cat_ears": 0.9, "smile": 0.6, "rating:general": 0.9}
	c := BuildCaption(p, tags, "pink background")
	fmt.Println("     caption:", c)
	ok(c[:8] == "char99, " && !contains(c, "black_hair") && !contains(c, "cat ears") && contains(c, "sapphire blue eyes") && !contains(c, ":1.3"), "キャプションの形式（トリガー先頭・強調記法なし・髪/瞳タグの重複なし・ルール語を除く）")
	tags["closed_eyes"] = 0.9
	c2 := BuildCaption(p, tags, "")
	ok(!contains(c2, "sapphire blue eyes"), "目を閉じた画像では、瞳のグループを外す")
	// 7. 学習 yaml
	w := &Workspace{Dir: `C:\tmp\x`, P: p, S: &State{Images: map[string]*ImgState{}}}
	p.Train = TrainSettings{Rank: 16, Alpha: 8, Resolution: []int{896, 1024}, LR: 2e-4, SaveEvery: 1000, BaseModel: "m/n"}
	y := w.TrainYAML("t", `C:\d`, 2500)
	ok(contains(y, "save_every: 1000") && contains(y, "steps: 2500"), "yaml: 保存間隔・ステップ")
	p.Train.SaveEvery = 0
	ok(contains(w.TrainYAML("t", `C:\d`, 2500), "save_every: 2500"), "保存間隔 0 → 最後のステップだけ保存")
	// 7.5 設定（INI）の書き出しと読み込み
	{
		tmp, _ := os.MkdirTemp("", "ini")
		os.Setenv("APPDATA", tmp)
		in := DefaultSettings()
		in.Lang, in.Theme, in.TextSize, in.Root, in.LastProject = "en", "dark", 16, `C:\Users\テスト\LoRAStudio\projects`, "proj01"
		in.Win = WinPlace{X: 10, Y: 20, W: 1000, H: 700, Max: true, Valid: true}
		ok(in.Save() == nil, "設定を INI に書き出せる: %s", settingsPath())
		out := LoadSettings()
		ok(out == in, "INI を読み戻すと同じ内容になる（日本語のパスを含む）")
		b, _ := os.ReadFile(settingsPath())
		ok(contains(string(b), "[general]") && contains(string(b), "lang=en") && contains(string(b), "[window]"), "INI の形式（[general] [window] key=value）")
		os.RemoveAll(tmp)
	}
	// 8. 環境
	tg := NewTaggerEnv()
	items := RunChecks(NewProject("a", "b"), os.TempDir(), tg)
	for _, it := range items {
		fmt.Printf("     [%d] %s / %s : %s\n", it.Level, it.Group, it.Name, it.Detail)
	}
	if fail > 0 {
		fmt.Printf("\n失敗 %d 件\n", fail)
		return 1
	}
	fmt.Println("\nすべて OK")
	return 0
}
