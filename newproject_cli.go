package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// newProjectCLI: 画面を使わずに、プロジェクトを作る（スクリプト用）。
// 特徴の JSON は、Features の形（hair_color / hair_style / eyes / body / face / skin / free）。
func loadGlobalSettings() {
	set := LoadSettings()
	pathDefaults = PathDefaults{ComfyURL: set.ComfyURL, ComfyDir: set.ComfyDir, AiToolkit: set.AiToolkit}
	SetExtraAllowedClasses(strings.Split(set.AllowNodes, ","))
}

func newProjectCLI(args []string) int {
	loadGlobalSettings()
	if len(args) < 3 {
		fmt.Println("使い方: lorastudio_cli.exe -new-project <置き場所> <名前> <トリガー> [マスター画像.png] [特徴.json]")
		return 2
	}
	w, err := CreateWorkspace(args[0], args[1], args[2])
	if err != nil {
		fmt.Println("失敗:", err)
		return 1
	}
	if len(args) > 4 {
		b, err := os.ReadFile(args[4])
		if err != nil {
			fmt.Println("特徴の JSON を読めません:", err)
			return 1
		}
		var f Features
		if err := json.Unmarshal(b, &f); err != nil {
			fmt.Println("特徴の JSON が不正です:", err)
			return 1
		}
		w.P.Features = f
	}
	if len(args) > 3 && args[3] != "" {
		keep := w.P.Features
		if _, err := w.SetMaster(args[3]); err != nil {
			fmt.Println("マスターを設定できません:", err)
			return 1
		}
		w.P.Features = keep // 特徴は、指定したものを優先する
		w.P.CharPrompt = w.P.Features.PromptTags()
		w.P.CharPromptSplit = w.P.CharPrompt
		w.P.EyeHue = guessEyeHue(w.P.Features.Eyes)
	}
	if err := w.Save(); err != nil {
		fmt.Println("保存に失敗:", err)
		return 1
	}
	fmt.Println("作成:", w.Dir)
	return 0
}

// verifyCLI: 画面を使わずに、検証を実行する（試験・スクリプト用）。
// 使い方: -verify <プロジェクトのフォルダ> <LoRA の名前>...
func verifyCLI(args []string) int {
	loadGlobalSettings()
	if len(args) < 2 {
		fmt.Println("使い方: lorastudio_cli.exe -verify <プロジェクトのフォルダ> <LoRA の名前（例: Anima/xxx）>...")
		return 2
	}
	w, err := OpenWorkspace(args[0])
	if err != nil {
		fmt.Println("開けません:", err)
		return 1
	}
	w.VerifyCkpt = os.Getenv("LORASTUDIO_VERIFY_CKPT")
	t := &Task{}
	t.Start("検証", len(args[1:])*8)
	err = w.RunVerify(NewComfy(w.P.ComfyURL), NewTaggerEnv(), args[1:], t)
	if err != nil {
		fmt.Println("失敗:", err)
		return 1
	}
	sum := SummarizeVerify(w.LoadVerify())
	for _, s := range sum {
		fmt.Printf("%s / %s: 合格 %d / %d（髪色 %d、瞳 %d、猫耳 %d）\n", s.LoRA, s.Mode, s.Pass, s.N, s.HairOK, s.EyesOK, s.Ears)
	}
	_, msg := RecommendRegister(sum)
	fmt.Println(msg)
	return 0
}

// remapCLI: LoRA を、チェックポイントのブロック数向けに変換する（試験・スクリプト用）。
// 使い方: -remap <LoRA のファイル> <ComfyUI のフォルダ> <チェックポイントの名前（例: Anima\\x.safetensors）>
func remapCLI(args []string) int {
	if len(args) < 3 {
		fmt.Println("使い方: lorastudio_cli.exe -remap <LoRA のファイル> <ComfyUI のフォルダ> <チェックポイントの名前>")
		return 2
	}
	w := &Workspace{Dir: os.TempDir(), P: NewProject("remap", "remap"), S: &State{Images: map[string]*ImgState{}}}
	w.P.ComfyDir, w.P.Gen.Checkpoint = args[1], args[2]
	dst, info, err := w.ConvertForTarget(args[0])
	if err != nil {
		fmt.Println("失敗:", err)
		return 1
	}
	fmt.Println(info)
	fmt.Println("出力:", dst)
	return 0
}

// auditCLI: LoRA のメタデータに、個人に結びつきうる項目が無いかを調べる。-scrub を付けると、取り除く
// 使い方: -audit <LoRA のファイル> [-scrub]
func auditCLI(args []string) int {
	if len(args) < 1 {
		fmt.Println("使い方: lorastudio_cli.exe -audit <LoRA のファイル> [-scrub]")
		return 2
	}
	if len(args) > 1 && args[1] == "-scrub" {
		removed, err := ScrubLoRA(args[0])
		if err != nil {
			fmt.Println("失敗:", err)
			return 1
		}
		fmt.Println("取り除いた項目:", len(removed))
		for _, r := range removed {
			fmt.Println("  -", r)
		}
		return 0
	}
	f, err := AuditLoRA(args[0])
	if err != nil {
		fmt.Println("失敗:", err)
		return 1
	}
	if len(f) == 0 {
		fmt.Println("問題となるメタデータは、ありません")
		return 0
	}
	for _, r := range f {
		fmt.Println("  -", r)
	}
	return 1
}
