# Security Policy

Community Tokens connects volunteers' computers and browsers to a public AI gateway. We take security, provider safety and user privacy seriously.

## Supported versions

The `main` branch and the latest deployed release of `ct-gateway` and `ct-agent` receive security fixes.

## Reporting a vulnerability

Please report security vulnerabilities privately rather than opening a public GitHub issue:

- **Preferred:** Use GitHub's private vulnerability reporting (**Security** tab -> **Report a vulnerability**) on `economyofwisdom/communitytokens.org`.
- **Email:** Send details to `sev@economyofwisdom.com` with the subject prefix `[SECURITY] communitytokens.org`.

Include as much of the following as you can:

- Affected component (`ct-gateway`, `ct-agent`, `BrowserNode.exe`, web UI, deployment scripts)
- Steps to reproduce or a minimal proof of concept
- Potential impact and any suggested remediation

## What to expect

- We aim to acknowledge reports within 48 hours.
- We will coordinate a fix and disclosure timeline with you before publishing details.
- Unauthorized security testing, exploit frameworks, automated scanners, fuzzing, or stress testing against live `communitytokens.org` endpoints or volunteers' computers is prohibited without prior written authorization from the Economy of Wisdom Foundation. Test against a local gateway instance (`go run ./cmd/ct-gateway serve ...`) instead.

## In-scope security boundaries

- `ct-agent` loopback isolation (forwarding restricted to `127.0.0.1` / `::1`, zero inbound listening ports)
- Authentication, enrollment codes, owner keys, consumer keys and Community KYC vouching enforcement
- Content Security Policy (CSP), HTML sink safety and secret isolation on the web UI and `BrowserNode.exe`
- Prompt/answer privacy (keeping message bodies out of SQLite and logs)
- Rate limits, body size limits and denial-of-service safeguards on the gateway
