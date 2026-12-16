#!/usr/bin/env python3
"""Store separate live credentials using hidden terminal prompts."""

import base64
import getpass
import json
import os
import re
import subprocess
import sys
import tempfile
import urllib.error
import urllib.request

REGION = "us-east-1"
STACK = "sourcebound-live"
PARAMETER = "/sourcebound/live/credentials"


def main():
    if not sys.stdin.isatty():
        raise SystemExit("Run this from an interactive terminal so the credentials stay hidden.")
    deployment = subprocess.run(
        ["aws", "cloudformation", "describe-stacks", "--stack-name", STACK, "--region", REGION,
         "--query", "Stacks[0].Parameters[?ParameterKey=='PaymentMode'].ParameterValue | [0]",
         "--output", "text", "--no-cli-pager"],
        capture_output=True, text=True, check=True,
    )
    if deployment.stdout.strip() != "live":
        raise SystemExit("The target AWS stack is not configured for live payments.")

    keys = {
        "STRIPE_SECRET_KEY": "Stripe live API key",
        "STRIPE_WEBHOOK_SECRET": "Stripe live webhook signing secret",
        "LULU_CLIENT_KEY": "Lulu production client key",
        "LULU_CLIENT_SECRET": "Lulu production client secret",
        "SOURCEBOUND_ADMIN_PASSWORD": "Live admin password (at least 20 characters)",
    }
    credentials = {key: getpass.getpass(label + ": ").strip() for key, label in keys.items()}
    if not all(credentials.values()):
        raise SystemExit("Every credential is required.")
    if not credentials["STRIPE_SECRET_KEY"].startswith(("rk_live_", "sk_live_")):
        raise SystemExit("Enter a Stripe live API key.")
    if not credentials["STRIPE_WEBHOOK_SECRET"].startswith("whsec_"):
        raise SystemExit("Enter the signing secret for the live webhook.")
    if len(credentials["SOURCEBOUND_ADMIN_PASSWORD"]) < 20:
        raise SystemExit("The live admin password must be at least 20 characters.")

    lulu = credentials["LULU_CLIENT_KEY"] + ":" + credentials["LULU_CLIENT_SECRET"]
    basic = base64.b64encode(lulu.encode()).decode()
    request = urllib.request.Request(
        "https://api.lulu.com/auth/realms/glasstree/protocol/openid-connect/token",
        data=b"grant_type=client_credentials",
        headers={
            "Authorization": "Basic " + basic,
            "Content-Type": "application/x-www-form-urlencoded",
        },
    )
    try:
        with urllib.request.urlopen(request, timeout=20) as response:
            if not json.load(response).get("access_token"):
                raise SystemExit("Lulu did not issue a production access token.")
    except urllib.error.HTTPError as err:
        raise SystemExit(f"Lulu production authentication failed (HTTP {err.code}).") from None

    parameter = {
        "Name": PARAMETER,
        "Description": "Source Bound live checkout and admin credentials",
        "Type": "SecureString",
        "Tier": "Standard",
        "Value": json.dumps(credentials),
        "Overwrite": True,
    }
    # On macOS the AWS CLI can fail to reopen /dev/stdin when it is a pipe.
    # NamedTemporaryFile creates a private file and removes it on exit.
    with tempfile.NamedTemporaryFile(mode="w", encoding="utf-8", suffix=".json") as payload:
        json.dump(parameter, payload)
        payload.flush()
        result = subprocess.run(
            ["aws", "ssm", "put-parameter", "--region", REGION, "--no-cli-pager",
             "--cli-input-json", "file://" + os.path.abspath(payload.name)],
            text=True, capture_output=True,
        )
    if result.returncode:
        # AWS error text can contain request values; report only the error code.
        match = re.search(r"\(([A-Za-z][A-Za-z0-9_.-]{0,79})\)", result.stderr)
        code = match.group(1) if match else f"CLI exit {result.returncode}"
        raise SystemExit(f"AWS credential upload failed ({code}). Check SSM permissions and your AWS session.")
    print(f"Stored encrypted credentials at {PARAMETER}. Checkout is still disabled.")


if __name__ == "__main__":
    main()
