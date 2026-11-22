package main

import (
	"fmt"
	"sync/atomic"

	"gioui.org/widget/material"
)

var langEN atomic.Bool

func SetLang(l string) { langEN.Store(l == "en") }

// T: 画面の文言を、選んだ言語にする（辞書にないものは日本語のまま）
func T(s string) string {
	if langEN.Load() {
		if v, ok := enDict[s]; ok {
			return v
		}
	}
	return s
}

func Tf(format string, a ...any) string { return fmt.Sprintf(T(format), a...) }
func Te(format string, a ...any) error  { return fmt.Errorf(T(format), a...) }

func trBody1(th *material.Theme, s string) material.LabelStyle   { return material.Body1(th, T(s)) }
func trBody2(th *material.Theme, s string) material.LabelStyle   { return material.Body2(th, T(s)) }
func trH6(th *material.Theme, s string) material.LabelStyle      { return material.H6(th, T(s)) }
func trCaption(th *material.Theme, s string) material.LabelStyle { return material.Caption(th, T(s)) }
func trSubtitle1(th *material.Theme, s string) material.LabelStyle {
	return material.Subtitle1(th, T(s))
}
