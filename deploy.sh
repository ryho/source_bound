#!/usr/bin/env bash

sam deploy \
  --template-file deploy/aws/serverless.yml \
  --config-file samconfig.toml \
  --region us-east-1\
  --no-confirm-changeset

aws s3 sync site/ s3://sourcebound-website-l9qiiawguyen/ \
  --cache-control 'public,max-age=300' \
  --region us-east-1 \
  --only-show-errors

aws cloudfront create-invalidation \
  --distribution-id E1PDXNLRJWORU3 \
  --paths '/*'