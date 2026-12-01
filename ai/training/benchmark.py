"""Measures detection accuracy on drone images with known answers, through
the detector's own code (the same model loading, tiling and merging as the
live service), so settings can be chosen by numbers, not by eye.

Reports, for people and for vehicles:
  AP50  - average precision at IoU 0.5 (one number for the whole confidence range)
  P, R  - precision and recall at the confidence with the best F1, and that confidence
  s/img - CPU time per image

Datasets:
  visdrone  VisDrone-DET layout: images/*.jpg + annotations/*.txt
            (x,y,w,h,score,category,...). Ignore regions (0, 11) don't count;
            bicycles, tricycles and motorbikes are neither right nor wrong for
            "vehicle". Research licence: use for measuring, not for training a
            commercial model.
  yolo      images/*.jpg + labels/*.txt (class cx cy w h, 0-1) with
            --classes "person=0 vehicle=1,3" (HIT-UAV: person=0 vehicle=1,3)

Example:
  python benchmark.py --data VisDrone2019-DET-val --model rfdetr_medium/model.onnx \\
      --tile 0 --tile 640 --images 200 --threads 8
"""

from __future__ import annotations

import argparse
import glob
import os
import sys
import time

import cv2
import numpy as np

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "detector"))
from detector.model import load_model  # noqa: E402

GROUPS = ("person", "vehicle")


def visdrone_truth(img_path: str):
    ann = img_path.replace("/images/", "/annotations/").rsplit(".", 1)[0] + ".txt"
    rows = [list(map(int, l.strip().strip(",").split(",")[:6])) for l in open(ann) if l.strip()]
    boxes = [(x, y, x + w, y + h, cat) for x, y, w, h, _score, cat in rows]
    truth = {"person": [b[:4] for b in boxes if b[4] in (1, 2)],
             "vehicle": [b[:4] for b in boxes if b[4] in (4, 5, 6, 9)]}
    neutral = {"person": [], "vehicle": [b[:4] for b in boxes if b[4] in (3, 7, 8, 10)]}
    ignore = [b[:4] for b in boxes if b[4] in (0, 11)]
    return truth, neutral, ignore


def yolo_truth(img_path: str, classes: dict[str, set[int]], w: int, h: int):
    lab = img_path.replace("/images/", "/labels/").rsplit(".", 1)[0] + ".txt"
    truth = {g: [] for g in GROUPS}
    for line in (open(lab) if os.path.exists(lab) else []):
        p = line.split()
        if len(p) < 5:
            continue
        c, cx, cy, bw, bh = int(p[0]), *map(float, p[1:5])
        for g, ids in classes.items():
            if c in ids:
                truth[g].append(((cx - bw / 2) * w, (cy - bh / 2) * h, (cx + bw / 2) * w, (cy + bh / 2) * h))
    return truth, {g: [] for g in GROUPS}, []


def iou_many(a, B: np.ndarray) -> np.ndarray:
    x1 = np.maximum(a[0], B[:, 0]); y1 = np.maximum(a[1], B[:, 1])
    x2 = np.minimum(a[2], B[:, 2]); y2 = np.minimum(a[3], B[:, 3])
    inter = np.clip(x2 - x1, 0, None) * np.clip(y2 - y1, 0, None)
    return inter / ((a[2] - a[0]) * (a[3] - a[1]) + (B[:, 2] - B[:, 0]) * (B[:, 3] - B[:, 1]) - inter + 1e-9)


def run(model, images, tile, overlap, truth_fn):
    scored = {g: [] for g in GROUPS}
    positives = {g: 0 for g in GROUPS}
    t0 = time.time()
    for path in images:
        bgr = cv2.imread(path)
        h, w = bgr.shape[:2]
        truth, neutral, ignore = truth_fn(path, w, h)
        dets, _ = model.detect_sliced(bgr, tile, overlap, conf=0.05)
        ign = np.array(ignore, np.float32).reshape(-1, 4)
        for g in GROUPS:
            G = np.array(truth[g], np.float32).reshape(-1, 4)
            N = np.array(neutral[g], np.float32).reshape(-1, 4)
            positives[g] += len(G)
            used = np.zeros(len(G), bool)
            mine = sorted((d for d in dets if d.group == g), key=lambda d: -d.confidence)
            for d in mine:
                x, y, bw, bh = d.box
                box = np.array([x * w, y * h, (x + bw) * w, (y + bh) * h])
                cx, cy = (box[0] + box[2]) / 2, (box[1] + box[3]) / 2
                if len(ign) and ((ign[:, 0] <= cx) & (cx <= ign[:, 2]) & (ign[:, 1] <= cy) & (cy <= ign[:, 3])).any():
                    continue
                if len(G):
                    o = iou_many(box, G)
                    o[used] = 0
                    j = int(o.argmax())
                    if o[j] >= 0.5:
                        used[j] = True
                        scored[g].append((d.confidence, 1))
                        continue
                if len(N) and iou_many(box, N).max() >= 0.5:
                    continue
                scored[g].append((d.confidence, 0))
    per_img = (time.time() - t0) / max(1, len(images))
    out = {}
    for g in GROUPS:
        r = sorted(scored[g], key=lambda s: -s[0])
        tp = np.cumsum([s[1] for s in r]) if r else np.zeros(0)
        fp = np.cumsum([1 - s[1] for s in r]) if r else np.zeros(0)
        rec = tp / max(1, positives[g])
        prec = tp / np.maximum(1, tp + fp)
        env = np.maximum.accumulate(prec[::-1])[::-1] if len(prec) else prec
        ap = float(np.sum(np.diff(np.concatenate([[0.0], rec])) * env)) if len(rec) else 0.0
        f1 = 2 * prec * rec / np.maximum(1e-9, prec + rec)
        k = int(f1.argmax()) if len(f1) else 0
        out[g] = (ap, float(prec[k]) if len(prec) else 0, float(rec[k]) if len(rec) else 0,
                  r[k][0] if r else 0, positives[g])
    return out, per_img


def main() -> None:
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("--data", required=True)
    p.add_argument("--format", choices=["visdrone", "yolo"], default="visdrone")
    p.add_argument("--classes", default="person=0 vehicle=1,3", help="yolo format: group=ids ...")
    p.add_argument("--model", action="append", required=True, help="ONNX file; repeat to compare")
    p.add_argument("--tile", type=int, action="append", help="tile size; 0 = whole frame; repeat to compare")
    p.add_argument("--overlap", type=float, default=0.25)
    p.add_argument("--images", type=int, default=0, help="evenly spaced subset (0 = all)")
    p.add_argument("--threads", type=int, default=os.cpu_count() or 4)
    a = p.parse_args()

    images = sorted(glob.glob(os.path.join(a.data, "images", "*.jpg")))
    if a.images and a.images < len(images):
        images = images[:: len(images) // a.images][: a.images]
    classes = {g: {int(i) for i in ids.split(",")} for g, ids in (x.split("=") for x in a.classes.split())}
    truth_fn = (lambda path, w, h: visdrone_truth(path)) if a.format == "visdrone" else \
        (lambda path, w, h: yolo_truth(path, classes, w, h))
    print(f"{len(images)} images from {a.data}, {a.threads} threads\n")
    print(f"{'model':28s} {'tile':>5s} {'s/img':>6s} | {'person AP50   P    R  @conf  (n)':34s} | vehicle AP50   P    R  @conf  (n)")
    for path in a.model:
        model = load_model(path, threads=a.threads)
        name = os.path.basename(os.path.dirname(path)) if os.path.basename(path) == "model.onnx" else os.path.basename(path)
        for tile in a.tile or [0]:
            res, per_img = run(model, images, tile, a.overlap, truth_fn)
            cols = [f"{res[g][0]:.3f}  {res[g][1]:.2f} {res[g][2]:.2f}  {res[g][3]:.2f} ({res[g][4]})" for g in GROUPS]
            print(f"{name[:28]:28s} {tile:5d} {per_img:6.2f} | {cols[0]:34s} | {cols[1]}", flush=True)


if __name__ == "__main__":
    main()
