"""Downloads the RF-DETR detector at an exact Hugging Face revision and checks
every file's SHA-256, resuming interrupted downloads (the server's link can
be slow). Used by the Dockerfile; run by hand to fetch a model for testing:

  python fetch_models.py rfdetr_medium /app/models/rfdetr_medium

RF-DETR weights: Apache-2.0 (Roboflow), ONNX export by onnx-community.
"""

from __future__ import annotations

import hashlib
import os
import sys
import time
import urllib.request

REPO = "https://huggingface.co/onnx-community/{name}-ONNX/resolve/{rev}/{file}"
MODELS = {
    "rfdetr_medium": ("8553cefdd984bbaeb9d9ca8743d6a6a1c3e29dce", {
        "onnx/model.onnx": "768928acf337ac86d069c9d55a929e11e563c1e1d272a3ffc9366248d66b2654",
        "config.json": "246ba9f59fb646d9c76de7a6b8d0b36babc06f03564bb68c5d46fa01eb21faac",
        "preprocessor_config.json": "cbebbdc55872e61d2f9a15ae761ca28edbcfbaba7662c0ea3dd7b3733db95c14",
    }),
    "rfdetr_large": ("4988fbacee4aa815e43c2e0666377ab26bddf1e8", {
        "onnx/model.onnx": "3dded29a94ddaf3835a5c982a243f8f4aec7da22d47a0c8c690ba7d7fb658d6a",
        "config.json": "246ba9f59fb646d9c76de7a6b8d0b36babc06f03564bb68c5d46fa01eb21faac",
        "preprocessor_config.json": "0db308c5f2f0f33b98324ca00f848e355943b6a2efd45c38a998ee6f3896a75a",
    }),
}


def sha256(path: str) -> str:
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def fetch(url: str, dest: str, want: str, cache: str) -> None:
    part = os.path.join(cache, want)  # keyed by content, so a retry resumes the same file
    for attempt in range(1, 31):
        if os.path.exists(part) and sha256(part) == want:
            break
        have = os.path.getsize(part) if os.path.exists(part) else 0
        req = urllib.request.Request(url, headers={"Range": f"bytes={have}-"} if have else {})
        try:
            with urllib.request.urlopen(req, timeout=60) as r, open(part, "ab" if have and r.status == 206 else "wb") as f:
                while chunk := r.read(1 << 20):
                    f.write(chunk)
        except OSError as e:
            print(f"download of {url} interrupted (try {attempt}): {e}; resuming", file=sys.stderr)
            time.sleep(5)
            continue
        if sha256(part) != want:
            print(f"{url} does not match its checksum, starting over", file=sys.stderr)
            os.remove(part)
    else:
        sys.exit(f"could not download {url}")
    with open(part, "rb") as src, open(dest, "wb") as dst:
        while chunk := src.read(1 << 20):
            dst.write(chunk)


def main() -> None:
    name, out = sys.argv[1], sys.argv[2]
    cache = os.environ.get("MODEL_CACHE", "/tmp/model-cache")
    rev, files = MODELS[name]
    os.makedirs(out, exist_ok=True)
    os.makedirs(cache, exist_ok=True)
    for file, want in files.items():
        fetch(REPO.format(name=name, rev=rev, file=file), os.path.join(out, os.path.basename(file)), want, cache)
        print(f"{name}/{os.path.basename(file)} ok")


if __name__ == "__main__":
    main()
