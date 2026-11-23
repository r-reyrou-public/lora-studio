package main

// ComfyUI の画像から取り出したワークフローで、ノードの番号が既定（標準のワークフロー）と違っていても、
// つなぎ方から、各ノードの役割を見つける。標準の構成:
//
//	KSampler.negative ← 否定の CLIPTextEncode
//	KSampler.positive ← ConditioningCombine ← 肯定の CLIPTextEncode（text ← StringConcatenate）
//	StringConcatenate(最終) = a: StringConcatenate(a: 画風, b: 特徴), b: 固定語
//	モデル: Lora Loader (LoraManager).model ← CheckpointLoaderSimple / UNETLoader

func gLink(nd map[string]any, key string) (string, bool) {
	in, _ := nd["inputs"].(map[string]any)
	l, ok := in[key].([]any)
	if !ok || len(l) < 1 {
		return "", false
	}
	id, ok := l[0].(string)
	if !ok { // 数値で書かれる場合
		if f, isNum := l[0].(float64); isNum {
			return itoaF(f), true
		}
		return "", false
	}
	return id, true
}

func itoaF(f float64) string { return Tf("%d", int(f)) }

func gClass(cp ComfyPrompt, id string) string {
	c, _ := cp[id]["class_type"].(string)
	return c
}

// DetectNodeMap: つなぎ方から、標準の構成の役割を見つける。見つからなければ ok=false
func DetectNodeMap(cp ComfyPrompt) (NodeMap, bool) {
	var n NodeMap
	only := func(class string) (string, bool) {
		found := ""
		for id, nd := range cp {
			if c, _ := nd["class_type"].(string); c == class {
				if found != "" {
					return "", false // 複数あると、決められない
				}
				found = id
			}
		}
		return found, found != ""
	}
	var ok bool
	if n.Sampler, ok = only("KSampler"); !ok {
		return n, false
	}
	if n.Save, ok = only("SaveImage"); !ok {
		return n, false
	}
	if n.LoraLoad, ok = only("Lora Loader (LoraManager)"); !ok {
		return n, false
	}
	// 肯定・否定の文章のノードを、サンプラーからたどる
	var findText func(id string, wantConcat bool, depth int) string
	findText = func(id string, wantConcat bool, depth int) string {
		if depth > 6 || cp[id] == nil {
			return ""
		}
		switch gClass(cp, id) {
		case "CLIPTextEncode":
			if wantConcat {
				if t, ok := gLink(cp[id], "text"); ok && gClass(cp, t) == "StringConcatenate" {
					return id
				}
				return ""
			}
			return id
		case "ConditioningCombine":
			for _, k := range []string{"conditioning_1", "conditioning_2"} {
				if nx, ok := gLink(cp[id], k); ok {
					if r := findText(nx, wantConcat, depth+1); r != "" {
						return r
					}
				}
			}
		}
		return ""
	}
	negSrc, ok1 := gLink(cp[n.Sampler], "negative")
	posSrc, ok2 := gLink(cp[n.Sampler], "positive")
	if !ok1 || !ok2 {
		return n, false
	}
	n.Negative = findText(negSrc, false, 0)
	pos := findText(posSrc, true, 0)
	if n.Negative == "" || pos == "" {
		return n, false
	}
	top, _ := gLink(cp[pos], "text") // 最終の連結
	a, okA := gLink(cp[top], "string_a")
	r, okR := gLink(cp[top], "string_b")
	if !okA || !okR || gClass(cp, a) != "StringConcatenate" || gClass(cp, r) != "PrimitiveStringMultiline" {
		return n, false
	}
	st, okS := gLink(cp[a], "string_a")
	ft, okF := gLink(cp[a], "string_b")
	if !okS || !okF || gClass(cp, st) != "PrimitiveStringMultiline" || gClass(cp, ft) != "PrimitiveStringMultiline" {
		return n, false
	}
	n.Style, n.Features, n.Rules = st, ft, r
	// モデルの読み込み（LoRA ローダーの model 入力の先）
	if m, ok := gLink(cp[n.LoraLoad], "model"); ok {
		if c := gClass(cp, m); c == "CheckpointLoaderSimple" || c == "UNETLoader" {
			n.Ckpt = m
		}
	}
	return n, true
}
