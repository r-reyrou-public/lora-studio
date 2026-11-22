# LoRA Studio

A Windows GUI tool (Go + [Gio](https://gioui.org)) that automates the manual workflow of building a character LoRA
for the **Anima** model with **ComfyUI** and **ai-toolkit** (12 GB VRAM target).

Anima 系モデル向けのキャラクター LoRA 作成（ComfyUI + ai-toolkit、VRAM 12GB 想定）を、GUI にまとめたツールです。

## Features / 機能

- Per-character projects (resume where you left off) / キャラごとのプロジェクト（前回の続きから再開）
- Master image → settings extracted from the ComfyUI prompt embedded in the PNG / マスター画像の埋め込みプロンプトから設定を取得
- Two-stage method: base LoRA (1000 steps) → outfit-diverse dataset → main training / 2 段階方式
- Exclusion rules as editable data (tag checks via WD tagger, anime-face detection for eye measurements) / 除外ルール（設定データ）
- Visual review screen (original size, keyboard driven) / 目視選別の画面
- Caption builder with switchable groups (hair / eyes / body …) / キャプションのグループ設定
- Training launcher with progress and loss graph / 学習の起動と進捗表示
- Deploy to ComfyUI and register in LoraManager / ComfyUI への配置と LoraManager への登録
- Light / dark / follow-system theme, Japanese / English UI, window position memory, INI settings

## Requirements / 必要なもの

- Windows 10/11, Go 1.22+ (to build)
- [ComfyUI](https://github.com/comfyanonymous/ComfyUI) (API reachable) with the Anima checkpoint and
  ComfyUI-Lora-Manager (and `comfyui-advancedliveportrait` for the base stage)
- [ai-toolkit](https://github.com/ostris/ai-toolkit) with a working PyTorch/CUDA environment
- Python 3.10–3.13 (the tool can create a dedicated tagger environment for you)

Models and licenses are your responsibility; nothing here redistributes model files.

## Build / ビルド

```bat
build.bat
```

Produces `lorastudio.exe` (GUI) and `lorastudio_cli.exe` (`-selftest`, `-install-tagger`).
Start with `start_lorastudio.bat`.

## Settings / 設定

`%APPDATA%\LoRAStudio\settings.ini` (created on first run):

```ini
[general]
lang=ja            ; ja | en
theme=system       ; system | light | dark
root=C:\Users\you\LoRAStudio\projects

[paths]
comfy_url=http://127.0.0.1:8188
comfy_dir=C:\path\to\ComfyUI
ai_toolkit=C:\path\to\ai-toolkit
```

Paths for ComfyUI and ai-toolkit can also be set on the **Environment** page.

## Self-test

```bat
lorastudio_cli.exe -selftest
```

Optional environment variables for tests that need your own files:
`LORASTUDIO_TEST_MASTER` (a ComfyUI-made PNG), `LORASTUDIO_TEST_TRAINLOG` (an ai-toolkit log);
extra arguments are folders of sample images.

## Status

Early version. Eye measurement is a simple heuristic: it sends suspicious images to "needs check"
instead of excluding them automatically.

## License

[MIT](LICENSE)
