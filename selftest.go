package main

import (
	"encoding/json"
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
		fmt.Printf("     髪=[%s]\n     瞳=[%s]\n     体型=[%s]\n     顔=[%s]\n     肌=[%s]\n     他=[%s]\n", f.HairColor+" | "+f.HairStyle, f.Eyes, f.Body, f.Face, f.Skin, f.Free)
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
	// 2.5 マスター生成のワークフローが、実際のマスターのワークフローと、同じ形（ノードの種類・入力の名前）か
	if cp != nil {
		pm := NewProject("selftest", "mychar01")
		pm.Gen.Checkpoint = "x.safetensors"
		pm.Gen.Loras = []LoraSel{{Name: "A", Strength: 0.5}}
		gen := BuildMasterPrompt(pm, 1, "x/y")
		bad := 0
		for id, gn := range gen {
			mn, ok := cp[id]
			if !ok {
				fmt.Printf("     ノード %s は、実際のマスターにありません\n", id)
				bad++
				continue
			}
			if mn["class_type"] != gn["class_type"] {
				fmt.Printf("     ノード %s の種類が違います: %v / %v\n", id, gn["class_type"], mn["class_type"])
				bad++
				continue
			}
			gi, _ := gn["inputs"].(map[string]any)
			mi, _ := mn["inputs"].(map[string]any)
			for k := range gi {
				if _, ok := mi[k]; !ok {
					fmt.Printf("     ノード %s（%v）の入力 %s は、実際のマスターにありません\n", id, gn["class_type"], k)
					bad++
				}
			}
			for k := range mi {
				if _, ok := gi[k]; !ok && k != "__lm_autocomplete_meta_text" {
					fmt.Printf("     ノード %s（%v）に、入力 %s がありません\n", id, gn["class_type"], k)
					bad++
				}
			}
		}
		ok(bad == 0, "マスター生成のワークフローは、実際のマスターと同じ形（食い違い %d 件）", bad)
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
	p.Features = Features{HairColor: "black hair", HairStyle: "very long hair, straight hair, blunt bangs", Eyes: "(sapphire blue eyes:1.3), (both eyes the same color:1.4)", UseHairColor: true, UseHairStyle: true, UseEyes: true}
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
	ok(cleanValue(`C:\Tool`+string(rune(7))+`i-toolkit`) == `C:\Tooli-toolkit` && cleanValue("a"+string(rune(9))+"b") == "ab", "INI の値から、制御文字を除く")
	// 7.6 キャラクターのプロンプトの振り分け
	{
		pp := NewProject("t", "mychar01")
		pp.CharPrompt = "black hair, very long hair, blunt bangs, sapphire blue eyes, small breasts, fair skin, round face"
		ok(pp.SyncCharPrompt() && contains(pp.Features.HairStyle, "blunt bangs") && pp.Features.HairColor == "black hair" && contains(pp.Features.Eyes, "sapphire blue eyes") && contains(pp.Features.Body, "small breasts") && contains(pp.Features.Skin, "fair skin") && contains(pp.Features.Face, "round face"), "キャラクターのプロンプトを、髪・瞳・体型・顔・肌に振り分ける")
		ok(!pp.SyncCharPrompt(), "変わっていなければ、振り分け直さない")
	}
	// 7.7 髪色と髪型の分離・移行・登録する語
	{
		c, st := SplitHair("black hair, very long hair, straight hair, blunt bangs, jet black hair")
		ok(c == "black hair, jet black hair" && st == "very long hair, straight hair, blunt bangs", "髪を、色と髪型に分ける（色=%q 髪型=%q）", c, st)
		old := Features{Hair: "pink hair, ponytail", UseHair: true}
		old.migrate()
		ok(old.HairColor == "pink hair" && old.HairStyle == "ponytail" && old.UseHairColor && old.UseHairStyle && old.Hair == "", "旧形式（髪が 1 つ）を、髪色と髪型へ移行する")
		pp := NewProject("t", "mia_girl")
		pp.Features.HairColor, pp.Features.HairStyle, pp.Features.Eyes = "black hair", "very long hair, blunt bangs", "(sapphire blue eyes:1.3)"
		w1 := pp.LMTriggerWords()
		ok(len(w1) == 1 && w1[0] == "mia_girl, black hair, sapphire blue eyes", "登録する語は、1 つの項目（トリガー＋髪色・瞳。髪型は入れない）: %q", w1)
		pp.TriggerRegister = "trigger"
		ok(pp.LMTriggerWords()[0] == "mia_girl", "トリガーのみの登録")
		pp.TriggerRegister = "with_fixed"
		cap := BuildCaption(pp, map[string]float64{"red_dress": 0.9}, "")
		ok(contains(cap, "very long hair") && !contains(cap, "black hair") && !contains(cap, "sapphire"), "キャプションに、髪型は入り、髪色・瞳は入らない（既定）: %s", cap)
	}
	// 7.8 検証・髪型のバリエーション・トリガーの固有性
	{
		ok(eyeColorKey("(sapphire blue eyes:1.3)") == "blue_eyes" && eyeColorKey("emerald eyes") == "green_eyes", "瞳の記述から、タガーのタグ名を求める")
		ok(hairColorKey("black hair, jet black hair") == "black_hair", "髪色の記述から、タガーのタグ名を求める")
		rows := []VerifyRow{}
		for i := 0; i < 4; i++ {
			rows = append(rows, VerifyRow{LoRA: "L", Mode: "only", HairOK: i == 0, EyesOK: false}, VerifyRow{LoRA: "L", Mode: "chip", HairOK: true, EyesOK: true})
		}
		sm := SummarizeVerify(rows)
		m1, _ := RecommendRegister(sm)
		ok(len(sm) == 2 && m1 == "with_fixed", "検証の集計: トリガーのみ 0/4、トリガー＋髪色・瞳 4/4 → 「トリガー＋髪色・瞳」を勧める（%q）", m1)
		for i := range rows {
			if rows[i].Mode == "only" {
				rows[i].HairOK, rows[i].EyesOK = true, true
			}
		}
		m2, _ := RecommendRegister(SummarizeVerify(rows))
		ok(m2 == "trigger", "トリガーのみが 80%% 以上なら、「トリガーのみ」を勧める（%q）", m2)
		pv := NewProject("t", "mia_girl")
		pv.Features = Features{HairColor: "black hair", HairStyle: "very long hair", Eyes: "sapphire blue eyes", UseHairStyle: true}
		ok(pv.Features.PromptTagsWithStyle("ponytail") == "black hair, ponytail, sapphire blue eyes", "髪型のバリエーション: 髪色・瞳は固定、髪型だけ入れ替わる（%s）", pv.Features.PromptTagsWithStyle("ponytail"))
		cv := BuildCaption(pv, map[string]float64{"red_dress": 0.9}, "", "ponytail")
		ok(contains(cv, "ponytail") && !contains(cv, "very long hair") && !contains(cv, "black hair"), "髪型のバリエーションの画像は、その髪型だけをキャプションに書く: %s", cv)
		ok(len(CheckTrigger("mia_girl", nil, nil)) > 0 && len(CheckTrigger("char07", nil, nil)) > 0 && len(CheckTrigger("kiritsune", nil, nil)) == 0, "トリガーの固有性: 一般語の断片（girl, char）を含むものに、警告を出す")
		pr := NewProject("t", "mia_girl")
		g := GenJob{RawPositive: "RAW TEXT", Seed: 1, Prefix: "x"}
		cp, err2 := ExtractPrompt(os.Getenv("LORASTUDIO_TEST_MASTER"))
		if err2 == nil {
			ok(BuildPrompt(cp, pr, g).GetString("7", "value") == "RAW TEXT", "検証用: ポジティブを、指定の文だけにできる")
		}
	}
	// 7.9 ComfyUI の JSON に混ざる NaN / Infinity（Python の出力）を読める
	{
		raw := `{"1":{"class_type":"X","inputs":{"a":NaN,"b":-Infinity,"c":Infinity,"t":"NaN is text, Infinity too"}}}`
		var cp ComfyPrompt
		err := json.Unmarshal([]byte(fixPythonJSON(raw)), &cp)
		ok(err == nil && cp.GetString("1", "t") == "NaN is text, Infinity too", "NaN / Infinity を含む ComfyUI の JSON を読める（文字列の中の語は、そのまま）: %v", err)
	}
	// 7.95 検証では、LoraManager のトリガーワードの自動挿入を止める
	if cp != nil {
		pn := NewProject("t", "mia_girl")
		q := BuildPrompt(cp, pn, GenJob{RawPositive: "x", Seed: 1, Prefix: "x"})
		inj := false
		for _, nd := range q {
			if nd["class_type"] == "CLIPTextEncode" {
				if l, ok := nd["inputs"].(map[string]any)["text"].([]any); ok {
					if src, _ := l[0].(string); q[src]["class_type"] == "TriggerWord Toggle (LoraManager)" {
						inj = true
					}
				}
			}
		}
		ok(!inj, "検証用の生成では、トリガーワードの自動挿入が、止まっている")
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
