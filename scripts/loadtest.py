#!/usr/bin/env python3
"""HTTP load checks for the test-only Docker target, locally or on Heroku.

Usage: python3 scripts/loadtest.py https://your-test-app.herokuapp.com
Run against a disposable app built with --target loadtest, never user data.
"""
import argparse
import concurrent.futures
import json
import time
import urllib.error
import urllib.request
from collections import Counter

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("url", help="URL of the disposable loadtest service")
parser.add_argument("--soak-requests", type=int, default=0,
                    help="additional mixed cache-hit/SQLite requests at concurrency 16")
args = parser.parse_args()
if not 0 <= args.soak_requests <= 10000:
    parser.error("--soak-requests must be between 0 and 10000")
base = args.url.rstrip("/")


def fetch(path, timeout=35):
    start = time.monotonic()
    try:
        response = urllib.request.urlopen(base + path, timeout=timeout)
    except urllib.error.HTTPError as error:
        response = error
    with response:
        body = response.read()
        if response.status == 200 and "/images/" in path:
            assert response.headers["Content-Type"] == "image/webp"
            assert body[:4] == b"RIFF" and body[8:12] == b"WEBP"
        return {"status": response.status, "seconds": round(time.monotonic()-start, 3),
                "bytes": len(body), "cache": response.headers.get("X-Cache"),
                "retry_after": response.headers.get("Retry-After")}


deadline = time.monotonic() + 60
while time.monotonic() < deadline:
    try:
        if fetch("/readyz", timeout=2)["status"] == 200:
            break
    except (OSError, urllib.error.URLError):
        pass
    time.sleep(1)
else:
    raise RuntimeError("test app did not become ready")

for label, kinds, expected in [
    ("small-4", ["small"]*4, {200}),
    ("medium-4", ["medium"]*4, {200}),
    ("large-4", ["large"]*4, {200}),
    ("small-compressed-large-png", ["png"]*2, {200}),
    ("mixed-12", ["large","small","medium"]*4, {200,504}),
    ("bounded-overload-32", ["large"]*32, {200,503,504}),
]:
    # Each phase uses a different crop to avoid hits from a previous phase.
    position = {"small-4": 0, "medium-4": 0, "large-4": 0,
                "small-compressed-large-png": 0, "mixed-12": 0.5,
                "bounded-overload-32": 1}[label]
    paths = [f"/v1/images/primary/FANZA/{kind}{i:05d}?pos={position}" for i,kind in enumerate(kinds)]
    start = time.monotonic()
    with concurrent.futures.ThreadPoolExecutor(max_workers=len(paths)) as pool:
        results = list(pool.map(fetch, paths))
    assert all(item["status"] in expected for item in results), results
    assert any(item["status"] == 200 for item in results), results
    assert all(item["retry_after"] == "1" for item in results if item["status"] == 503), results
    assert fetch("/readyz")["status"] == 200
    print(json.dumps({"case":label,"seconds":round(time.monotonic()-start,3),
                      "results":results}), flush=True)

# Exercise the single-user batch-refresh workload with seeded SQLite records.
# These paths never ask an external provider for metadata.
for label, paths in [
    ("metadata-16", [f"/v1/movies/FANZA/small{i:05d}" for i in range(16)]),
    ("metadata-and-images-16", [f"/v1/movies/FANZA/medium{i:05d}" for i in range(8)]
     + [f"/v1/images/primary/FANZA/small{i:05d}?pos=0.25" for i in range(8)]),
]:
    start = time.monotonic()
    with concurrent.futures.ThreadPoolExecutor(max_workers=16) as pool:
        results = list(pool.map(fetch, paths))
    assert all(item["status"] == 200 for item in results), results
    assert fetch("/readyz")["status"] == 200
    print(json.dumps({"case": label, "seconds": round(time.monotonic()-start, 3),
                      "results": results}), flush=True)

if args.soak_requests:
    image_path = "/v1/images/primary/FANZA/small00039?pos=0.25"
    metadata_path = "/v1/movies/FANZA/small00039"
    assert fetch(image_path)["status"] == 200
    paths = [image_path if i % 2 == 0 else metadata_path for i in range(args.soak_requests)]
    start = time.monotonic()
    with concurrent.futures.ThreadPoolExecutor(max_workers=16) as pool:
        results = list(pool.map(fetch, paths))
    histogram = Counter(item["status"] for item in results)
    assert histogram == {200: len(paths)}, histogram
    assert all(item["cache"] == "HIT" for item in results[::2]), "expected warm WebP cache"
    assert fetch("/readyz")["status"] == 200
    latencies = sorted(item["seconds"] for item in results)
    p95_index = (95 * len(latencies) + 99) // 100 - 1
    print(json.dumps({"case": "warm-mixed-soak", "seconds": round(time.monotonic()-start, 3),
                      "status_counts": histogram, "p95_seconds": latencies[p95_index],
                      "requests": len(paths), "concurrency": 16}), flush=True)
