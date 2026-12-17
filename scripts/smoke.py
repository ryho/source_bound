#!/usr/bin/env python3
"""Exercise a running SourceBound instance; checkout is sandbox-only and unpaid."""

import argparse
import json
import os
import re
import subprocess
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def request_json(url, payload=None, headers=None):
    headers = dict(headers or {})
    data = None
    if payload is not None:
        data = json.dumps(payload).encode()
        headers["Content-Type"] = "application/json"
    req = urllib.request.Request(url, data=data, headers=headers)
    with urllib.request.urlopen(req, timeout=20) as response:
        return json.load(response)


def wait_for_snapshot(base, repository):
    job = request_json(base + "/v1/repositories", {"repositoryUrl": repository, "edition": "full"})
    deadline = time.monotonic() + 90
    while time.monotonic() < deadline:
        job = request_json(base + "/v1/repositories/" + job["id"])
        if job["status"] == "ready":
            return job
        if job["status"] == "failed":
            raise RuntimeError(job.get("error", "render failed"))
        time.sleep(1)
    raise RuntimeError("snapshot did not finish within 90 seconds")


def pdf_details(url, path):
    with urllib.request.urlopen(url, timeout=20) as response:
        if response.headers.get_content_type() != "application/pdf":
            raise RuntimeError(f"expected a PDF at {url}")
        path.write_bytes(response.read())
    info = subprocess.check_output(["pdfinfo", str(path)], text=True)
    pages = int(re.search(r"^Pages:\s+(\d+)", info, re.M).group(1))
    size = re.search(r"^Page size:\s+([\d.]+) x ([\d.]+)", info, re.M)
    return pages, float(size.group(1)), float(size.group(2))


def verify_volumes(base, job):
    volumes = job.get("volumes", [])
    if not volumes:
        raise RuntimeError("the selected fixture did not generate multiple volumes")
    with tempfile.TemporaryDirectory() as directory:
        path = Path(directory) / "volume.pdf"
        for volume in volumes:
            number = volume["number"]
            print_pages = volume["pages"]
            assert 32 <= print_pages <= 800
            root = f'{base}/repositories/{job["id"]}/print-files/{number}'
            interior = pdf_details(base + volume["pdfUrl"], path)
            cover = pdf_details(root + "/cover.pdf", path)
            width = int(1242 + (print_pages / 444 + 0.06) * 72 + 0.5)
            pdf_pages, pdf_width, pdf_height = interior
            assert (pdf_width, pdf_height) == (630.0, 810.0), interior
            assert 32 <= pdf_pages <= 800, interior
            # Lulu pads the interior to a multiple of four during printing.
            assert (pdf_pages + 3) // 4 * 4 == print_pages, (pdf_pages, print_pages)
            assert cover == (1, width, 810.0), cover
            print(f"Volume {number}: {print_pages} print pages, matching cover")
    return len(volumes)


def verify_checkout(base, job, count):
    key = os.environ.get("STRIPE_SECRET_KEY", "")
    if not key.startswith(("sk_test_", "rk_test_")):
        raise RuntimeError("--checkout requires a Stripe sandbox API key for read-only verification")
    selected = [2, 4] if count >= 4 else [2]
    fields = [
        ("selection", "selected"),
        ("shipping_name", "Sandbox Test"),
        ("shipping_phone", "+14045550142"),
        ("shipping_line1", "55 Trinity Ave SW"),
        ("shipping_city", "Atlanta"),
        ("shipping_state", "GA"),
        ("shipping_zip", "30303"),
    ] + [("volume", str(number)) for number in selected]
    endpoint = f'{base}/repositories/{job["id"]}/checkout'
    req = urllib.request.Request(endpoint, data=urllib.parse.urlencode(fields).encode(), headers={"Origin": base})
    try:
        with urllib.request.build_opener(NoRedirect).open(req, timeout=35):
            raise RuntimeError("checkout did not redirect")
    except urllib.error.HTTPError as response:
        if response.code != 303:
            raise RuntimeError(f"checkout returned HTTP {response.code}") from None
        target = urllib.parse.urlsplit(response.headers["Location"])
    session = target.path.split("/")[-1]
    if target.scheme != "https" or target.hostname != "checkout.stripe.com" or not session.startswith("cs_test_"):
        raise RuntimeError("checkout did not open a Stripe sandbox session")
    stripe = "https://api.stripe.com/v1/checkout/sessions/" + session
    headers = {"Authorization": "Bearer " + key}
    details = request_json(stripe, headers=headers)
    items = request_json(stripe + "/line_items", headers=headers)["data"]
    numbers = [int(item["description"].rsplit("Volume ", 1)[1]) for item in items]
    assert numbers == selected and all(item["quantity"] == 1 for item in items), numbers
    assert details["livemode"] is False and details["payment_status"] == "unpaid"
    print(f"Stripe sandbox checkout contains volumes {numbers}; subtotal {details['amount_subtotal']} cents.")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("base", help="SourceBound origin, such as http://127.0.0.1:8080")
    parser.add_argument("--repo", default="https://github.com/ytdl-org/youtube-dl")
    parser.add_argument("--snapshot", help="check an existing reviewed snapshot rather than creating one")
    parser.add_argument("--checkout", action="store_true", help="also verify an unpaid Stripe sandbox session")
    args = parser.parse_args()
    base = args.base.rstrip("/")
    job = (request_json(base + "/v1/repositories/" + urllib.parse.quote(args.snapshot, safe=""))
           if args.snapshot else wait_for_snapshot(base, args.repo))
    if job["status"] != "ready":
        raise RuntimeError("the snapshot has not finished rendering")
    if not job.get("pdfUrl") and not any(volume.get("pdfUrl") for volume in job.get("volumes", [])):
        raise SystemExit(f'{base}{job["permalink"]}: {job.get("licenseMessage", "PDF downloads are unavailable.")}')
    count = verify_volumes(base, job)
    history = request_json(base + "/v1/prints?" + urllib.parse.urlencode({"repository": job["repositoryUrl"]}))
    if not any(run["URL"] == job["permalink"] for run in history.get("Prints", [])):
        raise RuntimeError("the generated snapshot is missing from print history")
    if args.checkout:
        verify_checkout(base, job, count)
    print("Smoke test passed:", base + job["permalink"])


if __name__ == "__main__":
    main()
