# WD タガー（ONNX）。画像のパスの一覧(JSON)を受け取り、全タグの確信度をJSONで返す。
# 使い方: python tagger.py --model model.onnx --tags selected_tags.csv --list in.json --out out.json [--gpu] [--min 0.05]
import argparse, csv, json, sys
import os
import time
import numpy as np
from PIL import Image

try:
    import cv2
except Exception:  # 顔検出は任意
    cv2 = None


def load_tags(path):
    rows = []
    with open(path, encoding="utf-8") as f:
        r = csv.DictReader(f)
        for row in r:
            rows.append((row["name"], int(row["category"])))
    return rows


def prep(path, size):
    im = Image.open(path)
    if im.mode in ("RGBA", "LA", "P"):
        im = im.convert("RGBA")
        bg = Image.new("RGBA", im.size, (255, 255, 255, 255))
        bg.alpha_composite(im)
        im = bg
    im = im.convert("RGB")
    w, h = im.size
    m = max(w, h)
    pad = Image.new("RGB", (m, m), (255, 255, 255))
    pad.paste(im, ((m - w) // 2, (m - h) // 2))
    pad = pad.resize((size, size), Image.BICUBIC)
    a = np.asarray(pad, dtype=np.float32)[:, :, ::-1]  # BGR
    return np.ascontiguousarray(a)


def detect_face(path, cascade):
    if cv2 is None or cascade is None:
        return None
    data = np.fromfile(path, dtype=np.uint8)
    img = cv2.imdecode(data, cv2.IMREAD_COLOR)
    if img is None:
        return None
    gray = cv2.equalizeHist(cv2.cvtColor(img, cv2.COLOR_BGR2GRAY))
    faces = cascade.detectMultiScale(gray, scaleFactor=1.1, minNeighbors=4, minSize=(max(48, img.shape[1] // 14), max(48, img.shape[1] // 14)))
    if len(faces) == 0:
        return None
    x, y, w, h = max(faces, key=lambda f: f[2] * f[3])
    H, W = img.shape[:2]
    return x / W, y / H, w / W, h / H


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--model", required=True)
    ap.add_argument("--tags", required=True)
    ap.add_argument("--list", required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("--gpu", action="store_true")
    ap.add_argument("--cascade", default="")
    ap.add_argument("--min", type=float, default=0.05)
    ap.add_argument("--pause-file", default="")
    a = ap.parse_args()
    import onnxruntime as ort

    prov = ["CUDAExecutionProvider", "CPUExecutionProvider"] if a.gpu else ["CPUExecutionProvider"]
    sess = ort.InferenceSession(a.model, providers=prov)
    inp = sess.get_inputs()[0]
    size = inp.shape[1]
    tags = load_tags(a.tags)
    cascade = None
    if cv2 is not None and a.cascade and os.path.exists(a.cascade):
        # OpenCV は日本語を含むパスを開けないため、一時フォルダ(英数字)にコピーして読む
        import shutil, tempfile
        tmpd = tempfile.mkdtemp(prefix="lbp")
        shutil.copy(a.cascade, os.path.join(tmpd, "c.xml"))
        cascade = cv2.CascadeClassifier(os.path.join(tmpd, "c.xml"))
        if cascade.empty():
            cascade = None
    paths = json.load(open(a.list, encoding="utf-8"))
    out = {}
    for i, p in enumerate(paths):
        if a.pause_file and os.path.exists(a.pause_file):
            print("PAUSED", flush=True)
            while os.path.exists(a.pause_file):
                time.sleep(0.3)
            print("RESUMED", flush=True)
        try:
            x = prep(p, size)[None]
            pr = sess.run(None, {inp.name: x})[0][0]
            d = {}
            for (name, cat), v in zip(tags, pr):
                if v >= a.min and cat != 9:  # 9=rating は別に持つ
                    d[name] = round(float(v), 4)
            for (name, cat), v in zip(tags, pr):
                if cat == 9:
                    d["rating:" + name] = round(float(v), 4)
            try:
                fb = detect_face(p, cascade)
            except Exception:
                fb = None
            if fb:
                d["face:x"], d["face:y"], d["face:w"], d["face:h"] = [round(float(v), 4) for v in fb]
            out[p] = d
        except Exception as e:
            out[p] = {"error:" + str(e): 1.0}
        print(f"PROGRESS {i + 1}/{len(paths)}", flush=True)
        # 途中結果も保存（中断しても使える）
        if (i + 1) % 10 == 0:
            json.dump(out, open(a.out, "w", encoding="utf-8"), ensure_ascii=False)
    json.dump(out, open(a.out, "w", encoding="utf-8"), ensure_ascii=False)
    print("DONE", flush=True)


if __name__ == "__main__":
    sys.exit(main())
