package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTranslatePromptJaToEnDictAndSplit(t *testing.T) {
	ctx := context.Background()
	src := "黒髪、超ロング、ぱっつん前髪, 青い瞳, small breasts, 色白"
	out, n, unres, err := TranslatePromptJaToEn(ctx, src, func(context.Context, string) (string, error) {
		t.Fatalf("内蔵辞書で解決できる語ではフォールバックを呼ばないはずです")
		return "", nil
	})
	if err != nil || len(unres) != 0 || n != 5 {
		t.Fatalf("辞書変換結果が不正です: out=%q n=%d unres=%v err=%v", out, n, unres, err)
	}
	want := "black hair, very long hair, blunt bangs, blue eyes, small breasts, fair skin"
	if out != want {
		t.Fatalf("変換結果が一致しません:\ngot:  %q\nwant: %q", out, want)
	}

	// 変換結果をそのまま SplitCharPrompt に渡すと各グループ＋瞳色相に正しく振り分けられること
	p := NewProject("trtest", "trchar")
	p.CharPrompt = out
	if !p.SplitCharPrompt() {
		t.Fatalf("SplitCharPrompt が false を返しました")
	}
	if !strings.Contains(p.Features.HairColor, "black hair") {
		t.Errorf("髪色に black hair が入っていません: %q", p.Features.HairColor)
	}
	if !strings.Contains(p.Features.HairStyle, "very long hair") || !strings.Contains(p.Features.HairStyle, "blunt bangs") {
		t.Errorf("髪型が不正です: %q", p.Features.HairStyle)
	}
	if !strings.Contains(p.Features.Eyes, "blue eyes") || p.EyeHue != 215 {
		t.Errorf("瞳または色相が不正です: eyes=%q hue=%v", p.Features.Eyes, p.EyeHue)
	}
	if !strings.Contains(p.Features.Body, "small breasts") || !strings.Contains(p.Features.Skin, "fair skin") {
		t.Errorf("体型・肌が不正です: body=%q skin=%q", p.Features.Body, p.Features.Skin)
	}
}

func TestTranslatePromptJaToEnFallbackAndOffline(t *testing.T) {
	oldBase := translateAPIBase
	defer func() { translateAPIBase = oldBase }()

	// Google Translate 公開エンドポイントのモック（改行区切り複数語のバッチ翻訳）
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		lines := strings.Split(q, "\n")
		var segs []any
		for i, ln := range lines {
			en := "unknown"
			switch ln {
			case "星型のヘアピン":
				en = "Star-shaped hairpin."
			case "レースの手袋":
				en = "Lace gloves"
			}
			if i+1 < len(lines) {
				en += "\n"
			}
			segs = append(segs, []any{en, ln})
		}
		_ = json.NewEncoder(w).Encode([]any{segs})
	}))
	defer srv.Close()
	translateAPIBase = srv.URL

	out, n, unres, err := TranslatePromptJaToEn(context.Background(), "黒髪, 星型のヘアピン, レースの手袋, 1girl", nil)
	if err != nil || len(unres) != 0 || n != 3 {
		t.Fatalf("ハイブリッド変換失敗: out=%q n=%d unres=%v err=%v", out, n, unres, err)
	}
	want := "black hair, star-shaped hairpin, lace gloves, 1girl"
	if out != want {
		t.Fatalf("ハイブリッド変換結果不一致:\ngot:  %q\nwant: %q", out, want)
	}

	// オフライン失敗時でも辞書マッチ分は変換され、未変換語だけ残ること
	out2, n2, unres2, err2 := TranslatePromptJaToEn(context.Background(), "金髪, 未知の装飾品", func(context.Context, string) (string, error) {
		return "", errors.New("offline")
	})
	if err2 == nil || n2 != 1 || len(unres2) != 1 || unres2[0] != "未知の装飾品" {
		t.Fatalf("オフライン時フォールバック挙動が不正: out=%q n=%d unres=%v err=%v", out2, n2, unres2, err2)
	}
	if out2 != "blonde hair, 未知の装飾品" {
		t.Fatalf("オフライン時出力が不正: %q", out2)
	}
}

func TestTranslateHairHueJaToEn(t *testing.T) {
	cases := [][2]string{
		{"黒", "black"},
		{"茶髪", "brown"},
		{"金色", "blonde"},
		{"ピンク", "pink"},
	}
	for _, c := range cases {
		got, ok := TranslateHairHueJaToEn(c[0])
		if !ok || got != c[1] {
			t.Errorf("TranslateHairHueJaToEn(%q) = %q, %v (want %q, true)", c[0], got, ok, c[1])
		}
	}
	if got, ok := TranslateHairHueJaToEn("black"); ok || got != "black" {
		t.Errorf("英語入力はそのままのはず: %q %v", got, ok)
	}
}
