#!/bin/bash
# shellcheck disable=SC2310,SC2312 # check compares what a command printed, so a failed read shows as the wrong text
# Tests deploy/aws/create-waf.sh against a stub aws that holds an account's ACM certificates,
# WAFv2 WebACLs, ALBs, target groups, listeners, security groups and Route 53 records in JSON, so
# no case reaches AWS.
#
# Checks:
# - --dry-run prints planned AWS changes and changes nothing;
# - default run creates ACM cert (apex + wildcards), DNS validation records, a name for SSH, WAFv2 Regional
#   WebACL with SampledRequestsEnabled=false and the body rules overridden to Count, ALB SG, ALB
#   with idle_timeout 600 / drop_invalid_header_fields / xff append, WAF association, port 8088
#   and ACME port 80 target groups, HTTPS:443 and HTTP:80 listeners, and EC2 SG rules from ALB SG
#   without touching public 80/443 or SSH 22;
# - second run is idempotent, and a run whose certificate is pending ends well and is taken up by the next;
# - --cutover switches Route 53 to ALB ALIAS records only once ACM cert is ISSUED and SSH has its own name;
# - --lock-origin removes public 80/443 from EC2 SG while leaving SSH port 22 and ALB rules intact;
# - --direct restores Route 53 A records to ELASTIC_IP and public 80/443 ingress on EC2 SG,
#   before --lock-origin too;
# - --status prints state and changes nothing;
# - hub DNS guard refuses touching communitytokens.org or *.communitytokens.org for --target;
# - wrong AWS zone, bad --rate-limit and unknown flags stop before any AWS write.
#
# Usage: scripts/test/test_create_waf.sh
# bash 3.2 (macOS) or later; python3.
set -euo pipefail
export LC_ALL=C

root=$(cd "$(dirname "$0")/../.." && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/ct-create-waf-test.XXXXXX")
trap 'rm -rf "${work}"' EXIT
mkdir -p "${work}/bin"
aws_dir=${work}/deploy/aws

cat >"${work}/bin/aws" <<'PY'
#!/usr/bin/env python3
"""Stub aws for deploy/aws/create-waf.sh: state in STUB_DIR/account.json, writes logged in STUB_DIR/changes."""
import json, os, pathlib, re, sys

home = pathlib.Path(os.environ["STUB_DIR"])
args = sys.argv[1:]
assert args[0] == "--region", args
region, args = args[1], args[2:]
words, opts, i = args[:2], {}, 2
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


def one(key, default=None):
    return opts[key][0] if key in opts and opts[key] else default


def changed():
    with (home / "changes").open("a") as f:
        f.write(region + " " + call + "\n")
    path.write_text(json.dumps(acct))


def refuse(code, text):
    print(f"\nAn error occurred ({code}) when calling the {words[1]} operation: {text}", file=sys.stderr)
    sys.exit(254)


def asked_rules():
    """The rules a call names, each as PORT<SOURCE."""
    if "ip-permissions" not in opts:
        return [f"{one('port')}<{one('source-group') or one('cidr')}"]
    return [re.search(r"FromPort=(\d+)", p)[1] + "<" + src for p in opts["ip-permissions"] for src in re.findall(r"CidrIp(?:v6)?=([^},]+)", p)]


def sg_by_id(sg_id):
    for sg in here.get("sgs", {}).values():
        if sg["id"] == sg_id:
            return sg
    return None


if call == "route53 list-hosted-zones-by-name":
    assert one("dns-name") == "communitytokens.org", opts
    print("/hostedzone/ZSTUB\t" + acct["zone"])
elif call == "route53 list-resource-record-sets":
    name = re.search(r"Name=='([^']+)[.]'", one("query"))[1]
    print(acct["records"].get(name, "A:None").removeprefix("A:"))
elif call == "route53 change-resource-record-sets":
    assert one("hosted-zone-id") == "ZSTUB"
    batch = json.loads(one("change-batch"))
    for c in batch["Changes"]:
        assert c["Action"] == "UPSERT", c
        r = c["ResourceRecordSet"]
        if "AliasTarget" in r:
            acct["records"][r["Name"]] = "ALIAS:" + r["AliasTarget"]["DNSName"]
        else:
            acct["records"][r["Name"]] = r["Type"] + ":" + r["ResourceRecords"][0]["Value"]
    changed()
    print("/change/C1")
elif call == "ec2 describe-vpcs":
    q = one("query", "")
    if "CidrBlock" in q:
        print("vpc-1\t172.31.0.0/16")
    else:
        print("vpc-1")
elif call == "ec2 describe-addresses":
    print(acct["eips"][one("allocation-ids")])
elif call == "ec2 describe-subnets":
    print("subnet-a\tsubnet-b")
elif call == "ec2 describe-security-groups":
    if "group-ids" in opts:
        assert "0.0.0.0/0" in one("query"), opts  # --status asks which of 80 and 443 are open to everybody
        print("\t".join(sorted({r.split("<")[0] for r in sg_by_id(one("group-ids"))["rules"] if r.split("<")[0] in ("80", "443") and r.split("<")[1] in ("0.0.0.0/0", "::/0")})))
    else:
        name = [v.split("Values=")[1] for v in opts["filters"] if v.startswith("Name=group-name,")][0]
        sg = here.get("sgs", {}).get(name)
        print(sg["id"] if sg else "None")
elif call == "ec2 create-security-group":
    name = one("group-name")
    sgs = here.setdefault("sgs", {})
    assert name not in sgs
    sg_id = "sg-alb-" + region
    sgs[name] = {"id": sg_id, "name": name, "rules": []}
    changed()
    print(sg_id)
elif call == "ec2 authorize-security-group-ingress":  # one rule that is there refuses the whole call, as at Amazon
    sg, rules = sg_by_id(one("group-id")), asked_rules()
    if any(r in sg["rules"] for r in rules):
        refuse("InvalidPermission.Duplicate", "the specified rule already exists")
    sg["rules"] += rules
    changed()
elif call == "ec2 revoke-security-group-ingress":
    sg, rules = sg_by_id(one("group-id")), asked_rules()
    assert not any(r.startswith("22<") for r in rules), f"must never touch SSH: {rules}"
    if any(r not in sg["rules"] for r in rules):
        refuse("InvalidPermission.NotFound", "the specified rule does not exist in this security group")
    sg["rules"] = [r for r in sg["rules"] if r not in rules]
    changed()
elif call == "acm list-certificates":
    certs = here.get("certs", {})
    want = one("query", "")
    # Find cert matching domain embedded in query
    for dom, cert in certs.items():
        if f"DomainName==`{dom}`" in want:
            print(cert["arn"])
            sys.exit(0)
    print("None")
elif call == "acm request-certificate":
    dom = one("domain-name")
    certs = here.setdefault("certs", {})
    arn = f"arn:aws:acm:{region}:123456789012:certificate/{dom}"
    certs[dom] = {
        "arn": arn,
        "domain": dom,
        "sans": opts.get("subject-alternative-names", []),
        "status": acct.get("initial_cert_status", "PENDING_VALIDATION"),
        "asked": 0,
    }
    changed()
    print(arn)
elif call == "acm describe-certificate":
    arn = one("certificate-arn")
    cert = next(c for c in here.get("certs", {}).values() if c["arn"] == arn)
    q = one("query", "")
    if "DomainValidationOptions" in q:  # a name and its wildcard share a record, and it takes Amazon a moment to give any
        cert["asked"] += 1
        path.write_text(json.dumps(acct))
        for name in [cert["domain"]] + cert["sans"]:
            base = name.removeprefix("*.")
            print(f"_acm.{base}.\t_val.{base}.acm-validations.aws." if cert["asked"] > 2 else "None")
    else:
        print(cert["status"])
elif call == "wafv2 describe-managed-rule-group":
    assert (one("vendor-name"), one("scope")) == ("AWS", "REGIONAL"), opts
    names = {
        "AWSManagedRulesKnownBadInputsRuleSet": ["JavaDeserializationRCE_HEADER", "JavaDeserializationRCE_BODY", "Log4JRCE_BODY", "Host_localhost_HEADER"],
        "AWSManagedRulesCommonRuleSet": ["NoUserAgent_HEADER", "UserAgent_BadBots_HEADER", "SizeRestrictions_BODY", "GenericLFI_BODY", "CrossSiteScripting_BODY", "CrossSiteScripting_QUERYARGUMENTS"],
    }[one("name")]
    print("\t".join(names))
elif call == "wafv2 list-web-acls":
    assert one("scope") == "REGIONAL"
    acls = here.get("wafs", {})
    q = one("query", "")
    for name, w in acls.items():
        if f"Name==`{name}`" in q:
            print(f"{w['id']}\t{w['arn']}")
            sys.exit(0)
    print("None\tNone")
elif call == "wafv2 create-web-acl":
    assert one("scope") == "REGIONAL"
    name = one("name")
    vis = json.loads(one("visibility-config"))
    rules = json.loads(one("rules"))
    wafs = here.setdefault("wafs", {})
    assert name not in wafs
    w = {
        "id": "waf-id-" + region,
        "arn": f"arn:aws:wafv2:{region}:123456789012:regional/webacl/{name}/waf-id-{region}",
        "name": name,
        "visibility": vis,
        "rules": rules,
    }
    wafs[name] = w
    changed()
    print(f"{w['id']}\t{w['arn']}")
elif call == "wafv2 get-web-acl-for-resource":
    arn = one("resource-arn")
    print(here.get("waf_assoc", {}).get(arn, "None"))
elif call == "wafv2 associate-web-acl":
    here.setdefault("waf_assoc", {})[one("resource-arn")] = one("web-acl-arn")
    changed()
elif call == "elbv2 describe-load-balancers":
    name = one("names")
    alb = here.get("albs", {}).get(name)
    if not alb:
        sys.exit(254)
    print(f"{alb['arn']}\t{alb['dns']}\t{alb['zone']}")
elif call == "elbv2 create-load-balancer":
    name = one("name")
    albs = here.setdefault("albs", {})
    assert name not in albs
    alb = {
        "arn": f"arn:aws:elasticloadbalancing:{region}:123456789012:loadbalancer/app/{name}/abc",
        "dns": f"{name}-123.{region}.elb.amazonaws.com",
        "zone": "ZALB" + region.upper().replace("-", ""),
        "attrs": {},
        "sgs": opts.get("security-groups", []),
        "subnets": opts.get("subnets", []),
    }
    albs[name] = alb
    changed()
    print(f"{alb['arn']}\t{alb['dns']}\t{alb['zone']}")
elif call == "elbv2 modify-load-balancer-attributes":
    arn = one("load-balancer-arn")
    alb = next(a for a in here.get("albs", {}).values() if a["arn"] == arn)
    for kv in opts.get("attributes", []):
        parts = dict(p.split("=", 1) for p in kv.split(","))
        alb["attrs"][parts["Key"]] = parts["Value"]
    changed()
elif call == "elbv2 describe-target-groups":
    name = one("names")
    tg = here.get("tgs", {}).get(name)
    if not tg:
        sys.exit(254)
    print(tg["arn"])
elif call == "elbv2 create-target-group":
    name = one("name")
    tgs = here.setdefault("tgs", {})
    assert name not in tgs
    tg = {
        "arn": f"arn:aws:elasticloadbalancing:{region}:123456789012:targetgroup/{name}/xyz",
        "port": one("port"),
        "protocol": one("protocol"),
        "health_path": one("health-check-path"),
        "targets": [],
    }
    tgs[name] = tg
    changed()
    print(tg["arn"])
elif call == "elbv2 describe-target-health":
    arn = one("target-group-arn")
    tg = next(t for t in here.get("tgs", {}).values() if t["arn"] == arn)
    if one("query", "").startswith("TargetHealthDescriptions[0].TargetHealth.State"):
        print("healthy" if tg["targets"] else "None")
    else:
        print("\n".join(tg["targets"]))
elif call == "elbv2 register-targets":
    arn = one("target-group-arn")
    tg = next(t for t in here.get("tgs", {}).values() if t["arn"] == arn)
    tid = one("targets").split("Id=", 1)[1].split(",")[0]
    if tid not in tg["targets"]:
        tg["targets"].append(tid)
    changed()
elif call == "elbv2 describe-listeners":
    alb_arn = one("load-balancer-arn")
    lst = here.get("listeners", {}).get(alb_arn, [])
    q = one("query", "")
    for l in lst:
        if f"Port==`{l['port']}`" in q:
            print(l["arn"])
            sys.exit(0)
    print("None")
elif call == "elbv2 create-listener":
    alb_arn = one("load-balancer-arn")
    port = one("port")
    if one("protocol") == "HTTPS" and any(c["arn"] in opts["certificates"][0] and c["status"] != "ISSUED" for c in here["certs"].values()):
        refuse("UnsupportedCertificate", "the certificate must have a fully-qualified domain name, a supported signature, and a supported key size")
    lst = here.setdefault("listeners", {}).setdefault(alb_arn, [])
    l = {
        "arn": f"arn:aws:elasticloadbalancing:{region}:123456789012:listener/app/x/{port}",
        "port": port,
        "protocol": one("protocol"),
        "ssl_policy": one("ssl-policy"),
        "certs": opts.get("certificates", []),
        "actions": opts.get("default-actions", []),
        "rules": [],
    }
    lst.append(l)
    changed()
    print(l["arn"])
elif call == "elbv2 describe-rules":
    l_arn = one("listener-arn")
    for lst in here.get("listeners", {}).values():
        for l in lst:
            if l["arn"] == l_arn:
                print(len(l["rules"]))
                sys.exit(0)
    print("0")
elif call == "elbv2 create-rule":
    l_arn = one("listener-arn")
    for lst in here.get("listeners", {}).values():
        for l in lst:
            if l["arn"] == l_arn:
                l["rules"].append({"priority": one("priority"), "conditions": opts.get("conditions", []), "actions": opts.get("actions", [])})
                changed()
                print("arn:rule/1")
                sys.exit(0)
    sys.exit(2)
else:
    print(f"stub aws: unexpected call: {sys.argv[1:]}", file=sys.stderr)
    sys.exit(2)
PY
chmod 755 "${work}/bin/aws"
printf '#!/bin/sh\n' >"${work}/bin/sleep" # the script waits for Amazon, and the stub is ready
chmod 755 "${work}/bin/sleep"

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
fresh() { # fresh [CERT_STATUS]
	local cert_status=${1:-ISSUED}
	rm -rf "${work}/deploy"
	cp -R "${root}/deploy" "${work}/deploy"
	cat >"${aws_dir}/frankfurt.env" <<'ENV'
DOMAIN=frankfurt.communitytokens.org
GATEWAY_NAME=Frankfurt Community Gateway
REGION=eu-central-1
INSTANCE_ID=i-0frankfurt
SECURITY_GROUP_ID=sg-ec2-frankfurt
ALLOCATION_ID=eipalloc-frankfurt
SSH_HOST=ssh.frankfurt.communitytokens.org
HOSTED_ZONE_ID=ZSTUB
SSH_USER=ubuntu
ENV
	cat >"${aws_dir}/infra.env" <<'ENV'
REGION=ca-central-1
INSTANCE_ID=i-0hub
SECURITY_GROUP_ID=sg-ec2-hub
ALLOCATION_ID=eipalloc-hub
SSH_HOST=ssh.communitytokens.org
HOSTED_ZONE_ID=ZSTUB
SSH_USER=ubuntu
ENV
	cat >"${work}/account.json" <<JSON
{
  "zone": "communitytokens.org.",
  "initial_cert_status": "${cert_status}",
  "eips": {
    "eipalloc-hub": "198.51.100.10",
    "eipalloc-frankfurt": "192.0.2.10"
  },
  "records": {
    "communitytokens.org": "A:198.51.100.10",
    "*.communitytokens.org": "A:198.51.100.10",
    "frankfurt.communitytokens.org": "A:192.0.2.10",
    "*.frankfurt.communitytokens.org": "A:192.0.2.10"
  },
  "regions": {
    "ca-central-1": {
      "sgs": {
        "ct-gateway": {
          "id": "sg-ec2-hub",
          "name": "ct-gateway",
          "rules": [
            "80<0.0.0.0/0", "80<::/0",
            "443<0.0.0.0/0", "443<::/0",
            "22<198.51.100.7/32"
          ]
        }
      }
    },
    "eu-central-1": {
      "sgs": {
        "ct-gateway-frankfurt": {
          "id": "sg-ec2-frankfurt",
          "name": "ct-gateway-frankfurt",
          "rules": [
            "80<0.0.0.0/0", "80<::/0",
            "443<0.0.0.0/0", "443<::/0",
            "22<198.51.100.7/32"
          ]
        }
      }
    }
  }
}
JSON
	: >"${work}/changes"
}
run() {
	rc=0
	env PATH="${work}/bin:${PATH}" STUB_DIR="${work}" "${aws_dir}/create-waf.sh" "$@" >"${work}/out" 2>&1 || rc=$?
}
changes() { tr '\n' ';' <"${work}/changes"; }
account() {
	python3 -I -c 'import json, sys; a = json.load(open(sys.argv[1])); r = a["regions"]; print(eval(sys.argv[2]))' "${work}/account.json" "$1" 2>&1
}
rules() { account 'sorted(r["ca-central-1"]["sgs"]["ct-gateway"]["rules"])'; }
hub_dns() { account '(a["records"]["communitytokens.org"], a["records"]["*.communitytokens.org"])'; }
readonly HUB_DNS="('A:198.51.100.10', 'A:198.51.100.10')"

# Dry run on hub changes nothing and prints planned resources.
fresh
run --dry-run
check "hub dry-run succeeds" 0 "${rc}"
check "hub dry-run changes nothing" "" "$(changes)"
for text in "request-certificate" "create-web-acl" "create-load-balancer" "associate-web-acl" "create-target-group" "create-listener" "172.31.0.0/16"; do
	says "hub dry-run mentions ${text}" "${text}"
done

# Default run on hub creates WAF, ALB, cert, target groups, listeners and EC2 SG ingress from ALB.
run
check "hub run succeeds" 0 "${rc}"
check "WAF WebACL disables sampled requests everywhere" "True" "$(account 'not r["ca-central-1"]["wafs"]["ct-waf"]["visibility"]["SampledRequestsEnabled"] and all(not rule["VisibilityConfig"]["SampledRequestsEnabled"] for rule in r["ca-central-1"]["wafs"]["ct-waf"]["rules"])')"
check "WAF counts what a prompt or a plain program may carry, and blocks nothing for it" \
	"['CrossSiteScripting_BODY', 'GenericLFI_BODY', 'JavaDeserializationRCE_BODY', 'Log4JRCE_BODY', 'NoUserAgent_HEADER', 'SizeRestrictions_BODY']" \
	"$(account 'sorted(o["Name"] for rule in r["ca-central-1"]["wafs"]["ct-waf"]["rules"] for o in rule["Statement"].get("ManagedRuleGroupStatement", {}).get("RuleActionOverrides", []) if o["ActionToUse"] == {"Count": {}})')"
check "WAF lets an address ask more often than the gateway's own limit does" "60000" "$(account 'next(rule["Statement"]["RateBasedStatement"]["Limit"] for rule in r["ca-central-1"]["wafs"]["ct-waf"]["rules"] if "RateBasedStatement" in rule["Statement"])')"
check "the certificate covers the boxes under gateway.DOMAIN too" "['*.communitytokens.org', '*.gateway.communitytokens.org']" "$(account 'r["ca-central-1"]["certs"]["communitytokens.org"]["sans"]')"
check "the server keeps a name of its own for SSH" "A:198.51.100.10" "$(account 'a["records"]["ssh.communitytokens.org"]')"
check "WAF includes rate-based rule, bad inputs and IP reputation" "['AWSManagedRulesAmazonIpReputationList', 'AWSManagedRulesCommonRuleSet', 'AWSManagedRulesKnownBadInputsRuleSet', 'rate']" "$(account 'sorted("rate" if "RateBasedStatement" in rule["Statement"] else rule["Statement"]["ManagedRuleGroupStatement"]["Name"] for rule in r["ca-central-1"]["wafs"]["ct-waf"]["rules"])')"
check "ALB sets idle_timeout 600, drop_invalid_header_fields and xff append" "('600', 'true', 'append')" "$(account '(r["ca-central-1"]["albs"]["ct-waf"]["attrs"]["idle_timeout.timeout_seconds"], r["ca-central-1"]["albs"]["ct-waf"]["attrs"]["routing.http.drop_invalid_header_fields.enabled"], r["ca-central-1"]["albs"]["ct-waf"]["attrs"]["routing.http.xff_header_processing.mode"])')"
check "WAF is associated with the ALB" "True" "$(account 'r["ca-central-1"]["waf_assoc"][r["ca-central-1"]["albs"]["ct-waf"]["arn"]] == r["ca-central-1"]["wafs"]["ct-waf"]["arn"]')"
check "EC2 SG accepts 8088 and 80 from ALB SG while keeping SSH 22 and public 80/443 before cutover" \
	"['22<198.51.100.7/32', '443<0.0.0.0/0', '443<::/0', '8088<sg-alb-ca-central-1', '80<0.0.0.0/0', '80<::/0', '80<sg-alb-ca-central-1']" "$(rules)"
check "default run does not switch Route 53 A records before --cutover" "${HUB_DNS}" "$(hub_dns)"

# Second run is idempotent.
: >"${work}/changes"
run
check "second run succeeds without recreating resources" "0 " "${rc} $(changes)"

# --status reports state without making changes.
run --status
check "--status succeeds and makes no changes" "0 " "${rc} $(changes)"
says "--status prints WebACL" "ct-waf"
says "--status prints target health" "healthy"

# --cutover switches Route 53 to ALB ALIAS records when cert is ISSUED.
: >"${work}/changes"
run --cutover
check "--cutover succeeds" 0 "${rc}"
check "--cutover points apex and wildcard at ALB" "('ALIAS:ct-waf-123.ca-central-1.elb.amazonaws.com', 'ALIAS:ct-waf-123.ca-central-1.elb.amazonaws.com')" "$(hub_dns)"

# --direct is the way back at every moment, also before --lock-origin, when the public rules are all there.
run --direct
check "--direct before --lock-origin succeeds and restores the hub's DNS" "0 ${HUB_DNS}" "${rc} $(hub_dns)"
run --cutover

# --lock-origin removes public 80/443 on EC2 SG while preserving SSH port 22 and ALB ingress.
: >"${work}/changes"
run --lock-origin
check "--lock-origin succeeds" 0 "${rc}"
check "--lock-origin leaves SSH and the ALB's rules alone" "['22<198.51.100.7/32', '8088<sg-alb-ca-central-1', '80<sg-alb-ca-central-1']" "$(rules)"
run --lock-origin
check "--lock-origin succeeds when run again" 0 "${rc}"
run --status
says "--status says that the origin is locked" "origin locked:   yes"
run
check "a run after --lock-origin leaves it locked" "0 ['22<198.51.100.7/32', '8088<sg-alb-ca-central-1', '80<sg-alb-ca-central-1']" "${rc} $(rules)"

# --direct restores Route 53 A records to Elastic IP and re-opens public 80/443 on EC2 SG.
: >"${work}/changes"
run --direct
check "--direct succeeds" 0 "${rc}"
check "--direct restores hub DNS to Elastic IP" "${HUB_DNS}" "$(hub_dns)"
check "--direct restores public 80 and 443 on EC2 SG" \
	"['22<198.51.100.7/32', '443<0.0.0.0/0', '443<::/0', '8088<sg-alb-ca-central-1', '80<0.0.0.0/0', '80<::/0', '80<sg-alb-ca-central-1']" "$(rules)"
run --status
says "--status says that the origin is open" "origin locked:   no"

# The names of DOMAIN lead to the ALB after --cutover, and it takes no SSH: deploys need a name of their own.
for name in communitytokens.org vancouver.communitytokens.org; do
	fresh
	sed "s/^SSH_HOST=.*/SSH_HOST=${name}/" "${aws_dir}/infra.env" >"${work}/env.new"
	mv "${work}/env.new" "${aws_dir}/infra.env"
	run
	: >"${work}/changes"
	run --cutover
	check "--cutover refuses while SSH goes to ${name}" "1  ${HUB_DNS}" "${rc} $(changes) $(hub_dns)"
	says "--cutover names the name for SSH" "SSH_HOST=ssh.communitytokens.org"
done

# --cutover refuses when ACM certificate is still PENDING_VALIDATION.
fresh PENDING_VALIDATION
run
check "a first run, whose certificate is pending, succeeds and has no HTTPS listener yet" "0 ['80']" "${rc} $(account '[l["port"] for ls in r["ca-central-1"]["listeners"].values() for l in ls]')"
says "it says to run again" "Run the same command again"
check "both validation records are written" "('CNAME:_val.communitytokens.org.acm-validations.aws.', 'CNAME:_val.gateway.communitytokens.org.acm-validations.aws.')" \
	"$(account '(a["records"]["_acm.communitytokens.org."], a["records"]["_acm.gateway.communitytokens.org."])')"
: >"${work}/changes"
run --cutover
check "--cutover refuses PENDING_VALIDATION cert and changes nothing" "1 " "${rc} $(changes)"
says "--cutover explains cert status" "PENDING_VALIDATION"
sed 's/"PENDING_VALIDATION"/"ISSUED"/g' "${work}/account.json" >"${work}/account.new"
mv "${work}/account.new" "${work}/account.json"
run
check "a run once the certificate is issued adds the HTTPS listener" "0 ['80', '443']" "${rc} $(account '[l["port"] for ls in r["ca-central-1"]["listeners"].values() for l in ls]')"

# Regional target (--target frankfurt) leaves hub DNS completely untouched.
fresh ISSUED
run --target frankfurt
check "frankfurt run succeeds" 0 "${rc}"
check "frankfurt run leaves hub DNS untouched" "${HUB_DNS}" "$(hub_dns)"
run --target frankfurt --cutover
check "frankfurt --cutover switches frankfurt DNS alone" "('ALIAS:ct-waf-frankfurt-123.eu-central-1.elb.amazonaws.com', 'ALIAS:ct-waf-frankfurt-123.eu-central-1.elb.amazonaws.com')" \
	"$(account '(a["records"]["frankfurt.communitytokens.org"], a["records"]["*.frankfurt.communitytokens.org"])')"
check "frankfurt --cutover leaves hub DNS untouched" "${HUB_DNS}" "$(hub_dns)"

# Direct guard test: change_dns for frankfurt refuses the hub's records.
guard() {
	: >"${work}/changes"
	rc=0
	# shellcheck disable=SC2016 # inner bash expands positional parameters
	env PATH="${work}/bin:${PATH}" STUB_DIR="${work}" bash -c '
		set -euo pipefail
		source "$1/create-waf.sh"
		load_target "$2" "$1"
		shift 2
		ZONE=ZSTUB
		change_dns "$1" "test"' guard "${aws_dir}" "$@" >"${work}/out" 2>&1 || rc=$?
}
guard frankfurt '{"Changes":[{"Action":"UPSERT","ResourceRecordSet":{"Name":"communitytokens.org","Type":"A","TTL":300,"ResourceRecords":[{"Value":"192.0.2.10"}]}}]}'
check "guard refuses hub apex for frankfurt" "1  ${HUB_DNS}" "${rc} $(changes) $(hub_dns)"
guard frankfurt '{"Changes":[{"Action":"UPSERT","ResourceRecordSet":{"Name":"*.communitytokens.org","Type":"A","TTL":300,"ResourceRecords":[{"Value":"192.0.2.10"}]}}]}'
check "guard refuses hub wildcard for frankfurt" "1  ${HUB_DNS}" "${rc} $(changes) $(hub_dns)"

# Wrong AWS zone stops before any AWS write.
fresh
sed 's/"communitytokens.org."/"example.org."/' "${work}/account.json" >"${work}/account.new"
mv "${work}/account.new" "${work}/account.json"
run
check "wrong Route 53 zone fails and writes nothing" "1 " "${rc} $(changes)"

# Invalid flags and rate limits stop before any AWS call.
fresh
run --rate-limit 50
check "--rate-limit below 100 refused" "1 " "${rc} $(changes)"
run --rate-limit abc
check "non-numeric --rate-limit refused" "1 " "${rc} $(changes)"
run --bogus
check "unknown flag refused" "1 " "${rc} $(changes)"

printf '\n%d passed, %d failed\n' "${passed}" "${failed}"
[[ "${failed}" -eq 0 ]]
