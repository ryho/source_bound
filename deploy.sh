#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"

usage() {
  echo "Usage: ./deploy.sh staging|production [--static]" >&2
  exit 2
}

case "${1:-}" in
  staging)    stack=sourcebound; mode=sandbox ;;
  production) stack=sourcebound-live; mode=live ;;
  *) usage ;;
esac
[[ $# == 1 || ( $# == 2 && "$2" == --static ) ]] || usage

region=us-east-1
account=655591525603
stack_args=(--stack-name "$stack" --region "$region" --output text --no-cli-pager)
target=$(aws cloudformation describe-stacks "${stack_args[@]}" \
  --query "Stacks[0].[StackId, Parameters[?ParameterKey=='PaymentMode'].ParameterValue | [0]]")
read -r id actual_mode <<< "$target"
if [[ "$id" != "arn:aws:cloudformation:$region:$account:stack/$stack/"* || "$actual_mode" != "$mode" ]]; then
  echo "Unexpected AWS account, stack or payment mode for $1. Stopping." >&2
  exit 1
fi

if [[ $# == 1 ]]; then
  sh scripts/build-lambda.sh
  sam deploy --template-file deploy/aws/serverless.yml --config-file samconfig.toml \
    --config-env "$1" --region "$region" --stack-name "$stack" --s3-prefix "$stack" \
    --resolve-s3 --capabilities CAPABILITY_IAM --no-confirm-changeset \
    --no-disable-rollback --no-fail-on-empty-changeset
fi

# Resolve both destinations after the update in case resources were replaced.
resource() {
  aws cloudformation describe-stack-resource "${stack_args[@]}" \
    --logical-resource-id "$1" --query StackResourceDetail.PhysicalResourceId
}

bucket=$(resource Website)
distribution=$(resource Distribution)
if [[ "$bucket" != "$stack-website-"* || ! "$distribution" =~ ^E[A-Z0-9]+$ ]]; then
  echo "Unexpected website bucket or CloudFront distribution for $stack. Stopping." >&2
  exit 1
fi
aws s3 sync site/ "s3://$bucket/" --cache-control public,max-age=300 \
  --region "$region" --no-cli-pager --only-show-errors
aws cloudfront create-invalidation --distribution-id "$distribution" --paths '/*' \
  --region "$region" --no-cli-pager --query Invalidation.Id --output text
