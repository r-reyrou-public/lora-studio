package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"gioui.org/layout"
)

// 完了画面の「検証」: トリガーだけで、髪色・瞳が保たれるかを、色の強い衣装で調べる
func (a *App) verifyItems(saved []string) []layout.Widget {
	w := a.ws
	if !a.verifyLoaded {
		a.verifyRows = w.LoadVerify()
		a.verifyLoaded = true
	}
	if a.verifyLoras == "" && len(saved) > 0 {
		var names []string
		for _, f := range saved {
			names = append(names, "Anima/"+strings.TrimSuffix(filepath.Base(f), ".safetensors"))
		}
		a.verifyLoras = strings.Join(names, "\n")
	}
	var items []layout.Widget
	items = append(items, a.cardW("検証（トリガーだけで、髪色・瞳が保たれるか）",
		a.label("色の強い衣装のプロンプトで、「トリガーのみ」と「トリガー＋髪色・瞳」を、同じシードで生成して、タグで判定します（髪色・瞳が保たれ、猫耳が出ていないものを合格とします）。"),
		a.label("検証には、LoRA が ComfyUI（LoraManager）に配置・登録されていることと、「衣装・生成設定」の有効な衣装プロンプト（最大 4 つ）が要ります。"),
		vgap(4),
		a.field("検証する LoRA", "v.loras", &a.verifyLoras, "Anima/名前（1 行に 1 つ）", 3),
		vgap(4),
		a.row(a.btnW("v.run", "検証生成を実行", func() { a.startVerify() }), a.btnW("v.stop", "停止", func() { a.vTask.Cancel() })),
	))
	items = append(items, a.taskCard("検証の進み具合", a.vTask))
	sum := SummarizeVerify(a.verifyRows)
	if len(sum) > 0 {
		var rows []layout.Widget
		for _, s := range sum {
			mode := T("トリガーのみ")
			if s.Mode == "chip" {
				mode = T("トリガー＋髪色・瞳")
			}
			rows = append(rows, a.label(Tf("%s / %s: 合格 %d / %d（髪色 %d、瞳 %d、猫耳 %d）", s.LoRA, mode, s.Pass, s.N, s.HairOK, s.EyesOK, s.Ears)))
		}
		mode, msg := RecommendRegister(sum)
		rows = append(rows, vgap(4), a.colored(msg, colOK))
		if mode != "" && mode != a.ws.P.TriggerRegister {
			rows = append(rows, a.btnW("v.apply", Tf("推奨を適用する（登録する語: %s）", map[string]string{"trigger": T("トリガーのみ"), "with_fixed": T("トリガー＋髪色・瞳")}[mode]), func() {
				a.ws.P.TriggerRegister = mode
				_ = a.ws.Save()
				a.setStatus("登録する語を切り替えました")
			}))
		}
		rows = append(rows, a.label(Tf("画像: %s", w.verifyDir())))
		items = append(items, a.cardW("検証の結果", rows...))
	}
	return items
}

func (a *App) startVerify() {
	w := a.ws
	t := a.vTask
	if _, _, _, _, _, r, _ := t.Snap(); r {
		return
	}
	var loras []string
	for _, l := range strings.Split(a.verifyLoras, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			loras = append(loras, l)
		}
	}
	if len(loras) == 0 {
		a.setStatus("エラー: 検証する LoRA がありません")
		return
	}
	_ = w.Save()
	c := NewComfy(w.P.ComfyURL)
	t.Start("検証", len(loras)*2*4)
	go func() {
		defer handlePanic()
		err := w.RunVerify(c, a.tagger, loras, t)
		if err != nil {
			a.setStatus("エラー: %s", err)
		} else {
			a.verifyRows = w.LoadVerify()
			beep()
			a.setStatus(fmt.Sprintf(T("検証が終わりました（%d 枚）"), len(a.verifyRows)))
		}
		t.Finish(err)
		a.invalidate()
	}()
}
