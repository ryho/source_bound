#!/usr/bin/env python3
"""Provision sandbox credentials without printing secrets or passing them in argv.

Reads ~/.config/sourcebound/{stripe,lulu}-sandbox.env. Creates one deployed
Stripe sandbox webhook and an SSM Standard SecureString JSON bundle. Re-running
reuses the webhook and admin password. Local listener credentials are untouched.
"""
import argparse
import base64
import json
import os
from pathlib import Path
import secrets
import shlex
import subprocess
import sys
import tempfile
import urllib.error
import urllib.parse
import urllib.request


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--origin', required=True)
    parser.add_argument('--stripe-account', required=True)
    parser.add_argument('--region', default='us-east-1')
    parser.add_argument('--parameter', default='/sourcebound/sandbox/credentials')
    args = parser.parse_args()
    origin = urllib.parse.urlsplit(args.origin)
    if origin.scheme != 'https' or not origin.netloc or origin.path or origin.query or origin.fragment:
        raise RuntimeError('An HTTPS origin without a path is required')

    def aws(operation, payload, missing_ok=False):
        descriptor, filename = tempfile.mkstemp(prefix='sourcebound-ssm-', suffix='.json')
        try:
            with os.fdopen(descriptor, 'w') as stream:
                json.dump(payload, stream)
            result = subprocess.run(['aws', 'ssm', operation, '--region', args.region,
                                     '--cli-input-json', 'file://' + filename, '--output', 'json'],
                                    text=True, capture_output=True)
        finally:
            os.unlink(filename)
        if result.returncode:
            if missing_ok and 'ParameterNotFound' in result.stderr:
                return None
            raise RuntimeError(f'AWS SSM {operation} failed; secret values were not logged')
        return json.loads(result.stdout)

    values = {}
    for filename in ['stripe-sandbox.env', 'lulu-sandbox.env']:
        for line in (Path.home() / '.config/sourcebound' / filename).read_text().splitlines():
            for token in shlex.split(line, comments=True):
                if '=' in token:
                    key, value = token.split('=', 1)
                    values[key] = value
    stripe_key = values['STRIPE_SECRET_KEY']
    if not stripe_key.startswith(('sk_test_', 'rk_test_')):
        raise RuntimeError('Only Stripe sandbox keys are allowed')

    def stripe(path, data=None):
        body = urllib.parse.urlencode(data).encode() if data is not None else None
        headers = {'Authorization': 'Bearer ' + stripe_key}
        if body is not None:
            headers['Content-Type'] = 'application/x-www-form-urlencoded'
        request = urllib.request.Request('https://api.stripe.com/v1/' + path, data=body, headers=headers)
        try:
            with urllib.request.urlopen(request, timeout=20) as response:
                return json.load(response)
        except urllib.error.HTTPError as error:
            raise RuntimeError(f'Stripe {path.split("?")[0]} returned HTTP {error.code}') from None

    account = stripe('account')
    if account['id'] != args.stripe_account:
        raise RuntimeError('Local Stripe key does not match the expected sandbox account')
    request = urllib.request.Request(
        'https://api.sandbox.lulu.com/auth/realms/glasstree/protocol/openid-connect/token',
        data=b'grant_type=client_credentials',
        headers={'Authorization': 'Basic ' + base64.b64encode(
            (values['LULU_CLIENT_KEY'] + ':' + values['LULU_CLIENT_SECRET']).encode()).decode(),
            'Content-Type': 'application/x-www-form-urlencoded'})
    try:
        with urllib.request.urlopen(request, timeout=20) as response:
            if not json.load(response).get('access_token'):
                raise RuntimeError('Lulu sandbox did not return an access token')
    except urllib.error.HTTPError as error:
        raise RuntimeError(f'Lulu sandbox authentication returned HTTP {error.code}') from None

    existing = aws('get-parameter', {'Name': args.parameter, 'WithDecryption': True}, missing_ok=True)
    bundle = json.loads(existing['Parameter']['Value']) if existing else {}
    url = args.origin + '/v1/stripe/webhook'
    endpoints = stripe('webhook_endpoints?limit=100')['data']
    endpoint = next((item for item in endpoints if item['url'] == url), None)
    events = ['checkout.session.completed', 'checkout.session.async_payment_succeeded',
              'checkout.session.async_payment_failed', 'checkout.session.expired']
    if endpoint:
        if endpoint['id'] != bundle.get('_stripe_webhook_endpoint_id') or not bundle.get('STRIPE_WEBHOOK_SECRET'):
            raise RuntimeError('An endpoint exists without its saved signing secret; refusing to rotate it automatically')
        if endpoint.get('livemode') or endpoint.get('status') != 'enabled':
            raise RuntimeError('Existing endpoint is not an enabled sandbox endpoint')
    else:
        endpoint = stripe('webhook_endpoints', {
            'url': url, 'description': 'SourceBound AWS sandbox checkout and fulfillment',
            **{f'enabled_events[{i}]': event for i, event in enumerate(events)},
        })
        if endpoint.get('livemode'):
            raise RuntimeError('Refusing a live webhook endpoint')
        bundle['STRIPE_WEBHOOK_SECRET'] = endpoint['secret']
        bundle['_stripe_webhook_endpoint_id'] = endpoint['id']
    for key in ['STRIPE_SECRET_KEY', 'LULU_CLIENT_KEY', 'LULU_CLIENT_SECRET']:
        bundle[key] = values[key]
    bundle.setdefault('SOURCEBOUND_ADMIN_PASSWORD', secrets.token_urlsafe(32))
    aws('put-parameter', {'Name': args.parameter, 'Type': 'SecureString', 'Tier': 'Standard',
                         'Description': 'SourceBound sandbox API keys, deployed webhook secret, and admin credential',
                         'Value': json.dumps(bundle, separators=(',', ':')), 'Overwrite': bool(existing)})
    print(json.dumps({'parameter': args.parameter, 'webhook_id': endpoint['id'], 'webhook_url': url,
                      'stripe_account': account['id'], 'lulu': 'sandbox', 'secret_values': 'not displayed'}))


if __name__ == '__main__':
    try:
        main()
    except Exception as error:
        # Never dump requests, CLI input, or credential bundles on failure.
        print(str(error) if isinstance(error, RuntimeError) else
              f'Configuration failed ({type(error).__name__}); secret values were not logged', file=sys.stderr)
        sys.exit(1)
