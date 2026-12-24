#!/bin/bash
# shellcheck disable=SC2034 # the scripts that source this file read the variables it sets
# Says which gateway a deploy script works on (ADR 0062). deploy.sh, admin.sh, restore-check.sh and
# the create scripts in aws/ source it; it runs nothing by itself, and each script brings its own die.
#
# A gateway's facts are KEY=VALUE lines, read without being run. The hub's are in aws/infra.env and
# aws/backup.env, and it is the gateway a script works on unless --target NAME names another. That
# one's are in aws/NAME.env and aws/NAME.backup.env, and its domain is NAME.communitytokens.org: a
# target file that gives another domain is refused, so no target can take the hub's address.
# bash 3.2 (macOS) or later.

readonly HUB_DOMAIN=communitytokens.org
readonly HUB_ALIAS=vancouver.communitytokens.org # the hub's second address, in ct-gateway.service
readonly HUB_NAMES="www gateway vancouver"       # labels under HUB_DOMAIN that the hub answers

target_name= # empty for the hub
target_file=
target_backup=
name_target() { # name_target NAME AWS_DIR: check NAME ("" is the hub) and set its two files
	target_name=$1
	target_file=$2/infra.env
	target_backup=$2/backup.env
	if [[ -z "${target_name}" ]]; then return 0; fi
	[[ "${target_name}" =~ ^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$ ]] || die "${target_name} is not a target's name: lowercase letters, digits and hyphens"
	[[ " ${HUB_NAMES} " != *" ${target_name} "* ]] || die "${target_name}.${HUB_DOMAIN} belongs to the hub: leave --target out to work on the hub"
	target_file=$2/${target_name}.env
	target_backup=$2/${target_name}.backup.env
	[[ -f "${target_file}" ]] || die "there is no ${target_file}"
}

DOMAIN=
GATEWAY_NAME=
REGION=
INSTANCE_ID=
ELASTIC_IP=
SSH_USER=
load_target() { # load_target NAME AWS_DIR: name_target, then read the target's facts and check its domain
	local key value
	name_target "$1" "$2"
	while IFS='=' read -r key value || [[ -n "${key}" ]]; do
		case ${key} in
		DOMAIN | GATEWAY_NAME | REGION | INSTANCE_ID | ELASTIC_IP | SSH_USER) printf -v "${key}" '%s' "${value}" ;;
		*) ;;
		esac
	done <"${target_file}"
	if [[ -z "${target_name}" ]]; then
		DOMAIN=${HUB_DOMAIN}
		return 0
	fi
	[[ -n "${DOMAIN}" ]] || die "${target_file} names no DOMAIN"
	[[ "${DOMAIN}" = "${target_name}.${HUB_DOMAIN}" ]] ||
		die "${target_file} gives the domain ${DOMAIN}, and it must be ${target_name}.${HUB_DOMAIN}"
	# The rule of ct-gateway's gateway name, in ASCII without the apostrophe: it goes into a unit file.
	[[ "${GATEWAY_NAME}" =~ ^[A-Za-z0-9]([A-Za-z0-9\ -]{0,38}[A-Za-z0-9])?$ ]] || die "${target_file} has no usable GATEWAY_NAME"
}

# need_server: the target has a server to reach by SSH, or stop.
need_server() {
	if [[ ! "${ELASTIC_IP}" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
		[[ -z "${target_name}" ]] || die "${target_file} has no ELASTIC_IP: make the server first, with deploy/aws/create-infra.sh --target ${target_name}"
		die "deploy/aws/infra.env has no ELASTIC_IP"
	fi
	[[ "${SSH_USER}" =~ ^[a-z_][a-z0-9_-]*$ ]] || die "${target_file} has no SSH_USER"
}
