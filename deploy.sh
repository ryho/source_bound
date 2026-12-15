#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")"
sh scripts/build-lambda.sh

sam deploy \
  --template-file deploy/aws/serverless.yml \
  --config-file samconfig.toml \
  --region us-east-1\
  --no-confirm-changeset

./deploy_static.sh
