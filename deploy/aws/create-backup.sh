#!/bin/bash
# shellcheck disable=SC2310 # functions used in conditions return their status explicitly
# Makes the place one gateway's nightly copies go (ADR 0061): an S3 bucket in the gateway's own
# region, and an instance role on its server that may add copies there and do no more. Run it once
# for each gateway, from the operator's computer.
#
# Usage: AWS_PROFILE=communitytokens deploy/aws/create-backup.sh [--target NAME] [--dry-run]
#            [--bucket NAME] [--config FILE] [--infra FILE]
#
#   --target NAME  the gateway in deploy/aws/NAME.env and NAME.backup.env (ADR 0062), where the hub is
#                  the default
#   --dry-run      print each change and make none; it still reads AWS
#   --bucket NAME  the bucket, when the config names none. Without it the name is
#                  communitytokens-backup-GATEWAY-REGION, where GATEWAY is hub or the target's name.
#                  It is also how a run takes a bucket that exists already and the config does not name
#   --config FILE  the gateway's backup.env (deploy/aws/backup.env unless given)
#   --infra FILE   the gateway's infra.env, for REGION and INSTANCE_ID (deploy/aws/infra.env)
#
# The bucket blocks all public access, refuses calls without TLS, encrypts with SSE-S3, keeps
# versions, and expires copies after 35 days and each month's first copy after 400. A copy someone
# deletes stays 7 more days as an old version. The role, named after the bucket, may only
# s3:PutObject under BACKUP_PREFIX/ of this bucket in this account, and only to a key that is free:
# it can read, list, replace and delete nothing.
#
# Safe to run again: it makes what is missing and sets the bucket's settings and the policies to
# those in this file. Before its first change it reads everything it depends on, and stops when the
# bucket name is taken by another account, when the bucket exists and the config does not name it (it
# may hold another gateway's copies), when the server has another instance profile, or when the role
# holds a policy of someone else's. Last, it writes BACKUP_BUCKET into the config: commit that and
# deploy, and the server's next nightly run uses it. A run that failed before that line left a bucket
# the config does not name: run it again with --bucket and that bucket's name.
# bash 3.2 (macOS) or later; AWS CLI v2.
set -euo pipefail
export AWS_PAGER='' LC_ALL=C

readonly POLICY_NAME=put-backups
readonly KEEP_DAYS=35 KEEP_MONTHLY_DAYS=400 KEEP_DELETED_DAYS=7

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
config=
infra=
target=
bucket=
dry_run=0

die() {
	printf 'create-backup.sh: %s\n' "$*" >&2
	exit 1
}
say() { printf '  %s\n' "$*"; }
# shellcheck source=deploy/target.sh
source "${here}/../target.sh"

while [[ $# -gt 0 ]]; do
	case $1 in
	--dry-run) dry_run=1 ;;
	--target | --bucket | --config | --infra)
		[[ $# -ge 2 && -n "$2" ]] || die "$1 needs a value"
		printf -v "${1#--}" '%s' "$2"
		shift
		;;
	-h | --help)
		sed -n '3,/^# bash 3.2/s/^# \{0,1\}//p' "${BASH_SOURCE[0]}"
		exit 0
		;;
	*) die "unknown argument $1 (see --help)" ;;
	esac
	shift
done

[[ -z "${target}" || -z "${config}${infra}" ]] || die "--target names both files: leave out --config and --infra"
name_target "${target}" "${here}"
config=${config:-${target_backup}}
infra=${infra:-${target_file}}

BACKUP_BUCKET=
BACKUP_REGION=
BACKUP_PREFIX=
REGION=
INSTANCE_ID=
load() { # load FILE: the KEY=VALUE lines this script uses, read without running them
	local key value
	[[ -f "$1" ]] || die "there is no $1"
	while IFS='=' read -r key value || [[ -n "${key}" ]]; do
		case ${key} in
		BACKUP_BUCKET | BACKUP_REGION | BACKUP_PREFIX | REGION | INSTANCE_ID) printf -v "${key}" '%s' "${value}" ;;
		*) ;;
		esac
	done <"$1"
}
load "${config}"
load "${infra}"
[[ "${BACKUP_REGION}" =~ ^[a-z]+(-[a-z]+)+-[0-9]+$ ]] || die "${config} has no usable BACKUP_REGION"
[[ "${BACKUP_PREFIX}" =~ ^[a-z0-9-]+$ ]] || die "${config} has no usable BACKUP_PREFIX"
[[ "${INSTANCE_ID}" =~ ^i-[0-9a-f]+$ ]] || die "${infra} has no usable INSTANCE_ID"
[[ "${BACKUP_REGION}" = "${REGION}" ]] ||
	die "BACKUP_REGION is ${BACKUP_REGION} where the server is in ${REGION:-no region}: a gateway's copies stay in its own region"
if [[ -n "${bucket}" && -n "${BACKUP_BUCKET}" && "${bucket}" != "${BACKUP_BUCKET}" ]]; then
	die "${config} already names the bucket ${BACKUP_BUCKET}"
fi
chosen=${BACKUP_BUCKET:-${bucket}} # the bucket this gateway's config or the operator names
bucket=${chosen:-communitytokens-backup-${target_name:-hub}-${REGION}}
# S3 takes 63 characters. The role has the same name, and IAM takes 64.
[[ -n "${chosen}" || "${#bucket}" -le 63 ]] || die "${bucket} is longer than the 63 characters S3 takes: choose a shorter name with --bucket NAME"
[[ "${bucket}" =~ ^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$ ]] || die "${bucket} is not a usable bucket name"
readonly role=${bucket} # the role and its instance profile: IAM names are per account, bucket names global

aws() { command aws --region "${REGION}" "$@"; }

found=
lookup() { # lookup MISSING COMMAND...: read AWS into found; 1 when the error says MISSING, and stop on any other
	local missing=$1 errors
	shift
	errors=$(mktemp "${TMPDIR:-/tmp}/ct-create-backup.XXXXXX")
	if found=$(aws "$@" 2>"${errors}"); then
		rm -f "${errors}"
		return 0
	fi
	if grep -Fq "(${missing})" "${errors}"; then
		rm -f "${errors}"
		return 1
	fi
	cat "${errors}" >&2
	rm -f "${errors}"
	die "could not read AWS (aws $1 $2)"
}

change() { # change WHAT COMMAND...: make one change, or in a dry run print it
	local what=$1 line='' a quoted
	shift
	if [[ "${dry_run}" = 0 ]]; then
		aws "$@" >/dev/null || die "could not ${what}"
		say "done: ${what}"
		return 0
	fi
	for a in "$@"; do
		printf -v quoted '%q' "${a}"
		line="${line} ${quoted}"
	done
	say "would ${what}:"
	printf '      aws --region %s%s\n' "${REGION}" "${line}"
}

# Everything the run depends on is read here, before the first change.
printf '== Reading AWS\n'
lookup none sts get-caller-identity --query Account --output text || die "could not read the account"
account=${found}
[[ "${account}" =~ ^[0-9]{12}$ ]] || die "could not read the account"
have_bucket=0
errors=$(aws s3api head-bucket --bucket "${bucket}" --expected-bucket-owner "${account}" 2>&1 >/dev/null) && have_bucket=1
if [[ "${have_bucket}" = 0 && "${errors}" != *"(404)"* ]]; then
	printf '%s\n' "${errors}" >&2
	die "cannot use the bucket ${bucket}: another account may hold the name (choose one with --bucket NAME), or AWS could not be read"
fi
if [[ "${have_bucket}" = 1 && -z "${chosen}" ]]; then
	die "the bucket ${bucket} exists already and ${config} does not name it, so it may hold another gateway's copies; nothing changed. If an earlier run for this gateway failed halfway and left it, run this again with --bucket ${bucket}. Otherwise choose another name with --bucket NAME"
fi
lookup none ec2 describe-iam-instance-profile-associations \
	--filters "Name=instance-id,Values=${INSTANCE_ID}" "Name=state,Values=associating,associated" \
	--query 'IamInstanceProfileAssociations[0].IamInstanceProfile.Arn' --output text || die "could not read the server's instance profile"
association=${found}
if [[ "${association}" != None && "${association}" != */"${role}" ]]; then
	die "${INSTANCE_ID} has the instance profile ${association} already; nothing changed"
fi
have_role=0
if lookup NoSuchEntity iam get-role --role-name "${role}" --query Role.RoleName --output text; then
	have_role=1
	lookup none iam list-attached-role-policies --role-name "${role}" --query 'AttachedPolicies[].PolicyName' --output text ||
		die "could not read the role's policies"
	[[ -z "${found}" || "${found}" = None ]] || die "the role ${role} has other policies attached (${found}); nothing changed"
	lookup none iam list-role-policies --role-name "${role}" --query 'PolicyNames[]' --output text ||
		die "could not read the role's policies"
	[[ -z "${found}" || "${found}" = None || "${found}" = "${POLICY_NAME}" ]] || die "the role ${role} holds other policies (${found}); nothing changed"
fi
have_profile=0
profile_roles=
if lookup NoSuchEntity iam get-instance-profile --instance-profile-name "${role}" --query 'InstanceProfile.Roles[].RoleName' --output text; then
	have_profile=1
	profile_roles=${found}
	[[ -z "${profile_roles}" || "${profile_roles}" = None || "${profile_roles}" = "${role}" ]] ||
		die "the instance profile ${role} holds another role (${profile_roles}); nothing changed"
fi
say "account read; the server is ${INSTANCE_ID} in ${REGION}"

printf '== The bucket %s\n' "${bucket}"
if [[ "${have_bucket}" = 0 ]]; then
	if [[ "${REGION}" = us-east-1 ]]; then # the one region that takes no LocationConstraint
		change "make the bucket ${bucket}" s3api create-bucket --bucket "${bucket}" --object-ownership BucketOwnerEnforced
	else
		change "make the bucket ${bucket}" s3api create-bucket --bucket "${bucket}" --object-ownership BucketOwnerEnforced \
			--create-bucket-configuration "LocationConstraint=${REGION}"
	fi
fi
on_bucket=(--bucket "${bucket}" --expected-bucket-owner "${account}")
change "block all public access" s3api put-public-access-block "${on_bucket[@]}" --public-access-block-configuration \
	BlockPublicAcls=true,IgnorePublicAcls=true,BlockPublicPolicy=true,RestrictPublicBuckets=true
change "turn access lists off" s3api put-bucket-ownership-controls "${on_bucket[@]}" \
	--ownership-controls 'Rules=[{ObjectOwnership=BucketOwnerEnforced}]'
change "encrypt with SSE-S3" s3api put-bucket-encryption "${on_bucket[@]}" --server-side-encryption-configuration \
	'{"Rules":[{"ApplyServerSideEncryptionByDefault":{"SSEAlgorithm":"AES256"}}]}'
change "keep versions" s3api put-bucket-versioning "${on_bucket[@]}" --versioning-configuration Status=Enabled
change "require TLS" s3api put-bucket-policy "${on_bucket[@]}" --policy \
	"{\"Version\":\"2012-10-17\",\"Statement\":[{\"Sid\":\"RequireTLS\",\"Effect\":\"Deny\",\"Principal\":\"*\",\"Action\":\"s3:*\",\"Resource\":[\"arn:aws:s3:::${bucket}\",\"arn:aws:s3:::${bucket}/*\"],\"Condition\":{\"Bool\":{\"aws:SecureTransport\":\"false\"}}}]}"
# Daily copies sit under PREFIX/YYYY/, so PREFIX/2 matches them and leaves PREFIX/monthly/ out. When
# two rules match an object S3 takes the shorter time, so the two prefixes must stay apart.
gone="\"NoncurrentVersionExpiration\":{\"NoncurrentDays\":${KEEP_DELETED_DAYS}}"
change "expire copies after ${KEEP_DAYS} days and monthly ones after ${KEEP_MONTHLY_DAYS}" \
	s3api put-bucket-lifecycle-configuration "${on_bucket[@]}" --lifecycle-configuration \
	"{\"Rules\":[{\"ID\":\"daily\",\"Status\":\"Enabled\",\"Filter\":{\"Prefix\":\"${BACKUP_PREFIX}/2\"},\"Expiration\":{\"Days\":${KEEP_DAYS}},${gone}},{\"ID\":\"monthly\",\"Status\":\"Enabled\",\"Filter\":{\"Prefix\":\"${BACKUP_PREFIX}/monthly/\"},\"Expiration\":{\"Days\":${KEEP_MONTHLY_DAYS}},${gone}},{\"ID\":\"leftovers\",\"Status\":\"Enabled\",\"Filter\":{\"Prefix\":\"\"},\"Expiration\":{\"ExpiredObjectDeleteMarker\":true},\"AbortIncompleteMultipartUpload\":{\"DaysAfterInitiation\":7}}]}"
change "tag the bucket" s3api put-bucket-tagging "${on_bucket[@]}" --tagging 'TagSet=[{Key=Project,Value=communitytokens}]'

printf '== The role %s\n' "${role}"
trust='{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"ec2.amazonaws.com"},"Action":"sts:AssumeRole"}]}'
if [[ "${have_role}" = 0 ]]; then
	change "make the role ${role}" iam create-role --role-name "${role}" --assume-role-policy-document "${trust}" \
		--description "Adds nightly database copies to ${bucket}" --tags Key=Project,Value=communitytokens
else
	change "let EC2 alone take the role" iam update-assume-role-policy --role-name "${role}" --policy-document "${trust}"
fi
change "let the role add copies under ${BACKUP_PREFIX}/ and do no more" iam put-role-policy --role-name "${role}" --policy-name "${POLICY_NAME}" \
	--policy-document "{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Action\":\"s3:PutObject\",\"Resource\":\"arn:aws:s3:::${bucket}/${BACKUP_PREFIX}/*\",\"Condition\":{\"Null\":{\"s3:if-none-match\":\"false\"},\"StringEquals\":{\"s3:ResourceAccount\":\"${account}\"}}}]}"
if [[ "${have_profile}" = 0 ]]; then
	change "make the instance profile ${role}" iam create-instance-profile --instance-profile-name "${role}"
fi
if [[ "${profile_roles}" != "${role}" ]]; then
	change "put the role in the instance profile" iam add-role-to-instance-profile --instance-profile-name "${role}" --role-name "${role}"
fi

if [[ "${association}" = None ]]; then
	attach=(ec2 associate-iam-instance-profile --instance-id "${INSTANCE_ID}" --iam-instance-profile "Name=${role}")
	if [[ "${dry_run}" = 0 ]]; then
		for _ in 1 2 3 4 5 6; do # a new profile takes some seconds to reach EC2
			if aws "${attach[@]}" >/dev/null 2>&1; then
				association=${role}
				say "done: give ${INSTANCE_ID} the role"
				break
			fi
			sleep "${CT_RETRY_WAIT:-10}"
		done
	fi
	if [[ "${association}" = None ]]; then change "give ${INSTANCE_ID} the role" "${attach[@]}"; fi
fi

printf '== The config %s\n' "${config}"
if [[ "${BACKUP_BUCKET}" = "${bucket}" ]]; then
	say "it names the bucket already"
elif [[ "${dry_run}" = 1 ]]; then
	say "would write BACKUP_BUCKET=${bucket}"
else
	grep -q '^BACKUP_BUCKET=$' "${config}" || die "${config} has no empty BACKUP_BUCKET= line; write BACKUP_BUCKET=${bucket} there"
	text=$(sed "s/^BACKUP_BUCKET=\$/BACKUP_BUCKET=${bucket}/" "${config}")
	printf '%s\n' "${text}" >"${config}"
	say "wrote BACKUP_BUCKET=${bucket}: commit it and deploy, then make the first copy (docs/operations.md)"
fi
