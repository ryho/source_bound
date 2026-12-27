"""Track retirement after successful SAM deployments. Run with the deploy profile."""
import datetime
import json
import subprocess
import sys

BUCKET = "aws-sam-cli-managed-default-samclisourcebucket-wufdpwkgf7s6"
STACKS = {"sourcebound", "sourcebound-live"}
TAG = "sourcebound-retired"


def aws(*args):
    output = subprocess.check_output(["aws", *args, "--region", "us-east-1",
                                      "--output", "json", "--no-cli-pager"])
    return json.loads(output) if output else {}


def reconcile():
    protected = set()
    for stack in sorted(STACKS):
        args = ["--stack-name", stack]
        status = aws("cloudformation", "describe-stacks", *args)["Stacks"][0]["StackStatus"]
        if status not in {"CREATE_COMPLETE", "UPDATE_COMPLETE", "UPDATE_ROLLBACK_COMPLETE"}:
            raise RuntimeError(f"{stack} is {status}")
        template = aws("cloudformation", "get-template", *args,
                       "--template-stage", "Processed")["TemplateBody"]
        for resource in template["Resources"].values():
            if resource["Type"] == "AWS::Lambda::Function":
                code = resource["Properties"]["Code"]
                if code["S3Bucket"] != BUCKET:
                    raise RuntimeError("Unexpected Lambda bucket")
                protected.add(code["S3Key"])

    objects = aws("s3api", "list-objects-v2", "--bucket", BUCKET)["Contents"]
    if not protected <= {item["Key"] for item in objects}:
        raise RuntimeError("Missing deployed package")
    now = datetime.datetime.now(datetime.timezone.utc)
    for item in objects:
        key = item["Key"]
        if key.split("/")[0] not in STACKS or key.endswith(".template"):
            continue
        args = ["--bucket", BUCKET, "--key", key]
        tags = aws("s3api", "get-object-tagging", *args)["TagSet"]
        values = {tag["Key"]: tag["Value"] for tag in tags}
        if key in protected:
            if TAG not in values and "cleanup" not in values:
                continue
            values.pop(TAG, None)
            values.pop("cleanup", None)
        elif TAG not in values:
            values[TAG] = now.isoformat()
        elif now - datetime.datetime.fromisoformat(values[TAG]) >= datetime.timedelta(days=30):
            if values.get("cleanup") == "eligible":
                continue
            values["cleanup"] = "eligible"
        else:
            continue
        updated = [{"Key": k, "Value": v} for k, v in values.items()]
        aws("s3api", "put-object-tagging", *args, "--tagging", json.dumps({"TagSet": updated}))


if __name__ == "__main__":
    reconcile()
