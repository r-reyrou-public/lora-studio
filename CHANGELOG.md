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
- **Discard all progress / 作成を全部破棄**: on the Home page, deletes the open project's generated images, judgments, trained LoRAs and logs (and its LoRAs deployed to ComfyUI), keeping only the master image and the settings. Asks for confirmation and refuses while a task or training is running. マスターと設定だけ残して、最初から作り直せます。
- **Custom training model input / カスタムモデルの入力欄**: choosing "Custom" now shows the model field (Hugging Face name, or a local Diffusers folder via a folder button) right below the choice, with checks for empty / malformed names, local folders on Colab and folders without `model_index.json`. With a preset, the base model is shown read-only. カスタム指定のモデルの入力欄を、選んだすぐ下に出しました。
- **Visual review of base images / 土台の画像の目視選別**: base (stage 1) images now go through Visual review like outfit images (the master original is still accepted as-is; a checkbox restores the old auto-accept). Accepted base images can be put back in the queue for re-review. 土台の画像も目視選別で選べるようにしました。
- **Regenerate excluded base images / 除外した土台の画像の作り直し**: when the accepted base images fall below the minimum (the number of base patterns, 25), the excluded ones (visually rejected, auto-excluded or deleted) are regenerated with a new seed and judged again — via a button, or automatically in the automatic run (up to 3 rounds per run; the run pauses for visual review, then continues to training when pressed again). 採用が 25 枚に足りなければ、除外した分を作り直します。
- Freeze diagnostics: if a frame takes over 8 seconds, all goroutine stacks are written to `crash.log`. 画面が 8 秒以上固まったら、内部の状態を crash.log に記録します。

### Colab fixes / Colab の修正
- **Log fetch / ログ取得**: when the server ignored the Range header and the log passed 16 MB, it was cut off and could be re-written as a duplicate; now read correctly. A line with no newline can no longer grow the carry-over without limit (64 KB cap) / Range を無視する相手でログが 16MB を超えると、途中で切れて重複して書かれることがあった問題と、改行のない出力で持ち越しが増え続ける問題を修正
- **UI refresh / 画面更新**: a panic in the 1-second refresh task is now logged / 1 秒ごとの更新処理のパニックを記録
- **Overnight Colab run produced nothing**: the runner was looked for only under `/content` (API runtimes use `/`), and the kernel was deleted right after launch so the runtime looked idle. The runner is now located by search, the kernel is kept alive with a periodic keep-alive, and an unreachable/vanished runtime fails the job instead of waiting forever. 学習ランナーが起動せず、朝まで何も起きなかった不具合。
- **Dependency install failed** (`scipy` had no wheel for Colab's Python): installs prefer binary wheels and retry with only the failing packages relaxed. 依存パッケージのインストールの失敗。
- **Termination check 3/3 failed** because the old proxy kept answering for a few seconds after deletion: it now waits for the proxy to stop; the automatic run continues when the LoRA was already retrieved. 終了の 3 重チェックが早すぎる判定で未合格になり、自動の進行が止まった不具合。
- **No GPU available (NO_RUNTIMES)**: the runtime request is retried a configurable number of times at a configurable interval (default 6 times, every 5 minutes; set on the Colab page or `busy_retries` / `busy_wait_min` in `settings.ini`). A "Stop waiting for a GPU" button (Training and Colab pages) cancels the wait; previously the message mentioned a "Stop" button that did not exist, and the manual stop command did not end the wait. 空き待ちは「GPU の空き待ちをやめる」で中止できます（以前は、案内にある「停止」ボタンが無く、手動停止でも待ちが止まりませんでした）。 GPU に空きが無いとき、設定の回数・間隔でやり直します（既定 5 分おきに 6 回）。 Each attempt checks the selected memory type first, then the other one when the GPU has it (e.g. A100: standard → High-RAM); the log shows the order. 毎回、選択中のメモリの種類 → 別の種類（ハイメモリがある GPU のみ）の順に確かめます。
- Progress no longer shows preparation steps as training steps; "updated - ago" shows "just now". 準備の進み具合を、学習のステップと取り違えて表示していた不具合。

### Bug fixes / バグ修正
- **Leaked Colab runtime when a GPU request was cancelled or failed midway**: a runtime that was created after the request (or while stopping) kept consuming compute units; the request is now cancelled (deleted) on any non-refusal failure, and a missing runtime name is filled in so shutdown always runs. Also: two Colab jobs could start at once while the dataset was being prepared; the shutdown check could report "old proxy stopped" when it had merely timed out (and its time limit was too short); a data race in manual termination; a stuck kernel connection on cancel. GPU 確保の中止・失敗のあとに、ランタイムが残って計算単位を使い続ける恐れ、ほか。
- **Regenerated images showed the old picture** (image/thumbnail cache was keyed by path only); the cache now notices replaced files. 同じ名前で作り直した画像が、古いまま表示される不具合。
- **Discard**: no longer deletes other LoRAs whose names merely start with the project LoRA's name (e.g. `x.v2.safetensors`); the old `state.json.bak` no longer comes back; the confirmation is dropped when switching projects; other tasks cannot start while discarding. 破棄が、名前の似た別の LoRA を消す恐れ、ほか。
- **Audit round 2**: trained LoRA download no longer cut off after 60 s and is retried 3 times before the runtime is shut down; logging out is refused while a Colab job runs; token refresh no longer blocks the UI/log; the OAuth callback ignores stray requests; gcloud stderr no longer corrupts the ADC token; "all runtimes stopped" is no longer reported when the list could not be read; ComfyUI: cancelling now removes the queued/running job, images are taken from saved outputs (not previews), duplicate seeds are avoided, jobs without a prompt id are rejected, master-generation negative prompt was doubled; images that failed tagging are no longer treated as passing; switching projects is refused while a task runs and saves/clears the old project's state; NaN input no longer makes saving fail forever; `project.json` is fsynced and backed up; training PID reuse can no longer make the tool kill an unrelated python; relative paths like `stage1/../project.json` in state.json are rejected; duplicate-start check before the dataset is rebuilt; block mapping tie-break is deterministic; requirement names like `pkg<1.0` are skipped correctly on Colab; pasted quoted paths are cleaned. 精査（2 回目）の修正一式。
- **Audit round 3**: training-error detection now looks at errors after the last progress line (also catches crashes before any progress, ignores harmless mid-run warnings); loss-graph downsampling; LoRA metadata with non-string values is now audited/scrubbed; `llm_adapter.blocks.N` keys are no longer remapped as DiT blocks; "stop all runtimes" waits for the running job's own shutdown instead of overlapping with it; Colab retry settings are captured at job start; per-frame file reads removed (checkpoint block counts, HF token check); folder-picker flag made thread-safe; tagger install no longer stays "running" after an internal error. 精査（3 回目）の修正。
- **Hangs / leftovers**: tagger output lines over 64 KB (e.g. many images) no longer stall the tool; stopping a task now kills the whole process tree; ``-only progress output is split into lines; partial downloads and an unclosed log file on a failed start are cleaned up. タグ付けの出力が長いと止まる不具合、停止時に子孫プロセスが残る不具合、ほか。
- Undo history no longer points at regenerated base images; base-image regeneration refuses to start while another task runs; auto-run no longer stays "running" after an internal error; "delete all auto-rejected" saves once instead of per image; copying base images no longer blocks the UI. 取り消し履歴・多重起動・異常終了後の状態・保存回数・画面停止の修正。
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
