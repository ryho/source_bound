"""Print an IAM policy for routine deploy.sh updates."""

import argparse
import json
import re
import subprocess
import sys

REGION = "us-east-1"
ACCOUNT = "655591525603"
STACKS = {"production": "sourcebound-live", "staging": "sourcebound"}
SAM = "aws-sam-cli-managed-default"


def cloudformation(operation, stack, query):
    return json.loads(subprocess.check_output([
        "aws", "cloudformation", operation, "--stack-name", stack,
        "--region", REGION, "--no-cli-pager", "--output", "json", "--query", query,
    ]))


def stack_resources(stack):
    info = cloudformation("describe-stacks", stack, "Stacks[0].{id:StackId,role:RoleARN}")
    if not info["id"].startswith(f"arn:aws:cloudformation:{REGION}:{ACCOUNT}:stack/{stack}/"):
        sys.exit(f"Unexpected account or stack for {stack}")
    expected_role = f"arn:aws:iam::{ACCOUNT}:role/SourceBoundLiveCloudFormation"
    if stack in STACKS.values() and info["role"] and not (
        stack == STACKS["production"] and info["role"] == expected_role
    ):
        sys.exit(f"{stack} already delegates to a service role. Review its permissions before granting change-set access.")
    rows = cloudformation("list-stack-resources", stack,
                          "StackResourceSummaries[?ResourceStatus!='DELETE_COMPLETE'].[LogicalResourceId,PhysicalResourceId]")
    return info["id"], dict(rows)


def allow(actions, resources, **extra):
    return dict(Effect="Allow", Action=actions.split(), Resource=resources, **extra)


def refresh_rule_arn(resources):
    prefix = f"arn:aws:events:{REGION}:{ACCOUNT}:rule/"
    name = resources["RefreshFunctionRefresh"].removeprefix(prefix)
    if not re.fullmatch(r"[A-Za-z0-9_.-]{1,64}", name):
        sys.exit(f"Unexpected refresh rule identifier: {name}")
    return prefix + name


def check_refresh_rule(stack):
    _, resources = stack_resources(stack)
    arn = refresh_rule_arn(resources)
    name = arn.rsplit("/", 1)[1]
    aws = ["aws", "events", "--region", REGION, "--no-cli-pager"]
    actual = subprocess.check_output(
        aws + ["describe-rule", "--name", name, "--query", "Arn", "--output", "text"],
        text=True).strip()
    if actual != arn:
        sys.exit(f"Expected {arn}, received {actual}")
    subprocess.run(aws + ["list-targets-by-rule", "--rule", name], stdout=subprocess.DEVNULL, check=True)
    subprocess.run(aws + ["list-tags-for-resource", "--resource-arn", arn], stdout=subprocess.DEVNULL, check=True)
    print(f"Verified EventBridge rule, targets and tags: {arn}")


def policy(stack):
    stack_arn, resources = stack_resources(stack)
    sam, managed = stack_resources(SAM)
    website = "arn:aws:s3:::" + resources["Website"]
    builds = "arn:aws:s3:::" + managed["SamCliSourceBucket"]
    functions = ["ApiFunction", "WorkerFunction", "FulfillmentFunction", "RefreshFunction"]
    roles = [f"arn:aws:iam::{ACCOUNT}:role/{resources[name + 'Role']}" for name in functions]
    # CloudFormation identifies SQS queues by URL and Lambda mappings by UUID.
    queue = resources["WorkerFailures"].rsplit("/", 1)[-1]
    mappings = [f"arn:aws:lambda:{REGION}:{ACCOUNT}:event-source-mapping:{resources[name]}"
                for name in ("WorkerFunctionChanges", "FulfillmentFunctionChanges")]
    return {"Version": "2012-10-17", "Statement": [
        allow("cloudformation:DescribeStacks cloudformation:DescribeStackResource "
              "cloudformation:GetTemplate", [stack_arn, sam]),
        allow("cloudformation:DescribeStackEvents cloudformation:GetTemplateSummary "
              "cloudformation:DescribeChangeSet cloudformation:ExecuteChangeSet "
              "cloudformation:ListStackResources", stack_arn),
        allow("cloudformation:CreateChangeSet", [
            stack_arn, f"arn:aws:cloudformation:{REGION}:aws:transform/Serverless-2016-10-31"]),
        allow("s3:ListBucket s3:GetBucketLocation", [website, builds]),
        allow("s3:GetObject s3:PutObject s3:AbortMultipartUpload",
              [website + "/*", builds + "/" + stack + "/*"]),
        allow("cloudfront:CreateInvalidation cloudfront:GetDistribution",
              f"arn:aws:cloudfront::{ACCOUNT}:distribution/{resources['Distribution']}"),
        # Resolve the failure destination and source stream for both mappings.
        allow("sqs:GetQueueAttributes", f"arn:aws:sqs:{REGION}:{ACCOUNT}:{queue}"),
        allow("dynamodb:DescribeTable", f"arn:aws:dynamodb:{REGION}:{ACCOUNT}:table/{resources['Database']}"),
        allow("lambda:GetEventSourceMapping lambda:ListTags", mappings),
        allow("events:DescribeRule events:ListTargetsByRule events:ListTagsForResource",
              refresh_rule_arn(resources)),
        allow("lambda:GetFunction lambda:GetFunctionConfiguration lambda:ListTags "
              "lambda:UpdateFunctionCode lambda:UpdateFunctionConfiguration",
              [f"arn:aws:lambda:{REGION}:{ACCOUNT}:function:{resources[name]}" for name in functions]),
        # CloudFormation resolves role ARNs before passing them to Lambda.
        allow("iam:GetRole", roles),
        allow("iam:PassRole", roles,
              Condition={"StringEquals": {"iam:PassedToService": "lambda.amazonaws.com"}}),
    ]}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("environment", choices=STACKS, nargs="?", default="production",
                        help="Deployment environment (default: production).")
    parser.add_argument("--check-refresh-rule", action="store_true",
                        help="Verify EventBridge reads using the current profile instead of printing a policy.")
    args = parser.parse_args()
    stack = STACKS[args.environment]
    try:
        if args.check_refresh_rule:
            check_refresh_rule(stack)
        else:
            print(json.dumps(policy(stack), indent=2))
    except subprocess.CalledProcessError as error:
        sys.exit(error.returncode)
