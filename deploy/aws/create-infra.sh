#!/usr/bin/env bash
# shellcheck disable=SC2310 # functions used in conditions return their status explicitly
# Makes the server one gateway runs on, in AWS: one EC2 t4g.small (Ubuntu 24.04 arm64, 20 GB gp3), an
# Elastic IP, a security group with 80 and 443 open and 22 open only to the operator's current
# address, the operator's existing SSH public key imported as the key pair, two Route 53 A records for
# the gateway's domain and *.domain, and the server's host keys pinned in deploy/aws/known_hosts.
#
# Usage: AWS_PROFILE=communitytokens deploy/aws/create-infra.sh [--target NAME] [--dry-run]
#            [path-to-ssh-public-key]
#
#   --target NAME  the gateway in deploy/aws/NAME.env, in its own region (ADR 0062). Without it, the
#                  hub: ca-central-1, communitytokens.org and deploy/aws/infra.env
#   --dry-run      print each change and make none; it still reads AWS and this computer's address
#
# The key is ~/.ssh/id_rsa.pub unless given. Only the public key is read.
#
# The hub's address is safe from a target. The one DNS call goes through change_dns, which refuses
# the whole batch when it names anything but the gateway's own domain or *.domain, and a target's
# domain is always NAME.communitytokens.org (deploy/target.sh).
#
# The host keys come from the server's console, which AWS gives over its own authenticated API, so
# nobody between here and the server can put another key in their place. The console fills some
# minutes after the start, and the script waits.
#
# Safe to run again: each step looks for its resource by name or tag first. Writes the resource ids,
# none of them secret, to the target file. docs/operations.md, "Adding a region", gives what follows.
# bash 3.2 (macOS) or later; AWS CLI v2, curl and ssh-keygen.
set -euo pipefail
export AWS_PAGER='' LC_ALL=C

HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
KNOWN_HOSTS=${HERE}/known_hosts
dry_run=0

die() {
	printf 'create-infra.sh: %s\n' "$*" >&2
	exit 1
}
say() { printf '  %s\n' "$*"; }
# shellcheck source=deploy/target.sh
source "${HERE}/../target.sh"

aws() { command aws --region "${REGION}" "$@"; }

made=
change() { # change WHAT PLACEHOLDER COMMAND...: make one change and set made to its answer, or in a dry run print it
	local what=$1 placeholder=$2 line='' a quoted
	shift 2
	if [[ "${dry_run}" = 0 ]]; then
		made=$(aws "$@") || die "could not ${what}"
		say "done: ${what}"
		return 0
	fi
	for a in "$@"; do
		printf -v quoted '%q' "${a}"
		line="${line} ${quoted}"
	done
	say "would ${what}:"
	printf '      aws --region %s%s\n' "${REGION}" "${line}"
	made=${placeholder}
}

dns_batch() { # dns_batch NAME...: the change that points each NAME at EIP
	local n list=''
	for n in "$@"; do
		list="${list:+${list},}
 {\"Action\":\"UPSERT\",\"ResourceRecordSet\":{\"Name\":\"${n}\",\"Type\":\"A\",\"TTL\":300,\"ResourceRecords\":[{\"Value\":\"${EIP}\"}]}}"
	done
	printf '{"Comment":"Community Tokens gateway","Changes":[%s]}\n' "${list}"
}

# change_dns BATCH: the only way this script writes DNS. It reads the names out of the batch itself
# and stops unless each is this gateway's own.
change_dns() {
	local batch=$1 names n count keys
	names=$(grep -o '"Name":"[^"]*"' <<<"${batch}" | sed 's/^"Name":"//; s/"$//') || die "the DNS change names nothing"
	count=$(grep -c . <<<"${names}")
	keys=$(grep -o '"Name"' <<<"${batch}" | grep -c .)
	[[ "${count}" = "${keys}" ]] || die "the DNS change has a name this script cannot read; nothing changed"
	while IFS= read -r n; do
		[[ "${n}" = "${DOMAIN}" || "${n}" = "*.${DOMAIN}" ]] || die "refusing to change the DNS of ${n}: this gateway's names are ${DOMAIN} and *.${DOMAIN}"
		if [[ -n "${target_name}" && ("${n}" = "${HUB_DOMAIN}" || "${n}" = "*.${HUB_DOMAIN}") ]]; then
			die "refusing to change the DNS of ${n}: it is the hub's"
		fi
	done <<<"${names}"
	change "point ${names//$'\n'/ and } at ${EIP}" "" \
		route53 change-resource-record-sets --hosted-zone-id "${ZONE}" --change-batch "${batch}" --query ChangeInfo.Id --output text
}

write_target() { # put the ids into the target file, the other lines as they are
	local text='' line key
	if [[ -z "${target_name}" ]]; then
		cat >"${target_file}" <<ENV
REGION=${REGION}
INSTANCE_ID=${INSTANCE}
SECURITY_GROUP_ID=${SG}
ALLOCATION_ID=${ALLOC}
ELASTIC_IP=${EIP}
HOSTED_ZONE_ID=${ZONE}
SSH_USER=ubuntu
ENV
		return 0
	fi
	for key in INSTANCE_ID SECURITY_GROUP_ID ALLOCATION_ID ELASTIC_IP HOSTED_ZONE_ID; do
		grep -q "^${key}=" "${target_file}" || die "${target_file} has no ${key}= line"
	done
	while IFS= read -r line || [[ -n "${line}" ]]; do
		case ${line} in
		INSTANCE_ID=*) line=INSTANCE_ID=${INSTANCE} ;;
		SECURITY_GROUP_ID=*) line=SECURITY_GROUP_ID=${SG} ;;
		ALLOCATION_ID=*) line=ALLOCATION_ID=${ALLOC} ;;
		ELASTIC_IP=*) line=ELASTIC_IP=${EIP} ;;
		HOSTED_ZONE_ID=*) line=HOSTED_ZONE_ID=${ZONE} ;;
		*) ;;
		esac
		text=${text}${line}$'\n'
	done <"${target_file}"
	printf '%s' "${text}" >"${target_file}"
}

console_keys() { # the host keys in the console's text on standard input, one "TYPE KEY" a line, each one checked
	local type key
	tr -d '\r' | awk '/-----BEGIN SSH HOST KEY KEYS-----/ { on = 1; next } /-----END SSH HOST KEY KEYS-----/ { on = 0 } on' |
		grep -oE '(ssh-ed25519|ssh-rsa|ecdsa-sha2-nistp256) [A-Za-z0-9+/]+=*' |
		while read -r type key; do
			if printf '%s %s\n' "${type}" "${key}" | ssh-keygen -l -f - >/dev/null 2>&1; then printf '%s %s\n' "${type}" "${key}"; fi
		done
}

pin_host_keys() { # the server's host keys into known_hosts, from its console
	local keys='' today type key
	if [[ "${dry_run}" = 1 ]]; then
		say "would read the server's host keys from its console and pin them in ${KNOWN_HOSTS}:"
		printf '      aws --region %s ec2 get-console-output --latest --instance-id %q\n' "${REGION}" "${INSTANCE}"
		return 0
	fi
	if awk -v ip="${EIP}" '$1 == ip { found = 1 } END { exit !found }' "${KNOWN_HOSTS}"; then
		say "known_hosts holds keys for ${EIP} already"
		return 0
	fi
	say "waiting for the server's console to show its host keys (some minutes)"
	for _ in $(seq 60); do
		keys=$(aws ec2 get-console-output --latest --instance-id "${INSTANCE}" --query Output --output text | console_keys) || keys=
		if [[ -n "${keys}" ]]; then break; fi
		sleep "${CT_RETRY_WAIT:-10}"
	done
	[[ -n "${keys}" ]] || die "the console of ${INSTANCE} shows no usable host keys yet. The server and its address are made: run this again in some minutes to pin them"
	today=$(date -u +%F)
	{
		printf '# Host keys of the %s gateway (%s), read on %s from the console of %s (aws ec2 get-console-output).\n' \
			"${target_name:-hub}" "${EIP}" "${today}" "${INSTANCE}"
		while read -r type key; do printf '%s %s %s\n' "${EIP}" "${type}" "${key}"; done <<<"${keys}"
	} >>"${KNOWN_HOSTS}"
	say "pinned the server's host keys in ${KNOWN_HOSTS}"
}

main() {
	local name='' pubkey=${HOME}/.ssh/id_rsa.pub resource zone zone_name batch on rules
	while [[ $# -gt 0 ]]; do
		case $1 in
		--dry-run) dry_run=1 ;;
		--target)
			[[ $# -ge 2 && -n "$2" ]] || die "--target needs a name, as in deploy/aws/NAME.env"
			name=$2
			shift
			;;
		-h | --help)
			sed -n '3,/^# bash 3.2/s/^# \{0,1\}//p' "${BASH_SOURCE[0]}"
			exit 0
			;;
		-*) die "unknown argument $1 (see --help)" ;;
		*) pubkey=$1 ;;
		esac
		shift
	done
	load_target "${name}" "${HERE}"
	if [[ -z "${target_name}" ]]; then REGION=ca-central-1; fi
	[[ "${REGION}" =~ ^[a-z]+(-[a-z]+)+-[0-9]+$ ]] || die "${target_file} has no usable REGION"
	[[ -f "${pubkey}" ]] || die "there is no public key at ${pubkey}"
	resource=ct-gateway${target_name:+-${target_name}} # the Name tag, and the names of the key pair and security group
	printf '== %s in %s, for %s and *.%s\n' "${resource}" "${REGION}" "${DOMAIN}" "${DOMAIN}"

	MYIP=$(curl -fsS https://checkip.amazonaws.com | tr -d '[:space:]')
	[[ "${MYIP}" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "could not read this computer's address"
	say "operator address: ${MYIP}"

	# Every gateway's records are in the one zone. Route 53 answers with the next zone when it has none
	# of that name, so the name is checked. This comes before the first change: a run under
	# the wrong AWS account stops here and makes nothing.
	zone=$(aws route53 list-hosted-zones-by-name --dns-name "${HUB_DOMAIN}" --query 'HostedZones[0].[Id,Name]' --output text)
	read -r ZONE zone_name <<<"${zone}"
	ZONE=${ZONE##*/}
	[[ "${zone_name}" = "${HUB_DOMAIN}." ]] || die "Route 53 has no zone for ${HUB_DOMAIN}: it answered with ${zone_name:-nothing}"

	# Key pair from the existing public key; no private key is created or written.
	if ! aws ec2 describe-key-pairs --key-names "${resource}" >/dev/null 2>&1; then
		change "import the SSH public key ${pubkey}" "" ec2 import-key-pair --key-name "${resource}" --public-key-material "fileb://${pubkey}" \
			--tag-specifications "ResourceType=key-pair,Tags=[{Key=Project,Value=communitytokens}]"
	fi
	say "key pair: ${resource}"

	VPC=$(aws ec2 describe-vpcs --filters Name=isDefault,Values=true --query 'Vpcs[0].VpcId' --output text)
	[[ "${VPC}" = vpc-* ]] || die "${REGION} has no default VPC"
	rules=0
	SG=$(aws ec2 describe-security-groups --filters Name=group-name,Values="${resource}" Name=vpc-id,Values="${VPC}" \
		--query 'SecurityGroups[0].GroupId' --output text)
	if [[ "${SG}" = None ]]; then
		change "make the security group ${resource}" "SECURITY_GROUP_ID" ec2 create-security-group --group-name "${resource}" \
			--description "Community Tokens gateway" --vpc-id "${VPC}" \
			--tag-specifications "ResourceType=security-group,Tags=[{Key=Project,Value=communitytokens}]" \
			--query GroupId --output text
		SG=${made}
	else
		rules=$(aws ec2 describe-security-groups --group-ids "${SG}" --query 'length(SecurityGroups[0].IpPermissions)' --output text)
	fi
	if [[ "${rules}" = 0 ]]; then
		change "open 80 and 443 to everyone, and 22 to ${MYIP} alone" "" ec2 authorize-security-group-ingress --group-id "${SG}" --ip-permissions \
			"IpProtocol=tcp,FromPort=80,ToPort=80,IpRanges=[{CidrIp=0.0.0.0/0}],Ipv6Ranges=[{CidrIpv6=::/0}]" \
			"IpProtocol=tcp,FromPort=443,ToPort=443,IpRanges=[{CidrIp=0.0.0.0/0}],Ipv6Ranges=[{CidrIpv6=::/0}]" \
			"IpProtocol=tcp,FromPort=22,ToPort=22,IpRanges=[{CidrIp=${MYIP}/32,Description=operator}]"
	fi
	say "security group: ${SG}"

	INSTANCE=$(aws ec2 describe-instances --filters Name=tag:Name,Values="${resource}" \
		Name=instance-state-name,Values=pending,running,stopping,stopped --query 'Reservations[0].Instances[0].InstanceId' --output text)
	if [[ "${INSTANCE}" = None ]]; then
		AMI=$(aws ssm get-parameter --name /aws/service/canonical/ubuntu/server/24.04/stable/current/arm64/hvm/ebs-gp3/ami-id \
			--query Parameter.Value --output text)
		change "start the server ${resource}" "INSTANCE_ID" ec2 run-instances --image-id "${AMI}" --instance-type t4g.small --key-name "${resource}" \
			--security-group-ids "${SG}" \
			--block-device-mappings 'DeviceName=/dev/sda1,Ebs={VolumeSize=20,VolumeType=gp3,DeleteOnTermination=true}' \
			--metadata-options HttpTokens=required,HttpEndpoint=enabled \
			--tag-specifications "ResourceType=instance,Tags=[{Key=Name,Value=${resource}},{Key=Project,Value=communitytokens}]" \
			"ResourceType=volume,Tags=[{Key=Name,Value=${resource}},{Key=Project,Value=communitytokens}]" \
			--query 'Instances[0].InstanceId' --output text
		INSTANCE=${made}
	fi
	say "instance: ${INSTANCE}"
	if [[ "${dry_run}" = 0 ]]; then aws ec2 wait instance-running --instance-ids "${INSTANCE}"; fi

	ALLOC=$(aws ec2 describe-addresses --filters Name=tag:Name,Values="${resource}" --query 'Addresses[0].AllocationId' --output text)
	EIP=ELASTIC_IP
	on=None
	if [[ "${ALLOC}" = None ]]; then
		change "take an Elastic IP" "ALLOCATION_ID" ec2 allocate-address --domain vpc \
			--tag-specifications "ResourceType=elastic-ip,Tags=[{Key=Name,Value=${resource}},{Key=Project,Value=communitytokens}]" \
			--query AllocationId --output text
		ALLOC=${made}
	else
		on=$(aws ec2 describe-addresses --allocation-ids "${ALLOC}" --query 'Addresses[0].InstanceId' --output text)
	fi
	if [[ "${on}" != "${INSTANCE}" ]]; then
		change "give the server the address" "" ec2 associate-address --allocation-id "${ALLOC}" --instance-id "${INSTANCE}" --allow-reassociation
	fi
	if [[ "${ALLOC}" = eipalloc-* ]]; then
		EIP=$(aws ec2 describe-addresses --allocation-ids "${ALLOC}" --query 'Addresses[0].PublicIp' --output text)
		[[ "${EIP}" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "could not read the address of ${ALLOC}"
	fi
	say "elastic ip: ${EIP}"

	batch=$(dns_batch "${DOMAIN}" "*.${DOMAIN}")
	change_dns "${batch}"
	if [[ "${dry_run}" = 0 ]]; then
		aws route53 wait resource-record-sets-changed --id "${made}"
		write_target
		say "wrote ${target_file}"
	else
		say "would write these ids to deploy/aws/${target_file##*/}"
	fi

	pin_host_keys
	if [[ "${dry_run}" = 1 ]]; then
		printf '== Dry run: nothing was changed. The names in capitals are ids AWS gives when the parts are made.\n'
		return 0
	fi
	printf '== Next (docs/operations.md, "Adding a region")\n'
	say "1. deploy/aws/create-backup.sh${target_name:+ --target ${target_name}}, for the nightly copies"
	say "2. commit deploy/aws through a pull request, and wait for ci-status on main"
	say "3. scripts/build.sh, then deploy/deploy.sh${target_name:+ --target ${target_name}}"
}

# Run when executed; scripts/test/test_create_infra.sh sources this file for its guard.
if [[ "${BASH_SOURCE[0]}" = "$0" ]]; then main "$@"; fi
