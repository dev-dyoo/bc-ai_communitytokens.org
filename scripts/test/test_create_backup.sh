#!/bin/bash
# shellcheck disable=SC2310,SC2312 # check compares what a command printed, so a failed read shows as the wrong text
# Tests deploy/aws/create-backup.sh against a stub aws that keeps its account in a JSON file, so no
# case reaches AWS. The stub knows the calls the script may make and fails on any other, and it
# writes each call that changes something to a log. The cases: a dry run changes nothing, a run
# makes the bucket and the role with the policies ADR 0061 gives, a second run makes nothing new,
# two gateways in one region get a bucket and a role each, and a run that failed halfway can be
# finished. The script stops before its first change when the bucket is someone else's or another
# gateway's, the server has another role, the role holds other policies, the regions differ, or AWS
# cannot be read.
#
# Usage: scripts/test/test_create_backup.sh
# bash 3.2 (macOS) or later; python3.
set -euo pipefail
export LC_ALL=C

root=$(cd "$(dirname "$0")/../.." && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/ct-create-backup-test.XXXXXX")
trap 'rm -rf "${work}"' EXIT
mkdir -p "${work}/bin"
config=${work}/backup.env
infra=${work}/infra.env
bucket=communitytokens-backup-hub-ca-central-1

cat >"${work}/bin/aws" <<'PY'
#!/usr/bin/env python3
"""Stub aws: one account in STUB_DIR/account.json; changes are logged to STUB_DIR/changes."""
import json, os, pathlib, sys

home = pathlib.Path(os.environ["STUB_DIR"])
fault = os.environ.get("STUB_FAULT", "")
args = sys.argv[1:]
opts, words = {}, []
i = 0
while i < len(args):
    if args[i].startswith("--"):
        values = []
        while i + 1 < len(args) and not args[i + 1].startswith("--"):
            values.append(args[i + 1])
            i += 1
        opts[args[i - len(values)][2:]] = " ".join(values)
    else:
        words.append(args[i])
    i += 1
path = home / "account.json"
acct = json.loads(path.read_text()) if path.exists() else {"buckets": {}, "roles": {}, "profiles": {}, "associations": {}}


def stop(message):
    print(f"\nAn error occurred {message}", file=sys.stderr)
    sys.exit(254)


def changed():
    with (home / "changes").open("a") as f:
        f.write(" ".join(words) + "\n")
    path.write_text(json.dumps(acct))


# The global --region comes first, so the service and the call are the two words after its value.
region = opts.get("region", "").split()
words = region[1:] if len(region) > 1 else words
opts["region"] = region[0] if region else ""
call = " ".join(words)
name = opts.get("bucket") or opts.get("role-name") or opts.get("instance-profile-name")
if fault == "offline":
    print("Could not connect to the endpoint URL", file=sys.stderr)
    sys.exit(255)
if fault == call:  # AWS fails at this call
    stop("(ServiceUnavailable) when calling " + call)
if call == "sts get-caller-identity":
    print("111122223333")
elif call == "s3api head-bucket":
    if fault == "foreign":
        stop("(403) when calling the HeadBucket operation: Forbidden")
    if name not in acct["buckets"]:
        stop("(404) when calling the HeadBucket operation: Not Found")
    assert opts["expected-bucket-owner"] == "111122223333"
elif call == "s3api create-bucket":
    assert name not in acct["buckets"]
    acct["buckets"][name] = {"create": opts}
    changed()
elif words[0] == "s3api" and words[1].startswith("put-"):
    assert opts["expected-bucket-owner"] == "111122223333"
    acct["buckets"][name][words[1]] = opts
    changed()
elif call == "iam get-role":
    if name not in acct["roles"]:
        stop("(NoSuchEntity) when calling the GetRole operation: no such role")
    print(name)
elif call == "iam create-role":
    assert name not in acct["roles"]
    acct["roles"][name] = {"trust": opts["assume-role-policy-document"], "inline": {}, "attached": []}
    changed()
elif call == "iam update-assume-role-policy":
    acct["roles"][name]["trust"] = opts["policy-document"]
    changed()
elif call == "iam list-attached-role-policies":
    print("\t".join(acct["roles"][name]["attached"]))
elif call == "iam list-role-policies":
    print("\t".join(acct["roles"][name]["inline"]))
elif call == "iam put-role-policy":
    acct["roles"][name]["inline"][opts["policy-name"]] = opts["policy-document"]
    changed()
elif call == "iam get-instance-profile":
    if name not in acct["profiles"]:
        stop("(NoSuchEntity) when calling the GetInstanceProfile operation: no such profile")
    print("\t".join(acct["profiles"][name]))
elif call == "iam create-instance-profile":
    assert name not in acct["profiles"]
    acct["profiles"][name] = []
    changed()
elif call == "iam add-role-to-instance-profile":
    acct["profiles"][name].append(opts["role-name"])
    changed()
elif call == "ec2 describe-iam-instance-profile-associations":
    asked = opts["filters"].split()[0].removeprefix("Name=instance-id,Values=")
    assert asked in ("i-0123", "i-0456"), opts
    print(acct["associations"].get(asked, "None"))
elif call == "ec2 associate-iam-instance-profile":
    late = home / "late"
    if late.exists():  # a new profile takes a few seconds to reach EC2
        late.unlink()
        stop("(InvalidParameterValue) when calling the AssociateIamInstanceProfile operation: Invalid IAM Instance Profile name")
    profile = opts["iam-instance-profile"].removeprefix("Name=")
    assert profile in acct["profiles"]
    acct["associations"][opts["instance-id"]] = "arn:aws:iam::111122223333:instance-profile/" + profile
    changed()
else:
    print(f"stub aws: unexpected call: {sys.argv[1:]}", file=sys.stderr)
    sys.exit(2)
PY
chmod 755 "${work}/bin/aws"

passed=0
failed=0
pass() {
	printf 'ok    %s\n' "$1"
	passed=$((passed + 1))
}
fail() {
	printf 'FAIL  %s\n' "$1"
	sed 's/^/      /' "${work}/out"
	failed=$((failed + 1))
}
check() { # check NAME WANT GOT
	if [[ "$3" = "$2" ]]; then pass "$1"; else fail "$1: got '$3', want '$2'"; fi
}
says() { # says NAME TEXT
	if grep -Fq -- "$2" "${work}/out"; then pass "$1"; else fail "$1: the output lacks '$2'"; fi
}
fresh() { # fresh: an empty account, a config without a bucket and an instance
	rm -f "${work}/account.json" "${work}/changes" "${work}/late"
	: >"${work}/changes"
	printf '# keep this line\nBACKUP_BUCKET=\nBACKUP_REGION=ca-central-1\nBACKUP_PREFIX=db\nBACKUP_DB=/x\nBACKUP_STATE=/y\n' >"${config}"
	printf 'REGION=ca-central-1\nINSTANCE_ID=i-0123\nELASTIC_IP=192.0.2.1\n' >"${infra}"
}
run() { # run FAULT [ARG...]
	local fault=$1
	shift
	rc=0
	env PATH="${work}/bin:${PATH}" STUB_DIR="${work}" STUB_FAULT="${fault}" CT_RETRY_WAIT=0 \
		"${root}/deploy/aws/create-backup.sh" --config "${config}" --infra "${infra}" "$@" >"${work}/out" 2>&1 || rc=$?
}
changes() { tr '\n' ';' <"${work}/changes"; }
account() { # account EXPRESSION: a Python expression over the stub's account a
	python3 -I -c 'import json, sys; a = json.load(open(sys.argv[1])); b = a["buckets"].get(sys.argv[2], {}); r = a["roles"].get(sys.argv[2], {}); print(eval(sys.argv[3]))' \
		"${work}/account.json" "${bucket}" "$1" 2>&1
}

fresh
before=$(cat "${config}")
run '' --dry-run
check "a dry run succeeds" 0 "${rc}"
check "a dry run changes nothing in AWS" "" "$(changes)"
check "a dry run leaves the config as it was" "${before}" "$(cat "${config}")"
for text in "create-bucket" "put-public-access-block" "put-bucket-ownership-controls" "put-bucket-encryption" "put-bucket-versioning" \
	"put-bucket-policy" "put-bucket-lifecycle-configuration" "create-role" "put-role-policy" "create-instance-profile" \
	"add-role-to-instance-profile" "associate-iam-instance-profile" "BACKUP_BUCKET=${bucket}"; do
	says "a dry run prints ${text}" "${text}"
done

: >"${work}/late"
run ''
check "a run succeeds, and waits for the new profile to reach EC2" 0 "${rc}"
made=$(sort "${work}/changes" | tr '\n' ';')
check "a run makes each part once" "ec2 associate-iam-instance-profile;iam add-role-to-instance-profile;iam create-instance-profile;iam create-role;iam put-role-policy;s3api create-bucket;s3api put-bucket-encryption;s3api put-bucket-lifecycle-configuration;s3api put-bucket-ownership-controls;s3api put-bucket-policy;s3api put-bucket-tagging;s3api put-bucket-versioning;s3api put-public-access-block;" "${made}"
check "a run writes the bucket into the config and keeps its other lines" \
	"${before/BACKUP_BUCKET=/BACKUP_BUCKET=${bucket}}" "$(cat "${config}")"
check "the bucket is in the gateway's region" "ca-central-1 LocationConstraint=ca-central-1" \
	"$(account 'b["create"]["region"] + " " + b["create"]["create-bucket-configuration"]')"
check "all four kinds of public access are blocked" "BlockPublicAcls=true,IgnorePublicAcls=true,BlockPublicPolicy=true,RestrictPublicBuckets=true" \
	"$(account 'b["put-public-access-block"]["public-access-block-configuration"]')"
check "versioning is on" "Status=Enabled" "$(account 'b["put-bucket-versioning"]["versioning-configuration"]')"
check "encryption is SSE-S3" "AES256" \
	"$(account 'json.loads(b["put-bucket-encryption"]["server-side-encryption-configuration"])["Rules"][0]["ApplyServerSideEncryptionByDefault"]["SSEAlgorithm"]')"
check "the bucket denies every call without TLS" "[('Deny', '*', 's3:*', {'Bool': {'aws:SecureTransport': 'false'}}, 2)]" \
	"$(account '[(s["Effect"], s["Principal"], s["Action"], s["Condition"], len(s["Resource"])) for s in json.loads(b["put-bucket-policy"]["policy"])["Statement"]]')"
check "copies stay 35 days and monthly ones 400" "[('db/2', 35), ('db/monthly/', 400)]" \
	"$(account '[(r["Filter"]["Prefix"], r["Expiration"]["Days"]) for r in json.loads(b["put-bucket-lifecycle-configuration"]["lifecycle-configuration"])["Rules"] if "Days" in r.get("Expiration", {})]')"
check "the role may do one thing, under db/ of its own bucket" "[('Allow', 's3:PutObject', 'arn:aws:s3:::${bucket}/db/*')]" \
	"$(account '[(s["Effect"], s["Action"], s["Resource"]) for p in r["inline"].values() for s in json.loads(p)["Statement"]]')"
check "the role may replace no copy and write to no other account's bucket" "[{'Null': {'s3:if-none-match': 'false'}, 'StringEquals': {'s3:ResourceAccount': '111122223333'}}]" \
	"$(account '[s["Condition"] for p in r["inline"].values() for s in json.loads(p)["Statement"]]')"
check "EC2 alone takes the role" "[{'Service': 'ec2.amazonaws.com'}]" \
	"$(account '[s["Principal"] for s in json.loads(r["trust"])["Statement"]]')"

: >"${work}/changes"
kept=$(cat "${config}")
run ''
check "a second run succeeds" 0 "${rc}"
if grep -E 'create-(bucket|role|instance)|add-role|associate' "${work}/changes" >/dev/null; then
	fail "a second run makes nothing new"
else
	pass "a second run makes nothing new"
fi
check "a second run leaves the config as it was" "${kept}" "$(cat "${config}")"

: >"${work}/changes"
python3 -I - "${work}/account.json" "${bucket}" <<'PY'
import json, sys
a = json.load(open(sys.argv[1]))
a["roles"][sys.argv[2]]["attached"].append("AdministratorAccess")
json.dump(a, open(sys.argv[1], "w"))
PY
run ''
check "a role with another policy stops the run before a change" "1 " "${rc} $(changes)"
says "the refusal names the policy" "AdministratorAccess"

fresh
run foreign
check "a bucket of that name in another account stops the run before a change" "1 " "${rc} $(changes)"
says "the refusal says how to take another name" "--bucket"

fresh
printf '{"buckets":{},"roles":{},"profiles":{},"associations":{"i-0123":"arn:aws:iam::111122223333:instance-profile/other"}}' >"${work}/account.json"
run ''
check "a server with another instance profile stops the run before a change" "1 " "${rc} $(changes)"
says "the refusal names the profile" "instance-profile/other"

fresh
printf 'REGION=eu-central-1\nINSTANCE_ID=i-0123\n' >"${infra}"
run ''
check "a bucket region other than the server's stops the run" "1 " "${rc} $(changes)"

# A bucket this gateway's config does not name may hold another gateway's copies.
fresh
printf '{"buckets":{"%s":{}},"roles":{},"profiles":{},"associations":{}}' "${bucket}" >"${work}/account.json"
before=$(cat "${config}")
run ''
check "a bucket the config does not name stops the run before a change" "1 " "${rc} $(changes)"
check "and leaves the config as it was" "${before}" "$(cat "${config}")"
says "the refusal names the config" "${config} does not name it"
run '' --dry-run
check "a dry run stops there too" "1 " "${rc} $(changes)"

# A run that fails halfway has made the bucket and written no config. The next run says how to go on.
fresh
run 'iam create-role'
check "a run that fails at the role stops after the bucket" "1 s3api create-bucket" "${rc} $(head -n 1 "${work}/changes")"
check "and has written no bucket into the config" "BACKUP_BUCKET=" "$(grep '^BACKUP_BUCKET=' "${config}")"
: >"${work}/changes"
run ''
check "the run after it stops before a change" "1 " "${rc} $(changes)"
says "and gives the flag that finishes the work" "run this again with --bucket ${bucket}"
run '' --bucket "${bucket}"
check "with that flag the run succeeds" 0 "${rc}"
check "it makes the missing parts and no second bucket" \
	"ec2 associate-iam-instance-profile;iam add-role-to-instance-profile;iam create-instance-profile;iam create-role;" \
	"$(grep -E 'create-|add-role|associate' "${work}/changes" | sort | tr '\n' ';')"
check "it writes the bucket into the config" "BACKUP_BUCKET=${bucket}" "$(grep '^BACKUP_BUCKET=' "${config}")"
run ''
check "and later runs need no flag" 0 "${rc}"

fresh
run offline
check "an AWS that cannot be read stops the run before a change" "1 " "${rc} $(changes)"

fresh
run '' --bucket ct-backup-other --dry-run
check "--bucket names another bucket" 0 "${rc}"
says "the dry run uses that name" "BACKUP_BUCKET=ct-backup-other"
run '' --bucket 'Bad/Name'
check "a bucket name S3 does not allow is refused" "1 " "${rc} $(changes)"

# --target names another gateway's two files, from a copy of deploy/ whose server is the stub's.
fresh
cp -R "${root}/deploy" "${work}/deploy"
sed 's/^INSTANCE_ID=.*/INSTANCE_ID=i-0123/' "${root}/deploy/aws/frankfurt.env" >"${work}/deploy/aws/frankfurt.env"
sed 's/^BACKUP_BUCKET=.*/BACKUP_BUCKET=/' "${root}/deploy/aws/frankfurt.backup.env" >"${work}/deploy/aws/frankfurt.backup.env"
sed 's/^INSTANCE_ID=.*/INSTANCE_ID=/' "${root}/deploy/aws/singapore.env" >"${work}/deploy/aws/singapore.env"
hub_config=$(cat "${work}/deploy/aws/backup.env")
target_run() { # target_run [ARG...]
	rc=0
	env PATH="${work}/bin:${PATH}" STUB_DIR="${work}" STUB_FAULT='' CT_RETRY_WAIT=0 \
		"${work}/deploy/aws/create-backup.sh" "$@" >"${work}/out" 2>&1 || rc=$?
}
target_run --target frankfurt --dry-run
check "a dry run for frankfurt changes nothing" "0 " "${rc} $(changes)"
says "it names frankfurt's bucket" "BACKUP_BUCKET=communitytokens-backup-frankfurt-eu-central-1"
target_run --target frankfurt
check "a run for frankfurt succeeds" 0 "${rc}"
bucket=communitytokens-backup-frankfurt-eu-central-1
check "frankfurt's bucket is in frankfurt's region" "eu-central-1 LocationConstraint=eu-central-1" \
	"$(account 'b["create"]["region"] + " " + b["create"]["create-bucket-configuration"]')"
check "frankfurt's config has the bucket" "BACKUP_BUCKET=${bucket}" "$(grep '^BACKUP_BUCKET=' "${work}/deploy/aws/frankfurt.backup.env")"
check "the hub's config is as it was" "${hub_config}" "$(cat "${work}/deploy/aws/backup.env")"
: >"${work}/changes"
target_run --target singapore
check "a target without a server stops the run" "1 " "${rc} $(changes)"
target_run --target frankfurt --infra "${infra}"
check "--target and --infra together are refused" "1 " "${rc} $(changes)"
target_run --target atlantis
check "a target without a file is refused" "1 " "${rc} $(changes)"

# Two gateways in one region: each has its own bucket and role.
fresh
sed 's/^INSTANCE_ID=.*/INSTANCE_ID=i-0123/' "${root}/deploy/aws/infra.env" >"${work}/deploy/aws/infra.env"
sed 's/^BACKUP_BUCKET=.*/BACKUP_BUCKET=/' "${root}/deploy/aws/backup.env" >"${work}/deploy/aws/backup.env"
city() { # city NAME REGION: a gateway's two files, as "Another city" in docs/operations.md asks
	printf 'DOMAIN=%s.communitytokens.org\nGATEWAY_NAME=Test Town\nREGION=%s\nINSTANCE_ID=i-0456\n' "$1" "$2" >"${work}/deploy/aws/$1.env"
	printf 'BACKUP_BUCKET=\nBACKUP_REGION=%s\nBACKUP_PREFIX=db\n' "$2" >"${work}/deploy/aws/$1.backup.env"
}
city toronto ca-central-1
bucket=communitytokens-backup-hub-ca-central-1
target_run
check "the hub's run succeeds" 0 "${rc}"
hub_made=$(account '(b, r, a["profiles"][sys.argv[2]])')
target_run --target toronto
check "a run for a second gateway in the hub's region succeeds" 0 "${rc}"
check "each has its own bucket" "['communitytokens-backup-hub-ca-central-1', 'communitytokens-backup-toronto-ca-central-1']" "$(account 'sorted(a["buckets"])')"
check "each has its own role" "['communitytokens-backup-hub-ca-central-1', 'communitytokens-backup-toronto-ca-central-1']" "$(account 'sorted(a["roles"])')"
check "each server has its own profile" "[('i-0123', 'communitytokens-backup-hub-ca-central-1'), ('i-0456', 'communitytokens-backup-toronto-ca-central-1')]" \
	"$(account 'sorted((k, v.split("/")[1]) for k, v in a["associations"].items())')"
check "each config names its own bucket" "BACKUP_BUCKET=communitytokens-backup-hub-ca-central-1 BACKUP_BUCKET=communitytokens-backup-toronto-ca-central-1" \
	"$(grep '^BACKUP_BUCKET=' "${work}/deploy/aws/backup.env") $(grep '^BACKUP_BUCKET=' "${work}/deploy/aws/toronto.backup.env")"
check "the hub's parts are as its own run left them" "${hub_made}" "$(account '(b, r, a["profiles"][sys.argv[2]])')"

# S3 takes 63 characters and IAM 64. A default past that is refused before AWS is read.
fresh
long=st-johns-newfoundland-labr # 26 characters, one too many beside a region of 14
city "${long}" ap-southeast-1
target_run --target "${long}"
check "a default name past S3's limit is refused before a change" "1 " "${rc} $(changes)"
says "the refusal says how to take a shorter one" "choose a shorter name with --bucket"
target_run --target "${long}" --bucket ct-backup-st-johns --dry-run
check "a shorter name is accepted" 0 "${rc}"
city "${long%?}" ap-southeast-1
target_run --target "${long%?}" --dry-run
check "a default of 63 characters is accepted" 0 "${rc}"
says "it is the bucket's name in full" "BACKUP_BUCKET=communitytokens-backup-${long%?}-ap-southeast-1"

printf '\n%d passed, %d failed\n' "${passed}" "${failed}"
[[ "${failed}" -eq 0 ]]
