# Changelog / 更新履歴

## Unreleased

### New / 新機能
- **Google Colab training / Colab での学習**: run stage 1/2 training on a Colab runtime (GPU selection, OAuth sign-in, job status/log viewer, automatic download of the trained LoRA and block conversion). Only one Colab job runs at a time. Colab の GPU で学習し、結果を自動で回収・変換します。
- **Target generation model / 利用予定の生成モデル**: pick the checkpoint you will generate with (works without ComfyUI running); its DiT block count is read and the LoRA's target block layout is decided automatically (`_blk40` / `_blk52` conversion after training). 生成に使うモデルを選ぶと、ブロック数を読み取り、LoRA の構造を自動で決めます。
- **Master page tabs / マスター画面のタブ**: the "Master & features" page is split into "Master" and "Generate master" tabs. 「マスター」と「マスター生成」のタブに分けました。
- **Minimum image count / 最低枚数**: the accepted-image count is a minimum, not a fixed number (more is fine). 規定枚数を「最低枚数」に変更（超えてもよい）。
- Japanese→English prompt translation button. 日本語のプロンプトを英語タグに変換するボタン。
- **Automatic run from base to outfits / 土台から衣装入りまで自動で進める**: generates the base images, tags/judges them, trains the base LoRA, sets it as the base, then generates and judges the outfit images; finished steps are skipped and a completed base LoRA is reused instead of retraining. 終わっている工程は飛ばし、学習済みの土台の LoRA は学習し直さずに使います。
- **Delete auto-rejected images / 自動除外の画像の削除**: per-image and "delete all" (with confirmation); deleted images are remembered so they are not re-imported. 1 枚ずつ・まとめて削除できます（削除した画像は、取り込み直しません）。
- Mask-related rules can treat the master's own traits (e.g. the character's hair colour) as allowed. マスターにある特徴（キャラの髪色など）を、除外の対象にしません。
- Freeze diagnostics: if a frame takes over 8 seconds, all goroutine stacks are written to `crash.log`. 画面が 8 秒以上固まったら、内部の状態を crash.log に記録します。

### Colab fixes / Colab の修正
- **Overnight Colab run produced nothing**: the runner was looked for only under `/content` (API runtimes use `/`), and the kernel was deleted right after launch so the runtime looked idle. The runner is now located by search, the kernel is kept alive with a periodic keep-alive, and an unreachable/vanished runtime fails the job instead of waiting forever. 学習ランナーが起動せず、朝まで何も起きなかった不具合。
- **Dependency install failed** (`scipy` had no wheel for Colab's Python): installs prefer binary wheels and retry with only the failing packages relaxed. 依存パッケージのインストールの失敗。
- **Termination check 3/3 failed** because the old proxy kept answering for a few seconds after deletion: it now waits for the proxy to stop; the automatic run continues when the LoRA was already retrieved. 終了の 3 重チェックが早すぎる判定で未合格になり、自動の進行が止まった不具合。
- Progress no longer shows preparation steps as training steps; "updated - ago" shows "just now". 準備の進み具合を、学習のステップと取り違えて表示していた不具合。

### Bug fixes / バグ修正
- **Could not leave the Visual review page**: its key handler covered the whole window and swallowed clicks on the side menu. 目視選別から、ほかのページへ移れなかった不具合。
- **"Delete" did nothing** for outfit prompts, generation LoRAs and exclusion rules (the click was handled after the page had been built). Deletion now applies on the next frame and is saved. 衣装プロンプト・生成用 LoRA・除外ルールの「削除」が効かなかった不具合。
- **Outfit images had a different face every time** when generated without a base LoRA: manual outfit generation now refuses to start until a base LoRA is set. 土台の LoRA なしで衣装入りを生成し、顔が毎回変わっていた不具合（未設定なら生成しません）。
- **"Missing LoRA(s) in local library"** right after "Set as base": LoraManager is now rescanned and the tool waits until it knows the new LoRA. 土台に設定した直後、LoraManager が LoRA を知らずに生成が失敗した不具合。
- The auto-rejected list could freeze the UI with many images (all thumbnails were decoded every frame); only visible rows are drawn now. Button state for images that are no longer shown is released. 自動除外の一覧が多いと画面が固まるおそれ、ボタンの状態が増え続ける点を修正。

### Bug fixes / バグ修正
- **Master image from ComfyUI output was rejected** ("contains nodes that are not allowed" / "differs from the standard layout"): extra standard nodes are allowed, renumbered node IDs are detected by graph links, and non-standard workflows (LLM prompt nodes, wildcards, etc.) are now imported by reading only their settings (model, LoRAs, sampler, negative, size) and rebuilding the standard workflow — foreign nodes are never run. A button lets you explicitly trust unknown node classes. ComfyUI の出力画像をマスターに指定すると、エラーで取り込めなかった不具合。


## v0.9

### New / 新機能
- **Block-count check and automatic matching / ブロック数の確認と自動合わせ**:
  reads the DiT block count (28 = Base, 40, 52) from the safetensors header of the generation checkpoint and of the LoRA's training base. If the training base is smaller, the LoRA is trained on the base as usual and converted afterwards to the checkpoint's layout (`<name>_blk40.safetensors`) by mapping blocks via weight similarity. Warnings compare against the LoRA's own training base, never a fixed 28. CLI: `-remap`.
  生成用チェックポイントと、学習の土台のブロック数を事前に調べ、土台が小さい場合は、学習後に自動で変換します（重みの類似度でブロックを対応づけ）。警告は、固定の 28 ではなく、LoRA の土台と比べて出します。
- **Metadata scrub / メタデータの除去**: deployed LoRA copies keep only an allow-list of metadata; paths, user/host names, e-mail addresses, dataset captions and folder names are removed. CLI: `-audit <file> [-scrub]`.
  配置する LoRA のメタデータを許可項目だけに絞り、個人に結びつきうる情報を取り除きます。
- Master-image generation page, hairstyle variations, trigger-word verification (trigger only vs. trigger + fixed words), folder pickers, settings/theme/English UI, app icon (added since v0.8).

### Bug fixes / バグ修正
- **LoRA did not take effect on 40/52-block checkpoints** (block indices are shifted in expanded Anima variants): now detected beforehand and converted automatically. 拡張版（40/52 ブロック）のチェックポイントで、LoRA が効かなかった不具合。
- **Verification was confounded** by LoraManager's automatic trigger-word injection and by rule negatives (trigger-only looked like 4/4): verification now neutralizes both. 検証が、トリガー語の自動注入とルールのネガティブに影響され、結果が偽の合格になっていた不具合。
- "Invalid character" error when reading the `N:` drive; mojibake in the ai-toolkit folder path; control characters in `settings.ini`. `N:` ドライブでのエラー、ai-toolkit のパスの文字化け、設定ファイルの制御文字。
- Menus/master/rule items could not be selected without a project; window flickered at a wrong position on start-up. プロジェクトなしで項目を選べない、起動時のウィンドウのちらつき。
- `NaN` in ComfyUI PNG workflow JSON broke parsing. ComfyUI の PNG の `NaN` で、読み込みが壊れる不具合。
- Concurrent map reads and a nil dereference between worker and UI threads; button mashing (double deploy/convert/start) could run jobs twice; "use as base" froze the UI during conversion; editor reset from a worker thread could panic. 作業側と画面側の競合、ボタン連打による二重実行、変換中の画面停止、入力欄リセットでの異常終了。
- Corrupt safetensors headers (negative / reversed / out-of-range tensor offsets) could crash conversion; converted files are now verified to have the expected block count; if conversion fails, the original LoRA is still deployed. 壊れた safetensors での異常終了、変換結果の確認、変換失敗時も元の LoRA は配置。
- Very large or malformed files (images, JSON, logs), stalled ComfyUI jobs / training (stall detection), and runaway log files (`crash.log` 1 MB / `tool.log` 4 MB rotation). 巨大・壊れたファイル、止まったジョブの検出、ログの肥大化。

### Security / privacy / セキュリティ・プライバシー
- Allow-list of ComfyUI node classes for imported workflows; path/URL/settings sanitization; YAML escaping; size caps; panic recovery.
- Tagger model downloads are pinned to fixed commits and verified by SHA-256 (the download is aborted on mismatch).
- `build.bat` now uses `-trimpath` so release binaries carry no build-machine paths.
- Output LoRA metadata scrub (above).

## v0.8
- First public release (English/Japanese README, MIT license).
