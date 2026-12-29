#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"

usage() {
  echo "Usage: ./deploy.sh staging|production|both [--static]" >&2
  exit 2
}

[[ $# == 1 || ( $# == 2 && "$2" == --static ) ]] || usage
static=false
if [[ ${2:-} == --static ]]; then
  static=true
fi
built=false
region=us-east-1
account=655591525603

# Resolve both destinations after the update in case resources were replaced.
resource() {
  aws cloudformation describe-stack-resource "${stack_args[@]}" \
    --logical-resource-id "$1" --query StackResourceDetail.PhysicalResourceId
}

deploy_live() (
  local stack=$1 release=$2 packaged overrides
  packaged=$(mktemp)
  trap 'rm -f "$packaged"' EXIT
  sam package --template-file deploy/aws/serverless.yml --region "$region" \
    --resolve-s3 --s3-prefix "$stack/$release" --output-template-file "$packaged"
  # Submit the template inline. Lambda packages still use the release's S3 prefix.
  overrides=$(python3 -c 'import tomllib; print(tomllib.load(open("deploy/aws/samconfig.toml","rb"))["production"]["deploy"]["parameters"]["parameter_overrides"])')
  local -a parameters
  read -r -a parameters <<< "$overrides"
  aws cloudformation deploy --region "$region" --stack-name "$stack" \
    --template-file "$packaged" --parameter-overrides "${parameters[@]}" \
    --role-arn "arn:aws:iam::$account:role/SourceBoundLiveCloudFormation" \
    --capabilities CAPABILITY_IAM --no-fail-on-empty-changeset
)

deploy() {
  local stack mode stack_args target id actual_mode bucket distribution
  case "$1" in
    staging)    stack=sourcebound; mode=sandbox ;;
    production) stack=sourcebound-live; mode=live ;;
    *) usage ;;
  esac
  echo "Deploying $1..."
  stack_args=(--stack-name "$stack" --region "$region" --output text --no-cli-pager)
  target=$(aws cloudformation describe-stacks "${stack_args[@]}" \
    --query "Stacks[0].[StackId, Parameters[?ParameterKey=='PaymentMode'].ParameterValue | [0]]")
  read -r id actual_mode <<< "$target"
  if [[ "$id" != "arn:aws:cloudformation:$region:$account:stack/$stack/"* || "$actual_mode" != "$mode" ]]; then
    echo "Unexpected AWS account, stack or payment mode for $1. Stopping." >&2
    exit 1
  fi

  if [[ $static == false ]]; then
    if [[ $built == false ]]; then
      sh scripts/build-lambda.sh
      built=true
    fi
    # Isolate each release so SAM cannot reuse a package pending expiration.
    local release
    release=$(python3 -c "import uuid; print(uuid.uuid4())")
    if [[ $1 == production ]]; then
      deploy_live "$stack" "$release"
    else
      sam deploy --template-file deploy/aws/serverless.yml --config-file samconfig.toml \
      --config-env "$1" --region "$region" --stack-name "$stack" --s3-prefix "$stack/$release" \
      --resolve-s3 --capabilities CAPABILITY_IAM --no-confirm-changeset \
      --no-disable-rollback --no-fail-on-empty-changeset
    fi
  fi

  bucket=$(resource Website)
  distribution=$(resource Distribution)
  if [[ "$bucket" != "$stack-website-"* || ! "$distribution" =~ ^E[A-Z0-9]+$ ]]; then
    echo "Unexpected website bucket or CloudFront distribution for $stack. Stopping." >&2
    exit 1
  fi
  aws s3 sync "site/" "s3://$bucket/" --exclude '*.go' --cache-control public,max-age=300 \
    --region "$region" --no-cli-pager --only-show-errors
  aws s3 cp site/book-recovery.html "s3://$bucket/book-recovery" --content-type 'text/html; charset=utf-8' \
    --cache-control public,max-age=300 --region "$region" --no-cli-pager --only-show-errors
  aws cloudfront create-invalidation --distribution-id "$distribution" --paths '/*' \
    --region "$region" --no-cli-pager --query Invalidation.Id --output text
  if [[ $static == false ]] && ! python3 scripts/sam_retention.py; then
    echo "Deployment published. SAM cleanup failed and will retry on the next full deploy." >&2
  fi
}

if [[ $1 == both ]]; then
  deploy staging
  deploy production
else
  deploy "$1"
fi
