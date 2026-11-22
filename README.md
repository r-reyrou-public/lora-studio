<p align="center"><img src="assets/icon.png" width="96" alt="LoRA Studio icon"></p>

# LoRA Studio

**English** | [日本語](README.ja.md)

A Windows desktop tool that automates building a **character LoRA** for the **Anima** image model,
using **ComfyUI** for image generation and **ai-toolkit** for training. It is written in Go with the
[Gio](https://gioui.org) GUI toolkit and targets a single consumer GPU (12 GB VRAM).

It turns a hand-made workflow — set up a master image, generate a varied dataset, weed out bad images,
write captions, train, deploy — into one guided, resumable application.

> **Status:** early version. It works end to end on the author's setup, but expect rough edges.
> See [Limitations](#limitations).

## Why

Training a character LoRA that keeps its hair and eye colour no matter what outfit is prompted is mostly
dataset work: many outfits with strong colours, no animal ears, no odd eyes, no stray inner hair colour,
consistent captions. LoRA Studio encodes those lessons as rules you can edit, so the process is repeatable
for the next character.

## Features

- **Per-character projects** that resume where you left off (`project.json` + `state.json`).
- **Master image import**: reads the ComfyUI prompt embedded in a PNG and extracts the character tags,
  style, negative prompt, LoRA stack and sampler settings.
- **Two-stage method**
  1. *Base*: expression / angle / lighting variations of the master (via LivePortrait) → a short base LoRA.
  2. *Main*: outfit-diverse images generated with the base LoRA → filtered → trained from scratch
     (the base images are kept in the final dataset).
- **Outfit-driven generation**: paste outfit prompts, the tool varies pose and background and caps how
  much of the dataset one outfit may take.
- **Exclusion rules stored as data** (enable/disable, thresholds, tags, negative/positive additions):
  animal ears, inner hair colour, odd eyes, dark eyes, missing bangs, large bust, nudity/underwear/swimwear,
  off-model body type. Add your own tag rules in the UI.
- **Automatic filtering** using the [WD tagger](https://huggingface.co/SmilingWolf/wd-swinv2-tagger-v3)
  (ONNX, CPU by default) plus anime-face detection for simple eye measurements. Suspicious images go to a
  *needs check* queue instead of being dropped silently; auto-excluded images can be restored one by one.
- **Visual review screen**: one image at a time at original size, keyboard driven, with undo.
- **Caption builder** with switchable groups (hair colour / hairstyle / eyes / body / face / skin / free tags).
  Default policy: **features you want fixed (hair colour, eyes) are *not* written in captions** so the trigger
  word absorbs them; **features you want to change (hairstyle, outfit, expression) are written**. Eye tags are
  dropped automatically for closed-eye images; background colour is named from the actual image.
- **Hairstyle variations**: a list of hairstyles is mixed into the generated images (hair colour and eyes stay
  fixed, only the hairstyle changes) and written into those images' captions, so the hairstyle is not absorbed
  by the trigger.
- **Trigger-word management**: validation, warnings for common words / generic fragments (such as `char`, `girl`) / Danbooru tags / duplicates, and
  automatic caption rewriting when you rename it.
- **Training launcher** that runs ai-toolkit as a detached process, reads its log for progress, ETA and a
  loss graph, and survives closing the app.
- **Deploy**: copy finished LoRAs into ComfyUI and register them in LoraManager. The registered word is one chip:
  the trigger only, or *trigger + hair colour + eyes* (never the hairstyle, so changing the hairstyle does not clash).
- **Checkpoint structure check**: Anima comes in 28-block (Base), 40-block and 52-block variants whose block indices are shifted,
  so a LoRA trained on Base does not work correctly on the larger ones. The tool reads the checkpoint's safetensors header,
  shows its block count (and sorts checkpoints matching the LoRA's training base first), and warns only when it differs from the base the LoRA was trained on (28 for Anima-Base by default; configurable, and read from the LoRA file during verification).
- **Automatic block matching**: the tool checks block counts beforehand. If the LoRA's training base is smaller than the checkpoint you generate with (e.g. trained on 28 blocks, generating on 40), it trains on the base as usual and, when training finishes, converts the LoRA automatically (`<name>_blk40.safetensors`) by mapping each original block to its position in the larger checkpoint via weight similarity (CLI: `-remap`). Both files are deployed. If no matching reference checkpoint is found, it says so instead of guessing.
- **Metadata scrub**: when a LoRA is deployed to ComfyUI, its safetensors metadata is reduced to an allow-list (format, version, name, base model, step count, hashes); anything that could identify you (folder paths, user/host name, e-mail addresses, training settings, dataset captions/folder names) is removed from the deployed copy. Weights are untouched and the original training output is left as is. Check any file with `lorastudio_cli.exe -audit <file>` (add `-scrub` to clean it).
- **Verification**: generates strongly coloured outfit prompts with "trigger only" and "trigger + hair colour + eyes"
  using the same seeds, judges them with the tagger, and recommends which words to register.
- **Environment check** on startup with one-click setup for the tagging environment.
- Light / dark / follow-system theme, **Japanese / English UI**, adjustable text size, remembered window
  position and size, settings in a plain **INI** file.

## Requirements

- Windows 10 / 11, an NVIDIA GPU (12 GB VRAM or more recommended).
- [ComfyUI](https://github.com/comfyanonymous/ComfyUI) reachable over its HTTP API, with:
  - an Anima-family checkpoint,
  - [ComfyUI-Lora-Manager](https://github.com/willmiao/ComfyUI-Lora-Manager),
  - `comfyui-advancedliveportrait` (only needed for the base stage).
- [ai-toolkit](https://github.com/ostris/ai-toolkit) with a working PyTorch + CUDA environment.
- Python 3.10 – 3.13 on `PATH` (used to create the tagging environment).
- Go 1.24 or newer, to build from source.

Model files and their licenses are your responsibility. This repository does not redistribute any model.

## Build

```bat
build.bat
```

This produces:

- `lorastudio.exe` — the GUI (no console window),
- `lorastudio_cli.exe` — console build for `-selftest` and `-install-tagger`.

Start the GUI with `start_lorastudio.bat` or by running `lorastudio.exe`. The `helpers\` folder must stay
next to the executable.

## First run

1. Open **Environment** and set the ComfyUI URL / folder and the ai-toolkit folder. Press **Re-check**.
2. If the tagger is missing, press **Install**. It creates a dedicated Python virtual environment inside
   `tagger_env\` (it never touches the ai-toolkit environment) and downloads the WD tagger model
   (~450 MB) and an anime-face cascade.
3. Go to **Home**, create a project (name + trigger word).
4. **Master & Features**: choose a master PNG made in ComfyUI, review the extracted tags, pick which
   groups go into captions.
5. **Exclusion Rules** and **Outfits & Generation**: adjust rules, paste 3–4 strongly coloured outfit prompts.
6. **Generate & Filter**: generate the base set, filter it, then train the base LoRA on the
   **Training** page (or point to an existing LoRA as the base).
7. Generate outfit images, filter, and do the **Visual Review** until you reach the target count.
8. Run the main training, then use **Done** to copy the prompt prefix and deploy the LoRA.

Review keys: `→`/`←` next/previous, `A`/`Enter` accept, `D`/`Delete` reject, `Ctrl+Z` undo,
`F` fit/1:1, mouse wheel or `+`/`-` zoom, drag to pan.

## Settings

Stored in `%APPDATA%\LoRAStudio\settings.ini`, created on first run:

```ini
[general]
lang=en              ; ja | en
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

[window]
x=100
y=100
width=1280
height=860
maximized=false
valid=true
```

Lines starting with `;` or `#` are comments. The same options are available on the **Settings** page.

## Project layout

```text
<projects root>\<character>\
├─ project.json          settings: features, trigger word, rules, outfits, generation/training options
├─ state.json            progress: image states, review cursor, undo stack
├─ master\               the master image and its extracted workflow
├─ stage1\               base images and training data
├─ stage2\
│  ├─ generated\         everything the generator produced
│  ├─ accepted\          images you accepted
│  ├─ rejected_auto\     auto-excluded images (restorable)
│  └─ rejected_manual\   images you rejected
├─ loras\                trained LoRAs (final and intermediate steps)
└─ logs\                 tool and training logs
```

Copying the folder elsewhere is enough to move a project.

## How filtering works

Each generated image is tagged with the WD tagger. Each enabled rule then looks at the tag confidences:

- at or above the rule's **auto-exclude** threshold → excluded (restorable),
- at or above its **needs-check** threshold → shown first in the review queue.

Two measurements complement the tags: an eye-pair comparison (hue / saturation / brightness difference
inside the detected face) and a check for a different colour next to dark hair. Both are heuristics, so they
only *flag* images for review. The thresholds ship with defaults tuned on a small set of real images and can
be edited on the **Exclusion Rules** page.

## Self-test

```bat
lorastudio_cli.exe -selftest
```

Optional environment variables for tests that use your own files:

- `LORASTUDIO_TEST_MASTER` — a ComfyUI-made PNG with an embedded prompt,
- `LORASTUDIO_TEST_TRAINLOG` — an ai-toolkit training log.

Extra command-line arguments are folders of sample images for the face / eye measurement test.

## Changelog

See [CHANGELOG.md](CHANGELOG.md) for what changed in each version (v0.9 adds automatic block matching, metadata scrubbing and many bug fixes).

## Limitations

- Windows only (window placement and process handling use Win32).
- Eye measurement is a simple heuristic; dark-eye detection relies on tags only and the measurement is
  disabled by default.
- Whether trigger-word-only captions (no hair / eye tags) beat captions with those tags has not been
  verified for every character; the caption groups are switchable so you can compare.
- No automatic quality evaluation of the trained LoRA yet; comparing outputs at fixed seeds is manual.
- The UI strings are translated by a dictionary; untranslated strings fall back to Japanese.

## Contributing

Issues and pull requests are welcome. Please run `lorastudio_cli.exe -selftest`, `go test -run Robust .` and `go vet ./...`
before submitting, and keep personal paths, e-mail addresses and tokens out of commits.

## License

[MIT](LICENSE)

## Security notes

LoRA Studio treats everything it reads as untrusted data:

- **Master images** carry an embedded ComfyUI workflow that the tool re-submits to ComfyUI. Only a fixed allow-list of
  standard node types is accepted; anything else (custom nodes that could run code), out-of-range numbers (huge image
  sizes, step counts), oversized or malformed graphs are refused. Add node types you trust yourself under
  `[security] allow_node_classes` in `settings.ini`.
- **Project files** (`project.json`, `state.json`) are validated on open: paths pointing outside the project are dropped,
  the ai-toolkit / ComfyUI locations and the ComfyUI URL come from your own `settings.ini` (not from the project), the
  trigger word and project name are checked, list sizes are capped, and values written into the training YAML are escaped.
- **Servers and downloads**: response sizes are capped, downloads go to a temporary file first, and the model download
  and `pip` run in a dedicated environment (`--only-binary`).
- **Training**: the dataset is verified before starting (broken images, empty captions), free disk / GPU memory are
  checked, a previous run with the same name is moved aside, and a stalled log is reported.

Run `go test -run "Robust|Security" .` to exercise these checks.
