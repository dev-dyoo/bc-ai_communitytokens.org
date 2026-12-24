#!/usr/bin/env python3
"""CommunityChronicles.exe: Distributed Multimodal Collage Archive Pipeline.

Turns a folder of multi-image event collages and standalone photographs (such as
April's 4:5 Vancouver AI documentary archive, "From Squatchies to Squatchies")
into a structured, AI-annotated historical archive and Win98 Community Showcase
bundle powered by the Community Tokens unified gateway.

Pipeline stages:
  1. Preprocess & Dedup: trim dark margins, compute exact SHA-256 and perceptual
     dHash fingerprints to verify duplicates, and adaptively segment irregular
     multi-panel collages into individual panels (preserving standalone photos).
  2. Distributed Vision + OCR Fan-Out (Strategy A vs. Strategy B):
     - Strategy A: whole-collage inference (1 task per source image).
     - Strategy B: panel-level inference across extracted panels on multi-panel
       collages (reusing Strategy A on standalone photos without duplication).
     All tasks run in parallel against https://gateway.communitytokens.org/v1
     with responsible-AI governance guardrails (visible scenes/signage only,
     no facial recognition or sensitive personal attribute inference).
  3. Strategy C Multimodal Synthesis & Human-in-the-Loop Metadata:
     Combines Strategy A + Strategy B outputs with optional human-authored event
     context (--events events.json) and writes an editable events.template.json.
  4. CommunityChronicles.exe Showcase Bundle & Archive Repo:
     Generates chronicles.json, README.md, events.template.json, a CSP-safe
     (< 4 MiB, zero <script>) Win98 showcase.html with expandable Distributed
     Compute Telemetry per collage, and showcase_payload.json (optional --publish).

Usage:
  export CT_API_KEY="ctk_..."
  python3 examples/community-chronicles.py \\
    --input /tmp/apr-chronicles-raw \\
    --out ./community-chronicles-archive \\
    --model qwen3.5:4b \\
    --workers 6
"""

from __future__ import annotations

import argparse
import base64
import collections
import concurrent.futures
import datetime as dt
import hashlib
import html as html_lib
import io
import json
import mimetypes
import os
import re
import ssl
import subprocess
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path
from typing import Any

try:
    from PIL import Image, ImageOps  # type: ignore

    HAS_PIL = True
except Exception:
    Image = None  # type: ignore
    ImageOps = None  # type: ignore
    HAS_PIL = False

IMAGE_EXTS = {".jpg", ".jpeg", ".png", ".webp", ".gif"}
DEFAULT_BASE_URL = "https://gateway.communitytokens.org/v1"
DEFAULT_SHOWCASE_URL = "https://communitytokens.org/api/showcase"
MAX_SHOWCASE_HTML_BYTES = 3_900_000  # this page's own budget; the gateway takes 25 MiB

GOVERNANCE_RULES = (
    "Responsible archival rules: describe only visible documentary scenes, activities, "
    "settings, event branding, printed text, presentation slides, and creative artwork. "
    "Do not perform facial recognition, do not guess names of people unless printed on "
    "visible signage or slides, and do not infer sensitive personal attributes. "
    "Clearly distinguish documentary photographs from promotional graphics or AI artwork."
)

STRATEGY_A_SYSTEM = (
    "You are an archival vision-language cataloguer documenting community tech history. "
    + GOVERNANCE_RULES
    + " Return strictly valid JSON with keys: "
    "title (short 3-8 word event title), "
    "caption (2-3 factual sentences describing the overall collage or photograph), "
    "visible_text (array of exact readable titles, dates, event numbers, or signage strings), "
    "themes (array of 2-6 concise lowercase keywords), "
    "panel_type (one of: composite_collage, documentary_photo, graphic_poster, slide_capture), "
    "estimated_panels (integer)."
)

STRATEGY_B_SYSTEM = (
    "You are an archival vision-language cataloguer inspecting one individual visual panel "
    "segmented from a community event collage. "
    + GOVERNANCE_RULES
    + " Return strictly valid JSON with keys: "
    "caption (1-2 factual sentences describing this panel), "
    "visible_text (array of exact readable signage, slide titles, dates, or branding), "
    "panel_type (one of: documentary_photo, presentation_slide, promotional_graphic, "
    "community_memorabilia, creative_artwork), "
    "themes (array of 2-5 concise lowercase keywords)."
)

STRATEGY_C_SYSTEM = (
    "You are a community historian running Strategy C multimodal narrative reconstruction "
    "for CommunityChronicles.exe. Combine the Strategy A whole-collage observation, the "
    "Strategy B distributed panel-level observations, visible OCR signage, and any human "
    "curator narrative provided. Stay strictly faithful to the inputs without inventing "
    "names, dates, or venues. Return strictly valid JSON with keys: "
    "chronicle_summary (3-4 crisp sentences reconstructing the event narrative), "
    "strategy_a_vs_b_delta (1-2 sentences comparing what distributed panel-level inference "
    "captured that whole-collage inference missed or generalized), "
    "suggested_event_title (short title), "
    "suggested_date (visible date string or 'undated'), "
    "extracted_signage (deduplicated array of key readable titles/dates/organizations)."
)


def make_ssl_context() -> ssl.SSLContext:
    """Build an HTTPS SSL context with macOS system CA bundle fallback."""
    env_ca = os.environ.get("SSL_CERT_FILE", "").strip()
    if env_ca and os.path.exists(env_ca):
        return ssl.create_default_context(cafile=env_ca)
    ctx = ssl.create_default_context()
    if sys.platform == "darwin" and os.path.exists("/etc/ssl/cert.pem"):
        try:
            ctx.load_verify_locations(cafile="/etc/ssl/cert.pem")
        except Exception:
            pass
    try:
        import certifi  # type: ignore

        ctx.load_verify_locations(cafile=certifi.where())
    except Exception:
        pass
    return ctx


SSL_CTX = make_ssl_context()


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def dhash_image(im: Any) -> str:
    """Compute a 64-bit perceptual difference hash (16 hex chars) when Pillow is available."""
    if not HAS_PIL or im is None:
        return ""
    small = im.convert("L").resize((9, 8))
    px = small.load()
    bits = 0
    for y in range(8):
        for x in range(8):
            bits = (bits << 1) | (1 if px[x, y] > px[x + 1, y] else 0)
    return f"{bits:016x}"


def hamming_hex(a: str, b: str) -> int:
    if not a or not b or len(a) != len(b):
        return 64
    return bin(int(a, 16) ^ int(b, 16)).count("1")


def segment_collage(im: Any) -> list[tuple[int, int, int, int]]:
    """Adaptively segment irregular photographic collages by detecting crisp gutter seams."""
    w, h = im.size
    if w < 220 or h < 220:
        return [(0, 0, w, h)]
    g = im.convert("L")
    px = g.load()

    def is_solid_dark_row(y: int, x0: int, x1: int) -> bool:
        step = max(1, (x1 - x0) // 80)
        vals = [px[x, y] for x in range(x0, x1, step)]
        return sum(1 for v in vals if v < 35) / max(1, len(vals)) > 0.95

    def is_solid_dark_col(x: int, y0: int, y1: int) -> bool:
        step = max(1, (y1 - y0) // 80)
        vals = [px[x, y] for y in range(y0, y1, step)]
        return sum(1 for v in vals if v < 35) / max(1, len(vals)) > 0.95

    def trim_box(x0: int, y0: int, x1: int, y1: int) -> tuple[int, int, int, int]:
        while y0 < y1 - 40 and is_solid_dark_row(y0, x0, x1):
            y0 += 1
        while y1 > y0 + 40 and is_solid_dark_row(y1 - 1, x0, x1):
            y1 -= 1
        while x0 < x1 - 40 and is_solid_dark_col(x0, y0, y1):
            x0 += 1
        while x1 > x0 + 40 and is_solid_dark_col(x1 - 1, y0, y1):
            x1 -= 1
        return x0, y0, x1, y1

    def is_seam_row(y: int, x0: int, x1: int) -> bool:
        step = max(1, (x1 - x0) // 120)
        vals = [px[x, y] for x in range(x0, x1, step)]
        mx, mn = max(vals), min(vals)
        mean = sum(vals) / len(vals)
        if mx - mn <= 16 and (mean < 38 or mean > 225):
            return True
        dark = sum(1 for v in vals if v < 28) / len(vals)
        bright = sum(1 for v in vals if v > 238) / len(vals)
        return dark > 0.95 or bright > 0.95

    def is_seam_col(x: int, y0: int, y1: int) -> bool:
        step = max(1, (y1 - y0) // 120)
        vals = [px[x, y] for y in range(y0, y1, step)]
        mx, mn = max(vals), min(vals)
        mean = sum(vals) / len(vals)
        if mx - mn <= 16 and (mean < 38 or mean > 225):
            return True
        dark = sum(1 for v in vals if v < 28) / len(vals)
        bright = sum(1 for v in vals if v > 238) / len(vals)
        return dark > 0.95 or bright > 0.95

    def find_runs(flags: list[bool], min_len: int = 2, max_len: int = 45) -> list[tuple[int, int]]:
        runs: list[tuple[int, int]] = []
        i = 0
        n = len(flags)
        while i < n:
            if flags[i]:
                j = i
                while j < n and flags[j]:
                    j += 1
                if min_len <= (j - i) <= max_len:
                    runs.append((i, j))
                i = j
            else:
                i += 1
        return runs

    def split_box(box: tuple[int, int, int, int], depth: int = 0) -> list[tuple[int, int, int, int]]:
        x0, y0, x1, y1 = trim_box(*box)
        bw, bh = x1 - x0, y1 - y0
        if depth > 4 or bw < 220 or bh < 220:
            return [(x0, y0, x1, y1)]
        row_flags = [is_seam_row(y, x0, x1) for y in range(y0, y1)]
        col_flags = [is_seam_col(x, y0, y1) for x in range(x0, x1)]
        h_runs = [(y0 + a, y0 + b) for a, b in find_runs(row_flags) if a >= 140 and (bh - b) >= 140]
        v_runs = [(x0 + a, x0 + b) for a, b in find_runs(col_flags) if a >= 140 and (bw - b) >= 140]
        if h_runs and (not v_runs or len(h_runs) >= len(v_runs)):
            parts: list[tuple[int, int, int, int]] = []
            prev = y0
            for a, b in h_runs:
                if a - prev >= 140:
                    parts.extend(split_box((x0, prev, x1, a), depth + 1))
                prev = b
            if y1 - prev >= 140:
                parts.extend(split_box((x0, prev, x1, y1), depth + 1))
            if len(parts) > 1:
                return parts
        if v_runs:
            parts = []
            prev = x0
            for a, b in v_runs:
                if a - prev >= 140:
                    parts.extend(split_box((prev, y0, a, y1), depth + 1))
                prev = b
            if x1 - prev >= 140:
                parts.extend(split_box((prev, y0, x1, y1), depth + 1))
            if len(parts) > 1:
                return parts
        return [(x0, y0, x1, y1)]

    return split_box((0, 0, w, h))


def encode_jpeg_data_uri(im: Any, max_dim: int, quality: int = 80) -> str:
    work = im.convert("RGB")
    if max(work.size) > max_dim:
        work.thumbnail((max_dim, max_dim))
    buf = io.BytesIO()
    work.save(buf, format="JPEG", quality=quality, optimize=True)
    b64 = base64.b64encode(buf.getvalue()).decode("ascii")
    return f"data:image/jpeg;base64,{b64}"


def raw_file_data_uri(path: Path) -> str:
    mime, _ = mimetypes.guess_type(path.name)
    if not mime or not mime.startswith("image/"):
        mime = "image/jpeg"
    b64 = base64.b64encode(path.read_bytes()).decode("ascii")
    return f"data:{mime};base64,{b64}"


def parse_json_reply(raw: str) -> dict[str, Any]:
    text = raw.strip()
    if not text:
        return {}
    if text.startswith("```"):
        text = re.sub(r"^```[a-zA-Z0-9_-]*\s*", "", text)
        text = re.sub(r"\s*```$", "", text)
    try:
        obj = json.loads(text)
        if isinstance(obj, dict):
            return obj
    except Exception:
        pass
    m = re.search(r"\{.*\}", text, re.S)
    if m:
        try:
            obj = json.loads(m.group(0))
            if isinstance(obj, dict):
                return obj
        except Exception:
            pass
    # Never treat a truncated JSON fragment (starting with '{') as a finished caption.
    if text.startswith("{"):
        return {}
    return {"caption": text[:400]}


def is_valid_task_result(res: dict[str, Any] | None, required_key: str) -> bool:
    if not isinstance(res, dict) or not res.get("ok"):
        return False
    parsed = res.get("parsed") if isinstance(res.get("parsed"), dict) else res
    val = str(parsed.get(required_key) or "").strip()
    return bool(val) and not val.startswith("{")


def probe_models(base_url: str, api_key: str, want_model: str) -> dict[str, Any]:
    req = urllib.request.Request(
        f"{base_url.rstrip('/')}/models",
        headers={"Authorization": f"Bearer {api_key}"},
        method="GET",
    )
    try:
        with urllib.request.urlopen(req, timeout=20, context=SSL_CTX) as resp:
            data = json.loads(resp.read().decode("utf-8"))
        for item in data.get("data", []):
            if item.get("id") == want_model:
                return item
    except Exception:
        pass
    return {}


def call_gateway_chat(
    base_url: str,
    api_key: str,
    model: str,
    messages: list[dict[str, Any]],
    max_tokens: int,
    required_key: str = "caption",
    timeout: int = 180,
    max_retries: int = 4,
) -> dict[str, Any]:
    payload = json.dumps(
        {
            "model": model,
            "messages": messages,
            "max_tokens": max_tokens,
            "temperature": 0.2,
            "stream": False,
            "chat_template_kwargs": {"enable_thinking": False},
        }
    ).encode("utf-8")
    url = f"{base_url.rstrip('/')}/chat/completions"
    last_err = ""
    retries_used = 0
    for attempt in range(max_retries):
        t0 = time.perf_counter()
        req = urllib.request.Request(
            url,
            data=payload,
            headers={
                "Authorization": f"Bearer {api_key}",
                "Content-Type": "application/json",
            },
            method="POST",
        )
        try:
            with urllib.request.urlopen(req, timeout=timeout, context=SSL_CTX) as resp:
                elapsed = time.perf_counter() - t0
                body = json.loads(resp.read().decode("utf-8"))
                ct = body.get("communitytokens") or {}
                node = ct.get("node") or resp.headers.get("X-CT-Box") or "unknown"
                served_model = ct.get("model") or resp.headers.get("X-CT-Model") or body.get("model") or model
                node_kind = ct.get("node_kind") or resp.headers.get("X-CT-Node-Kind") or "dedicated"
                choices = body.get("choices") or []
                msg = (choices[0].get("message") or {}) if choices else {}
                content = str(msg.get("content") or "").strip()
                usage = body.get("usage") or {}
                parsed = parse_json_reply(content)
                result = {
                    "ok": True,
                    "node": node,
                    "model": served_model,
                    "node_kind": node_kind,
                    "latency_s": round(elapsed, 2),
                    "prompt_tokens": int(usage.get("prompt_tokens") or 0),
                    "completion_tokens": int(usage.get("completion_tokens") or 0),
                    "total_tokens": int(usage.get("total_tokens") or 0),
                    "retries": retries_used,
                    "raw_content": content,
                    "parsed": parsed,
                    "error": "",
                }
                if required_key and not is_valid_task_result(result, required_key):
                    last_err = f"empty or truncated JSON from {node} (missing {required_key})"
                    if attempt + 1 < max_retries:
                        retries_used += 1
                        time.sleep(0.5 * (attempt + 1))
                        continue
                    result["ok"] = False
                    result["error"] = last_err
                    return result
                return result
        except urllib.error.HTTPError as e:
            err_body = ""
            try:
                err_body = e.read().decode("utf-8", errors="replace")[:300]
            except Exception:
                pass
            last_err = f"HTTP {e.code}: {err_body}"
            if e.code in (429, 500, 502, 503, 504) and attempt + 1 < max_retries:
                retries_used += 1
                time.sleep(1.5 * (attempt + 1))
                continue
            break
        except Exception as e:
            last_err = str(e)
            if attempt + 1 < max_retries:
                retries_used += 1
                time.sleep(1.5 * (attempt + 1))
                continue
            break
    return {
        "ok": False,
        "node": "error",
        "model": model,
        "node_kind": "",
        "latency_s": 0.0,
        "prompt_tokens": 0,
        "completion_tokens": 0,
        "total_tokens": 0,
        "retries": retries_used,
        "raw_content": "",
        "parsed": {},
        "error": last_err,
    }


def load_human_events(path: Path | None) -> dict[str, dict[str, Any]]:
    if not path or not path.exists():
        return {}
    raw = json.loads(path.read_text(encoding="utf-8"))
    if isinstance(raw, dict):
        return {str(k): v for k, v in raw.items() if isinstance(v, dict)}
    if isinstance(raw, list):
        out: dict[str, dict[str, Any]] = {}
        for item in raw:
            if isinstance(item, dict) and item.get("filename"):
                out[str(item["filename"])] = item
        return out
    return {}


def init_git_repo(out_dir: Path) -> None:
    env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
    subprocess.run(["git", "init", "-q"], cwd=out_dir, env=env, check=True)
    subprocess.run(["git", "config", "user.name", "Community Tokens Archive"], cwd=out_dir, env=env, check=True)
    subprocess.run(["git", "config", "user.email", "archive@communitytokens.org"], cwd=out_dir, env=env, check=True)
    subprocess.run(["git", "add", "."], cwd=out_dir, env=env, check=True)
    subprocess.run(
        ["git", "commit", "-q", "-m", "chore: generate CommunityChronicles.exe distributed archive"],
        cwd=out_dir,
        env=env,
        check=True,
    )


def build_showcase_html(report: dict[str, Any], thumbs: dict[str, str], panel_thumbs: dict[str, list[str]]) -> str:
    """Build a Win98-styled CSP-safe (< 4 MiB, zero <script>) CommunityChronicles.exe HTML bundle."""
    summary = report["summary"]
    credits = report["credits"]
    events = report["events"]
    esc = html_lib.escape

    credit_chips = []
    for c in credits:
        node = esc(str(c["node"]))
        model = esc(str(c["model"]))
        tasks = int(c["tasks"])
        pct = float(c["share_pct"])
        toks = int(c["total_tokens"])
        avg = float(c["avg_latency_s"])
        credit_chips.append(
            f'<div class="credit-card">'
            f'<div class="credit-head"><a href="https://communitytokens.org/hero/{node}" target="_blank" rel="noopener noreferrer">{node}</a>'
            f'<span class="credit-share">{tasks} tasks ({pct:.1f}%)</span></div>'
            f'<div class="credit-meta">Model: <code>{model}</code> &middot; {toks:,} tokens &middot; avg {avg:.2f}s</div>'
            f"</div>"
        )

    event_cards = []
    for idx, ev in enumerate(events, 1):
        fname = ev["filename"]
        hm = ev.get("human_metadata") or {}
        sa = ev.get("strategy_a") or {}
        sc = ev.get("strategy_c") or {}
        panels = ev.get("panels") or []
        sa_parsed = sa.get("parsed") or {}

        title = (
            hm.get("event_name")
            or sc.get("suggested_event_title")
            or sa_parsed.get("title")
            or Path(fname).stem
        )
        ev_date = hm.get("event_date") or sc.get("suggested_date") or "2025-2026"
        venue = hm.get("venue") or ""
        narrative = hm.get("narrative") or ""
        verified_badge = (
            '<span class="badge badge-verified">Human context attached</span>'
            if narrative or hm.get("event_name")
            else '<span class="badge">AI draft &middot; ready for curator review</span>'
        )

        collage_uri = thumbs.get(fname, "")
        collage_img = (
            f'<img class="collage-img" src="{collage_uri}" alt="{esc(title)}">'
            if collage_uri
            else '<div class="collage-placeholder">Preview unavailable</div>'
        )

        signage = sc.get("extracted_signage") or sa_parsed.get("visible_text") or []
        signage_html = ""
        if signage:
            tags = "".join(f'<span class="ocr-tag">{esc(str(s))}</span>' for s in signage[:12])
            signage_html = f'<div class="ocr-row"><strong>Visible OCR &amp; signage:</strong> {tags}</div>'

        human_block = (
            f'<div class="narrative-box"><strong>Curator narrative (APR):</strong> {esc(narrative)}</div>'
            if narrative
            else ""
        )

        # Panel grid inside expandable <details>
        p_thumbs = panel_thumbs.get(fname, [])
        panel_items = []
        for p_idx, p in enumerate(panels):
            pp = p.get("parsed") or {}
            pt_uri = p_thumbs[p_idx] if p_idx < len(p_thumbs) else ""
            p_img = f'<img class="panel-img" src="{pt_uri}" alt="Panel {p_idx + 1}">' if pt_uri else ""
            p_ocr = pp.get("visible_text") or []
            p_ocr_str = f'<div class="panel-ocr">OCR: {esc(", ".join(str(x) for x in p_ocr[:6]))}</div>' if p_ocr else ""
            p_type = esc(str(pp.get("panel_type") or "panel"))
            p_cap = esc(str(pp.get("caption") or p.get("error") or ""))
            p_node = esc(str(p.get("node") or ""))
            p_lat = float(p.get("latency_s") or 0.0)
            panel_items.append(
                f'<div class="panel-card">'
                f"{p_img}"
                f'<div class="panel-body">'
                f'<div class="panel-head">Panel #{p_idx + 1} &middot; <span class="panel-type">{p_type}</span></div>'
                f"<p>{p_cap}</p>"
                f"{p_ocr_str}"
                f'<div class="panel-tel">Hero Box: <code>{p_node}</code> &middot; {p_lat:.2f}s &middot; {int(p.get("total_tokens") or 0)} tok</div>'
                f"</div></div>"
            )

        # Telemetry rows per collage (Strategy A + Strategy B panels + Strategy C)
        tel_rows = []
        tel_rows.append(
            f"<tr><td>Strategy A (Whole collage)</td><td><code>{esc(str(sa.get('node') or ''))}</code></td>"
            f"<td><code>{esc(str(sa.get('model') or ''))}</code></td><td>{float(sa.get('latency_s') or 0):.2f}s</td>"
            f"<td>{int(sa.get('total_tokens') or 0)}</td><td>{esc('ok' if sa.get('ok') else 'error')}</td></tr>"
        )
        for p_idx, p in enumerate(panels, 1):
            tel_rows.append(
                f"<tr><td>Strategy B (Panel #{p_idx})</td><td><code>{esc(str(p.get('node') or ''))}</code></td>"
                f"<td><code>{esc(str(p.get('model') or ''))}</code></td><td>{float(p.get('latency_s') or 0):.2f}s</td>"
                f"<td>{int(p.get('total_tokens') or 0)}</td><td>{esc('ok' if p.get('ok') else 'error')}</td></tr>"
            )
        if sc.get("node"):
            tel_rows.append(
                f"<tr><td>Strategy C (Synthesis)</td><td><code>{esc(str(sc.get('node') or ''))}</code></td>"
                f"<td><code>{esc(str(sc.get('model') or ''))}</code></td><td>{float(sc.get('latency_s') or 0):.2f}s</td>"
                f"<td>{int(sc.get('total_tokens') or 0)}</td><td>{esc('ok' if sc.get('ok', True) else 'error')}</td></tr>"
            )

        ev_nodes = sorted({str(x) for x in ev.get("participating_nodes") or [] if x and x != "error"})
        ev_nodes_str = ", ".join(ev_nodes) if ev_nodes else "none"

        sha_full = str(ev.get("sha256") or "")
        sha_short = sha_full[:12] if sha_full else "n/a"
        event_cards.append(
            f'<article class="event-win">'
            f'<div class="event-bar">'
            f'<span class="event-num">#{idx:02d}</span> '
            f'<span class="event-title">{esc(str(title))}</span>'
            f'<span class="event-date">{esc(str(ev_date))}{(" &middot; " + esc(str(venue))) if venue else ""}</span>'
            f"</div>"
            f'<div class="event-grid">'
            f'<div class="event-visual">{collage_img}'
            f'<div class="visual-meta">{esc(fname)} &middot; {int(ev.get("panel_count") or 1)} panel(s) &middot; dHash <code>{esc(str(ev.get("dhash") or "n/a"))}</code> &middot; SHA-256 <code title="{esc(sha_full)}">{esc(sha_short)}</code></div></div>'
            f'<div class="event-copy">'
            f'<div class="badge-row">{verified_badge} <span class="badge">Nodes: {esc(ev_nodes_str)}</span></div>'
            f"{human_block}"
            f'<div class="strategy-box"><strong>Strategy C chronicle reconstruction:</strong> '
            f'{esc(str(sc.get("chronicle_summary") or sa_parsed.get("caption") or ""))}</div>'
            f'<div class="compare-grid">'
            f'<div class="compare-col"><strong>Strategy A (Whole collage):</strong> {esc(str(sa_parsed.get("caption") or ""))}</div>'
            f'<div class="compare-col"><strong>Strategy A vs. B delta:</strong> {esc(str(sc.get("strategy_a_vs_b_delta") or "Single-panel photograph."))}</div>'
            f"</div>"
            f"{signage_html}"
            f'<details class="drawer"><summary>Segmented panels ({len(panels)} distributed panel inference tasks)</summary>'
            f'<div class="panel-grid">{"".join(panel_items) or "<p>Standalone photograph (reused Strategy A inference without duplication).</p>"}</div></details>'
            f'<details class="drawer"><summary>Distributed Compute Telemetry ({len(tel_rows)} tasks &middot; {ev_nodes_str})</summary>'
            f'<table class="tel-table"><thead><tr><th>Task</th><th>Hero Box</th><th>Model</th><th>Latency</th><th>Tokens</th><th>Status</th></tr></thead>'
            f'<tbody>{"".join(tel_rows)}</tbody></table></details>'
            f"</div></div></article>"
        )

    return f"""<!doctype html>
<html lang="en-CA">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>CommunityChronicles.exe - From Squatchies to Squatchies</title>
<style>
  :root {{
    --cobalt: #0033cc; --grey: #c0c0c0; --navy: #000080; --green: #39ff14;
    --ink: #000000; --paper: #ffffff; --light: #dfdfdf; --mid: #808080; --dark: #404040;
    --code: #eeeeee; --body: Verdana, Tahoma, Arial, sans-serif; --mono: ui-monospace, Menlo, Consolas, monospace;
  }}
  * {{ box-sizing: border-box; }}
  body {{ margin: 0; padding: 14px; background: var(--cobalt); color: var(--ink); font: 14px/1.45 var(--body); }}
  .window {{ max-width: 1180px; margin: 0 auto; background: var(--grey); border: 2px solid; border-color: var(--light) var(--ink) var(--ink) var(--light); padding: 4px; }}
  .titlebar {{ background: var(--navy); color: var(--paper); padding: 6px 10px; display: flex; justify-content: space-between; align-items: center; gap: 8px; flex-wrap: wrap; }}
  .titlebar h1 {{ margin: 0; font-size: 18px; letter-spacing: 0.3px; }}
  .subtitle {{ font-size: 12px; color: var(--green); font-weight: 700; }}
  .body {{ padding: 12px; display: flex; flex-direction: column; gap: 14px; }}
  .hero-box {{ background: var(--paper); border: 2px solid; border-color: var(--mid) var(--paper) var(--paper) var(--mid); padding: 12px; }}
  .hero-box h2 {{ margin: 0 0 6px; font-size: 16px; color: var(--navy); }}
  .hero-box p {{ margin: 4px 0; }}
  .exp-notice {{ background: #fff9db; border: 2px solid #8a4b00; border-left: 6px solid #8a4b00; padding: 12px 14px; color: var(--ink); }}
  .exp-notice-head {{ margin: 0 0 6px; font-size: 14px; font-weight: 700; letter-spacing: 0.4px; color: #6e3b00; }}
  .exp-notice p {{ margin: 5px 0; font-size: 13px; }}
  .exp-notice .exp-motto {{ margin-top: 8px; font-weight: 700; color: var(--navy); }}
  .stats-row {{ display: grid; grid-template-columns: repeat(auto-fit, minmax(150px, 1fr)); gap: 8px; }}
  .stat {{ background: var(--paper); border: 2px solid; border-color: var(--mid) var(--paper) var(--paper) var(--mid); padding: 8px 10px; }}
  .stat-val {{ font-size: 20px; font-weight: 700; color: var(--navy); }}
  .stat-lbl {{ font-size: 12px; color: var(--dark); }}
  .credits-grid {{ display: grid; grid-template-columns: repeat(auto-fit, minmax(240px, 1fr)); gap: 8px; }}
  .credit-card {{ background: var(--paper); border: 2px solid; border-color: var(--mid) var(--paper) var(--paper) var(--mid); padding: 8px 10px; }}
  .credit-head {{ display: flex; justify-content: space-between; gap: 6px; font-weight: 700; }}
  .credit-head a {{ color: var(--navy); }}
  .credit-share {{ background: var(--navy); color: var(--paper); padding: 1px 6px; font-size: 12px; }}
  .credit-meta {{ margin-top: 4px; font-size: 12px; color: var(--dark); }}
  .event-win {{ background: var(--grey); border: 2px solid; border-color: var(--paper) var(--dark) var(--dark) var(--paper); padding: 3px; }}
  .event-bar {{ background: var(--navy); color: var(--paper); padding: 5px 8px; display: flex; flex-wrap: wrap; align-items: center; gap: 8px; font-weight: 700; }}
  .event-num {{ background: var(--green); color: var(--ink); padding: 0 5px; font-family: var(--mono); }}
  .event-date {{ margin-left: auto; font-weight: 400; font-size: 12px; color: var(--light); }}
  .event-grid {{ display: grid; grid-template-columns: minmax(220px, 320px) minmax(0, 1fr); gap: 12px; padding: 10px; background: var(--paper); }}
  @media (max-width: 760px) {{ .event-grid {{ grid-template-columns: 1fr; }} }}
  .collage-img {{ width: 100%; height: auto; display: block; border: 2px solid var(--dark); }}
  .visual-meta {{ margin-top: 6px; font-size: 11px; color: var(--dark); overflow-wrap: anywhere; }}
  .event-copy {{ display: flex; flex-direction: column; gap: 8px; min-width: 0; }}
  .badge-row {{ display: flex; flex-wrap: wrap; gap: 6px; }}
  .badge {{ background: var(--code); border: 1px solid var(--mid); padding: 2px 6px; font-size: 12px; font-weight: 700; }}
  .badge-verified {{ background: #d9ffd4; border-color: #178a00; }}
  .narrative-box {{ background: #f4f7ff; border-left: 4px solid var(--navy); padding: 7px 9px; }}
  .strategy-box {{ background: var(--code); border: 1px solid var(--mid); padding: 8px 10px; }}
  .compare-grid {{ display: grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap: 8px; }}
  .compare-col {{ background: var(--paper); border: 1px solid var(--mid); padding: 7px 9px; font-size: 13px; }}
  .ocr-row {{ display: flex; flex-wrap: wrap; gap: 4px; align-items: center; font-size: 12px; }}
  .ocr-tag {{ background: var(--code); border: 1px solid var(--mid); padding: 1px 6px; font-family: var(--mono); font-size: 11px; }}
  .drawer {{ border: 2px solid; border-color: var(--paper) var(--dark) var(--dark) var(--paper); background: var(--grey); padding: 4px 8px; }}
  .drawer summary {{ cursor: pointer; font-weight: 700; padding: 3px 0; }}
  .panel-grid {{ display: grid; grid-template-columns: repeat(auto-fit, minmax(200px, 1fr)); gap: 8px; padding: 8px 0 4px; }}
  .panel-card {{ background: var(--paper); border: 1px solid var(--mid); padding: 6px; display: flex; flex-direction: column; gap: 5px; }}
  .panel-img {{ width: 100%; max-height: 150px; object-fit: contain; background: #111; border: 1px solid var(--mid); }}
  .panel-head {{ font-size: 12px; font-weight: 700; color: var(--navy); }}
  .panel-type {{ font-weight: 400; color: var(--dark); }}
  .panel-card p {{ margin: 0; font-size: 12px; }}
  .panel-ocr {{ font-size: 11px; font-family: var(--mono); color: var(--navy); }}
  .panel-tel {{ font-size: 11px; color: var(--dark); border-top: 1px solid var(--light); padding-top: 4px; }}
  .tel-table {{ width: 100%; border-collapse: collapse; margin-top: 6px; background: var(--paper); font-size: 12px; }}
  .tel-table th, .tel-table td {{ border: 1px solid var(--mid); padding: 4px 6px; text-align: left; }}
  .tel-table th {{ background: var(--light); }}
  .gov-note {{ font-size: 12px; color: var(--dark); background: var(--paper); border: 1px solid var(--mid); padding: 8px 10px; }}
  code {{ font-family: var(--mono); font-size: 12px; }}
</style>
</head>
<body>
<main class="window">
  <header class="titlebar">
    <h1>CommunityChronicles.exe &middot; From Squatchies to Squatchies</h1>
    <span class="subtitle">Vancouver AI: A Year in Review (2025-2026) &middot; Curated by APR</span>
  </header>
  <div class="body">
    <section class="exp-notice" role="note" aria-label="Experimental Research Showcase Notice">
      <h2 class="exp-notice-head">EXPERIMENTAL RESEARCH SHOWCASE</h2>
      <p>This demonstration explores distributed computer vision, panel-level inference and AI-assisted historical chronicle reconstruction using an independently curated photographic dataset.</p>
      <p>All AI-generated descriptions, OCR results, names, dates and contextual interpretations are experimental and may contain inaccuracies, hallucinations or conflicting information.</p>
      <p>The displayed outputs are preserved for transparency, comparative evaluation and engineering research.</p>
      <p>Historical accuracy remains subject to human curator verification by <strong>APR (April Ai)</strong>.</p>
      <p>This showcase demonstrates experimental community-powered AI infrastructure, not a finalized or historically verified archive.</p>
      <p class="exp-motto">Public AI. By the People. For the People.</p>
    </section>

    <section class="hero-box">
      <h2>Distributed Multimodal Computer Vision &amp; Community Archival</h2>
      <p>Photographed, documented and curated by <strong>APR (April Ai)</strong> using her 4:5 Visual Narrative Compression format. Segmented into individual visual panels and processed in parallel across volunteer community boxes via <code>gateway.communitytokens.org/v1</code>.</p>
      <p>Comparing <strong>Strategy A</strong> (whole-collage inference), <strong>Strategy B</strong> (distributed panel-level vision + OCR), and <strong>Strategy C</strong> (multimodal narrative reconstruction with human context).</p>
    </section>

    <section class="stats-row">
      <div class="stat"><div class="stat-val">{int(summary['source_images'])}</div><div class="stat-lbl">Source collages &amp; photos</div></div>
      <div class="stat"><div class="stat-val">{int(summary['panels_detected'])}</div><div class="stat-lbl">Adaptive panels detected</div></div>
      <div class="stat"><div class="stat-val">{int(summary['tasks_completed'])}</div><div class="stat-lbl">Distributed AI tasks</div></div>
      <div class="stat"><div class="stat-val">{int(summary['unique_nodes'])}</div><div class="stat-lbl">Hero Boxes contributed</div></div>
      <div class="stat"><div class="stat-val">{float(summary['speedup_x']):.2f}x</div><div class="stat-lbl">Dataset parallel speedup ({float(summary.get('cumulative_task_s') or 0):.0f}s compute / {float(summary.get('wall_time_s') or 0):.0f}s wall)</div></div>
      <div class="stat"><div class="stat-val">{int(summary['total_tokens']):,}</div><div class="stat-lbl">Total community tokens</div></div>
    </section>

    <section>
      <h2 style="margin:0 0 6px;font-size:15px;">Community Compute Credits</h2>
      <div class="credits-grid">{"".join(credit_chips)}</div>
    </section>

    <section style="display:flex;flex-direction:column;gap:12px;">
      {"".join(event_cards)}
    </section>

    <footer class="gov-note">
      <strong>Responsible AI &amp; Dataset Governance:</strong> Independently curated documentary retrospective by APR (April Ai), Economy of Wisdom Foundation. Prompts restrict models to visible documentary scenes, signage, slides and artwork only: zero facial recognition, zero biometric identification, and zero sensitive personal attribute inference. Public AI. By the People. For the People.
    </footer>
  </div>
</main>
</body>
</html>
"""


def build_readme(report: dict[str, Any]) -> str:
    s = report["summary"]
    lines = [
        "# CommunityChronicles.exe: From Squatchies to Squatchies",
        "",
        "Vancouver AI: A Year in Review (2025-2026). Photographed, documented and curated by **APR (April Ai)**.",
        "Powered by the **Community Tokens** distributed compute network (`gateway.communitytokens.org/v1`).",
        "",
        "## Run Summary",
        "",
        f"- **Source images:** {s['source_images']} ({s['exact_duplicates']} exact duplicates, {s['near_duplicates']} near duplicates)",
        f"- **Adaptive panels detected:** {s['panels_detected']}",
        f"- **Distributed inference tasks completed:** {s['tasks_completed']} / {s['tasks_total']} (Strategy A whole-collage + Strategy B panel-level + Strategy C synthesis)",
        f"- **Wall time:** {s['wall_time_s']:.2f} s vs. {s['cumulative_task_s']:.2f} s cumulative (**{s['speedup_x']:.2f}x** parallel speedup)",
        f"- **Total tokens:** {s['total_tokens']:,}",
        "",
        "## Community Compute Credits",
        "",
        "| Hero Box | Model | Tasks | Share | Tokens | Avg Latency |",
        "| --- | --- | ---: | ---: | ---: | ---: |",
    ]
    for c in report["credits"]:
        node = c["node"]
        lines.append(
            f"| [{node}](https://communitytokens.org/hero/{node}) | `{c['model']}` | "
            f"{c['tasks']} | {c['share_pct']:.1f}% | {c['total_tokens']:,} | {c['avg_latency_s']:.2f} s |"
        )
    lines.extend(["", "## Chronological Archive", ""])
    for idx, ev in enumerate(report["events"], 1):
        hm = ev.get("human_metadata") or {}
        sc = ev.get("strategy_c") or {}
        sa = (ev.get("strategy_a") or {}).get("parsed") or {}
        title = hm.get("event_name") or sc.get("suggested_event_title") or sa.get("title") or ev["filename"]
        lines.append(f"### {idx:02d}. {title}")
        lines.append(f"- **File:** `{ev['filename']}` ({ev['panel_count']} panel(s), dHash `{ev.get('dhash') or 'n/a'}`)")
        if hm.get("event_date") or sc.get("suggested_date"):
            lines.append(f"- **Date:** {hm.get('event_date') or sc.get('suggested_date')}")
        if hm.get("narrative"):
            lines.append(f"- **Curator narrative:** {hm['narrative']}")
        lines.append(f"- **Strategy C summary:** {sc.get('chronicle_summary') or sa.get('caption') or ''}")
        lines.append(f"- **Strategy A vs. B delta:** {sc.get('strategy_a_vs_b_delta') or 'Standalone photo.'}")
        lines.append(f"- **Participating Hero Boxes:** {', '.join(ev.get('participating_nodes') or [])}")
        lines.append("")
    return "\n".join(lines)


def main() -> int:
    ap = argparse.ArgumentParser(description="CommunityChronicles.exe distributed multimodal collage pipeline")
    ap.add_argument("--input", required=True, help="Directory of source collages and photographs")
    ap.add_argument("--out", required=True, help="Output directory for archive repo and showcase HTML")
    ap.add_argument("--events", default="", help="Optional path to human-authored events.json metadata")
    ap.add_argument("--base-url", default=DEFAULT_BASE_URL, help="Community Tokens OpenAI-compatible /v1 endpoint")
    ap.add_argument("--model", default="qwen3.5:4b", help="Vision model ID for Strategy A & B inference")
    ap.add_argument("--synth-model", default="", help="Optional model ID for Strategy C synthesis (defaults to --model)")
    ap.add_argument("--workers", type=int, default=6, help="Parallel worker threads across the community pool")
    ap.add_argument("--max-tokens", type=int, default=1600, help="Max completion tokens per task")
    ap.add_argument("--max-dim", type=int, default=1024, help="Max pixel dimension sent to vision models")
    ap.add_argument("--skip-panels", action="store_true", help="Run Strategy A whole-collage only (skip Strategy B panel segmentation)")
    ap.add_argument("--resume", action="store_true", help="Reuse valid completed tasks from existing <out>/chronicles.json and only retry missing or truncated tasks")
    ap.add_argument("--render-only", action="store_true", help="Rebuild showcase.html, showcase_payload.json, and README.md from existing <out>/chronicles.json without calling the gateway")
    ap.add_argument("--git-init", action="store_true", help="Initialize a git repository in --out with the generated archive")
    ap.add_argument("--publish", action="store_true", help="Publish generated showcase_payload.json to communitytokens.org/api/showcase")
    ap.add_argument("--showcase-url", default=DEFAULT_SHOWCASE_URL, help="Showcase publish endpoint when --publish is set")
    args = ap.parse_args()

    api_key = os.environ.get("CT_API_KEY", "").strip()
    if not api_key and (not args.render_only or args.publish):
        print("Error: set CT_API_KEY environment variable first.", file=sys.stderr)
        return 1

    in_dir = Path(args.input).expanduser().resolve()
    out_dir = Path(args.out).expanduser().resolve()
    out_dir.mkdir(parents=True, exist_ok=True)
    panels_root = out_dir / "panels"
    panels_root.mkdir(parents=True, exist_ok=True)

    files = sorted(p for p in in_dir.iterdir() if p.is_file() and p.suffix.lower() in IMAGE_EXTS)
    if not files:
        print(f"No images found in {in_dir}", file=sys.stderr)
        return 1

    human_events = load_human_events(Path(args.events).expanduser().resolve() if args.events else None)
    synth_model = args.synth_model.strip() or args.model

    prev_by_file: dict[str, dict[str, Any]] = {}
    prev_wall_s = 0.0
    prev_chronicles = out_dir / "chronicles.json"
    if (args.resume or args.render_only) and prev_chronicles.exists():
        try:
            prev_data = json.loads(prev_chronicles.read_text(encoding="utf-8"))
            prev_wall_s = float((prev_data.get("summary") or {}).get("wall_time_s") or 0.0)
            for pev in prev_data.get("events") or []:
                if isinstance(pev, dict) and pev.get("filename"):
                    prev_by_file[str(pev["filename"])] = pev
            print(f"[resume] loaded {len(prev_by_file)} existing event(s) from {prev_chronicles}")
        except Exception as e:
            print(f"[resume] warning: could not read {prev_chronicles}: {e}", file=sys.stderr)

    model_info = probe_models(args.base_url, api_key, args.model) if not args.render_only else None
    if model_info:
        nodes_str = ", ".join(model_info.get("nodes") or [])
        print(f"[gateway] model `{args.model}` -> {model_info.get('replicas', 0)} replica(s): {nodes_str}")
    else:
        print(f"[gateway] targeting {args.base_url} with model `{args.model}`")

    # Stage 1: Preprocess, dedup fingerprints, and adaptive collage segmentation.
    source_records: list[dict[str, Any]] = []
    seen_sha: dict[str, str] = {}
    dhashes: list[tuple[str, str]] = []
    exact_dups: list[tuple[str, str]] = []
    near_dups: list[tuple[str, str, int]] = []
    showcase_thumbs: dict[str, str] = {}
    showcase_panel_thumbs: dict[str, list[str]] = {}

    vision_jobs: list[dict[str, Any]] = []
    total_panels = 0

    for idx, fpath in enumerate(files):
        raw = fpath.read_bytes()
        sha = sha256_bytes(raw)
        if sha in seen_sha:
            exact_dups.append((fpath.name, seen_sha[sha]))
        else:
            seen_sha[sha] = fpath.name

        width, height = 0, 0
        dh = ""
        boxes: list[tuple[int, int, int, int]] = []
        whole_uri = ""
        panel_uris: list[str] = []
        p_thumbs: list[str] = []

        if HAS_PIL:
            try:
                with Image.open(fpath) as raw_im:
                    im = ImageOps.exif_transpose(raw_im).convert("RGB")
                    width, height = im.size
                    dh = dhash_image(im)
                    for prev_name, prev_dh in dhashes:
                        dist = hamming_hex(dh, prev_dh)
                        if dist <= 4 and prev_name != fpath.name:
                            near_dups.append((fpath.name, prev_name, dist))
                    dhashes.append((fpath.name, dh))

                    whole_uri = encode_jpeg_data_uri(im, args.max_dim, quality=82)
                    showcase_thumbs[fpath.name] = encode_jpeg_data_uri(im, 420, quality=68)

                    if args.skip_panels:
                        boxes = [(0, 0, width, height)]
                    else:
                        boxes = segment_collage(im)

                    if len(boxes) > 1:
                        ev_panel_dir = panels_root / f"{idx + 1:03d}_{re.sub(r'[^a-zA-Z0-9_-]+', '_', fpath.stem)}"
                        ev_panel_dir.mkdir(parents=True, exist_ok=True)
                        for p_i, box in enumerate(boxes, 1):
                            crop = im.crop(box)
                            crop.save(ev_panel_dir / f"panel_{p_i:02d}.jpg", format="JPEG", quality=85)
                            panel_uris.append(encode_jpeg_data_uri(crop, min(args.max_dim, 768), quality=82))
                            p_thumbs.append(encode_jpeg_data_uri(crop, 200, quality=60))
            except Exception:
                whole_uri = raw_file_data_uri(fpath)
                showcase_thumbs[fpath.name] = whole_uri
                boxes = [(0, 0, 0, 0)]
        else:
            whole_uri = raw_file_data_uri(fpath)
            showcase_thumbs[fpath.name] = whole_uri
            boxes = [(0, 0, 0, 0)]

        showcase_panel_thumbs[fpath.name] = p_thumbs
        panel_count = max(1, len(boxes))
        total_panels += panel_count

        prev_ev = prev_by_file.get(fpath.name) or {}
        prev_sa = prev_ev.get("strategy_a")
        prev_panels = prev_ev.get("panels") if isinstance(prev_ev.get("panels"), list) else []

        rec = {
            "index": idx,
            "filename": fpath.name,
            "sha256": sha,
            "dhash": dh,
            "width": width,
            "height": height,
            "panel_count": panel_count,
            "panel_boxes": [list(b) for b in boxes],
            "human_metadata": human_events.get(fpath.name, {}),
            "strategy_a": prev_sa if is_valid_task_result(prev_sa, "caption") else None,
            "panels": [],
            "strategy_c": None,
            "_dirty": False,
        }
        source_records.append(rec)

        if rec["strategy_a"] is None:
            rec["_dirty"] = True
            vision_jobs.append(
                {
                    "kind": "strategy_a",
                    "event_idx": idx,
                    "panel_idx": -1,
                    "label": f"{fpath.name} [whole]",
                    "data_uri": whole_uri,
                }
            )
        for p_i, p_uri in enumerate(panel_uris):
            prev_p = prev_panels[p_i] if p_i < len(prev_panels) else None
            if len(prev_panels) == len(panel_uris) and is_valid_task_result(prev_p, "caption"):
                rec["panels"].append((p_i, prev_p))
            else:
                rec["_dirty"] = True
                vision_jobs.append(
                    {
                        "kind": "strategy_b",
                        "event_idx": idx,
                        "panel_idx": p_i,
                        "label": f"{fpath.name} [panel {p_i + 1}/{len(panel_uris)}]",
                        "data_uri": p_uri,
                    }
                )

    print(
        f"[stage 1] {len(files)} source image(s) -> {total_panels} adaptive panel(s), "
        f"{len(vision_jobs)} vision+OCR job(s) to run ({len(exact_dups)} exact dup, {len(near_dups)} near dup)"
    )

    # Stage 2: Distributed Vision + OCR Fan-Out (Strategy A + Strategy B).
    t_wall0 = time.perf_counter()
    all_tasks: list[dict[str, Any]] = []

    for rec in source_records:
        if rec["strategy_a"] is not None:
            all_tasks.append({"kind": "strategy_a", "label": f"{rec['filename']} [whole]", **rec["strategy_a"]})
        for p_i, prev_p in rec["panels"]:
            all_tasks.append({"kind": "strategy_b", "label": f"{rec['filename']} [panel {p_i + 1}]", **prev_p})

    def run_vision_job(job: dict[str, Any]) -> tuple[dict[str, Any], dict[str, Any]]:
        is_whole = job["kind"] == "strategy_a"
        sys_prompt = STRATEGY_A_SYSTEM if is_whole else STRATEGY_B_SYSTEM
        user_text = (
            "Analyze this full community event collage or photograph and return the required JSON."
            if is_whole
            else "Analyze this individual segmented visual panel and return the required JSON."
        )
        messages = [
            {"role": "system", "content": sys_prompt},
            {
                "role": "user",
                "content": [
                    {"type": "text", "text": user_text},
                    {"type": "image_url", "image_url": {"url": job["data_uri"]}},
                ],
            },
        ]
        res = call_gateway_chat(args.base_url, api_key, args.model, messages, args.max_tokens, required_key="caption")
        return job, res

    done_count = 0
    if vision_jobs and not args.render_only:
        with concurrent.futures.ThreadPoolExecutor(max_workers=max(1, args.workers)) as pool:
            futs = [pool.submit(run_vision_job, j) for j in vision_jobs]
            for fut in concurrent.futures.as_completed(futs):
                job, res = fut.result()
                done_count += 1
                rec = source_records[job["event_idx"]]
                if job["kind"] == "strategy_a":
                    rec["strategy_a"] = res
                else:
                    rec["panels"].append((job["panel_idx"], res))
                all_tasks.append({"kind": job["kind"], "label": job["label"], **res})
                status_txt = (
                    f"-> {res['node']} ({res['model']}, {res['latency_s']:.2f}s)"
                    if res["ok"]
                    else f"FAILED: {res['error'][:120]}"
                )
                print(f"[{done_count:3d}/{len(vision_jobs)}] {job['label']} {status_txt}", flush=True)

    for rec in source_records:
        rec["panels"].sort(key=lambda pair: pair[0])
        rec["panels"] = [r for _, r in rec["panels"]]

    # Stage 3: Distributed Strategy C Multimodal Narrative Synthesis.
    synth_todo: list[dict[str, Any]] = []
    for rec in source_records:
        prev_ev = prev_by_file.get(rec["filename"]) or {}
        prev_sc = prev_ev.get("strategy_c")
        if not rec["_dirty"] and is_valid_task_result(prev_sc, "chronicle_summary"):
            rec["strategy_c"] = prev_sc
            all_tasks.append({"kind": "strategy_c", "label": f"{rec['filename']} [synthesis]", **prev_sc})
        else:
            synth_todo.append(rec)

    print(f"[stage 3] running Strategy C synthesis for {len(synth_todo)} of {len(source_records)} event(s)...", flush=True)

    def run_synth_job(rec: dict[str, Any]) -> tuple[int, dict[str, Any]]:
        sa_parsed = (rec["strategy_a"] or {}).get("parsed") or {}
        panel_summaries = []
        for p_i, p in enumerate(rec["panels"], 1):
            pp = p.get("parsed") or {}
            panel_summaries.append(
                {
                    "panel": p_i,
                    "panel_type": pp.get("panel_type", ""),
                    "caption": pp.get("caption", ""),
                    "visible_text": pp.get("visible_text", []),
                }
            )
        dossier = {
            "filename": rec["filename"],
            "panel_count": rec["panel_count"],
            "human_metadata": rec["human_metadata"],
            "strategy_a_whole_collage": sa_parsed,
            "strategy_b_panels": panel_summaries,
        }
        messages = [
            {"role": "system", "content": STRATEGY_C_SYSTEM},
            {"role": "user", "content": json.dumps(dossier, ensure_ascii=False)},
        ]
        res = call_gateway_chat(
            args.base_url,
            api_key,
            synth_model,
            messages,
            max(args.max_tokens, 2000),
            required_key="chronicle_summary",
        )
        return rec["index"], res

    if synth_todo and not args.render_only:
        with concurrent.futures.ThreadPoolExecutor(max_workers=max(1, min(args.workers, len(synth_todo)))) as pool:
            futs = [pool.submit(run_synth_job, r) for r in synth_todo]
            for fut in concurrent.futures.as_completed(futs):
                eidx, res = fut.result()
                rec = source_records[eidx]
                parsed = res.get("parsed") or {}
                rec["strategy_c"] = {
                    "ok": res["ok"],
                    "node": res["node"],
                    "model": res["model"],
                    "latency_s": res["latency_s"],
                    "total_tokens": res["total_tokens"],
                    "chronicle_summary": parsed.get("chronicle_summary") or parsed.get("caption") or "",
                    "strategy_a_vs_b_delta": parsed.get("strategy_a_vs_b_delta") or "",
                    "suggested_event_title": parsed.get("suggested_event_title") or "",
                    "suggested_date": parsed.get("suggested_date") or "",
                    "extracted_signage": parsed.get("extracted_signage") or [],
                    "error": res["error"],
                }
                all_tasks.append({"kind": "strategy_c", "label": f"{rec['filename']} [synthesis]", **res})

    for rec in source_records:
        rec.pop("_dirty", None)

    ran_new_work = bool(vision_jobs or synth_todo) and not args.render_only
    # Preserve exact original wall_time_s on render-only or no-op resume passes so re-rendering
    # never perturbs the measured dataset run timing.
    if not ran_new_work and prev_wall_s > 0:
        wall_s = prev_wall_s
    else:
        wall_s = (prev_wall_s if args.resume and prev_wall_s > 0 else 0.0) + (time.perf_counter() - t_wall0)

    # Compute per-node Community Compute Credits and summary telemetry.
    by_node: dict[tuple[str, str], dict[str, Any]] = collections.defaultdict(
        lambda: {"tasks": 0, "total_tokens": 0, "latency_sum": 0.0, "roles": set()}
    )
    ok_tasks = [t for t in all_tasks if t["ok"]]
    cum_s = sum(float(t["latency_s"]) for t in ok_tasks)
    tot_tokens = sum(int(t["total_tokens"]) for t in ok_tasks)

    for t in ok_tasks:
        key = (str(t["node"]), str(t["model"]))
        by_node[key]["tasks"] += 1
        by_node[key]["total_tokens"] += int(t["total_tokens"])
        by_node[key]["latency_sum"] += float(t["latency_s"])
        by_node[key]["roles"].add("synthesis" if t["kind"] == "strategy_c" else "vision+ocr")

    credits = []
    for (node, model), agg in sorted(by_node.items(), key=lambda kv: (-kv[1]["tasks"], kv[0][0])):
        tasks_n = agg["tasks"]
        credits.append(
            {
                "node": node,
                "model": model,
                "role": ", ".join(sorted(agg["roles"])),
                "tasks": tasks_n,
                "share_pct": round((tasks_n / max(1, len(ok_tasks))) * 100.0, 1),
                "total_tokens": agg["total_tokens"],
                "avg_latency_s": round(agg["latency_sum"] / max(1, tasks_n), 2),
            }
        )

    for rec in source_records:
        nodes_here = set()
        if rec["strategy_a"] and rec["strategy_a"]["ok"]:
            nodes_here.add(rec["strategy_a"]["node"])
        for p in rec["panels"]:
            if p["ok"]:
                nodes_here.add(p["node"])
        if rec["strategy_c"] and rec["strategy_c"]["ok"]:
            nodes_here.add(rec["strategy_c"]["node"])
        rec["participating_nodes"] = sorted(nodes_here)

    report = {
        "project": "CommunityChronicles.exe",
        "subtitle": "From Squatchies to Squatchies - Vancouver AI: A Year in Review (2025-2026)",
        "curator": "APR (April Ai)",
        "generated_at": dt.datetime.now(dt.timezone.utc).isoformat(),
        "gateway": args.base_url,
        "summary": {
            "source_images": len(source_records),
            "panels_detected": total_panels,
            "tasks_total": len(all_tasks),
            "tasks_completed": len(ok_tasks),
            "tasks_failed": len(all_tasks) - len(ok_tasks),
            "unique_nodes": len({c["node"] for c in credits}),
            "wall_time_s": round(wall_s, 2),
            "cumulative_task_s": round(cum_s, 2),
            "speedup_x": round(cum_s / max(0.01, wall_s), 2),
            "total_tokens": tot_tokens,
            "exact_duplicates": len(exact_dups),
            "near_duplicates": len(near_dups),
        },
        "duplicates": {
            "exact": [{"file": a, "duplicate_of": b} for a, b in exact_dups],
            "near": [{"file": a, "near_of": b, "hamming_distance": d} for a, b, d in near_dups],
        },
        "credits": credits,
        "events": source_records,
    }

    (out_dir / "chronicles.json").write_text(json.dumps(report, indent=2, ensure_ascii=False), encoding="utf-8")
    (out_dir / "README.md").write_text(build_readme(report), encoding="utf-8")

    # Editable human-in-the-loop event metadata template for April.
    template: dict[str, dict[str, Any]] = {}
    for rec in source_records:
        hm = rec.get("human_metadata") or {}
        sc = rec.get("strategy_c") or {}
        sa_p = (rec.get("strategy_a") or {}).get("parsed") or {}
        template[rec["filename"]] = {
            "event_name": hm.get("event_name") or sc.get("suggested_event_title") or sa_p.get("title") or "",
            "event_number": hm.get("event_number") or "",
            "event_date": hm.get("event_date") or sc.get("suggested_date") or "",
            "venue": hm.get("venue") or "",
            "photographer": hm.get("photographer") or "APR (April Ai)",
            "narrative": hm.get("narrative") or "",
            "human_verified": bool(hm.get("human_verified", False)),
        }
    (out_dir / "events.template.json").write_text(json.dumps(template, indent=2, ensure_ascii=False), encoding="utf-8")

    # Build CSP-safe Win98 CommunityChronicles.exe showcase HTML (< 4 MiB).
    showcase_html = build_showcase_html(report, showcase_thumbs, showcase_panel_thumbs)
    if len(showcase_html.encode("utf-8")) > MAX_SHOWCASE_HTML_BYTES:
        # Drop panel thumbnails first so the bundle always stays safely under 4 MiB.
        showcase_html = build_showcase_html(report, showcase_thumbs, {})
    (out_dir / "showcase.html").write_text(showcase_html, encoding="utf-8")

    showcase_nodes = [
        {"box": c["node"], "model": c["model"], "role": f"{c['role']} ({c['tasks']} tasks)"}
        for c in credits
        if c["node"] and c["node"] != "error"
    ]
    showcase_payload = {
        "title": "CommunityChronicles.exe: From Squatchies to Squatchies (APR Archive)",
        "prompt": (
            f"Adaptive collage segmentation + distributed Strategy A/B/C vision & OCR archive across "
            f"{len(source_records)} collages ({total_panels} panels, {len(ok_tasks)} tasks) on "
            f"{report['summary']['unique_nodes']} community Hero Boxes."
        ),
        "nodes": showcase_nodes,
        "html": showcase_html,
    }
    (out_dir / "showcase_payload.json").write_text(
        json.dumps(showcase_payload, ensure_ascii=False), encoding="utf-8"
    )

    if args.git_init:
        init_git_repo(out_dir)

    print("\n=== Community Compute Credits ===")
    for c in credits:
        print(
            f"  - {c['node']} ({c['model']}): {c['tasks']} task(s) ({c['share_pct']:.1f}%), "
            f"{c['total_tokens']} tokens, avg {c['avg_latency_s']:.2f}s"
        )
    html_mib = len(showcase_html.encode("utf-8")) / (1024 * 1024)
    print(f"\nWrote archive + CommunityChronicles.exe ({html_mib:.2f} MiB) to {out_dir}")

    if args.publish:
        pub_req = urllib.request.Request(
            args.showcase_url,
            data=json.dumps(showcase_payload).encode("utf-8"),
            headers={"Authorization": f"Bearer {api_key}", "Content-Type": "application/json"},
            method="POST",
        )
        with urllib.request.urlopen(pub_req, timeout=60, context=SSL_CTX) as resp:
            pub_res = json.loads(resp.read().decode("utf-8"))
        print(f"Published to Showcase: {json.dumps(pub_res)}")

    return 0


if __name__ == "__main__":
    raise SystemExit(main())
