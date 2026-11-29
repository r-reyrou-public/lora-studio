#!/usr/bin/env python
# -*- coding: utf-8 -*-
"""
LoRA 学習用データセット＆キャプション(.txt) 全自動生成スクリプト
(ComfyUI API + AdvancedLivePortrait + Anima / MOSS i2i)

使い方:
  1. ComfyUI を起動しておく (通常 http://127.0.0.1:8188)
  2. dataset_presets.json の character_settings (character_name, trigger_word, character_features_*) を編集
  3. run_dataset_generator.bat をダブルクリック、またはコマンドラインから実行:
     python generate_lora_dataset.py --image "マスター絵のパス.png" --model anima
     python generate_lora_dataset.py --image "マスター絵のパス.png" --model moss
"""

import argparse
import json
import os
import random
import shutil
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
from pathlib import Path


DEFAULT_COMFY_URL = "http://127.0.0.1:8188"


def check_server(base_url: str) -> bool:
    try:
        req = urllib.request.Request(f"{base_url}/system_stats", method="GET")
        with urllib.request.urlopen(req, timeout=5) as resp:
            return resp.status == 200
    except Exception:
        return False


def upload_image(base_url: str, image_path: Path) -> str:
    """マスター画像を ComfyUI の input フォルダへ API アップロードする"""
    boundary = f"----WebKitFormBoundary{uuid.uuid4().hex}"
    filename = image_path.name
    file_bytes = image_path.read_bytes()

    body = (
        f"--{boundary}\r\n"
        f'Content-Disposition: form-data; name="image"; filename="{filename}"\r\n'
        f"Content-Type: image/png\r\n\r\n"
    ).encode("utf-8") + file_bytes + (
        f"\r\n--{boundary}\r\n"
        f'Content-Disposition: form-data; name="overwrite"\r\n\r\n'
        f"true\r\n"
        f"--{boundary}--\r\n"
    ).encode("utf-8")

    req = urllib.request.Request(
        f"{base_url}/upload/image",
        data=body,
        headers={"Content-Type": f"multipart/form-data; boundary={boundary}"},
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=30) as resp:
        result = json.loads(resp.read().decode("utf-8"))
        return result["name"]


def build_api_prompt_anima(
    uploaded_image_name: str,
    char_features: str,
    variation_prompt: str,
    lp_params: dict,
    denoise: float,
    seed: int,
    save_prefix: str,
    ckpt_name: str = "Anima\\animaDeltaMix38BQwen0_deltamixV70.safetensors",
) -> dict:
    """Anima 用の ComfyUI API Prompt 辞書を構築する"""
    quality_prefix = (
        "masterpiece, best quality, newest, score_7, safe, "
        "professional quality, anime style, clean lineart, crisp outlines, balanced shading, "
        "polished anime illustration, @NJSW33T, very aesthetic, MeIoN Style Type-II"
    )
    full_positive = f"{quality_prefix},\n{char_features},\n{variation_prompt}"
    negative_prompt = (
        "(jewelry:1.4), (accessories:1.4), (earrings:1.4), (necklace:1.4), (choker:1.4), "
        "(hair ornament:1.4), (hairpin:1.4), (hairclip:1.4), (hairband:1.3), (headband:1.3), "
        "(hair ribbon:1.3), (bow:1.3), (tiara:1.3), (crown:1.3), (brooch:1.3), (pendant:1.3), "
        "(bracelet:1.3), (ring:1.3), (piercing:1.3), (glasses:1.3), (collar:1.3), white background, "
        "(blonde hair:1.5), (brown hair:1.4), (colored hair:1.4), (multicolored hair:1.5), (two-tone hair:1.5), (streaked hair:1.5), (colored inner hair:1.5), (gradient hair:1.4), (red hair:1.4), (pink hair:1.4), (green hair:1.4), (purple hair:1.4), (orange hair:1.4), (white hair:1.4), (grey hair:1.4), (red eyes:1.4), (green eyes:1.4), (brown eyes:1.4), (purple eyes:1.4), (yellow eyes:1.4), (heterochromia:1.5), "
        "(large breasts:1.8), (huge breasts:1.8), (big breasts:1.7), (medium breasts:1.5), (cleavage:1.5), (tight shirt:1.4), (curvy:1.4), "
        "score_3, score_2, score_1, worst quality, low quality, blurry, jpeg artifacts, "
        "chromatic aberration, artist name, signature, watermark, text, logo, bad anatomy, "
        "bad proportions, deformed face, asymmetrical eyes, cross-eyed, deformed eyes, "
        "extra fingers, missing fingers, bad hands, hands near face, face obscured by hair"
    )

    return {
        "3": {
            "class_type": "CheckpointLoaderSimple",
            "inputs": {"ckpt_name": ckpt_name},
        },
        "10": {
            "class_type": "CLIPLoader",
            "inputs": {
                "clip_name": "qwen_3_06b_base.safetensors",
                "type": "stable_diffusion",
                "device": "default",
            },
        },
        "12": {
            "class_type": "VAELoader",
            "inputs": {"vae_name": "qwen_image_vae.safetensors"},
        },
        "20": {
            "class_type": "LoraLoader",
            "inputs": {
                "model": ["3", 0],
                "clip": ["10", 0],
                "lora_name": "Anima\\Anima_NIJI_SWEET_SPOT_v5.safetensors",
                "strength_model": 0.50,
                "strength_clip": 0.50,
            },
        },
        "21": {
            "class_type": "LoraLoader",
            "inputs": {
                "model": ["20", 0],
                "clip": ["20", 1],
                "lora_name": "Anima\\anima-base-1-masterpiece-v51.safetensors",
                "strength_model": 0.70,
                "strength_clip": 0.70,
            },
        },
        "22": {
            "class_type": "LoraLoader",
            "inputs": {
                "model": ["21", 0],
                "clip": ["21", 1],
                "lora_name": "Anima\\MeIoN_Anima.safetensors",
                "strength_model": 0.80,
                "strength_clip": 0.80,
            },
        },
        "45": {
            "class_type": "LoadImage",
            "inputs": {"image": uploaded_image_name},
        },
        "46": {
            "class_type": "ExpressionEditor",
            "inputs": {
                "src_image": ["45", 0],
                "rotate_pitch": float(lp_params.get("rotate_pitch", 0.0)),
                "rotate_yaw": float(lp_params.get("rotate_yaw", 0.0)),
                "rotate_roll": float(lp_params.get("rotate_roll", 0.0)),
                "blink": float(lp_params.get("blink", 0.0)),
                "eyebrow": float(lp_params.get("eyebrow", 0.0)),
                "wink": float(lp_params.get("wink", 0.0)),
                "pupil_x": float(lp_params.get("pupil_x", 0.0)),
                "pupil_y": float(lp_params.get("pupil_y", 0.0)),
                "aaa": float(lp_params.get("aaa", 0.0)),
                "eee": float(lp_params.get("eee", 0.0)),
                "woo": float(lp_params.get("woo", 0.0)),
                "smile": float(lp_params.get("smile", 0.0)),
                "src_ratio": 1.0,
                "sample_ratio": 1.0,
                "sample_parts": "OnlyExpression",
                "crop_factor": 1.7,
                "half_precision": False,
            },
        },
        "47": {
            "class_type": "VAEEncode",
            "inputs": {
                "pixels": ["46", 0],
                "vae": ["12", 0],
            },
        },
        "8": {
            "class_type": "CLIPTextEncode",
            "inputs": {
                "clip": ["22", 1],
                "text": full_positive,
            },
        },
        "40": {
            "class_type": "CLIPTextEncode",
            "inputs": {
                "clip": ["22", 1],
                "text": negative_prompt,
            },
        },
        "13": {
            "class_type": "KSampler",
            "inputs": {
                "model": ["22", 0],
                "positive": ["8", 0],
                "negative": ["40", 0],
                "latent_image": ["47", 0],
                "seed": seed,
                "steps": 35,
                "cfg": 4.0,
                "sampler_name": "dpmpp_2m_sde_gpu",
                "scheduler": "simple",
                "denoise": float(denoise),
            },
        },
        "14": {
            "class_type": "VAEDecode",
            "inputs": {
                "samples": ["13", 0],
                "vae": ["12", 0],
            },
        },
        "2": {
            "class_type": "SaveImage",
            "inputs": {
                "images": ["14", 0],
                "filename_prefix": save_prefix,
            },
        },
    }


def build_api_prompt_moss(
    uploaded_image_name: str,
    char_features: str,
    variation_prompt: str,
    lp_params: dict,
    denoise: float,
    seed: int,
    save_prefix: str,
    unet_name: str = "MOSS\\moss_image_sft_int8_convrot.safetensors",
) -> dict:
    """MOSS 用の ComfyUI API Prompt 辞書を構築する"""
    quality_prefix = (
        "@NJSW33T, MeIoN Style Type-II. A professional-quality anime-style illustration "
        "with crisp, clean lineart and balanced cel shading, polished character design."
    )
    full_positive = f"{quality_prefix}\n{char_features}.\n{variation_prompt}"
    negative_prompt = (
        "jewelry, accessories, earrings, necklace, choker, collar, hair ornament, hairpin, "
        "hairclip, hairband, headband, hair ribbon, bow, tiara, crown, brooch, pendant, "
        "bracelet, ring, piercing, glasses, white background, "
        "worst quality, low quality, blurry, jpeg artifacts, chromatic aberration, watermark, "
        "text, signature, logo, bad anatomy, bad proportions, deformed face, asymmetrical eyes, "
        "cross-eyed, extra fingers, missing fingers, bad hands, hands near face, face obscured by hair"
    )

    return {
        "40": {
            "class_type": "UNETLoader",
            "inputs": {
                "unet_name": unet_name,
                "weight_dtype": "default",
            },
        },
        "10": {
            "class_type": "CLIPLoader",
            "inputs": {
                "clip_name": "qwen3.5_9b_w4a8_gptq.safetensors",
                "type": "moss_image",
                "device": "default",
            },
        },
        "12": {
            "class_type": "VAELoader",
            "inputs": {"vae_name": "flux2-vae_small.safetensors"},
        },
        "20": {
            "class_type": "LoraLoader",
            "inputs": {
                "model": ["40", 0],
                "clip": ["10", 0],
                "lora_name": "MOSS\\NIJI SWEET SPOT_MOSS_V1B.safetensors",
                "strength_model": 0.60,
                "strength_clip": 0.60,
            },
        },
        "21": {
            "class_type": "LoraLoader",
            "inputs": {
                "model": ["20", 0],
                "clip": ["20", 1],
                "lora_name": "MOSS\\Moss-Afterlight-V1.safetensors",
                "strength_model": 0.70,
                "strength_clip": 0.70,
            },
        },
        "22": {
            "class_type": "LoraLoader",
            "inputs": {
                "model": ["21", 0],
                "clip": ["21", 1],
                "lora_name": "MOSS\\MeIoN_MOSS.safetensors",
                "strength_model": 0.50,
                "strength_clip": 0.50,
            },
        },
        "45": {
            "class_type": "LoadImage",
            "inputs": {"image": uploaded_image_name},
        },
        "46": {
            "class_type": "ExpressionEditor",
            "inputs": {
                "src_image": ["45", 0],
                "rotate_pitch": float(lp_params.get("rotate_pitch", 0.0)),
                "rotate_yaw": float(lp_params.get("rotate_yaw", 0.0)),
                "rotate_roll": float(lp_params.get("rotate_roll", 0.0)),
                "blink": float(lp_params.get("blink", 0.0)),
                "eyebrow": float(lp_params.get("eyebrow", 0.0)),
                "wink": float(lp_params.get("wink", 0.0)),
                "pupil_x": float(lp_params.get("pupil_x", 0.0)),
                "pupil_y": float(lp_params.get("pupil_y", 0.0)),
                "aaa": float(lp_params.get("aaa", 0.0)),
                "eee": float(lp_params.get("eee", 0.0)),
                "woo": float(lp_params.get("woo", 0.0)),
                "smile": float(lp_params.get("smile", 0.0)),
                "src_ratio": 1.0,
                "sample_ratio": 1.0,
                "sample_parts": "OnlyExpression",
                "crop_factor": 1.7,
                "half_precision": False,
            },
        },
        "47": {
            "class_type": "VAEEncode",
            "inputs": {
                "pixels": ["46", 0],
                "vae": ["12", 0],
            },
        },
        "8": {
            "class_type": "CLIPTextEncode",
            "inputs": {
                "clip": ["22", 1],
                "text": full_positive,
            },
        },
        "48": {
            "class_type": "CLIPTextEncode",
            "inputs": {
                "clip": ["22", 1],
                "text": negative_prompt,
            },
        },
        "13": {
            "class_type": "KSampler",
            "inputs": {
                "model": ["22", 0],
                "positive": ["8", 0],
                "negative": ["48", 0],
                "latent_image": ["47", 0],
                "seed": seed,
                "steps": 35,
                "cfg": 3.5,
                "sampler_name": "er_sde",
                "scheduler": "simple",
                "denoise": float(denoise),
            },
        },
        "14": {
            "class_type": "VAEDecode",
            "inputs": {
                "samples": ["13", 0],
                "vae": ["12", 0],
            },
        },
        "2": {
            "class_type": "SaveImage",
            "inputs": {
                "images": ["14", 0],
                "filename_prefix": save_prefix,
            },
        },
    }


def queue_prompt(base_url: str, prompt_dict: dict, client_id: str) -> str:
    payload = json.dumps({"prompt": prompt_dict, "client_id": client_id}).encode("utf-8")
    req = urllib.request.Request(
        f"{base_url}/prompt",
        data=payload,
        headers={"Content-Type": "application/json"},
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=30) as resp:
        data = json.loads(resp.read().decode("utf-8"))
        return data["prompt_id"]


def wait_for_completion(base_url: str, prompt_id: str, timeout_sec: int = 600) -> dict:
    start = time.time()
    while time.time() - start < timeout_sec:
        req = urllib.request.Request(f"{base_url}/history/{prompt_id}", method="GET")
        with urllib.request.urlopen(req, timeout=15) as resp:
            history = json.loads(resp.read().decode("utf-8"))
            if prompt_id in history:
                return history[prompt_id]
        time.sleep(1.5)
    raise TimeoutError(f"Prompt {prompt_id} timed out after {timeout_sec}s.")


def download_output_image(base_url: str, img_info: dict, dest_path: Path):
    params = urllib.parse.urlencode(
        {
            "filename": img_info["filename"],
            "subfolder": img_info.get("subfolder", ""),
            "type": img_info.get("type", "output"),
        }
    )
    req = urllib.request.Request(f"{base_url}/view?{params}", method="GET")
    with urllib.request.urlopen(req, timeout=30) as resp:
        dest_path.write_bytes(resp.read())


def build_caption(char_settings: dict, preset: dict) -> str:
    """
    LoRA学習の鉄則に基づくキャプション構築:
    [トリガーワード], [基本属性(1girl, solo)], [アングル・表情・照明の差分タグ], [服装・背景タグ]
    ※髪色・目の色・顔立ちは絶対に含めない（トリガーワードに100%吸収させるため）
    """
    parts = [
        char_settings["trigger_word"],
        char_settings.get("gender_base_tag", "1girl, solo"),
        preset["caption_tags"],
        char_settings.get(
            "base_outfit_and_bg_tags",
            "waist up, white t-shirt, simple background, slate-blue background",
        ),
    ]
    seen = set()
    cleaned = []
    for part in parts:
        for tag in part.split(","):
            t = tag.strip()
            if t and t.lower() not in seen:
                seen.add(t.lower())
                cleaned.append(t)
    return ", ".join(cleaned)


def main():
    parser = argparse.ArgumentParser(
        description="マスター絵1枚からLoRA学習用データセット(25パターン)＋キャプション(.txt)を全自動生成します"
    )
    parser.add_argument(
        "--image",
        required=True,
        help="ベースとなるマスター絵 (.png / .jpg) のファイルパス",
    )
    parser.add_argument(
        "--model",
        choices=["anima", "moss"],
        default="anima",
        help="使用するベースモデル (anima または moss)",
    )
    parser.add_argument(
        "--presets",
        default="dataset_presets.json",
        help="プリセット設定JSONファイルのパス (デフォルト: dataset_presets.json)",
    )
    parser.add_argument(
        "--url",
        default=DEFAULT_COMFY_URL,
        help=f"ComfyUI サーバーURL (デフォルト: {DEFAULT_COMFY_URL})",
    )
    parser.add_argument(
        "--repeats",
        type=int,
        default=10,
        help="Kohya_ss 形式の繰り返し回数フォルダ名 (デフォルト: 10 -> 10_<trigger_word>)",
    )
    parser.add_argument(
        "--output-dir",
        default=None,
        help="データセットの出力先ベースフォルダ（省略時はマスター絵と同じフォルダ内、またはスクリプトのdatasetフォルダ）",
    )
    parser.add_argument(
        "--pause-file",
        default=None,
        help="このファイルが存在する間、次の画像生成を一時停止して待機する",
    )
    parser.add_argument(
        "--ckpt",
        default=None,
        help="使用するチェックポイント名（省略時は既定値）",
    )
    args = parser.parse_args()

    script_dir = Path(__file__).resolve().parent
    presets_path = Path(args.presets)
    if not presets_path.is_absolute():
        presets_path = script_dir / presets_path

    if not presets_path.exists():
        print(f"[エラー] 設定ファイルが見つかりません: {presets_path}")
        sys.exit(1)

    master_img_path = Path(args.image.strip('"'))
    if not master_img_path.exists():
        print(f"[エラー] マスター絵ファイルが見つかりません: {master_img_path}")
        sys.exit(1)

    with open(presets_path, "r", encoding="utf-8-sig") as f:
        config = json.load(f)

    char_settings = config["character_settings"]
    presets = config["presets"]
    char_name = char_settings["character_name"]
    trigger_word = char_settings["trigger_word"]

    base_out = Path(args.output_dir) if args.output_dir else master_img_path.parent
    dataset_dir = (
        base_out
        / f"dataset_{char_name}_{args.model}"
        / "img"
        / f"{args.repeats}_{trigger_word}"
    )
    dataset_dir.mkdir(parents=True, exist_ok=True)

    # 合わせて、スクリプトの dataset フォルダ側にもミラー保存用ディレクトリを用意
    local_dataset_dir = (
        script_dir
        / "dataset"
        / f"{char_name}_{args.model}"
        / "img"
        / f"{args.repeats}_{trigger_word}"
    )
    local_dataset_dir.mkdir(parents=True, exist_ok=True)

    print("=" * 65, flush=True)
    print(f" LoRA データセット＆キャプション全自動生成 ({args.model.upper()})", flush=True)
    print("=" * 65, flush=True)
    print(f"・マスター画像   : {master_img_path}", flush=True)
    print(f"・キャラクター名 : {char_name}", flush=True)
    print(f"・トリガーワード : {trigger_word}", flush=True)
    print(f"・生成パターン数 : 全 {len(presets)} 枚 (+ マスター絵原本 1枚 = 計26枚)", flush=True)
    print(f"・保存先フォルダ : {dataset_dir}", flush=True)
    print("=" * 65, flush=True)

    if not check_server(args.url):
        print(f"\n[エラー] ComfyUI ({args.url}) に接続できません。", flush=True)
        print("先に ComfyUI を起動してから、もう一度実行してください。", flush=True)
        sys.exit(1)

    # 0. マスター絵原本も 00_master_original.png としてデータセットに含める
    for target_dir in (dataset_dir, local_dataset_dir):
        master_dest_img = target_dir / "00_master_original.png"
        master_dest_txt = target_dir / "00_master_original.txt"
        shutil.copy2(master_img_path, master_dest_img)
        master_caption = build_caption(
            char_settings,
            {
                "caption_tags": "front view, straight-on, looking at viewer, neutral expression, closed mouth, arms at sides, even lighting"
            },
        )
        master_dest_txt.write_text(master_caption, encoding="utf-8")
    print(f"[00/{len(presets)}] マスター絵原本とキャプションを保存しました: 00_master_original.png", flush=True)

    # 1. ComfyUI にマスター絵をアップロード
    print("ComfyUI にマスター絵をアップロード中...", flush=True)
    uploaded_name = upload_image(args.url, master_img_path)
    print(f"アップロード完了: {uploaded_name}\n", flush=True)

    client_id = uuid.uuid4().hex

    # 2. 各プリセットを順番に生成
    pause_path = Path(args.pause_file) if args.pause_file else None
    for idx, preset in enumerate(presets, start=1):
        if pause_path and pause_path.exists():
            print("PAUSED 一時停止中（再開待ち）...", flush=True)
            while pause_path.exists():
                time.sleep(0.5)
            print("RESUMED 作業を再開しました", flush=True)
        preset_id = preset["id"]
        name_ja = preset["name_ja"]
        denoise = preset.get("denoise", 0.28)
        lp_params = preset["liveportrait"]
        seed = random.randint(10000000000000, 99999999999999)
        save_prefix = f"Dataset_{char_name}_{args.model}/{preset_id}"

        out_img_path = dataset_dir / f"{preset_id}.png"
        out_txt_path = dataset_dir / f"{preset_id}.txt"
        if out_img_path.exists() and out_txt_path.exists():
            print(f"[{idx:02d}/{len(presets):02d}] スキップ (生成済み): {preset_id} ({name_ja})", flush=True)
            continue

        print(f"[{idx:02d}/{len(presets):02d}] 生成中: {preset_id} ({name_ja}) [denoise={denoise}] ...", flush=True)

        if args.model == "anima":
            anima_kwargs = dict(
                uploaded_image_name=uploaded_name,
                char_features=char_settings["character_features_anima"],
                variation_prompt=preset["variation_prompt_anima"],
                lp_params=lp_params,
                denoise=denoise,
                seed=seed,
                save_prefix=save_prefix,
            )
            if args.ckpt:
                anima_kwargs["ckpt_name"] = args.ckpt
            prompt_dict = build_api_prompt_anima(**anima_kwargs)
        else:
            prompt_dict = build_api_prompt_moss(
                uploaded_image_name=uploaded_name,
                char_features=char_settings["character_features_moss"],
                variation_prompt=preset["variation_prompt_moss"],
                lp_params=lp_params,
                denoise=denoise,
                seed=seed,
                save_prefix=save_prefix,
            )

        prompt_id = queue_prompt(args.url, prompt_dict, client_id)
        history_item = wait_for_completion(args.url, prompt_id)

        outputs = history_item.get("outputs", {})
        save_node_out = outputs.get("2", {})
        images = save_node_out.get("images", [])
        if not images:
            print(f"  [警告] {preset_id} の画像出力が見つかりませんでした。スキップします。", flush=True)
            continue

        download_output_image(args.url, images[0], out_img_path)
        caption_text = build_caption(char_settings, preset)
        out_txt_path.write_text(caption_text, encoding="utf-8")

        # ローカル側にもコピー
        shutil.copy2(out_img_path, local_dataset_dir / f"{preset_id}.png")
        (local_dataset_dir / f"{preset_id}.txt").write_text(caption_text, encoding="utf-8")

        print(f"  -> 保存完了: {out_img_path.name} + {out_txt_path.name}", flush=True)
        print(f"  -> キャプション: {caption_text}", flush=True)

    print("\n" + "=" * 65, flush=True)
    print(" 全バリエーション画像＋キャプション(.txt)の自動生成が完了しました！", flush=True)
    print(f" 出力先(メイン): {dataset_dir}", flush=True)
    print(f" 出力先(バックアップ): {local_dataset_dir}", flush=True)
    print("=" * 65, flush=True)


if __name__ == "__main__":
    main()
