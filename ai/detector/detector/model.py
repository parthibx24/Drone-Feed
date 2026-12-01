"""Runs object detectors exported to ONNX, on whole frames or on a grid of
overlapping tiles (slicing-aided inference, as in SAHI), on the CPU.

Two formats, recognised from the file itself (load_model):

- RF-DETR (Apache-2.0, the default for accuracy): input pixel_values
  Bx3xSxS RGB, ImageNet-normalised; outputs pred_boxes BxQx4 (centre x, y,
  width, height, 0-1) and logits BxQxC (sigmoid scores, COCO class ids). The
  class names come from the Hugging Face config.json next to the model, the
  input size from its preprocessor_config.json (or MODEL_SIZE).
- Ultralytics YOLO: input 1x3xSxS RGB in 0-1, letterboxed with grey (114)
  padding; output 1x(4+nc)xN, rows are centre-x, centre-y, width, height
  (input pixels) followed by one score per class. NMS is not in the graph.
"""

from __future__ import annotations

import ast
import json
import os
import time
from dataclasses import dataclass

import cv2
import numpy as np
import onnxruntime as ort

from .labels import normalise


@dataclass
class Detection:
    label: str
    group: str
    confidence: float
    box: tuple[float, float, float, float]  # x, y, w, h normalised to the frame, top-left origin


def parse_names(meta: dict[str, str]) -> list[str]:
    """Class names from Ultralytics export metadata: "{0: 'person', ...}" or "person,car"."""
    raw = meta.get("names", "")
    if not raw:
        return []
    if raw.lstrip().startswith("{"):
        d = ast.literal_eval(raw)
        return [d[k] for k in sorted(d)]
    return [n.strip() for n in raw.split(",")]


def nms(boxes: np.ndarray, scores: np.ndarray, iou: float, smaller: bool = False) -> list[int]:
    """NMS over xyxy boxes; returns kept indices, best first. With smaller=True the
    overlap is measured against the smaller box, which also removes a box cut off
    at a tile edge that lies inside the whole box from another pass."""
    order = scores.argsort()[::-1]
    keep: list[int] = []
    x1, y1, x2, y2 = boxes.T
    areas = (x2 - x1) * (y2 - y1)
    while order.size:
        i = order[0]
        keep.append(int(i))
        xx1 = np.maximum(x1[i], x1[order[1:]])
        yy1 = np.maximum(y1[i], y1[order[1:]])
        xx2 = np.minimum(x2[i], x2[order[1:]])
        yy2 = np.minimum(y2[i], y2[order[1:]])
        inter = np.clip(xx2 - xx1, 0, None) * np.clip(yy2 - yy1, 0, None)
        if smaller:
            ov = inter / (np.minimum(areas[i], areas[order[1:]]) + 1e-9)
        else:
            ov = inter / (areas[i] + areas[order[1:]] - inter + 1e-9)
        order = order[1:][ov <= iou]
    return keep


def make_session(path: str, threads: int) -> ort.InferenceSession:
    """A CPU session. ORT_PROVIDER=openvino uses Intel's OpenVINO when the
    onnxruntime-openvino package is installed (much faster on Xeons with
    AVX-512/VNNI/AMX); otherwise ONNX Runtime's own CPU kernels."""
    opts = ort.SessionOptions()
    opts.intra_op_num_threads = max(1, threads)
    opts.inter_op_num_threads = 1
    opts.graph_optimization_level = ort.GraphOptimizationLevel.ORT_ENABLE_ALL
    providers = ["CPUExecutionProvider"]
    if os.environ.get("ORT_PROVIDER", "").lower() == "openvino" and "OpenVINOExecutionProvider" in ort.get_available_providers():
        providers.insert(0, ("OpenVINOExecutionProvider", {"device_type": "CPU", "num_of_threads": str(max(1, threads))}))
    return ort.InferenceSession(path, sess_options=opts, providers=providers)


def tile_grid(w: int, h: int, tile: int, overlap: float) -> list[tuple[int, int, int, int]]:
    """Overlapping square tiles (x0, y0, x1, y1) covering a w x h frame, each
    `tile` pixels (or the whole side when the frame is smaller). Neighbours
    share `overlap` of a tile, so an object on a seam is whole in one of them."""
    def starts(length: int) -> list[int]:
        if length <= tile:
            return [0]
        step = max(1, int(tile * (1 - overlap)))
        out = list(range(0, length - tile, step))
        out.append(length - tile)
        return sorted(set(out))
    return [(x, y, min(w, x + tile), min(h, y + tile)) for y in starts(h) for x in starts(w)]


def merge(dets: list[Detection], iou: float = 0.6) -> list[Detection]:
    """Removes duplicates found by more than one pass (the whole frame and the
    tiles), per label. Overlap is measured against the smaller box, so a box
    cut off at a tile edge inside the whole box from another pass goes too."""
    if not dets:
        return []
    names = sorted({d.label for d in dets})
    boxes = np.array([[d.box[0], d.box[1], d.box[0] + d.box[2], d.box[1] + d.box[3]] for d in dets], dtype=np.float32)
    offs = np.array([names.index(d.label) * 2.0 for d in dets], dtype=np.float32)[:, None]
    scores = np.array([d.confidence for d in dets], dtype=np.float32)
    return [dets[i] for i in nms(boxes + offs, scores, iou, smaller=True)]


class SlicedMixin:
    """Slicing-aided inference for any model with detect_batch()."""

    def detect_sliced(self, bgr: np.ndarray, tile: int, overlap: float = 0.25, conf: float = 0.35,
                      whole: bool = True) -> tuple[list[Detection], float]:
        """Runs the model on the whole frame (finds large objects) and on a grid
        of `tile`-pixel tiles (each seen at the model's full resolution, so
        objects a few pixels tall become detectable), then merges the results.
        tile <= 0 means the whole frame only."""
        if bgr.ndim == 2:
            bgr = cv2.cvtColor(bgr, cv2.COLOR_GRAY2BGR)
        h, w = bgr.shape[:2]
        regions = [(0, 0, w, h)] if whole or tile <= 0 else []
        if tile > 0 and (w > tile or h > tile):
            regions += tile_grid(w, h, tile, overlap)
        crops = [bgr[y0:y1, x0:x1] for x0, y0, x1, y1 in regions]
        per_crop, ms = self.detect_batch(crops, conf)
        out = []
        for (x0, y0, x1, y1), dets in zip(regions, per_crop):
            cw, ch = x1 - x0, y1 - y0
            for d in dets:
                x, y, bw, bh = d.box
                out.append(Detection(d.label, d.group, d.confidence,
                                     ((x0 + x * cw) / w, (y0 + y * ch) / h, bw * cw / w, bh * ch / h)))
        return (merge(out) if len(regions) > 1 else out)[:300], ms

    def detect_batch(self, crops: list[np.ndarray], conf: float) -> tuple[list[list[Detection]], float]:
        results, total = [], 0.0
        for c in crops:
            dets, ms = self.detect(c, conf)
            results.append(dets)
            total += ms
        return results, total


class RFDetrOnnx(SlicedMixin):
    """RF-DETR (DETR family: 300 queries, no NMS needed within one pass)."""

    # Only these become detections; a COCO model knows 80 classes, most irrelevant here.
    KEEP_GROUPS = ("person", "vehicle")
    KEEP_LABELS = ("boat", "aircraft")
    MEAN = np.array([0.485, 0.456, 0.406], dtype=np.float32)
    STD = np.array([0.229, 0.224, 0.225], dtype=np.float32)

    def __init__(self, path: str, threads: int = 1, name: str | None = None, batch: int = 4):
        self.session = make_session(path, threads)
        self.input_name = self.session.get_inputs()[0].name
        out_names = [o.name for o in self.session.get_outputs()]
        self.box_out = "pred_boxes" if "pred_boxes" in out_names else out_names[0]
        self.logit_out = "logits" if "logits" in out_names else out_names[1]
        folder = os.path.dirname(path)
        cfg = _read_json(os.path.join(folder, "config.json"))
        pre = _read_json(os.path.join(folder, "preprocessor_config.json"))
        shape = self.session.get_inputs()[0].shape
        size = shape[2] if isinstance(shape[2], int) else (pre.get("size") or {}).get("height")
        self.size = int(os.environ.get("MODEL_SIZE") or size or 576)
        id2label = {int(k): v for k, v in (cfg.get("id2label") or {}).items()}
        n_cls = self.session.get_outputs()[1].shape[-1]
        n_cls = n_cls if isinstance(n_cls, int) else (max(id2label) + 1 if id2label else 91)
        self.labels: list[tuple[str, str] | None] = []
        for i in range(n_cls):
            label, group = normalise(id2label.get(i, f"class{i}"))
            keep = group in self.KEEP_GROUPS or label in self.KEEP_LABELS
            self.labels.append((label, group) if keep else None)
        self.batch = max(1, batch)
        self.name = name or os.path.basename(path)
        # The kept labels, as Ultralytics models expose their class names.
        self.names = sorted({lab[0] for lab in self.labels if lab})

    def _prep(self, bgr: np.ndarray) -> np.ndarray:
        if bgr.ndim == 2:
            bgr = cv2.cvtColor(bgr, cv2.COLOR_GRAY2BGR)
        x = cv2.resize(cv2.cvtColor(bgr, cv2.COLOR_BGR2RGB), (self.size, self.size), interpolation=cv2.INTER_LINEAR)
        x = (x.astype(np.float32) / 255.0 - self.MEAN) / self.STD
        return x.transpose(2, 0, 1)

    def detect_batch(self, crops: list[np.ndarray], conf: float) -> tuple[list[list[Detection]], float]:
        results: list[list[Detection]] = []
        total = 0.0
        for i in range(0, len(crops), self.batch):
            x = np.stack([self._prep(c) for c in crops[i:i + self.batch]]).astype(np.float32)
            t0 = time.perf_counter()
            boxes, logits = self.session.run([self.box_out, self.logit_out], {self.input_name: x})
            total += (time.perf_counter() - t0) * 1000
            scores = 1.0 / (1.0 + np.exp(-logits))
            for b in range(x.shape[0]):
                cls = scores[b].argmax(axis=1)
                best = scores[b][np.arange(len(cls)), cls]
                dets = []
                for q in np.nonzero(best >= conf)[0]:
                    lab = self.labels[int(cls[q])] if int(cls[q]) < len(self.labels) else None
                    if lab is None:
                        continue
                    cx, cy, bw, bh = (float(v) for v in boxes[b, q])
                    x1, y1 = max(0.0, cx - bw / 2), max(0.0, cy - bh / 2)
                    x2, y2 = min(1.0, cx + bw / 2), min(1.0, cy + bh / 2)
                    if x2 - x1 <= 0 or y2 - y1 <= 0:
                        continue
                    dets.append(Detection(lab[0], lab[1], float(best[q]), (x1, y1, x2 - x1, y2 - y1)))
                results.append(dets)
        return results, total

    def detect(self, bgr: np.ndarray, conf: float = 0.35, iou: float = 0.5) -> tuple[list[Detection], float]:
        res, ms = self.detect_batch([bgr], conf)
        return res[0], ms

    def detect_tiled(self, bgr: np.ndarray, tiles: int, conf: float = 0.35, iou: float = 0.5) -> tuple[list[Detection], float]:
        return self.detect(bgr, conf) if tiles not in (2, 4) else self.detect_sliced(bgr, max(bgr.shape[:2]) // 2 + 1, 0.15, conf)


def _read_json(path: str) -> dict:
    try:
        with open(path) as f:
            return json.load(f)
    except (OSError, ValueError):
        return {}


def load_model(path: str, threads: int = 1, name: str | None = None):
    """Opens a detector, choosing the format from the file's inputs and outputs."""
    probe = ort.InferenceSession(path, providers=["CPUExecutionProvider"])
    outs = [o.name for o in probe.get_outputs()]
    inp = probe.get_inputs()[0].name
    del probe
    if "pred_boxes" in outs or inp == "pixel_values" or len(outs) == 2:
        return RFDetrOnnx(path, threads=threads, name=name, batch=int(os.environ.get("BATCH", "4")))
    return YoloOnnx(path, threads=threads, name=name)


class YoloOnnx(SlicedMixin):
    def __init__(self, path: str, threads: int = 1, name: str | None = None):
        self.session = make_session(path, threads)
        inp = self.session.get_inputs()[0]
        self.input_name = inp.name
        shape = inp.shape
        self.size = int(shape[2]) if isinstance(shape[2], int) else 640
        meta = self.session.get_modelmeta().custom_metadata_map
        self.names = parse_names(meta)
        out_shape = self.session.get_outputs()[0].shape
        if not self.names and isinstance(out_shape[1], int):
            self.names = [f"class{i}" for i in range(out_shape[1] - 4)]
        self.labels = [normalise(n) for n in self.names]
        self.name = name or meta.get("description", path)

    def _letterbox(self, img: np.ndarray) -> tuple[np.ndarray, float, int, int]:
        h, w = img.shape[:2]
        r = min(self.size / h, self.size / w)
        nh, nw = round(h * r), round(w * r)
        resized = cv2.resize(img, (nw, nh), interpolation=cv2.INTER_LINEAR) if (nh, nw) != (h, w) else img
        top = (self.size - nh) // 2
        left = (self.size - nw) // 2
        canvas = np.full((self.size, self.size, 3), 114, dtype=np.uint8)
        canvas[top:top + nh, left:left + nw] = resized
        return canvas, r, left, top

    def detect_tiled(self, bgr: np.ndarray, tiles: int, conf: float = 0.35, iou: float = 0.5) -> tuple[list[Detection], float]:
        """Like detect, but also runs the model on `tiles` overlapping parts of the
        frame (2 = left/right halves, 4 = quadrants), so small objects are seen at
        higher resolution. Costs about (tiles + 1) times the CPU."""
        if tiles not in (2, 4):
            return self.detect(bgr, conf, iou)
        h, w = bgr.shape[:2]
        cols, rows = (2, 1) if tiles == 2 else (2, 2)
        ov = 0.15  # overlap so objects on a seam are whole in one tile
        tw, th = int(w / cols * (1 + ov)), int(h / rows * (1 + (ov if rows > 1 else 0)))
        all_dets, total_ms = self.detect(bgr, conf, iou)
        for r in range(rows):
            for c in range(cols):
                x0 = 0 if c == 0 else w - tw
                y0 = 0 if r == 0 else h - th
                dets, ms = self.detect(bgr[y0:y0 + th, x0:x0 + tw], conf, iou)
                total_ms += ms
                for d in dets:
                    x, y, bw, bh = d.box
                    all_dets.append(Detection(d.label, d.group, d.confidence,
                                              ((x0 + x * tw) / w, (y0 + y * th) / h, bw * tw / w, bh * th / h)))
        if not all_dets:
            return [], total_ms
        # merge duplicates from the full frame and the tiles, per label
        names = sorted({d.label for d in all_dets})
        boxes = np.array([[d.box[0], d.box[1], d.box[0] + d.box[2], d.box[1] + d.box[3]] for d in all_dets], dtype=np.float32)
        offs = np.array([names.index(d.label) * 2.0 for d in all_dets], dtype=np.float32)[:, None]
        scores = np.array([d.confidence for d in all_dets], dtype=np.float32)
        keep = nms(boxes + offs, scores, 0.6, smaller=True)
        return [all_dets[i] for i in keep][:300], total_ms

    def detect(self, bgr: np.ndarray, conf: float = 0.35, iou: float = 0.5) -> tuple[list[Detection], float]:
        """Detects objects in a BGR frame. Returns detections and inference time (ms)."""
        if bgr.ndim == 2:
            bgr = cv2.cvtColor(bgr, cv2.COLOR_GRAY2BGR)
        h, w = bgr.shape[:2]
        canvas, r, left, top = self._letterbox(bgr)
        x = cv2.cvtColor(canvas, cv2.COLOR_BGR2RGB).transpose(2, 0, 1)[None].astype(np.float32) / 255.0
        t0 = time.perf_counter()
        out = self.session.run(None, {self.input_name: x})[0][0]  # (4+nc, N)
        ms = (time.perf_counter() - t0) * 1000
        preds = out.T
        scores_all = preds[:, 4:]
        cls = scores_all.argmax(axis=1)
        scores = scores_all[np.arange(len(cls)), cls]
        m = scores >= conf
        if not m.any():
            return [], ms
        preds, cls, scores = preds[m], cls[m], scores[m]
        cx, cy, bw, bh = preds[:, 0], preds[:, 1], preds[:, 2], preds[:, 3]
        x1 = (cx - bw / 2 - left) / r
        y1 = (cy - bh / 2 - top) / r
        x2 = (cx + bw / 2 - left) / r
        y2 = (cy + bh / 2 - top) / r
        boxes = np.stack([np.clip(x1, 0, w), np.clip(y1, 0, h), np.clip(x2, 0, w), np.clip(y2, 0, h)], axis=1)
        # class-aware NMS: offset each class far apart so boxes of different classes never suppress each other
        offs = cls[:, None].astype(np.float32) * (max(w, h) + 1)
        keep = nms(boxes + offs, scores, iou)[:300]
        dets = []
        for i in keep:
            bx1, by1, bx2, by2 = boxes[i]
            if bx2 - bx1 < 1 or by2 - by1 < 1:
                continue
            label, group = self.labels[int(cls[i])] if int(cls[i]) < len(self.labels) else (f"class{int(cls[i])}", "other")
            dets.append(Detection(label, group, float(scores[i]),
                                  (float(bx1 / w), float(by1 / h), float((bx2 - bx1) / w), float((by2 - by1) / h))))
        return dets, ms
