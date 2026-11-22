package main

import (
	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget/material"
)

// 選択肢のボタン（選ばれているものを強調）
func (a *App) choice(key string, cur string, opts [][2]string, onPick func(v string)) layout.Widget {
	return func(gtx C) D {
		var kids []layout.FlexChild
		for _, o := range opts {
			o := o
			c := a.click(key + "." + o[0])
			for c.Clicked(gtx) {
				onPick(o[0])
			}
			kids = append(kids, layout.Rigid(func(gtx C) D {
				b := material.Button(a.th, c, T(o[1]))
				if o[0] != cur {
					b.Background = colGray
				}
				return layout.Inset{Right: unit.Dp(8)}.Layout(gtx, b.Layout)
			}))
		}
		return layout.Flex{}.Layout(gtx, kids...)
	}
}

func (a *App) pageSettings(gtx C) []layout.Widget {
	var items []layout.Widget
	s := &a.set
	size := float64(s.TextSize)
	items = append(items, a.cardW("言語 / Language",
		a.choice("set.lang", s.Lang, [][2]string{{"ja", "日本語"}, {"en", "English"}}, func(v string) {
			s.Lang = v
			a.applyAppearance()
			a.startEnvCheck() // 環境チェックの文言も、選んだ言語で作り直す
			a.saveSettings()
		}),
		vgap(4),
		a.label("言語を変えると、環境チェックの文言もすぐ更新されます。"),
	))
	items = append(items, a.cardW("表示モード",
		a.choice("set.theme", s.Theme, [][2]string{{"system", "システムに合わせる"}, {"light", "ライト"}, {"dark", "ダーク"}}, func(v string) {
			s.Theme = v
			a.applyAppearance()
			a.saveSettings()
		}),
		vgap(6),
		a.floatField("文字の大きさ", "set.size", &size),
		func() layout.Widget {
			if float32(size) != s.TextSize && size >= 10 && size <= 24 {
				s.TextSize = float32(size)
				a.applyAppearance()
				a.saveSettings()
			}
			return func(gtx C) D { return D{} }
		}(),
	))
	items = append(items, a.cardW("画面の位置と大きさ",
		a.check("画面の位置と大きさを保存する", "set.rw", &s.RememberWin),
		a.check("前回開いていたプロジェクトを、起動時に開く", "set.ol", &s.OpenLast),
		vgap(4),
		a.row(
			a.btnW("set.savewin", "画面の位置と大きさを、今の状態で保存する", func() {
				if p, ok := getPlacement(a.hwnd); ok {
					s.Win, a.lastPlace = p, p
					a.saveSettings()
					a.setStatus("画面の位置と大きさを保存しました")
				}
			}),
			a.btnW("set.clearwin", "保存した画面の位置と大きさを消す", func() {
				s.Win = WinPlace{}
				a.saveSettings()
				a.setStatus("保存した画面の位置と大きさを消しました")
			}),
		),
		vgap(4),
		a.label(Tf("設定の保存先: %s", settingsPath())),
	))
	items = append(items, a.cardW("", a.btnW("set.save", "保存", func() { a.saveSettings(); a.setStatus("設定を保存しました") })))
	return items
}
