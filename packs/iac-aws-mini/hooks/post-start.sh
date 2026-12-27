#!/bin/sh
# Waits for AWS Emulator, then builds what the tasks start from.
set -eu

i=0
until aws sts get-caller-identity >/dev/null 2>&1; do
  i=$((i + 1))
  if [ "$i" -ge 60 ]; then
    echo "timed out waiting for AWS Emulator" >&2
    exit 1
  fi
  sleep 1
done

build() {
  cd "/workspace/$1"
  "$TOOL" init -input=false -no-color >/dev/null
  "$TOOL" apply -auto-approve -input=false -no-color >/dev/null
}

# 3. Security groups that depend on their place in a list
build 03-services
group_id() {
  aws ec2 describe-security-groups --filters "Name=group-name,Values=$1" --query 'SecurityGroups[0].GroupId' --output text
}
{
  echo "web_group=$(group_id service-web)"
  echo "jobs_group=$(group_id service-jobs)"
} >> "$URUMI_OUTPUT_FILE"

# 4. A network with its state in a local file, and a bucket for shared state
build 04-state/platform
echo "platform_vpc=$("$TOOL" output -raw vpc_id)" >> "$URUMI_OUTPUT_FILE"
aws s3api create-bucket --bucket shop-infra-state >/dev/null
aws s3api put-bucket-versioning --bucket shop-infra-state --versioning-configuration Status=Enabled

# 5. A bucket that somebody made by hand
aws s3api create-bucket --bucket shop-invoices >/dev/null
aws s3api put-bucket-tagging --bucket shop-invoices --tagging 'TagSet=[{Key=CostCentre,Value=finance}]'
printf 'invoice,total\n1001,420\n1002,85\n' | aws s3 cp --quiet - s3://shop-invoices/2026/november.csv
