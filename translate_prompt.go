package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
)

// TranslateFallbackFunc: 内蔵辞書に無い日本語トークンを英語へ変換するフォールバック関数
type TranslateFallbackFunc func(ctx context.Context, ja string) (string, error)

// テスト時に差し替えるための翻訳エンドポイント（通常時は固定の Google Translate 公開エンドポイント）
var translateAPIBase = "https://translate.googleapis.com/translate_a/single"

// HasJapanese: ひらがな・カタカナ・漢字などの日本語文字を含むか判定する
func HasJapanese(s string) bool {
	for _, r := range s {
		if unicode.In(r, unicode.Hiragana, unicode.Katakana, unicode.Han) {
			return true
		}
	}
	return false
}

// jaHairHueDict: 「髪色（インナー判定の基準）」欄の日本語→英語色名変換
var jaHairHueDict = map[string]string{
	"黒":    "black",
	"黒髪":   "black",
	"くろ":   "black",
	"茶":    "brown",
	"茶色":   "brown",
	"茶髪":   "brown",
	"栗色":   "brown",
	"金":    "blonde",
	"金色":   "blonde",
	"金髪":   "blonde",
	"ブロンド": "blonde",
	"銀":    "silver",
	"銀色":   "silver",
	"銀髪":   "silver",
	"白":    "white",
	"白色":   "white",
	"白髪":   "white",
	"赤":    "red",
	"赤色":   "red",
	"赤髪":   "red",
	"紅":    "red",
	"青":    "blue",
	"青色":   "blue",
	"青髪":   "blue",
	"水色":   "aqua",
	"ピンク":  "pink",
	"桃色":   "pink",
	"ピンク髪": "pink",
	"紫":    "purple",
	"紫色":   "purple",
	"紫髪":   "purple",
	"緑":    "green",
	"緑色":   "green",
	"緑髪":   "green",
	"灰":    "grey",
	"灰色":   "grey",
	"グレー":  "grey",
	"オレンジ": "orange",
	"橙":    "orange",
}

// jaPromptDict: アニメ・キャラクター LoRA（Danbooru / Anima）向け高精度 日本語→英語タグ辞書
var jaPromptDict = map[string]string{
	// ---- 髪色
	"黒髪":         "black hair",
	"黒い髪":        "black hair",
	"漆黒の髪":       "jet black hair",
	"茶髪":         "brown hair",
	"茶色の髪":       "brown hair",
	"栗色の髪":       "chestnut hair",
	"ライトブラウンの髪":  "light brown hair",
	"ダークブラウンの髪":  "dark brown hair",
	"金髪":         "blonde hair",
	"ブロンド":       "blonde hair",
	"プラチナブロンド":   "platinum blonde hair",
	"銀髪":         "silver hair",
	"銀色の髪":       "silver hair",
	"白髪":         "white hair",
	"白い髪":        "white hair",
	"赤髪":         "red hair",
	"赤い髪":        "red hair",
	"深紅の髪":       "crimson hair",
	"青髪":         "blue hair",
	"青い髪":        "blue hair",
	"濃紺の髪":       "dark blue hair",
	"水色の髪":       "aqua hair",
	"水色髪":        "aqua hair",
	"緑髪":         "green hair",
	"緑の髪":        "green hair",
	"ピンク髪":       "pink hair",
	"ピンクの髪":      "pink hair",
	"桃色の髪":       "pink hair",
	"紫髪":         "purple hair",
	"紫の髪":        "purple hair",
	"ラベンダーの髪":    "lavender hair",
	"オレンジ髪":      "orange hair",
	"オレンジの髪":     "orange hair",
	"グレー髪":       "grey hair",
	"灰色の髪":       "grey hair",
	"グラデーション髪":   "gradient hair",
	"ツートン髪":      "two-tone hair",
	"ツートンカラー":    "two-tone hair",
	"インナーカラー":    "inner color",
	"メッシュ":       "streaked hair",
	"黒髪ロング":      "black hair, long hair",
	"黒髪ショート":     "black hair, short hair",
	"金髪ロング":      "blonde hair, long hair",
	"金髪ツインテール":   "blonde hair, twintails",
	"銀髪ロング":      "silver hair, long hair",
	"白髪ロング":      "white hair, long hair",
	"茶髪ロング":      "brown hair, long hair",
	"茶髪ショート":     "brown hair, short hair",
	"ピンク髪ツインテール": "pink hair, twintails",

	// ---- 髪型・長さ・前髪
	"超ロング":     "very long hair",
	"スーパーロング":  "very long hair",
	"とても長い髪":   "very long hair",
	"長い髪":      "long hair",
	"ロング":      "long hair",
	"ロングヘア":    "long hair",
	"長髪":       "long hair",
	"セミロング":    "medium hair",
	"ミディアム":    "medium hair",
	"ミディアムヘア":  "medium hair",
	"短い髪":      "short hair",
	"ショート":     "short hair",
	"ショートヘア":   "short hair",
	"短髪":       "short hair",
	"ボブ":       "bob cut",
	"ボブカット":    "bob cut",
	"おかっぱ":     "hime cut",
	"姫カット":     "hime cut",
	"ストレート":    "straight hair",
	"ストレートヘア":  "straight hair",
	"直毛":       "straight hair",
	"ウェーブ":     "wavy hair",
	"ウェーブヘア":   "wavy hair",
	"波打つ髪":     "wavy hair",
	"ゆるふわ":     "wavy hair, fluffy hair",
	"巻き髪":      "curly hair",
	"カール":      "curly hair",
	"縦ロール":     "drill hair",
	"ツインドリル":   "twin drills",
	"ぱっつん":     "blunt bangs",
	"ぱっつん前髪":   "blunt bangs",
	"前髪ぱっつん":   "blunt bangs",
	"前髪":       "bangs",
	"前髪あり":     "bangs",
	"前髪なし":     "forehead",
	"おでこ出し":    "forehead",
	"斜め前髪":     "swept bangs",
	"流し前髪":     "swept bangs",
	"センター分け":   "parted bangs",
	"シースルーバング": "parted bangs",
	"もみあげ":     "sidelocks",
	"横髪":       "sidelocks",
	"サイドロック":   "sidelocks",
	"ポニーテール":   "ponytail",
	"ポニテ":      "ponytail",
	"ハイポニーテール": "high ponytail",
	"サイドポニー":   "side ponytail",
	"サイドテール":   "side ponytail",
	"ツインテール":   "twintails",
	"ツインテ":     "twintails",
	"ローツインテール": "low twintails",
	"ハーフツイン":   "two side up",
	"三つ編み":     "braid",
	"おさげ":      "twin braids",
	"ツイン三つ編み":  "twin braids",
	"サイド三つ編み":  "side braid",
	"お団子":      "hair bun",
	"お団子ヘア":    "hair bun",
	"シニヨン":     "hair bun",
	"ツインお団子":   "double bun",
	"ハーフアップ":   "half updo",
	"アホ毛":      "ahoge",
	"あほ毛":      "ahoge",
	"ウルフカット":   "wolf cut",
	"外ハネ":      "flipped hair",
	"内巻き":      "inward curls",
	"ぼさぼさ髪":    "messy hair",
	"寝癖":       "messy hair",
	"リボン":      "hair ribbon",
	"ヘアピン":     "hairpin",
	"カチューシャ":   "hairband",

	// ---- 瞳・目元
	"青い目":         "blue eyes",
	"青い瞳":         "blue eyes",
	"青目":          "blue eyes",
	"青瞳":          "blue eyes",
	"サファイアブルーの瞳":  "sapphire blue eyes",
	"蒼い瞳":         "sapphire blue eyes",
	"水色の瞳":        "aqua eyes",
	"水色の目":        "aqua eyes",
	"赤い目":         "red eyes",
	"赤い瞳":         "red eyes",
	"赤目":          "red eyes",
	"赤瞳":          "red eyes",
	"紅い瞳":         "crimson eyes",
	"緑の目":         "green eyes",
	"緑の瞳":         "green eyes",
	"緑目":          "green eyes",
	"エメラルドの瞳":     "emerald eyes",
	"エメラルドグリーンの瞳": "emerald eyes",
	"紫の目":         "purple eyes",
	"紫の瞳":         "purple eyes",
	"紫目":          "purple eyes",
	"金色の目":        "golden eyes",
	"金色の瞳":        "golden eyes",
	"金目":          "golden eyes",
	"金瞳":          "golden eyes",
	"黄色の瞳":        "yellow eyes",
	"黄色い目":        "yellow eyes",
	"琥珀色の瞳":       "amber eyes",
	"アンバーの瞳":      "amber eyes",
	"茶色の目":        "brown eyes",
	"茶色の瞳":        "brown eyes",
	"茶目":          "brown eyes",
	"ピンクの瞳":       "pink eyes",
	"ピンクの目":       "pink eyes",
	"桃色の瞳":        "pink eyes",
	"黒い瞳":         "black eyes",
	"黒い目":         "black eyes",
	"黒目":          "black eyes",
	"灰色の瞳":        "grey eyes",
	"銀色の瞳":        "silver eyes",
	"オッドアイ":       "heterochromia",
	"つり目":         "tsurime",
	"ツリ目":         "tsurime",
	"たれ目":         "tareme",
	"タレ目":         "tareme",
	"ジト目":         "jitome",
	"じと目":         "jitome",
	"猫目":          "cat eyes",
	"大きい瞳":        "large eyes",
	"大きな瞳":        "large eyes",
	"ぱっちりした目":     "large eyes",
	"糸目":          "narrowed eyes",
	"細い目":         "narrowed eyes",
	"長いまつ毛":       "long eyelashes",
	"長いまつげ":       "long eyelashes",
	"泣きぼくろ":       "mole under eye",
	"眼鏡":          "glasses",
	"メガネ":         "glasses",
	"めがね":         "glasses",
	"丸メガネ":        "round eyewear",

	// ---- 体型
	"スレンダー":  "slender",
	"スリム":    "slender",
	"細身":     "slender",
	"細いウエスト": "slim waist",
	"くびれ":    "slim waist",
	"小柄":     "petite",
	"低身長":    "petite",
	"背が低い":   "petite",
	"高身長":    "tall",
	"背が高い":   "tall",
	"華奢":     "delicate build",
	"グラマー":   "curvy",
	"むっちり":   "plump",
	"貧乳":     "small breasts",
	"ちっぱい":   "small breasts",
	"控えめな胸":  "small breasts",
	"小さい胸":   "small breasts",
	"まな板":    "flat chest",
	"絶壁":     "flat chest",
	"普通乳":    "medium breasts",
	"普通の胸":   "medium breasts",
	"巨乳":     "large breasts",
	"大きい胸":   "large breasts",
	"大きな胸":   "large breasts",
	"爆乳":     "huge breasts",
	"美脚":     "long legs",
	"長い脚":    "long legs",
	"太もも":    "thick thighs",
	"ロリ":     "young",
	"幼い":     "young",
	"大人っぽい":  "mature female",
	"お姉さん":   "mature female",

	// ---- 顔・肌
	"丸顔":    "round face",
	"丸い顎":   "rounded chin",
	"小顔":    "small face",
	"面長":    "oval face",
	"童顔":    "baby face",
	"美人":    "beautiful face",
	"美少女":   "beautiful girl",
	"かわいい":  "cute",
	"可愛い":   "cute",
	"そばかす":  "freckles",
	"ほくろ":   "mole",
	"八重歯":   "skin fang",
	"赤面":    "blush",
	"照れ顔":   "blush",
	"頬染め":   "blush",
	"色白":    "fair skin",
	"白い肌":   "fair skin",
	"美肌":    "fair skin",
	"透き通る肌": "fair skin",
	"青白い肌":  "pale skin",
	"日焼け":   "tanned skin",
	"日焼け肌":  "tanned skin",
	"褐色":    "dark skin",
	"褐色肌":   "dark skin",
	"小麦肌":   "tanned skin",
	"つや肌":   "glossy skin",
	"艶肌":    "glossy skin",
	"獣耳":    "animal ears",
	"猫耳":    "cat ears",
	"うさ耳":   "rabbit ears",
	"狐耳":    "fox ears",
	"エルフ耳":  "pointy ears",

	// ---- 表情・視線・構図・ポーズ
	"笑顔":     "smile",
	"スマイル":   "smile",
	"優しい笑顔":  "gentle smile",
	"微笑み":    "light smile",
	"満面の笑み":  "happy smile",
	"嬉しい":    "happy",
	"無表情":    "expressionless",
	"クール":    "cool, expressionless",
	"困り顔":    "troubled",
	"怒り顔":    "angry",
	"悲しい":    "sad",
	"驚き":     "surprised",
	"ウインク":   "wink",
	"ウィンク":   "wink",
	"目を閉じる":  "closed eyes",
	"閉じ目":    "closed eyes",
	"口を開ける":  "open mouth",
	"カメラ目線":  "looking at viewer",
	"こっちを見る": "looking at viewer",
	"正面視線":   "looking at viewer",
	"正面":     "front view",
	"斜め":     "three-quarter view",
	"横顔":     "profile",
	"後ろ姿":    "from behind",
	"上半身":    "upper body",
	"腰上":     "waist up",
	"胸上":     "upper body",
	"バストアップ": "upper body",
	"全身":     "full body",
	"顔アップ":   "close-up",
	"立ち姿":    "standing",
	"立っている":  "standing",
	"座っている":  "sitting",
	"座り姿":    "sitting",
	"女の子":    "1girl, solo",
	"1人の女の子": "1girl, solo",
	"男の子":    "1boy, solo",
	"1人の男の子": "1boy, solo",
	"ピース":    "peace sign",

	// ---- 衣装・背景・画風・品質・ネガティブ
	"白Tシャツ":   "white t-shirt",
	"白いTシャツ":  "white t-shirt",
	"制服":      "school uniform",
	"学生服":     "school uniform",
	"セーラー服":   "sailor uniform",
	"ブレザー":    "blazer",
	"ワンピース":   "dress",
	"ドレス":     "dress",
	"パーカー":    "hoodie",
	"メイド服":    "maid",
	"着物":      "kimono",
	"和服":      "japanese clothes",
	"チャイナドレス": "china dress",
	"私服":      "casual",
	"シンプル背景":  "simple background",
	"無地背景":    "simple background",
	"白背景":     "white background",
	"白い背景":    "white background",
	"グレー背景":   "grey background",
	"灰色背景":    "grey background",
	"青空":      "blue sky",
	"教室":      "classroom",
	"屋外":      "outdoors",
	"室内":      "indoors",
	"アニメ調":    "anime illustration",
	"アニメイラスト": "anime illustration",
	"アニメ塗り":   "cel shading",
	"セル塗り":    "cel shading",
	"厚塗り":     "impasto",
	"水彩":      "watercolor",
	"水彩画":     "watercolor",
	"細い線画":    "thin lineart",
	"繊細な線画":   "crisp thin lineart",
	"高品質":     "best quality, masterpiece",
	"高画質":     "best quality, masterpiece",
	"低品質":     "worst quality, low quality",
	"低画質":     "worst quality, low quality",
	"ぼやけ":     "blurry",
	"ブレ":      "blurry",
	"文字":      "text",
	"署名":      "signature",
	"透かし":     "watermark",
	"崩れた顔":    "deformed face",
	"破綻した手":   "bad hands",
	"奇形":      "bad anatomy",
}

func TranslateHairHueJaToEn(s string) (string, bool) {
	t := strings.TrimSpace(s)
	if t == "" || !HasJapanese(t) {
		return s, false
	}
	if en, ok := jaHairHueDict[t]; ok {
		return en, true
	}
	// 「黒髪」「茶髪」等の部分一致フォールバック
	for k, v := range jaHairHueDict {
		if strings.Contains(t, k) {
			return v, true
		}
	}
	return s, false
}

func splitPromptTokens(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '、' || r == '，' || r == '\n' || r == '・'
	})
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(strings.ReplaceAll(p, "\u3000", " "))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func lookupJaPromptDict(tok string) (string, bool) {
	k := strings.TrimSpace(strings.ReplaceAll(tok, "\u3000", ""))
	if v, ok := jaPromptDict[k]; ok {
		return v, true
	}
	// 全角英数字を半角に寄せる簡易正規化
	kNoSpace := strings.ReplaceAll(k, " ", "")
	if v, ok := jaPromptDict[kNoSpace]; ok {
		return v, true
	}
	for _, suf := range []string{"の", "な", "だ", "です"} {
		if strings.HasSuffix(kNoSpace, suf) {
			trimmed := strings.TrimSuffix(kNoSpace, suf)
			if v, ok := jaPromptDict[trimmed]; ok {
				return v, true
			}
		}
	}
	return "", false
}

func sanitizeTranslatedToken(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	s = strings.Trim(s, ".。!！?？\"'")
	s = strings.Join(strings.Fields(s), " ")
	return strings.ToLower(s)
}

// googleTranslateJaToEn: 辞書に無い自由な日本語ワードを Google Translate 公開エンドポイントで英訳する
func googleTranslateJaToEn(ctx context.Context, ja string) (string, error) {
	ja = strings.TrimSpace(ja)
	if ja == "" {
		return "", nil
	}
	if len(ja) > 2000 {
		ja = ja[:2000]
	}
	u := translateAPIBase + "?client=gtx&sl=ja&tl=en&dt=t&q=" + url.QueryEscape(ja)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "LoRAStudio")
	hc := &http.Client{Timeout: 8 * time.Second}
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", Te("翻訳サーバーエラー (HTTP %d)", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", err
	}
	var root []any
	if err := json.Unmarshal(body, &root); err != nil || len(root) == 0 {
		return "", Te("翻訳結果の解析に失敗しました")
	}
	segs, ok := root[0].([]any)
	if !ok {
		return "", Te("翻訳結果の形式が想定外です")
	}
	var sb strings.Builder
	for _, seg := range segs {
		arr, ok := seg.([]any)
		if !ok || len(arr) == 0 {
			continue
		}
		if part, ok := arr[0].(string); ok {
			sb.WriteString(part)
		}
	}
	out := strings.TrimSpace(sb.String())
	if out == "" {
		return "", Te("翻訳結果が空でした")
	}
	return out, nil
}

// TranslatePromptJaToEn:
// プロンプト内の日本語トークンを Danbooru 英語タグへ変換する。
// 既に英語のトークンはそのまま保持し、内蔵辞書を優先、未知の日本語のみ fallback で翻訳する。
func TranslatePromptJaToEn(ctx context.Context, text string, fallback TranslateFallbackFunc) (out string, converted int, unresolved []string, lastErr error) {
	if !HasJapanese(text) {
		return text, 0, nil, nil
	}
	if fallback == nil {
		fallback = googleTranslateJaToEn
	}
	tokens := splitPromptTokens(text)
	if len(tokens) == 0 {
		return text, 0, nil, nil
	}

	var result []string
	var pendingIdx []int
	var pendingJa []string

	for _, tok := range tokens {
		if !HasJapanese(tok) {
			result = append(result, tok)
			continue
		}
		if en, ok := lookupJaPromptDict(tok); ok {
			for _, sub := range strings.Split(en, ",") {
				if sub = strings.TrimSpace(sub); sub != "" {
					result = append(result, sub)
				}
			}
			converted++
			continue
		}
		// 辞書に無い日本語は後段でまとめて翻訳
		pendingIdx = append(pendingIdx, len(result))
		pendingJa = append(pendingJa, tok)
		result = append(result, tok)
	}

	// 未知語は改行区切りで 1 リクエストにまとめて翻訳（高速 & レート制限回避）
	if len(pendingJa) > 0 {
		joined := strings.Join(pendingJa, "\n")
		translated, err := fallback(ctx, joined)
		if err == nil && translated != "" {
			lines := strings.Split(strings.ReplaceAll(translated, "\r\n", "\n"), "\n")
			if len(lines) == len(pendingJa) {
				for i, idx := range pendingIdx {
					clean := sanitizeTranslatedToken(lines[i])
					if clean != "" && !HasJapanese(clean) {
						result[idx] = clean
						converted++
					} else {
						unresolved = append(unresolved, pendingJa[i])
					}
				}
			} else {
				// 行数がずれた場合は 1 語ずつ安全に翻訳
				for i, idx := range pendingIdx {
					one, oerr := fallback(ctx, pendingJa[i])
					clean := sanitizeTranslatedToken(one)
					if oerr == nil && clean != "" && !HasJapanese(clean) {
						result[idx] = clean
						converted++
					} else {
						if oerr != nil {
							lastErr = oerr
						}
						unresolved = append(unresolved, pendingJa[i])
					}
				}
			}
		} else {
			lastErr = err
			unresolved = append(unresolved, pendingJa...)
		}
	}

	// 順序を保って重複除去（大文字小文字無視）
	seen := map[string]bool{}
	var final []string
	for _, r := range result {
		for _, sub := range strings.Split(r, ",") {
			sub = strings.TrimSpace(sub)
			if sub == "" {
				continue
			}
			k := strings.ToLower(sub)
			if !seen[k] {
				seen[k] = true
				final = append(final, sub)
			}
		}
	}
	return strings.Join(final, ", "), converted, unresolved, lastErr
}
