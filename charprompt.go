package main

import "strings"

// SplitCharPrompt: 「キャラクターのプロンプト」を、髪・瞳・体型・顔・肌・自由記述のグループに振り分ける。
// 入力がなければ何もしない。振り分けたら true。
func (p *Project) SplitCharPrompt() bool {
	cp := strings.TrimSpace(p.CharPrompt)
	if cp == "" {
		return false
	}
	p.Features = splitFeatures(cp, p.Features)
	p.CharPromptSplit = p.CharPrompt
	p.EyeHue = guessEyeHue(p.Features.Eyes)
	return true
}

// 入力が、前回の振り分けから変わっていたら、振り分け直す（生成・キャプションの前に呼ぶ）
func (p *Project) SyncCharPrompt() bool {
	if strings.TrimSpace(p.CharPrompt) != "" && p.CharPrompt != p.CharPromptSplit {
		return p.SplitCharPrompt()
	}
	return false
}
