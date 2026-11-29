package main

import (
	"errors"
	"sort"
	"strings"
	"sync"

	"gioui.org/layout"
)

// 許可していないノードのために、取り込めなかったマスター画像（利用者が確かめて、許可できるようにする）
var pending struct {
	sync.Mutex
	file    string
	classes []string
}

func setPendingNodes(file string, classes []string) {
	pending.Lock()
	pending.file, pending.classes = file, classes
	pending.Unlock()
}

func getPendingNodes() (string, []string) {
	pending.Lock()
	defer pending.Unlock()
	return pending.file, append([]string(nil), pending.classes...)
}

// loadMaster: マスター画像を取り込む。許可していないノードがあれば、取り込まずに、確認の欄を出す
func (a *App) loadMaster(f string) {
	w, p := a.ws, a.ws.P
	mi, err := w.SetMaster(f)
	var un *UnknownNodesError
	if errors.As(err, &un) {
		setPendingNodes(f, un.Classes)
		a.setStatus("許可していないノードが含まれているため、取り込めません。下の欄で、内容を確かめてください: %s", strings.Join(un.Classes, ", "))
		return
	}
	if err != nil {
		a.setStatus("エラー: %s", err)
		return
	}
	setPendingNodes("", nil)
	p.EyeHue = guessEyeHue(p.Features.Eyes)
	p.CharPrompt = p.Features.PromptTags() // マスターから取り出した特徴を、入力欄にも入れる
	p.CharPromptSplit = p.CharPrompt
	if len(p.Gen.Loras) == 0 && len(mi.Loras) > 0 {
		p.Gen.Loras = mi.Loras
	}
	picked, b, autoChanged := p.AutoSelectCompatibleCheckpoint(nil)
	a.resetEditors()
	_ = w.Save()
	if autoChanged {
		a.setStatus("マスターを読み込み、ブロック数が一致するチェックポイントを自動選択しました: %s（%d ブロック）", picked, b)
	} else {
		a.setStatus("マスターを読み込みました（特徴・画風・ネガティブ・LoRA・生成条件を取り出しました）")
	}
}

// allowNodes: 利用者が確かめたノードの種類を、設定に足して保存する
func (a *App) allowNodes(classes []string) {
	have := map[string]bool{}
	var list []string
	for _, c := range strings.Split(a.set.AllowNodes, ",") {
		if c = strings.TrimSpace(c); c != "" && !have[c] {
			have[c] = true
			list = append(list, c)
		}
	}
	for _, c := range classes {
		if !have[c] {
			have[c] = true
			list = append(list, c)
		}
	}
	sort.Strings(list)
	a.set.AllowNodes = strings.Join(list, ",")
	SetExtraAllowedClasses(list)
	a.saveSettings()
}

func (a *App) unknownNodesCard() layout.Widget {
	file, classes := getPendingNodes()
	if len(classes) == 0 {
		return func(gtx C) D { return D{} }
	}
	return a.cardW("許可していないノード",
		a.label(Tf("このマスター画像のワークフローには、次のノードが含まれています: %s", strings.Join(classes, ", "))),
		a.label("これらは、ComfyUI の標準のノードではない（あなたが導入したカスタムノードの）種類です。他人から受け取った画像のワークフローは、カスタムノードのコードを動かす恐れがあるため、既定では取り込みません。"),
		a.label("自分で作った画像で、これらのノードを信頼できる場合だけ、許可してください。許可した種類は、設定（settings.ini の [security] allow_node_classes）に保存され、あとから消せます。"),
		vgap(4),
		a.row(
			a.btnW("m.allow", "信頼して許可し、取り込む", func() {
				go func() {
					defer handlePanic()
					a.allowNodes(classes)
					a.loadMaster(file)
				}()
			}),
			a.btnW("m.deny", "許可しない", func() { setPendingNodes("", nil) }),
		),
	)
}
