#!/bin/bash
# shellcheck disable=SC2310,SC2312 # check compares what a command printed, so a failed read shows as the wrong text
# Tests deploy/aws/create-infra.sh against a stub aws that keeps its account, each region's servers
# and the DNS zone in a JSON file, so no case reaches AWS. The stub knows the calls the script may
# make and fails on any other, and writes each call that changes something to a log.
#
# The case that matters most: the hub's address. A run for frankfurt or singapore leaves the records
# of communitytokens.org and *.communitytokens.org as they were, whatever its target file says, and
# the guard before the one DNS call refuses a batch that names them. The others: a dry run changes
# nothing, a run makes each part once in the target's own region, a second run makes nothing new,
# the server's host keys come from its console through AWS, and the hub's run writes what it wrote
# before targets.
#
# Usage: scripts/test/test_create_infra.sh
# bash 3.2 (macOS) or later; python3 and ssh-keygen.
set -euo pipefail
export LC_ALL=C

root=$(cd "$(dirname "$0")/../.." && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/ct-create-infra-test.XXXXXX")
trap 'rm -rf "${work}"' EXIT
mkdir -p "${work}/bin" "${work}/console"
aws_dir=${work}/deploy/aws
printf 'ssh-ed25519 AAAA test\n' >"${work}/key.pub"
for t in ed25519 ecdsa; do ssh-keygen -q -t "${t}" -N '' -C root@stub -f "${work}/console/${t}"; done

cat >"${work}/bin/aws" <<'PY'
#!/usr/bin/env python3
"""Stub aws: one account in STUB_DIR/account.json; changes are logged to STUB_DIR/changes."""
import json, os, pathlib, sys

home = pathlib.Path(os.environ["STUB_DIR"])
args = sys.argv[1:]
assert args[0] == "--region", args
region, args = args[1], args[2:]
words, opts, i = args[:2], {}, 2
if words[1] == "wait":
    words, i = args[:3], 3
while i < len(args):
    assert args[i].startswith("--"), args
    key, values = args[i][2:], []
    i += 1
    while i < len(args) and not args[i].startswith("--"):
        values.append(args[i])
        i += 1
    opts[key] = values
call = " ".join(words)
path = home / "account.json"
acct = json.loads(path.read_text())
here = acct["regions"].setdefault(region, {})


def one(key):
    return opts[key][0]


def changed():
    with (home / "changes").open("a") as f:
        f.write(region + " " + call + "\n")
    path.write_text(json.dumps(acct))


def named(kind):  # the resource of that kind the filter's name finds, or None
    want = [v.split("Values=")[1] for v in opts["filters"] if v.startswith(("Name=tag:Name,", "Name=group-name,"))][0]
    return here.get(kind) if here.get(kind, {}).get("name") == want else None


def tag():
    return " ".join(opts["tag-specifications"]).split("{Key=Name,Value=")[1].split("}")[0]


if call == "ec2 describe-key-pairs":
    sys.exit(0 if here.get("key") == one("key-names") else 254)
elif call == "ec2 import-key-pair":
    here["key"] = one("key-name")
    changed()
elif call == "ec2 describe-vpcs":
    print("vpc-1")
elif call == "ec2 describe-security-groups":
    if "group-ids" in opts:
        print(len(here["sg"]["rules"]))
    else:
        print(named("sg")["id"] if named("sg") else "None")
elif call == "ec2 create-security-group":
    assert "sg" not in here
    here["sg"] = {"id": "sg-" + region, "name": one("group-name"), "rules": []}
    changed()
    print(here["sg"]["id"])
elif call == "ec2 authorize-security-group-ingress":
    assert one("group-id") == here["sg"]["id"]
    here["sg"]["rules"] = opts["ip-permissions"]
    changed()
elif call == "ec2 describe-instances":
    print(named("instance")["id"] if named("instance") else "None")
elif call == "ssm get-parameter":
    print("ami-1")
elif call == "ec2 run-instances":
    assert "instance" not in here
    here["instance"] = {"id": "i-0" + str(len(region)), "name": tag(), "opts": opts}
    changed()
    print(here["instance"]["id"])
elif call == "ec2 wait instance-running":
    pass
elif call == "ec2 describe-addresses":
    eip = here.get("eip")
    if "allocation-ids" in opts:
        print(eip["on"] if "InstanceId" in one("query") else eip["ip"])
    else:
        print(named("eip")["id"] if named("eip") else "None")
elif call == "ec2 allocate-address":
    assert "eip" not in here
    here["eip"] = {"id": "eipalloc-" + region, "ip": acct["next_ip"], "name": tag(), "on": "None"}
    changed()
    print(here["eip"]["id"])
elif call == "ec2 associate-address":
    here["eip"]["on"] = one("instance-id")
    changed()
elif call == "route53 list-hosted-zones-by-name":
    assert one("dns-name") == "communitytokens.org", opts
    print("/hostedzone/ZSTUB\t" + acct["zone"])
elif call == "route53 change-resource-record-sets":
    assert one("hosted-zone-id") == "ZSTUB"
    for c in json.loads(one("change-batch"))["Changes"]:
        assert c["Action"] == "UPSERT", c
        r = c["ResourceRecordSet"]
        assert r["Type"] == "A", r
        acct["records"][r["Name"]] = r["ResourceRecords"][0]["Value"]
    changed()
    print("/change/C1")
elif call == "route53 wait resource-record-sets-changed":
    pass
elif call == "ec2 get-console-output":
    late = home / "late"
    if late.exists():  # the console is empty for the first minutes
        late.unlink()
        print("None")
    else:
        print((home / "console/text").read_text())
else:
    print(f"stub aws: unexpected call: {sys.argv[1:]}", file=sys.stderr)
    sys.exit(2)
PY
cat >"${work}/bin/curl" <<'SH'
#!/bin/bash
echo 198.51.100.7 # checkip
SH
chmod 755 "${work}/bin/aws" "${work}/bin/curl"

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
console() { # console LINE...: what the server printed as it booted, host keys in the middle
	{
		printf '[   12.1] cloud-init[812]: ci-info: no authorized SSH keys fingerprints found\r\n'
		printf -- '-----BEGIN SSH HOST KEY KEYS-----\r\n'
		printf '%s\r\n' "$@"
		printf -- '-----END SSH HOST KEY KEYS-----\r\n[   14.0] done\r\n'
	} >"${work}/console/text"
}
fresh() { # fresh: this checkout's deploy/, the hub's records in the zone and no server anywhere
	local name
	rm -rf "${work}/deploy" "${work}/late"
	cp -R "${root}/deploy" "${work}/deploy"
	# The target files as they are before a server is made, whatever this checkout holds.
	for name in frankfurt singapore; do
		awk -F= '/^(INSTANCE_ID|SECURITY_GROUP_ID|ALLOCATION_ID|ELASTIC_IP|HOSTED_ZONE_ID)=/ { print $1 "="; next } { print }' \
			"${root}/deploy/aws/${name}.env" >"${aws_dir}/${name}.env"
	done
	grep -E '^(#|35\.183\.74\.165 )' "${root}/deploy/aws/known_hosts" >"${aws_dir}/known_hosts"
	printf '{"regions": {}, "next_ip": "192.0.2.10", "zone": "communitytokens.org.", "records": {"communitytokens.org": "35.183.74.165", "*.communitytokens.org": "35.183.74.165"}}' >"${work}/account.json"
	: >"${work}/changes"
	console "$(cat "${work}/console/ed25519.pub")" "$(cat "${work}/console/ecdsa.pub")"
}
run() { # run [ARG...]
	rc=0
	env PATH="${work}/bin:${PATH}" STUB_DIR="${work}" CT_RETRY_WAIT=0 "${aws_dir}/create-infra.sh" "$@" "${work}/key.pub" >"${work}/out" 2>&1 || rc=$?
}
changes() { tr '\n' ';' <"${work}/changes"; }
account() { # account EXPRESSION: a Python expression over the stub's account a
	python3 -I -c 'import json, sys; a = json.load(open(sys.argv[1])); r = a["regions"]; print(eval(sys.argv[2]))' "${work}/account.json" "$1" 2>&1
}
hub_dns() { account '(a["records"]["communitytokens.org"], a["records"]["*.communitytokens.org"])'; }
readonly HUB_DNS="('35.183.74.165', '35.183.74.165')"

for name in frankfurt singapore; do
	region=eu-central-1
	if [[ "${name}" = singapore ]]; then region=ap-southeast-1; fi
	fresh
	before=$(cat "${aws_dir}/${name}.env" "${aws_dir}/known_hosts")
	run --target "${name}" --dry-run
	check "${name}: a dry run succeeds" 0 "${rc}"
	check "${name}: a dry run changes nothing in AWS" "" "$(changes)"
	check "${name}: a dry run leaves the files as they were" "${before}" "$(cat "${aws_dir}/${name}.env" "${aws_dir}/known_hosts")"
	for text in "import-key-pair" "create-security-group" "authorize-security-group-ingress" "run-instances" "t4g.small" "allocate-address" \
		"associate-address" "change-resource-record-sets" "${name}.communitytokens.org" "--region ${region}" "known_hosts" "deploy/aws/${name}.env"; do
		says "${name}: a dry run prints ${text}" "${text}"
	done

	: >"${work}/late"
	run --target "${name}"
	check "${name}: a run succeeds, and waits for the console" 0 "${rc}"
	check "${name}: it makes each part once, the address before DNS" \
		"${region} ec2 import-key-pair;${region} ec2 create-security-group;${region} ec2 authorize-security-group-ingress;${region} ec2 run-instances;${region} ec2 allocate-address;${region} ec2 associate-address;${region} route53 change-resource-record-sets;" "$(changes)"
	check "${name}: the hub's address is as it was" "${HUB_DNS}" "$(hub_dns)"
	check "${name}: it adds its own two records and no other" \
		"['*.${name}.communitytokens.org=192.0.2.10', '${name}.communitytokens.org=192.0.2.10']" \
		"$(account 'sorted(k + "=" + v for k, v in a["records"].items() if v != "35.183.74.165")')"
	check "${name}: it works in one region" "['${region}']" "$(account 'sorted(r)')"
	check "${name}: its server is named for it" "ct-gateway-${name}" "$(account "r['${region}']['instance']['name']")"
	check "${name}: SSH is open to the operator's address alone" 1 "$(account "sum('FromPort=22' in p and 'CidrIp=198.51.100.7/32' in p and '0.0.0.0/0' not in p for p in r['${region}']['sg']['rules'])")"
	check "${name}: the server refuses the first metadata version" "HttpTokens=required,HttpEndpoint=enabled" "$(account "r['${region}']['instance']['opts']['metadata-options'][0]")"
	check "${name}: the target file has the address" "ELASTIC_IP=192.0.2.10" "$(grep '^ELASTIC_IP=' "${aws_dir}/${name}.env")"
	check "${name}: the target file has every id" "" "$(grep -E '^[A-Z_]+=$' "${aws_dir}/${name}.env" || true)"
	check "${name}: the target file keeps its other lines" "$(grep -E '^(#|DOMAIN|GATEWAY_NAME|REGION|SSH_USER)' "${root}/deploy/aws/${name}.env")" \
		"$(grep -E '^(#|DOMAIN|GATEWAY_NAME|REGION|SSH_USER)' "${aws_dir}/${name}.env")"
	check "${name}: the server's keys are pinned" "$(cut -d ' ' -f 1,2 "${work}/console/ed25519.pub" "${work}/console/ecdsa.pub")" \
		"$(sed -n 's/^192\.0\.2\.10 //p' "${aws_dir}/known_hosts")"
	check "${name}: the hub's pinned keys stay" 3 "$(grep -c '^35\.183\.74\.165 ' "${aws_dir}/known_hosts")"
	says "${name}: it says what comes next" "deploy/deploy.sh --target ${name}"

	kept=$(cat "${aws_dir}/${name}.env" "${aws_dir}/known_hosts")
	: >"${work}/changes"
	run --target "${name}"
	check "${name}: a second run makes nothing new" "0 ${region} route53 change-resource-record-sets;" "${rc} $(changes)"
	check "${name}: a second run leaves the files as they were" "${kept}" "$(cat "${aws_dir}/${name}.env" "${aws_dir}/known_hosts")"
	check "${name}: the hub's address is still as it was" "${HUB_DNS}" "$(hub_dns)"
done

# A target file that names the hub's address, or another gateway's, stops the run before AWS is read.
for domain in communitytokens.org "*.communitytokens.org" www.communitytokens.org gateway.communitytokens.org vancouver.communitytokens.org singapore.communitytokens.org; do
	fresh
	sed "s/^DOMAIN=.*/DOMAIN=${domain}/" "${root}/deploy/aws/frankfurt.env" >"${aws_dir}/frankfurt.env"
	run --target frankfurt
	check "frankfurt with the domain ${domain} makes nothing" "1  ${HUB_DNS}" "${rc} $(changes) $(hub_dns)"
done
fresh
cp "${aws_dir}/frankfurt.env" "${aws_dir}/www.env"
sed 's/^DOMAIN=.*/DOMAIN=www.communitytokens.org/' "${root}/deploy/aws/frankfurt.env" >"${aws_dir}/www.env"
run --target www
check "a target named www makes nothing" "1 " "${rc} $(changes)"

# The guard itself, with the script's functions sourced: the batch it is handed decides, so a slip
# elsewhere in the script still cannot write the hub's names.
guard() { # guard TARGET NAME...: change_dns with a batch that names NAME...
	: >"${work}/changes"
	rc=0
	# shellcheck disable=SC2016 # the inner bash expands these
	env PATH="${work}/bin:${PATH}" STUB_DIR="${work}" bash -c '
		set -euo pipefail
		source "$1/create-infra.sh"
		load_target "$2" "$1"
		shift 2
		EIP=203.0.113.9 ZONE=ZSTUB
		change_dns "$(dns_batch "$@")"' guard "${aws_dir}" "$@" >"${work}/out" 2>&1 || rc=$?
}
fresh
guard frankfurt frankfurt.communitytokens.org '*.frankfurt.communitytokens.org'
check "the guard lets frankfurt's own names through" "0 eu-central-1 route53 change-resource-record-sets; ${HUB_DNS}" "${rc} $(changes) $(hub_dns)"
for name in communitytokens.org '*.communitytokens.org' communitytokens.org. COMMUNITYTOKENS.ORG '\052.communitytokens.org' vancouver.communitytokens.org \
	gateway.communitytokens.org '*.singapore.communitytokens.org' xfrankfurt.communitytokens.org; do
	guard frankfurt frankfurt.communitytokens.org "${name}"
	check "the guard refuses ${name} for frankfurt, and the whole batch with it" "1  ${HUB_DNS}" "${rc} $(changes) $(hub_dns)"
done
guard frankfurt
check "the guard refuses a batch that names nothing" "1 " "${rc} $(changes)"
guard "" frankfurt.communitytokens.org
check "the guard refuses frankfurt's name for the hub" "1 " "${rc} $(changes)"

# Another zone, as Route 53 answers when it has none of that name.
fresh
sed 's/"communitytokens.org."/"example.org."/' "${work}/account.json" >"${work}/account.new"
mv "${work}/account.new" "${work}/account.json"
run --target frankfurt
check "another domain's zone gets no record" 1 "${rc}"
check "and nothing at all was made: a wrong AWS account must cost nothing" "" "$(changes)"

# A console that never gives usable keys leaves known_hosts alone, and a later run picks them up.
fresh
console "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAcut"
pinned=$(cat "${aws_dir}/known_hosts")
run --target frankfurt
check "a cut-off host key fails the run and pins nothing" "1 ${pinned}" "${rc} $(cat "${aws_dir}/known_hosts")"
says "it says to run it again" "run this again"
check "the address is written down by then" "ELASTIC_IP=192.0.2.10" "$(grep '^ELASTIC_IP=' "${aws_dir}/frankfurt.env")"
console "$(cat "${work}/console/ed25519.pub")"
: >"${work}/changes"
run --target frankfurt
check "a run after that pins the key and makes no second server" "0 eu-central-1 route53 change-resource-record-sets; 1" \
	"${rc} $(changes) $(grep -c '^192\.0\.2\.10 ' "${aws_dir}/known_hosts")"

# An address that ends another pinned address is not pinned yet: 5.183.74.165 ends the hub's.
fresh
sed 's/"next_ip": "192.0.2.10"/"next_ip": "5.183.74.165"/' "${work}/account.json" >"${work}/account.new"
mv "${work}/account.new" "${work}/account.json"
run --target frankfurt
check "an address that ends the hub's gets its own keys pinned" "0 2" "${rc} $(grep -c '^5\.183\.74\.165 ' "${aws_dir}/known_hosts" || true)"
check "the hub's pinned keys stay beside them" 3 "$(grep -c '^35\.183\.74\.165 ' "${aws_dir}/known_hosts")"

# A security group left without rules by a run that was cut short gets them.
fresh
printf '{"regions": {"eu-central-1": {"key": "ct-gateway-frankfurt", "sg": {"id": "sg-1", "name": "ct-gateway-frankfurt", "rules": []}}}, "next_ip": "192.0.2.10", "zone": "communitytokens.org.", "records": {}}' >"${work}/account.json"
run --target frankfurt
check "a security group without rules gets its three" "0 3" "${rc} $(account "len(r['eu-central-1']['sg']['rules'])")"

# The hub, as before targets: its names, its file and its pinned keys.
fresh
printf '{"regions": {}, "next_ip": "35.183.74.165", "zone": "communitytokens.org.", "records": {}}' >"${work}/account.json"
pinned=$(cat "${aws_dir}/known_hosts")
run --dry-run
check "the hub: a dry run changes nothing" "0 " "${rc} $(changes)"
run
check "the hub: a run succeeds" 0 "${rc}"
check "the hub: it writes its two records" "[('*.communitytokens.org', '35.183.74.165'), ('communitytokens.org', '35.183.74.165')]" "$(account 'sorted(a["records"].items())')"
check "the hub: its server keeps its name and region" "ct-gateway ca-central-1" "$(account 'r["ca-central-1"]["instance"]["name"] + " " + list(r)[0]')"
check "the hub: infra.env has the lines it had before targets" \
	"REGION INSTANCE_ID SECURITY_GROUP_ID ALLOCATION_ID ELASTIC_IP HOSTED_ZONE_ID SSH_USER " "$(sed 's/=.*//' "${aws_dir}/infra.env" | tr '\n' ' ')"
check "the hub: its pinned keys are as they were" "${pinned}" "$(cat "${aws_dir}/known_hosts")"

fresh
run --target
check "--target without a name is refused" "1 " "${rc} $(changes)"
run --bogus
check "an unknown flag is refused" "1 " "${rc} $(changes)"

printf '\n%d passed, %d failed\n' "${passed}" "${failed}"
[[ "${failed}" -eq 0 ]]
