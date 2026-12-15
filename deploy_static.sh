#!/usr/bin/env bash

aws s3 sync site/ s3://sourcebound-website-l9qiiawguyen/ \
  --cache-control 'public,max-age=300' \
  --region us-east-1 \
  --no-cli-pager \
  --only-show-errors

aws cloudfront create-invalidation \
  --distribution-id E1PDXNLRJWORU3 \
  --no-cli-pager \
  --paths '/*'