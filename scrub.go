package main

import (
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// 出力した LoRA（safetensors）のメタデータに、個人に結びつく情報（PC のユーザー名・フォルダのパス・メールアドレス・
// 学習に使った画像の説明文など）が残っていないかを調べ、あれば取り除く。
// 重み（テンソル）には、触れない。ヘッダーの「メタデータ」だけを、許可した項目に絞って、書き直す。

// 残してよいメタデータの項目（値にも、個人情報らしいものが無いときだけ残す）
var keepMeta = map[string]bool{
	"format": true, "version": true, "name": true, "software": true, "training_info": true,
	"ss_base_model_version": true, "ss_output_name": true, "sshs_model_hash": true, "sshs_legacy_hash": true,
	"lorastudio_remap": true,
}

var (
	pathLikeRe = regexp.MustCompile(`(?i)(^|[^a-z])[a-z]:[\\/]|\\\\[^\\\s]+\\|/(home|users|mnt)/|%[a-z]+%|\\users\\`)
	emailRe    = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
)

// 現在の PC のユーザー名・ホスト名（値に含まれていたら、個人情報として扱う）
func ownIdentifiers() []string {
	var ids []string
	if u, err := user.Current(); err == nil {
		n := u.Username
		if i := strings.LastIndex(n, `\`); i >= 0 {
			n = n[i+1:]
		}
		ids = append(ids, n, u.Name)
	}
	if h, err := os.Hostname(); err == nil {
		ids = append(ids, h)
	}
	var out []string
	for _, id := range ids {
		if len(strings.TrimSpace(id)) >= 3 {
			out = append(out, strings.ToLower(strings.TrimSpace(id)))
		}
	}
	return out
}

func suspiciousValue(v string, ids []string) string {
	if pathLikeRe.MatchString(v) {
		return "ファイルのパスらしい文字列"
	}
	if emailRe.MatchString(v) {
		return "メールアドレスらしい文字列"
	}
	lv := strings.ToLower(v)
	for _, id := range ids {
		if strings.Contains(lv, id) {
			return "この PC のユーザー名・ホスト名"
		}
	}
	return ""
}

// metaFindings: 取り除くべきメタデータの項目と、その理由（キーの名前順）
func metaFindings(meta map[string]string) map[string]string {
	ids := ownIdentifiers()
	res := map[string]string{}
	for k, v := range meta {
		if why := suspiciousValue(k+"="+v, ids); why != "" {
			res[k] = why
		} else if !keepMeta[k] {
			res[k] = "許可していない項目（学習の設定・画像の説明文・フォルダ名などが入りうる）"
		}
	}
	return res
}

// AuditLoRA: LoRA のメタデータを調べて、取り除くべき項目を「項目: 理由」の形で返す（ファイルは変えない）
func AuditLoRA(path string) ([]string, error) {
	s, err := openST(path)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	return formatFindings(metaFindings(s.meta)), nil
}

func formatFindings(m map[string]string) []string {
	var out []string
	for k, why := range m {
		out = append(out, k+": "+why)
	}
	sort.Strings(out)
	return out
}

// ScrubLoRA: 個人に結びつきうるメタデータを取り除いて、同じファイルを書き直す（取り除いた項目を返す。何も無ければ、何もしない）
func ScrubLoRA(path string) ([]string, error) {
	s, err := openST(path)
	if err != nil {
		return nil, err
	}
	bad := metaFindings(s.meta)
	if len(bad) == 0 {
		s.Close()
		return nil, nil
	}
	meta := map[string]string{}
	for k, v := range s.meta {
		if _, drop := bad[k]; !drop {
			meta[k] = v
		}
	}
	tmp := path + ".scrub"
	err = writeSafetensors(s, tmp, s.tensors, meta)
	s.Close() // Windows では、開いたままのファイルを、置き換えられない
	if err != nil {
		os.Remove(tmp)
		return nil, err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return nil, err
	}
	return formatFindings(bad), nil
}

// ScrubDeployed: 配置した（コピーした）LoRA のメタデータを整える。元の学習結果は、変えない
func (w *Workspace) ScrubDeployed(files []string) {
	for _, f := range files {
		if removed, err := ScrubLoRA(f); err != nil {
			w.Logf("%s: メタデータの点検に失敗しました: %v", filepath.Base(f), err)
		} else if len(removed) > 0 {
			w.Logf("%s: 個人に結びつきうるメタデータを取り除きました（%d 項目: %s）", filepath.Base(f), len(removed), strings.Join(removed, " / "))
		}
	}
}
