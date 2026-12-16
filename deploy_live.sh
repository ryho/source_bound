#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")"
stack=sourcebound-live
region=us-east-1
parameter=/sourcebound/live/credentials
public_url=https://usesourcebound.com
custom_domain=usesourcebound.com
certificate_arn=arn:aws:acm:us-east-1:655591525603:certificate/9edf522c-7a9f-42de-a0e8-f9b484afd74d
aws_args=(--region "$region" --no-cli-pager)
stack_args=(--stack-name "$stack" "${aws_args[@]}")

output() {
  aws cloudformation describe-stacks "${stack_args[@]}" \
    --query "Stacks[0].Outputs[?OutputKey=='$1'].OutputValue | [0]" --output text
}

mode=$(aws cloudformation describe-stacks "${stack_args[@]}" \
  --query "Stacks[0].Parameters[?ParameterKey=='PaymentMode'].ParameterValue | [0]" --output text)
if [[ "$mode" != live ]]; then
  echo "The target stack is not configured for live payments." >&2
  exit 1
fi

case "${1:-publish}" in
  publish) ;;
  deploy-service)
    sh scripts/build-lambda.sh
    parameter_json=$(aws cloudformation describe-stacks "${stack_args[@]}" --output json)
    parameter_overrides=()
    while IFS= read -r parameter; do
      [[ -n "$parameter" ]] && parameter_overrides+=("$parameter")
    done < <(python3 -c 'import json,sys; stack=json.load(sys.stdin)["Stacks"][0]; secret={"StripeSecretKey","StripeWebhookSecret","LuluClientKey","LuluClientSecret","AdminPassword"}; print("\n".join(p["ParameterKey"]+"="+p["ParameterValue"] for p in stack["Parameters"] if p["ParameterKey"] not in secret and p["ParameterValue"] not in ("", "****")))' <<< "$parameter_json")
    sam deploy --template-file deploy/aws/serverless.yml --stack-name "$stack" --region "$region" \
      --resolve-s3 --s3-prefix "$stack" --capabilities CAPABILITY_IAM --no-confirm-changeset --no-disable-rollback \
      --parameter-overrides "${parameter_overrides[@]}"
    ;;
  configure-contact)
    if [[ -z "${CONTACT_EMAIL:-}" ]]; then
      echo 'Set CONTACT_EMAIL to the recipient address.' >&2
      exit 1
    fi
    sh scripts/build-lambda.sh
    sam deploy --template-file deploy/aws/serverless.yml --stack-name "$stack" --region "$region" \
      --resolve-s3 --s3-prefix "$stack" --capabilities CAPABILITY_IAM --no-confirm-changeset --no-disable-rollback \
      --parameter-overrides PaymentMode=live "ContactEmail=$CONTACT_EMAIL"
    exit 0
    ;;
  configure-review)
    if [[ -z "${ORDER_REVIEW_EMAIL:-}" ]]; then
      echo 'Set ORDER_REVIEW_EMAIL to the recipient address.' >&2
      exit 1
    fi
    sh scripts/build-lambda.sh
    sam deploy --template-file deploy/aws/serverless.yml --stack-name "$stack" --region "$region" \
      --resolve-s3 --s3-prefix "$stack" --capabilities CAPABILITY_IAM --no-confirm-changeset --no-disable-rollback \
      --parameter-overrides PaymentMode=live "OrderReviewEmail=$ORDER_REVIEW_EMAIL"
    exit 0
    ;;
  configure-domain)
    sh scripts/build-lambda.sh
    sam deploy --template-file deploy/aws/serverless.yml --stack-name "$stack" --region "$region" \
      --resolve-s3 --s3-prefix "$stack" --capabilities CAPABILITY_IAM --no-confirm-changeset --no-disable-rollback \
      --parameter-overrides PaymentMode=live "PublicURL=$public_url" \
        "CustomDomainName=$custom_domain" "CertificateArn=$certificate_arn"
    exit 0
    ;;
  enable-admin)
    secret_type=$(aws ssm get-parameter --name "$parameter" "${aws_args[@]}" --query Parameter.Type --output text)
    if [[ "$secret_type" != SecureString ]]; then
      echo "Configure the live SecureString credential bundle first." >&2
      exit 1
    fi
    payments=$(aws cloudformation describe-stacks "${stack_args[@]}" \
      --query 'Stacks[0].Parameters[?ParameterKey==`EnablePayments`].ParameterValue | [0]' --output text)
    if [[ "$payments" != true && "$payments" != false ]]; then
      echo "Could not determine the current live payment setting." >&2
      exit 1
    fi
    sh scripts/build-lambda.sh
    sam deploy --template-file deploy/aws/serverless.yml --stack-name "$stack" --region "$region" \
      --resolve-s3 --s3-prefix "$stack" --capabilities CAPABILITY_IAM --no-confirm-changeset --no-disable-rollback \
      --parameter-overrides PaymentMode=live "EnablePayments=$payments" EnableAdmin=true \
        "LiveSecretsParameter=$parameter" "PublicURL=$public_url" \
        "CustomDomainName=$custom_domain" "CertificateArn=$certificate_arn"
    exit 0
    ;;
  enable-payments)
    secret_type=$(aws ssm get-parameter --name "$parameter" "${aws_args[@]}" --query Parameter.Type --output text)
    if [[ "$secret_type" != SecureString ]]; then
      echo "Configure the live SecureString credential bundle first." >&2
      exit 1
    fi
    site=$(output SiteURL)
    if [[ "$site" != https://* ]]; then
      echo "The live stack does not have a site URL yet." >&2
      exit 1
    fi
    sh scripts/build-lambda.sh
    sam deploy --template-file deploy/aws/serverless.yml --stack-name "$stack" --region "$region" \
      --resolve-s3 --s3-prefix "$stack" --capabilities CAPABILITY_IAM --no-confirm-changeset --no-disable-rollback \
      --parameter-overrides PaymentMode=live EnablePayments=true EnableAdmin=true \
        "LiveSecretsParameter=$parameter" "PublicURL=$public_url" \
        "CustomDomainName=$custom_domain" "CertificateArn=$certificate_arn"
    ;;
  *)
    echo "Usage: $0 [publish|deploy-service|configure-domain|configure-contact|configure-review|enable-admin|enable-payments]" >&2
    exit 2
    ;;
esac

bucket=$(output WebsiteBucket)
distribution=$(aws cloudformation describe-stack-resource "${stack_args[@]}" --logical-resource-id Distribution \
  --query StackResourceDetail.PhysicalResourceId --output text)
if [[ "$bucket" != sourcebound-live-website-* || -z "$distribution" || "$distribution" == None ]]; then
  echo "Could not verify the live website bucket and distribution." >&2
  exit 1
fi
aws s3 sync site/ "s3://$bucket/" --cache-control public,max-age=300 --only-show-errors "${aws_args[@]}"
aws cloudfront create-invalidation --distribution-id "$distribution" --paths '/*' "${aws_args[@]}" \
  --query Invalidation.Id --output text
