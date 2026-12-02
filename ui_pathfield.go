package main

import (
	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"golang.org/x/exp/shiny/materialdesign/icons"
	"strings"
)

var folderIcon = func() *widget.Icon {
	ic, _ := widget.NewIcon(icons.FileFolderOpen)
	return ic
}()

func (a *App) putPicked(key, v string) {
	a.mu.Lock()
	if a.picked == nil {
		a.picked = map[string]string{}
	}
	a.picked[key] = v
	a.mu.Unlock()
	a.invalidate()
}

func (a *App) takePicked(key string) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	v, ok := a.picked[key]
	if ok {
		delete(a.picked, key)
	}
	return v, ok
}

// pathField: 直接書き込める入力欄の右側に、フォルダのボタンを付ける。
// ボタンを押すと、エクスプローラーのフォルダ選択ダイアログが開く。
func (a *App) pathField(label, key string, val *string, hint, dialogTitle string) layout.Widget {
	if p, ok := a.takePicked(key); ok {
		*val = p
		a.setEditor(key, p)
	}
	e := a.editor(key, *val, true)
	if e.Text() != *val {
		*val = strings.Trim(strings.TrimSpace(e.Text()), "\"") // エクスプローラーの「パスのコピー」は、引用符で囲まれる
	}
	btn := a.click(key + ".browse")
	return func(gtx C) D {
		for btn.Clicked(gtx) {
			if a.pickBusy.Load() { // ダイアログが開いている間は、重ねて開かない
				continue
			}
			a.pickBusy.Store(true)
			start := *val
			go func() {
				defer handlePanic()
				defer func() { a.pickBusy.Store(false); a.invalidate() }()
				if p := pickFolderFrom(dialogTitle, start); p != "" {
					a.putPicked(key, p)
				}
			}()
		}
		return layout.Inset{Bottom: unit.Dp(4)}.Layout(gtx, func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					gtx.Constraints.Min.X = gtx.Dp(unit.Dp(150))
					gtx.Constraints.Max.X = gtx.Dp(unit.Dp(150))
					return trBody2(a.th, label).Layout(gtx)
				}),
				layout.Flexed(1, func(gtx C) D {
					return a.border(gtx, func(gtx C) D {
						return layout.UniformInset(unit.Dp(6)).Layout(gtx, material.Editor(a.th, e, T(hint)).Layout)
					})
				}),
				layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
				layout.Rigid(func(gtx C) D {
					b := material.IconButton(a.th, btn, folderIcon, T("フォルダを選ぶ"))
					b.Size = unit.Dp(22)
					b.Inset = layout.UniformInset(unit.Dp(8))
					return b.Layout(gtx)
				}),
			)
		})
	}
}
