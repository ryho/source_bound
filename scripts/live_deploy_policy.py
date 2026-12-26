"""Print an IAM policy for routine deploy.sh production updates."""

import json
import subprocess
import sys

REGION = "us-east-1"
ACCOUNT = "655591525603"
LIVE = "sourcebound-live"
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
    if stack == LIVE and info["role"]:
        sys.exit("Live stack already delegates to a service role. Review its permissions before granting change-set access.")
    rows = cloudformation("list-stack-resources", stack,
                          "StackResourceSummaries[?ResourceStatus!='DELETE_COMPLETE'].[LogicalResourceId,PhysicalResourceId]")
    return info["id"], dict(rows)


def allow(actions, resources, **extra):
    return dict(Effect="Allow", Action=actions.split(), Resource=resources, **extra)


def policy():
    live, resources = stack_resources(LIVE)
    sam, managed = stack_resources(SAM)
    website = "arn:aws:s3:::" + resources["Website"]
    builds = "arn:aws:s3:::" + managed["SamCliSourceBucket"]
    functions = ["ApiFunction", "WorkerFunction", "FulfillmentFunction", "RefreshFunction"]
    return {"Version": "2012-10-17", "Statement": [
        allow("cloudformation:DescribeStacks cloudformation:DescribeStackResource "
              "cloudformation:GetTemplate", [live, sam]),
        allow("cloudformation:DescribeStackEvents cloudformation:GetTemplateSummary "
              "cloudformation:DescribeChangeSet cloudformation:ExecuteChangeSet "
              "cloudformation:ListStackResources", live),
        allow("cloudformation:CreateChangeSet", [
            live, f"arn:aws:cloudformation:{REGION}:aws:transform/Serverless-2016-10-31"]),
        allow("s3:ListBucket s3:GetBucketLocation", [website, builds]),
        allow("s3:GetObject s3:PutObject s3:AbortMultipartUpload",
              [website + "/*", builds + "/" + LIVE + "/*"]),
        allow("cloudfront:CreateInvalidation",
              f"arn:aws:cloudfront::{ACCOUNT}:distribution/{resources['Distribution']}"),
        allow("lambda:GetFunction lambda:GetFunctionConfiguration lambda:ListTags "
              "lambda:UpdateFunctionCode lambda:UpdateFunctionConfiguration",
              [f"arn:aws:lambda:{REGION}:{ACCOUNT}:function:{resources[name]}" for name in functions]),
        allow("iam:PassRole",
              [f"arn:aws:iam::{ACCOUNT}:role/{resources[name + 'Role']}" for name in functions],
              Condition={"StringEquals": {"iam:PassedToService": "lambda.amazonaws.com"}}),
    ]}


if __name__ == "__main__":
    print(json.dumps(policy(), indent=2))
