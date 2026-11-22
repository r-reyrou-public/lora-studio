# LoRA Studio

[English](README.md) | **日本語**

**Anima** 画像モデル向けの**キャラクター LoRA** 作成を自動化する Windows 用のデスクトップツールです。
画像の生成は **ComfyUI**、学習は **ai-toolkit** を使います。Go と [Gio](https://gioui.org) で書かれていて、
一般的な GPU 1 枚（VRAM 12GB）を想定しています。

マスター画像の設定、多様なデータセットの生成、不要な画像の除外、キャプション作成、学習、配置までの
手作業を、再開できる 1 つのアプリにまとめます。

> **状態:** 初期版です。作者の環境では最後まで動きますが、粗い部分があります。[制限事項](#制限事項)を参照してください。

## 機能

- キャラごとのプロジェクト（前回の続きから再開）
- マスター画像の PNG に埋め込まれた ComfyUI のプロンプトから、特徴・画風・ネガティブ・LoRA・生成条件を取得
- 2 段階方式（土台の LoRA → 衣装入りの画像を生成して選別 → 本学習）
- 衣装プロンプトを貼り付けて生成（ポーズ・背景の入れ替え、1 つの衣装の上限枚数）
- 設定データとしての除外ルール（獣耳、インナーカラー、オッドアイ、暗い瞳、前髪なし、胸が大きい、裸・下着・水着、体型から外れるもの。画面で追加・変更）
- WD タガーと顔検出による自動判定。怪しい画像は「要確認」に回し、自動除外した画像は 1 枚ずつ戻せる
- 目視選別の画面（1 枚ずつ元の大きさで表示、キー操作、取り消し）
- グループごとに切り替えられるキャプション作成（髪・瞳・体型・顔・肌・自由記述）
- トリガーワードの検査と、変更時のキャプションの書き換え
- ai-toolkit を別プロセスで起動して、進捗・残り時間・loss のグラフを表示（ツールを閉じても学習は続く）
- ComfyUI への配置と LoraManager への登録
- 起動時の環境チェック（タグ付け環境はワンクリックで導入）
- ライト／ダーク／システム追従、日本語／英語、文字サイズ、画面位置の記憶、INI 形式の設定

## 必要なもの

- Windows 10 / 11、NVIDIA の GPU（VRAM 12GB 以上を推奨）
- HTTP API に接続できる [ComfyUI](https://github.com/comfyanonymous/ComfyUI)（Anima 系のチェックポイント、
  [ComfyUI-Lora-Manager](https://github.com/willmiao/ComfyUI-Lora-Manager)、土台の生成には `comfyui-advancedliveportrait`）
- PyTorch と CUDA が動く [ai-toolkit](https://github.com/ostris/ai-toolkit)
- `PATH` にある Python 3.10〜3.13（タグ付け環境の作成に使う）
- ソースからビルドするための Go 1.24 以降

モデルのファイルとそのライセンスは、各自で確認してください。このリポジトリはモデルを配布しません。

## ビルド

```bat
build.bat
```

`lorastudio.exe`（画面用）と、`-selftest`・`-install-tagger` 用の `lorastudio_cli.exe` ができます。
`start_lorastudio.bat` か `lorastudio.exe` で起動します。`helpers\` フォルダは、実行ファイルの隣に置いてください。

## 最初に行うこと

1. 「環境チェック」で、ComfyUI の URL・フォルダと ai-toolkit のフォルダを設定し、「再確認」を押す。
2. タグ付け環境が未導入なら「導入する」を押す（`tagger_env\` に専用の Python 環境と WD モデル約 450MB を入れます。ai-toolkit の環境には触れません）。
3. 「ホーム」でプロジェクト（名前とトリガーワード）を作る。
4. 「マスター・特徴」でマスターの PNG を選び、取り出されたタグを確認して、キャプションに入れるグループを選ぶ。
5. 「除外ルール」「衣装・生成設定」で、ルールを調整し、色の強い衣装プロンプトを 3〜4 つ貼る。
6. 「生成と判定」で土台を生成・判定し、「学習」で土台の LoRA を作る（既存の LoRA を土台に指定してもよい）。
7. 衣装入りの画像を生成・判定し、規定枚数に届くまで「目視選別」を行う。
8. 本学習のあと、「完了」でプロンプトの先頭をコピーし、LoRA を配置する。

選別のキー: `→`/`←` 次・前、`A`/`Enter` 採用、`D`/`Delete` 除外、`Ctrl+Z` 取り消し、`F` 全体表示/等倍、ホイールか `+`/`-` で拡大縮小、ドラッグで移動。

## 設定

`%APPDATA%\LoRAStudio\settings.ini` に、初回起動時に作られます。

```ini
[general]
lang=ja              ; ja | en
theme=system         ; system | light | dark
text_size=14
root=C:\Users\you\LoRAStudio\projects
last_project=
open_last=true
remember_window=true

[paths]
comfy_url=http://127.0.0.1:8188
comfy_dir=C:\path\to\ComfyUI
ai_toolkit=C:\path\to\ai-toolkit
```

`;` と `#` で始まる行はコメントです。同じ項目は、「設定」の画面でも変えられます。

## 制限事項

- Windows 専用です。
- 瞳の測定は簡易な方法です。暗い瞳の判定はタグだけに頼り、測定は既定で無効です。
- トリガーワードだけのキャプション（髪・瞳のタグなし）が、タグ付きより良いかは、キャラごとには検証していません。グループは切り替えられるので、比べてください。
- 学習した LoRA の品質の自動評価はまだありません。
- 画面の文言の翻訳は辞書方式で、未翻訳の文言は日本語のまま出ます。

## ライセンス

[MIT](LICENSE)
