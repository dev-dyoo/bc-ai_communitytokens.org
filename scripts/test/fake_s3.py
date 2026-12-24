"""A loopback stand-in for the EC2 metadata address and S3, for scripts/test/test_backup.sh.

It answers the two metadata reads as IMDSv2 does, and takes a PUT as S3 does: it works out the
AWS Signature Version 4 of the request for itself, compares the body with both SHA-256 headers, and
refuses a key that exists already when the request carries if-none-match. The made-up credentials
are drawn at the start and written to DIR/creds, where the test reads them to look for leaks.

DIR/mode chooses the answer: ok, norole, refuse (403 with a body that repeats the session token, as
S3's signature errors can), busy (503 to the first PUT), lost (the first PUT is stored and the
connection drops with no answer). DIR/puts gets one line for each PUT, DIR/objects the bodies.

Usage: python3 fake_s3.py DIR     (it listens on a free port and writes it to DIR/port)
"""

import base64
import hashlib
import hmac
import http.server
import json
import pathlib
import re
import secrets
import sys

HOME = pathlib.Path(sys.argv[1])
REGION = "ca-central-1"
ROLE = "test-role"
METADATA_TOKEN = secrets.token_urlsafe(24)
CREDS = {
    "Code": "Success",
    "AccessKeyId": "TEST" + secrets.token_hex(8).upper(),
    "SecretAccessKey": base64.b64encode(secrets.token_bytes(30)).decode(),
    "Token": base64.b64encode(secrets.token_bytes(300)).decode(),
    "Expiration": "2099-01-01T00:00:00Z",
}
MUST_SIGN = {"host", "if-none-match", "x-amz-checksum-sha256", "x-amz-content-sha256", "x-amz-date", "x-amz-security-token"}


def mac(key, text):
    return hmac.new(key, text.encode(), hashlib.sha256).digest()


def signature_error(handler, body):
    """Returns why S3 would refuse the request, or None."""
    h = handler.headers
    m = re.fullmatch(
        r"AWS4-HMAC-SHA256 Credential=([^/]+)/(\d{8})/([^/]+)/s3/aws4_request, ?SignedHeaders=([^,]+), ?Signature=([0-9a-f]{64})",
        h.get("Authorization", ""),
    )
    if not m:
        return "MissingSecurityHeader"
    key_id, day, region, signed, got = m.groups()
    names = signed.split(";")
    if key_id != CREDS["AccessKeyId"] or h.get("x-amz-security-token") != CREDS["Token"]:
        return "InvalidAccessKeyId"
    if region != REGION or not MUST_SIGN <= set(names) or names != sorted(names):
        return "AuthorizationHeaderMalformed"
    lines = "".join(f"{n}:{' '.join(h[n].split())}\n" for n in names)
    request = f"{handler.command}\n{handler.path}\n\n{lines}\n{signed}\n{h['x-amz-content-sha256']}"
    scope = f"{day}/{region}/s3/aws4_request"
    text = f"AWS4-HMAC-SHA256\n{h['x-amz-date']}\n{scope}\n{hashlib.sha256(request.encode()).hexdigest()}"
    k = mac(mac(mac(mac(("AWS4" + CREDS["SecretAccessKey"]).encode(), day), region), "s3"), "aws4_request")
    if not hmac.compare_digest(mac(k, text).hex(), got):
        return "SignatureDoesNotMatch"
    if hashlib.sha256(body).hexdigest() != h["x-amz-content-sha256"]:
        return "XAmzContentSHA256Mismatch"
    if base64.b64encode(hashlib.sha256(body).digest()).decode() != h["x-amz-checksum-sha256"]:
        return "BadDigest"
    return None


class Handler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, format, *args):  # noqa: A002 - the base class names it
        pass

    def answer(self, status, body=""):
        data = body.encode()
        self.send_response(status)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def refuse(self, status, code):
        self.answer(status, f"<Error><Code>{code}</Code><CanonicalRequest>x-amz-security-token:{CREDS['Token']}</CanonicalRequest></Error>")

    def do_GET(self):
        mode = (HOME / "mode").read_text().strip()
        base = "/latest/meta-data/iam/security-credentials/"
        if self.headers.get("X-aws-ec2-metadata-token") != METADATA_TOKEN:
            self.answer(401)
        elif mode == "norole":
            self.answer(404)
        elif self.path == base:
            self.answer(200, ROLE)
        elif self.path == base + ROLE:
            self.answer(200, json.dumps(CREDS, indent=2))
        else:
            self.answer(404)

    def do_PUT(self):
        mode = (HOME / "mode").read_text().strip()
        body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        if self.path == "/latest/api/token":
            if self.headers.get("X-aws-ec2-metadata-token-ttl-seconds"):
                self.answer(200, METADATA_TOKEN)
            else:
                self.answer(400)
            return
        puts = HOME / "puts"
        first = not puts.exists() or not puts.read_text()
        why = signature_error(self, body)
        with puts.open("a") as f:
            f.write(f"{self.path} {why or 'signed'}\n")
        target = HOME / "objects" / self.path.lstrip("/")
        if why:
            self.refuse(403, why)
        elif mode == "refuse":
            self.refuse(403, "AccessDenied")
        elif mode == "busy" and first:
            self.refuse(503, "SlowDown")
        elif self.headers.get("if-none-match") == "*" and target.exists():
            self.refuse(412, "PreconditionFailed")
        else:
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_bytes(body)
            if mode == "lost" and first:
                self.close_connection = True
                self.connection.close()
            else:
                self.answer(200)


server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
(HOME / "creds").write_text("\n".join([METADATA_TOKEN, CREDS["AccessKeyId"], CREDS["SecretAccessKey"], CREDS["Token"]]) + "\n")
(HOME / "port.new").write_text(str(server.server_port))
(HOME / "port.new").rename(HOME / "port")
server.serve_forever()
