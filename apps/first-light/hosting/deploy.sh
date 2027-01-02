#!/usr/bin/env bash
# shellcheck disable=SC2310,SC2311,SC2312 # an empty answer from aws is tested where it is used, and pipefail catches the rest
# Puts First Light on its public address. Run it with Sev's yes only. Safe to run again: it updates what is there.
# The page is files alone, so there is no key to hold and no server to start.
set -euo pipefail

export AWS_PROFILE="${FIRST_LIGHT_AWS_PROFILE:-communitytokens}" AWS_REGION=ca-central-1 AWS_PAGER=""
readonly STACK=firstlight HOST=first-light.app.communitytokens.org ZONE_ID=Z04366881W0NAF3IN6FA4

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
app="$(dirname "${here}")"
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT

say() { printf '== %s\n' "$*"; }
output() { aws cloudformation describe-stacks --stack-name "${STACK}" --query "Stacks[0].Outputs[?OutputKey=='$1'].OutputValue" --output text; }

# What goes up is what a commit holds, so that the page on the internet can be found again in the history.
changed="$(git -C "${app}" status --porcelain -- .)"
if [[ -n "${changed}" ]]; then
  printf '%s\n' "${changed}" "these changes are in no commit: stopped"
  exit 1
fi

say "tests"
(cd "${app}" && CI=true go test -count=1 .) >"${work}/tests.txt" 2>&1 || { tail -40 "${work}/tests.txt"; exit 1; }

say "files"
# Each file with its type. The page tells browsers to take no other type than the one named here. The page itself
# goes up last, when every file it asks for is there.
readonly FILES="
first-light.css|text/css; charset=utf-8
first-light.js|text/javascript; charset=utf-8
station.js|text/javascript; charset=utf-8
preview.png|image/png
icon.png|image/png
icon.svg|image/svg+xml
still.webp|image/webp
first-light.html|text/html; charset=utf-8
index.html|text/html; charset=utf-8
"
mkdir "${work}/up"
cp -R "${app}/web/." "${work}/up"
node "${here}/one-file.mjs" >"${work}/up/first-light.html"
node "${here}/template.mjs" >"${work}/template.json"
while IFS='|' read -r name _; do
  if [[ -n "${name}" && ! -s "${work}/up/${name}" ]]; then
    echo "${name} is missing or empty: stopped"
    exit 1
  fi
done <<<"${FILES}"

say "certificate"
# One that failed or timed out stays in the list for days, and can never be used: it is left out.
certificate() { aws acm list-certificates --region us-east-1 --certificate-statuses ISSUED PENDING_VALIDATION --query "CertificateSummaryList[?DomainName=='${HOST}'].CertificateArn | [0]" --output text; }
cert="$(certificate)"
if [[ "${cert}" == None ]]; then
  cert="$(aws acm request-certificate --region us-east-1 --domain-name "${HOST}" --validation-method DNS --query CertificateArn --output text)"
fi
status="$(aws acm describe-certificate --region us-east-1 --certificate-arn "${cert}" --query Certificate.Status --output text)"
if [[ "${status}" != ISSUED ]]; then
  record=None
  for _ in {1..20}; do
    record="$(aws acm describe-certificate --region us-east-1 --certificate-arn "${cert}" --query 'Certificate.DomainValidationOptions[0].ResourceRecord.[Name,Value]' --output text)"
    if [[ "${record}" != None* ]]; then break; fi
    sleep 3
  done
  if [[ "${record}" == None* ]]; then
    echo "the certificate has no DNS record to prove the address with yet: run this again in a minute"
    exit 1
  fi
  read -r name value <<<"${record}"
  aws route53 change-resource-record-sets --hosted-zone-id "${ZONE_ID}" --query ChangeInfo.Status --output text --change-batch \
    "{\"Changes\":[{\"Action\":\"UPSERT\",\"ResourceRecordSet\":{\"Name\":\"${name}\",\"Type\":\"CNAME\",\"TTL\":300,\"ResourceRecords\":[{\"Value\":\"${value}\"}]}}]}"
  aws acm wait certificate-validated --region us-east-1 --certificate-arn "${cert}"
fi

say "stack"
aws cloudformation deploy --stack-name "${STACK}" --template-file "${work}/template.json" --no-fail-on-empty-changeset \
  --parameter-overrides "Host=${HOST}" "ZoneId=${ZONE_ID}" "CertificateArn=${cert}"

say "upload"
bucket="$(output Files)"
site="$(output Site)"
while IFS='|' read -r name type; do
  if [[ -z "${name}" ]]; then continue; fi
  # The page and its scripts change together, so the browser asks for them anew each time.
  more=(--cache-control no-cache)
  if [[ "${type}" == image/* ]]; then more=(--cache-control 'public, max-age=86400'); fi
  if [[ "${name}" == first-light.html ]]; then more+=(--content-disposition 'attachment; filename="first-light.html"'); fi
  aws s3 cp "${work}/up/${name}" "s3://${bucket}/${name}" --content-type "${type}" "${more[@]}" --only-show-errors
done <<<"${FILES}"
aws cloudfront create-invalidation --distribution-id "${site}" --paths '/*' --query Invalidation.Status --output text

say "https://${HOST}"
