#!/usr/bin/env python3
"""field-guide.py: Pacific Northwest Illustrated Field Guide (FieldGuide.exe) on CommunityTokens.org.

Builds a self-contained, script-free, print-ready Pacific Northwest public art field guide
from City of Vancouver Open Data (Public Art Registry, Open Government Licence - Vancouver)
distributed across volunteer CommunityTokens.org compute boxes:

  Stage 1 (fetch)     Downloads and normalizes City of Vancouver Public Art records, selecting
                      rich entries across diverse neighbourhoods, and caches <out>/records.json.
  Stage 2 (author)    Fans out authoring in parallel across online community chat boxes to write
                      grounded stories, civic context, walking tips, colour notes, and woodblock
                      illustration prompts.
  Stage 3 (verify)    Runs deterministic fact checks (years, neighbourhood consistency, grounding,
                      repetition loops) plus cross-box peer verification on a distinct community
                      box whenever two or more chat boxes are online.
  Stage 4 (translate) Translates verified entries in parallel into BC community languages
                      (French, Punjabi, Traditional Chinese) with script and year guards.
  Stage 5 (image)     Generates vintage Pacific Northwest woodblock illustration plates on online
                      community image boxes, compressing plates to <= 85 KB for the 4 MiB
                      showcase limit (or renders clean typographic specimen plates when offline).
  Stage 6 (render)    Writes field-guide.html (zero <script>, offline, @media print ready),
                      field-guide.json, and showcase_payload.json, with optional --publish to
                      POST /api/showcase.

Zero external Python dependencies (Python 3.9+ stdlib only; optional Pillow for plate compression).

Examples:
  CT_KEY=ctk_your_key python3 examples/field-guide.py --out ./pnw-field-guide --limit 6
  CT_KEY=ctk_your_key python3 examples/field-guide.py --out ./pnw-field-guide --resume --publish
  python3 examples/field-guide.py --render-json ./pnw-field-guide/field-guide.json --out ./pnw-field-guide
"""

from __future__ import annotations

import argparse
import base64
import collections
from concurrent.futures import ThreadPoolExecutor, as_completed
from datetime import datetime, timezone
import hashlib
import html as html_lib
import http.client
import io
import json
import os
from pathlib import Path
import re
import shutil
import ssl
import subprocess
import sys
import tempfile
import threading
import time
from typing import Any
import unicodedata
import urllib.error
import urllib.parse
import urllib.request

try:
    from PIL import Image  # type: ignore

    HAS_PIL = True
except Exception:
    Image = None  # type: ignore
    HAS_PIL = False

DEFAULT_BASE_URL = "https://gateway.communitytokens.org/v1"
DEFAULT_BOXES_URL = "https://communitytokens.org/api/boxes"
DEFAULT_SHOWCASE_URL = "https://communitytokens.org/api/showcase"
DEFAULT_DATASET_URL = (
    "https://opendata.vancouver.ca/api/explore/v2.1/catalog/datasets/public-art/records"
)
VANCOUVER_PORTAL_URL = "https://opendata.vancouver.ca/explore/dataset/public-art/table/"
VANCOUVER_LICENCE_URL = "https://opendata.vancouver.ca/pages/licence/"

MAX_SHOWCASE_HTML_BYTES = 4 << 20  # 4 MiB gateway limit in internal/gateway/showcase.go
MAX_SHOWCASE_BODY_BYTES = 5 << 20  # 5 MiB JSON envelope limit in internal/gateway/showcase.go
MAX_SHOWCASE_TITLE = 80
MAX_SHOWCASE_SUMMARY = 200
MAX_SHOWCASE_MODEL = 64
MAX_SHOWCASE_ROLE = 24
MAX_SHOWCASE_NODES = 24
SHOWCASE_SLUG_RE = re.compile(r"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$")
BOX_NAME_RE = re.compile(r"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$")

STATEFUL_RATIO = 3.0
STATEFUL = "stateful"
SPENT = "spent token budget thinking"
CUT = "stopped at token limit"
NO_BOX = "no healthy chat box left in pool"
THINKING_OFF = {"chat_template_kwargs": {"enable_thinking": False}}

NON_CHAT_RE = re.compile(
    r"(?:whisper|kokoro|piper|bark|tts|z-image|flux|sdxl|stable-diffusion|dall|wan2|wan-|video|embed)",
    re.I,
)
IMAGE_MODEL_RE = re.compile(r"(?:z-image|flux|sdxl|sd3|stable-diffusion|dall|imagen|qwen-image)", re.I)

DEFAULT_LANGUAGES = ["fr", "pa", "zh-Hant"]
LANGUAGE_LABELS = {
    "fr": "Français",
    "pa": "ਪੰਜਾਬੀ (Punjabi)",
    "zh-Hant": "繁體中文 (Traditional Chinese)",
}
LANGUAGE_SCRIPT = {
    "pa": "GURMUKHI",
    "zh-Hant": "CJK",
}
SENTENCE_END = set(".!?。！？।॥")
YEAR_RE = re.compile(r"\b(1[89]\d{2}|20\d{2})\b")

SIMPLIFIED_ONLY = set(
    "这们说对会为过还时国发经来现动学区议产员项开关门问间东车长与专业从众优价党兴养写军农决况减则刚创别剧办务劳势医华协单卖卫厂厅"
    "历压县参双变叠号吗启响团园围图圆圣场坏块坚声处备复头夺奋奖妇妈孙宁宝实审宪宽寻导寿将尔尝层属岁岛币师帐带帮库应庙废异弃张弯弹强"
    "归当录彻径忆忧怀态总恋恶惊惯愿戏战户执扩扫扬扰护报担拟拥择挂损换据摄摆摇数断无旧显晒晓暂术机杀杂权条杨极构标栏树样桥档梦检楼欢"
    "欧残毁毕气汇汉汤沟没泪泽洁浅测济浓涨温湾湿满滚灭灯灵灾点炼烟烦烧热爱牵状独狮献环电画疗盖盘矿码础确礼离种积称稳穷竞笔签简类粮紧"
    "纠红约级纪纯纲纳纸线练组细织终结给统继绩续维综绿编缩网罗罚职联肃胜脑脚脱舰艺节苏荣药获营萧蓝虑虽见观规视览觉计订认讨让训讯记讲"
    "许论设访证评识诉词译试诗诚话询该详语误请诸读课谁调谈谋谢谨贝负贡财责贤败账货质贫购贯贴贵贷贸费资赋赔赛赞赠赢赶跃践转轮软轻载较"
    "辅辆输辞边达迁运进远违连迟适选递遗邮邻郑释鉴针钟钢钱铁银销错锋键镇闭闲闻阅队阳阴阶际陆陈险随隐难雾静韩页顶顺须顾顿预领频题颜额"
    "风飞饭饮馆马驻验骑鱼鸟鸡麦黄齐齿龙龟"
)
CANTONESE = set("嘅咗喺哋啲冇嚟佢唔嘢睇咁噉")

VANCOUVER_NEIGHBOURHOODS = (
    "Arbutus Ridge",
    "Downtown",
    "Dunbar-Southlands",
    "Fairview",
    "Grandview-Woodland",
    "Hastings-Sunrise",
    "Kensington-Cedar Cottage",
    "Kerrisdale",
    "Killarney",
    "Kitsilano",
    "Marpole",
    "Mount Pleasant",
    "Oakridge",
    "Renfrew-Collingwood",
    "Riley Park",
    "Shaughnessy",
    "South Cambie",
    "Strathcona",
    "Sunset",
    "Victoria-Fraserview",
    "West End",
    "West Point Grey",
)

TOPIC_STOP = set(
    "about after also among around before being between both could does each from have here into make more most other "
    "over piece public sculpture artwork vancouver city street park plaza work installation artist artists made built "
    "located stands sits features shows depicts along near beside across through under upon very what when where which "
    "while will with within would this that their them then there these they".split()
)

WOODBLOCK_STYLE = (
    "Vintage Pacific Northwest naturalist woodblock and linocut field-guide illustration plate on warm archival "
    "parchment paper, fine carved ink linework, layered hand-inked tones of deep cedar green, coastal slate blue, "
    "and weathered copper ochre, misty coastal conifer silhouettes in the background, museum botanical print craft, "
    "strictly zero text, zero letters, zero words, zero numbers, zero captions, zero borders with words, zero watermarks."
)

STAGE_ORDER = ("fetch", "author", "verify", "translate", "image", "render")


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


def log(msg: str) -> None:
    print(msg, file=sys.stderr, flush=True)


def warn(msg: str) -> None:
    print(f"WARNING: {msg}", file=sys.stderr, flush=True)


def now_iso() -> str:
    return datetime.now(timezone.utc).isoformat(timespec="seconds").replace("+00:00", "Z")


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def clean_text(text: Any) -> str:
    if text is None:
        return ""
    return re.sub(r"\s+", " ", str(text).replace("\r", " ").replace("\n", " ")).strip()


def plain_text(text: str) -> str:
    return re.sub(r"<think>.*?</think>", "", text or "", flags=re.S | re.I).strip()


def slugify(text: str, fallback: str = "specimen") -> str:
    s = re.sub(r"[^a-z0-9]+", "-", clean_text(text).lower()).strip("-")
    return s[:48] or fallback


def valid_showcase_slug(slug: str) -> bool:
    return 3 <= len(slug) <= 40 and bool(SHOWCASE_SLUG_RE.match(slug))


def valid_box_name(name: str) -> bool:
    return 3 <= len(name) <= 32 and bool(BOX_NAME_RE.match(name))


def esc(val: Any) -> str:
    return html_lib.escape("" if val is None else str(val), quote=True)


def request_tokens(messages: list[dict[str, str]]) -> int:
    chars = sum(len(str(m.get("content") or "")) + 20 for m in messages)
    return max(16, chars // 4)


def load_json_reply(raw: bytes) -> dict[str, Any]:
    try:
        obj = json.loads(raw.decode("utf-8", errors="replace"))
        return obj if isinstance(obj, dict) else {}
    except Exception:
        return {}


def parse_json_object(raw: str) -> dict[str, Any]:
    text = plain_text(raw)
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
    start = text.find("{")
    end = text.rfind("}")
    if start != -1 and end > start:
        try:
            obj = json.loads(text[start : end + 1])
            if isinstance(obj, dict):
                return obj
        except Exception:
            pass
    return {}


def _words(text: str) -> list[str]:
    return re.findall(r"[a-z0-9]+", (text or "").lower())


def has_repetition_loop(text: str, ngram: int = 5, repeats: int = 3) -> str:
    """Detect degenerate repetition loops in generated text."""
    ws = _words(text)
    if len(ws) < ngram * repeats:
        return ""
    counts: collections.Counter[tuple[str, ...]] = collections.Counter()
    for i in range(len(ws) - ngram + 1):
        g = tuple(ws[i : i + ngram])
        counts[g] += 1
        if counts[g] >= repeats:
            return f'repetition loop on "{" ".join(g)}"'
    return ""


def cut_reason(text: str) -> str:
    """Verify text concludes with terminal sentence punctuation."""
    end = (text or "").rstrip()
    while end and (
        end[-1].isspace()
        or unicodedata.category(end[-1]) == "Cf"
        or end[-1] in "\"'\u201d\u2019)]\u00bb\u300d\uff09"
    ):
        end = end[:-1]
    return "" if end and end[-1] in SENTENCE_END else "stops mid-sentence"


def redact_key(text: str, api_key: str) -> str:
    if api_key and api_key in text:
        return text.replace(api_key, "[REDACTED]")
    return text


# ---------------------------------------------------------------------------------------------
# Stage 1: City of Vancouver Open Data normalization & neighbourhood-diverse selection
# ---------------------------------------------------------------------------------------------


def _extract_artists(raw: dict[str, Any]) -> str:
    for key in ("artist_name", "artistname", "artist", "artists"):
        val = raw.get(key)
        if isinstance(val, str) and clean_text(val):
            cleaned = clean_text(val)
            if not re.fullmatch(r"[\d,\s;]+", cleaned):
                return cleaned
        elif isinstance(val, list):
            parts = []
            for item in val:
                if isinstance(item, dict):
                    nm = clean_text(item.get("name") or item.get("firstname") or "")
                    last = clean_text(item.get("lastname") or "")
                    full = f"{nm} {last}".strip() if last and last not in nm else nm
                    if full:
                        parts.append(full)
                elif isinstance(item, str):
                    s = clean_text(item)
                    if s and not s.isdigit():
                        parts.append(s)
            if parts:
                return ", ".join(parts)
    return ""


def _extract_coords(raw: dict[str, Any]) -> tuple[float | None, float | None]:
    gp = raw.get("geo_point_2d")
    if isinstance(gp, dict):
        lat = gp.get("lat")
        lon = gp.get("lon")
        if isinstance(lat, (int, float)) and isinstance(lon, (int, float)):
            return round(float(lat), 5), round(float(lon), 5)
    geom = raw.get("geom")
    if isinstance(geom, dict):
        coords = None
        if isinstance(geom.get("geometry"), dict):
            coords = geom["geometry"].get("coordinates")
        elif isinstance(geom.get("coordinates"), list):
            coords = geom.get("coordinates")
        if isinstance(coords, list) and len(coords) >= 2:
            try:
                return round(float(coords[1]), 5), round(float(coords[0]), 5)
            except (TypeError, ValueError):
                pass
    return None, None


def _extract_photo_url(raw: dict[str, Any]) -> str:
    pu = raw.get("photourl")
    if isinstance(pu, dict):
        return clean_text(pu.get("url") or "")
    return clean_text(pu or "")


def normalize_vancouver_record(raw: dict[str, Any]) -> dict[str, Any] | None:
    """Normalize one City of Vancouver Public Art record into a canonical specimen dict."""
    if not isinstance(raw, dict):
        return None
    fields = raw
    if "record" in raw and isinstance(raw["record"], dict) and isinstance(raw["record"].get("fields"), dict):
        fields = raw["record"]["fields"]
    elif "fields" in raw and isinstance(raw["fields"], dict):
        fields = raw["fields"]

    title = clean_text(fields.get("title_of_work") or fields.get("title"))
    desc = clean_text(fields.get("descriptionofwork") or fields.get("description"))
    neighbourhood = clean_text(fields.get("neighbourhood") or fields.get("neighborhood"))
    if not title or not desc or not neighbourhood:
        return None

    year_raw = clean_text(fields.get("yearofinstallation") or fields.get("year"))
    m_yr = YEAR_RE.search(year_raw)
    year = m_yr.group(1) if m_yr else ""

    reg_id = clean_text(fields.get("registryid") or fields.get("id"))
    slug_base = f"{title}-{year}" if year else title
    rec_slug = slugify(slug_base, fallback=f"art-{reg_id or 'item'}")

    source_url = clean_text(fields.get("url") or "")
    if not source_url or not source_url.startswith(("http://", "https://")):
        q = urllib.parse.quote_plus(title)
        source_url = f"{VANCOUVER_PORTAL_URL}?q={q}"

    lat, lon = _extract_coords(fields)
    return {
        "id": reg_id or rec_slug,
        "slug": rec_slug,
        "title": title,
        "artists": _extract_artists(fields),
        "artist_statement": clean_text(fields.get("artistprojectstatement")),
        "description": desc,
        "year": year,
        "art_type": clean_text(fields.get("type") or fields.get("art_type")),
        "material": clean_text(fields.get("primarymaterial") or fields.get("material")),
        "neighbourhood": neighbourhood,
        "site_name": clean_text(fields.get("sitename") or fields.get("site_name")),
        "site_address": clean_text(fields.get("siteaddress") or fields.get("site_address")),
        "location_on_site": clean_text(fields.get("locationonsite") or fields.get("location_on_site")),
        "lat": lat,
        "lon": lon,
        "photo_url": _extract_photo_url(fields),
        "source_url": source_url,
        "licence": "Open Government Licence - Vancouver",
    }


def _record_richness(rec: dict[str, Any]) -> tuple[int, int, str]:
    score = 0
    if rec.get("year"):
        score += 3
    if rec.get("material"):
        score += 2
    if rec.get("art_type"):
        score += 1
    if rec.get("site_address") or rec.get("site_name"):
        score += 2
    if rec.get("artists"):
        score += 2
    if rec.get("artist_statement"):
        score += 2
    if rec.get("lat") is not None and rec.get("lon") is not None:
        score += 1
    desc_len = min(len(rec.get("description") or ""), 800)
    return (score, desc_len, rec.get("title") or "")


def extract_raw_records(payload: Any) -> list[dict[str, Any]]:
    """Extract raw record dicts from OpenDataSoft v2.1, v2.0, or plain JSON list payloads."""
    if isinstance(payload, list):
        return [r for r in payload if isinstance(r, dict)]
    if isinstance(payload, dict):
        for key in ("results", "records", "items"):
            val = payload.get(key)
            if isinstance(val, list):
                return [r for r in val if isinstance(r, dict)]
    return []


def select_diverse_records(raw_records: list[dict[str, Any]], limit: int = 6, min_desc_len: int = 40) -> list[dict[str, Any]]:
    """Filter for rich Vancouver public-art records and maximize neighbourhood diversity."""
    normalized: list[dict[str, Any]] = []
    seen_titles: set[str] = set()
    for raw in raw_records:
        rec = normalize_vancouver_record(raw)
        if not rec:
            continue
        if len(rec["description"]) < min_desc_len:
            continue
        tkey = rec["title"].lower()
        if tkey in seen_titles:
            continue
        seen_titles.add(tkey)
        normalized.append(rec)

    if not normalized:
        return []

    by_nbhd: dict[str, list[dict[str, Any]]] = collections.defaultdict(list)
    for rec in normalized:
        by_nbhd[rec["neighbourhood"]].append(rec)

    for nbhd in by_nbhd:
        by_nbhd[nbhd].sort(key=_record_richness, reverse=True)

    # Order neighbourhoods by their richest artwork so first round picks top diverse neighbourhoods.
    ordered_nbhds = sorted(by_nbhd.keys(), key=lambda n: _record_richness(by_nbhd[n][0]), reverse=True)

    selected: list[dict[str, Any]] = []
    round_idx = 0
    while len(selected) < limit:
        added_this_round = False
        for nbhd in ordered_nbhds:
            bucket = by_nbhd[nbhd]
            if round_idx < len(bucket):
                selected.append(bucket[round_idx])
                added_this_round = True
                if len(selected) >= limit:
                    break
        if not added_this_round:
            break
        round_idx += 1

    # Ensure unique slugs across selected entries.
    used_slugs: set[str] = set()
    for idx, rec in enumerate(selected, start=1):
        rec["specimen_no"] = idx
        base = rec["slug"]
        cand = base
        suffix = 2
        while cand in used_slugs:
            cand = f"{base[:42]}-{suffix}"
            suffix += 1
        rec["slug"] = cand
        used_slugs.add(cand)
    return selected


def fetch_vancouver_records(dataset_url: str, limit: int, input_json: str = "") -> list[dict[str, Any]]:
    """Fetch public-art records from local JSON or City of Vancouver Open Data API."""
    if input_json:
        src = Path(input_json).expanduser().resolve()
        payload = json.loads(src.read_text(encoding="utf-8"))
        raw = extract_raw_records(payload)
        return select_diverse_records(raw, limit=limit)

    raw_all: list[dict[str, Any]] = []
    # Fetch two pages of 100 records with non-null description, title, and neighbourhood.
    page_size = 100
    max_pages = 3 if limit > 12 else 2
    for page in range(max_pages):
        params = urllib.parse.urlencode(
            {
                "limit": page_size,
                "offset": page * page_size,
                "where": "descriptionofwork IS NOT NULL AND title_of_work IS NOT NULL AND neighbourhood IS NOT NULL",
            }
        )
        sep = "&" if "?" in dataset_url else "?"
        url = f"{dataset_url}{sep}{params}"
        req = urllib.request.Request(
            url,
            headers={"User-Agent": "ct-field-guide/1.0", "Accept": "application/json"},
        )
        try:
            with urllib.request.urlopen(req, timeout=30, context=SSL_CTX) as resp:
                data = json.loads(resp.read().decode("utf-8", errors="replace"))
        except urllib.error.HTTPError:
            # Retry without where filter in case an alternate mirror lacks ODSQL support.
            fallback_url = f"{dataset_url}{sep}{urllib.parse.urlencode({'limit': page_size, 'offset': page * page_size})}"
            req2 = urllib.request.Request(
                fallback_url,
                headers={"User-Agent": "ct-field-guide/1.0", "Accept": "application/json"},
            )
            with urllib.request.urlopen(req2, timeout=30, context=SSL_CTX) as resp:
                data = json.loads(resp.read().decode("utf-8", errors="replace"))
        batch = extract_raw_records(data)
        raw_all.extend(batch)
        if len(batch) < page_size:
            break
        if len({r.get("neighbourhood") for r in raw_all if isinstance(r, dict) and r.get("neighbourhood")}) >= max(limit * 2, 12):
            break

    return select_diverse_records(raw_all, limit=limit)


# ---------------------------------------------------------------------------------------------
# Deterministic Fact & Translation Guards
# ---------------------------------------------------------------------------------------------


def _topic_stems(text: str) -> set[str]:
    return {w[:5] for w in _words(text) if w not in TOPIC_STOP and len(w) >= 4}


def guard_entry(entry: dict[str, Any], record: dict[str, Any]) -> str:
    """Deterministic fact guard checking year accuracy, neighbourhood consistency, grounding, and loops."""
    if not isinstance(entry, dict):
        return "entry is not a JSON object"

    headline = clean_text(entry.get("headline"))
    story = clean_text(entry.get("story"))
    why = clean_text(entry.get("why_it_matters"))
    tip = clean_text(entry.get("walking_tip"))
    palette = clean_text(entry.get("palette_note"))
    img_prompt = clean_text(entry.get("image_prompt"))

    if len(headline) < 4:
        return "missing or too-short headline"
    if len(story) < 40:
        return "story too short"
    if len(why) < 20:
        return "why_it_matters too short"
    if len(tip) < 15:
        return "walking_tip too short"
    if not palette:
        return "missing palette_note"
    if len(img_prompt) < 20:
        return "missing or too-short image_prompt"

    if cut_reason(story):
        return f"story {cut_reason(story)}"
    if cut_reason(why):
        return f"why_it_matters {cut_reason(why)}"

    for field_name, field_text in (
        ("headline", headline),
        ("story", story),
        ("why_it_matters", why),
        ("walking_tip", tip),
        ("palette_note", palette),
    ):
        loop = has_repetition_loop(field_text, ngram=5, repeats=3)
        if loop:
            return f"{field_name}: {loop}"

    source_blob = " ".join(
        str(record.get(k) or "")
        for k in (
            "title",
            "artists",
            "artist_statement",
            "description",
            "year",
            "art_type",
            "material",
            "neighbourhood",
            "site_name",
            "site_address",
            "location_on_site",
        )
    )
    authored_blob = " ".join([headline, story, why, tip])

    # Year grounding: any 4-digit year in authored text must match yearofinstallation or appear in source.
    allowed_years = set(YEAR_RE.findall(source_blob))
    if record.get("year"):
        allowed_years.add(str(record["year"]))
    authored_years = set(YEAR_RE.findall(authored_blob))
    bad_years = sorted(authored_years - allowed_years)
    if bad_years:
        expected = record.get("year") or "none"
        return f'year mismatch: authored {", ".join(bad_years)} contradicts source year ({expected})'

    # Neighbourhood contradiction guard: reject naming a different official Vancouver local area
    # unless that name appears in the source record itself.
    rec_nbhd = clean_text(record.get("neighbourhood")).lower()
    src_lower = source_blob.lower()
    auth_lower = authored_blob.lower()
    for nbhd in VANCOUVER_NEIGHBOURHOODS:
        nl = nbhd.lower()
        if nl == rec_nbhd or nl in src_lower:
            continue
        if re.search(rf"\b{re.escape(nl)}\b", auth_lower):
            return f'neighbourhood contradiction: named "{nbhd}" instead of "{record.get("neighbourhood")}"'

    # Grounding check: ensure authored entry shares title or key terms with the source record.
    title_words = [w for w in _words(record.get("title") or "") if len(w) >= 4]
    src_stems = _topic_stems(source_blob)
    auth_stems = _topic_stems(f"{headline} {story} {why}")
    title_hit = any(w in auth_lower for w in title_words)
    if src_stems and auth_stems and not title_hit and len(src_stems & auth_stems) < 2:
        return "authored entry shares fewer than 2 topic terms with the source record"

    return ""


def guard_translation(lang: str, tr: dict[str, Any], source_entry: dict[str, Any], record: dict[str, Any]) -> str:
    """Deterministic script, year, and repetition guard for one field-guide translation."""
    if not isinstance(tr, dict):
        return "translation is not a JSON object"
    headline = clean_text(tr.get("headline"))
    story = clean_text(tr.get("story"))
    tip = clean_text(tr.get("walking_tip"))
    if not headline or len(story) < 15 or not tip:
        return "missing headline, story, or walking_tip"
    if cut_reason(story):
        return f"translated story {cut_reason(story)}"

    full_tr = f"{headline} {story} {tip}"
    loop = has_repetition_loop(full_tr, ngram=5, repeats=3)
    if loop:
        return loop

    for ch in full_tr:
        if unicodedata.category(ch) == "Cn":
            return f"unassigned Unicode code point U+{ord(ch):04X}"

    want_script = LANGUAGE_SCRIPT.get(lang)
    if want_script:
        letters = [ch for ch in full_tr if ch.isalpha()]
        if not letters:
            return "missing alphabetic characters"
        in_script = sum(1 for ch in letters if want_script in unicodedata.name(ch, ""))
        if in_script / len(letters) < 0.55:
            return f"fewer than 55% {want_script} letters ({in_script}/{len(letters)})"
    if lang == "zh-Hant":
        bad_simp = [c for c in full_tr if c in SIMPLIFIED_ONLY]
        if bad_simp:
            return f'Simplified Chinese character "{bad_simp[0]}" in zh-Hant'
        bad_cant = [c for c in full_tr if c in CANTONESE]
        if bad_cant:
            return f'written Cantonese character "{bad_cant[0]}" in zh-Hant'

    # Ensure translation introduces zero ungrounded 4-digit years.
    allowed_years = set(YEAR_RE.findall(
        " ".join(
            str(x or "")
            for x in (
                record.get("year"),
                record.get("description"),
                source_entry.get("headline"),
                source_entry.get("story"),
                source_entry.get("walking_tip"),
            )
        )
    ))
    tr_years = set(YEAR_RE.findall(full_tr))
    extra_years = sorted(tr_years - allowed_years)
    if extra_years:
        return f'ungrounded year(s) in translation: {", ".join(extra_years)}'
    return ""


# ---------------------------------------------------------------------------------------------
# CommunityTokens.org Distributed Pool Client
# ---------------------------------------------------------------------------------------------


class Pool:
    """Thread-safe multimodal client for CommunityTokens.org with box rotation and tracking."""

    def __init__(
        self,
        base_url: str,
        boxes_url: str,
        api_key: str,
        chat_model: str = "auto",
        exclude: list[str] | None = None,
        timeout: int = 180,
        retries: int = 2,
        backoff: float = 2.0,
    ) -> None:
        self.base_url = base_url.rstrip("/")
        self.boxes_url = boxes_url.rstrip("/")
        self.key = api_key
        self.chat_model = chat_model
        self.timeout = timeout
        self.retries = retries
        self.backoff = backoff
        self.lock = threading.Lock()
        self.calls: list[dict[str, Any]] = []
        self.exclude = {b.strip().lower() for b in (exclude or []) if b.strip()}
        self.stateful: set[str] = set()
        self.in_flight: collections.Counter[str] = collections.Counter()
        self.failing: collections.Counter[str] = collections.Counter()
        self.thinking_stuck: collections.Counter[str] = collections.Counter()
        self._turn = 0

        self.box_info: dict[str, dict[str, Any]] = {}
        self.chat_boxes: dict[str, list[str]] = {}
        self.image_boxes: dict[str, list[str]] = {}

    def _headers(self, extra: dict[str, str] | None = None) -> dict[str, str]:
        h = {
            "Authorization": f"Bearer {self.key}",
            "User-Agent": "ct-field-guide/1.0",
            "Accept": "application/json",
        }
        if extra:
            h.update(extra)
        return h

    def box_route(self, box: str) -> tuple[str, dict[str, str]] | None:
        """Route to a named box via <box>.gateway.<domain> or X-CT-Box on localhost/IP."""
        u = urllib.parse.urlsplit(self.base_url)
        host = (u.hostname or "").lower()
        if host.startswith("gateway."):
            netloc = f"{box}.{host}" + (f":{u.port}" if u.port else "")
            return urllib.parse.urlunsplit((u.scheme, netloc, u.path, "", "")), {}
        if host == "localhost" or re.fullmatch(r"[\d.]+|\[?[0-9a-f:]+\]?", host):
            return self.base_url, {"X-CT-Box": box}
        return None

    def probe(self) -> dict[str, Any]:
        """Discover online chat and image boxes from /api/boxes (with /v1/models fallback)."""
        raw_boxes: list[dict[str, Any]] = []
        if self.boxes_url:
            try:
                req = urllib.request.Request(self.boxes_url, headers={"User-Agent": "ct-field-guide/1.0"})
                with urllib.request.urlopen(req, timeout=20, context=SSL_CTX) as resp:
                    parsed = json.loads(resp.read().decode("utf-8", errors="replace"))
                    if isinstance(parsed, list):
                        raw_boxes = [b for b in parsed if isinstance(b, dict)]
            except Exception as err:
                warn(f"[pool] could not read {self.boxes_url} ({redact_key(str(err), self.key)})")

        models_nodes: list[dict[str, Any]] = []
        if not raw_boxes:
            try:
                req = urllib.request.Request(self.base_url + "/models", headers=self._headers())
                with urllib.request.urlopen(req, timeout=20, context=SSL_CTX) as resp:
                    listing = json.loads(resp.read().decode("utf-8", errors="replace"))
                models_nodes = [n for n in (listing.get("nodes") or []) if isinstance(n, dict) and n.get("name")]
            except Exception as err:
                warn(f"[pool] could not read {self.base_url}/models ({redact_key(str(err), self.key)})")

        source_list = raw_boxes if raw_boxes else models_nodes
        for b in source_list:
            name = str(b.get("name") or "").strip()
            if not name:
                continue
            status = str(b.get("status") or "online").lower()
            if status != "online":
                continue
            if b.get("node_kind", "dedicated") != "dedicated":
                continue
            caps = [str(c).lower() for c in (b.get("capabilities") or [])]
            models_raw = b.get("models") or []
            model_names = [
                str(m.get("name") if isinstance(m, dict) else m).strip()
                for m in models_raw
                if (m.get("name") if isinstance(m, dict) else m)
            ]
            self.box_info[name] = {
                "name": name,
                "display_name": str(b.get("display_name") or name),
                "capabilities": caps,
                "models": model_names,
                "slots": int(b.get("slots") or 1),
            }
            if name.lower() in self.exclude:
                continue

            chat_ms = [m for m in model_names if not NON_CHAT_RE.search(m)]
            if self.chat_model != "auto":
                chat_ms = [m for m in chat_ms if m == self.chat_model]
            if chat_ms and (not caps or "chat" in caps):
                self.chat_boxes[name] = chat_ms

            img_ms = [m for m in model_names if IMAGE_MODEL_RE.search(m)]
            if img_ms or ("images" in caps and not chat_ms and model_names):
                self.image_boxes[name] = img_ms or model_names[:1]

        snapshot = {
            "probed_at": now_iso(),
            "chat_boxes": dict(sorted(self.chat_boxes.items())),
            "image_boxes": dict(sorted(self.image_boxes.items())),
        }
        log(f"[pool] online boxes: chat={sorted(self.chat_boxes)} images={sorted(self.image_boxes)}")
        return snapshot

    def pick_chat_box(self, avoid: set[str] | frozenset[str] = frozenset()) -> str | None:
        if self.box_route("box") is None:
            return None
        with self.lock:
            boxes = sorted(b for b in self.chat_boxes if b.lower() not in self.exclude and b not in self.stateful)
            healthy = [b for b in boxes if self.failing[b] < 2 and self.thinking_stuck[b] < 2]
            preferred = [b for b in healthy if b not in avoid] or [b for b in boxes if b not in avoid]
            if not preferred:
                return None
            self._turn += 1
            turn = self._turn
            return min(preferred, key=lambda b: (self.in_flight[b], (preferred.index(b) - turn) % len(preferred)))

    def pick_image_box(self, avoid: set[str] | frozenset[str] = frozenset()) -> str | None:
        with self.lock:
            boxes = sorted(b for b in self.image_boxes if b.lower() not in self.exclude)
            healthy = [b for b in boxes if self.failing[b] < 2]
            preferred = [b for b in healthy if b not in avoid] or [b for b in boxes if b not in avoid]
            if not preferred:
                return None
            self._turn += 1
            return preferred[self._turn % len(preferred)]

    def flag_stateful(self, box: str, reason: str) -> None:
        with self.lock:
            is_new = box not in self.stateful
            self.stateful.add(box)
        if is_new:
            warn(f"[pool] box {box} flagged stateful ({reason}); excluded from remaining chat calls")

    def _record(self, rec: dict[str, Any]) -> None:
        with self.lock:
            self.calls.append(rec)

    def _failed(self, stage: str, error: str, box: str = "", model: str = "") -> dict[str, Any]:
        rec = {
            "stage": stage,
            "ok": False,
            "node": box,
            "model": model or self.chat_model,
            "latency_s": 0.0,
            "prompt_tokens": None,
            "completion_tokens": None,
            "error": redact_key(error, self.key)[:300],
        }
        self._record(rec)
        return {**rec, "text": ""}

    def _request(
        self,
        method: str,
        url: str,
        body: bytes | None,
        headers: dict[str, str],
        timeout: int | None = None,
    ) -> tuple[bytes, dict[str, str], float]:
        last = ""
        eff_timeout = timeout or self.timeout
        for attempt in range(self.retries + 1):
            req = urllib.request.Request(url, data=body, headers=headers, method=method)
            t0 = time.perf_counter()
            try:
                with urllib.request.urlopen(req, timeout=eff_timeout, context=SSL_CTX) as resp:
                    data = resp.read()
                    return data, {k.lower(): v for k, v in resp.headers.items()}, time.perf_counter() - t0
            except urllib.error.HTTPError as e:
                try:
                    detail = e.read().decode("utf-8", errors="replace").strip()[:300]
                except (http.client.HTTPException, OSError):
                    detail = ""
                last = f"HTTP {e.code}: {redact_key(detail, self.key)}"
                if e.code not in (429, 500, 502, 503, 504) or attempt == self.retries:
                    raise RuntimeError(last) from e
                wait = e.headers.get("Retry-After") if e.headers else None
                time.sleep(float(wait) if wait and wait.isdigit() else self.backoff * (attempt + 1))
            except (http.client.HTTPException, OSError) as e:
                last = redact_key(f"{type(e).__name__}: {e}", self.key)
                if attempt == self.retries:
                    raise RuntimeError(last) from e
                time.sleep(self.backoff * (attempt + 1))
        raise RuntimeError(last)

    def chat(
        self,
        stage: str,
        messages: list[dict[str, str]],
        max_tokens: int,
        box: str | None = None,
        avoid: frozenset[str] = frozenset(),
        temperature: float = 0.25,
    ) -> dict[str, Any]:
        """Run a chat completion with box pinning, thinking-off retry, and failure rotation."""
        tried: set[str] = set(avoid)
        res: dict[str, Any] = {}
        for _ in range(2):
            target = box or self.pick_chat_box(frozenset(tried))
            if target is None and self.chat_boxes:
                return self._failed(stage, NO_BOX)
            res = self._chat_once(stage, messages, max_tokens, box=target, temperature=temperature)
            node = str(res.get("node") or "")
            if res.get("error") == SPENT and node not in ("", "unknown") and self.box_route(node) is not None:
                log(f"[{stage}] box {node}: {SPENT}; retrying with enable_thinking=false")
                res = self._chat_once(stage, messages, max_tokens, box=node, thinking_off=True, temperature=temperature)
                if res.get("error") == SPENT:
                    with self.lock:
                        self.thinking_stuck[node] += 1
                elif res.get("ok"):
                    with self.lock:
                        self.thinking_stuck[node] = 0
            elif res.get("ok") and node:
                with self.lock:
                    self.thinking_stuck[node] = 0

            failed_transport = not res.get("ok") and float(res.get("latency_s") or 0.0) == 0.0
            stuck_spent = res.get("error") == SPENT
            if not str(res.get("error") or "").startswith(STATEFUL) and not failed_transport and not stuck_spent:
                return res
            if node:
                tried.add(node)
            if target:
                tried.add(target)
            box = None
        return res

    def _chat_once(
        self,
        stage: str,
        messages: list[dict[str, str]],
        max_tokens: int,
        box: str | None = None,
        thinking_off: bool = False,
        temperature: float = 0.25,
    ) -> dict[str, Any]:
        url, extra, model = self.base_url, {}, self.chat_model
        body_fields: dict[str, Any] = {
            "model": model,
            "messages": messages,
            "max_tokens": max_tokens,
            "temperature": temperature,
            "stream": False,
        }
        if box:
            route = self.box_route(box)
            if route is None:
                return self._failed(stage, f"gateway cannot route directly to box {box}", box)
            url, extra = route
            if self.chat_model == "auto":
                body_fields["model"] = model = (self.chat_boxes.get(box) or ["auto"])[0]
            if thinking_off:
                body_fields.update(THINKING_OFF)
        payload = json.dumps(body_fields).encode("utf-8")
        headers = self._headers({"Content-Type": "application/json", **extra})
        with self.lock:
            self.in_flight[box or ""] += 1
        try:
            raw, hdrs, elapsed = self._request("POST", url + "/chat/completions", payload, headers)
        except Exception as err:
            with self.lock:
                self.failing[box or ""] += 1
            return self._failed(stage, str(err), box or "", model)
        finally:
            with self.lock:
                self.in_flight[box or ""] -= 1
        with self.lock:
            self.failing[box or ""] = 0

        body = load_json_reply(raw)
        attr = body.get("communitytokens") if isinstance(body.get("communitytokens"), dict) else {}
        usage = body.get("usage") if isinstance(body.get("usage"), dict) else {}
        choices = body.get("choices") or []
        choice = choices[0] if choices and isinstance(choices[0], dict) else {}
        msg = choice.get("message") if isinstance(choice.get("message"), dict) else {}
        text = str(msg.get("content") or "")
        node = str(attr.get("node") or hdrs.get("x-ct-box") or box or "unknown")
        prompt = usage.get("prompt_tokens") if isinstance(usage.get("prompt_tokens"), int) else None
        completion = usage.get("completion_tokens") if isinstance(usage.get("completion_tokens"), int) else None
        capped = choice.get("finish_reason") == "length" or (completion is not None and completion >= max_tokens)
        estimate = request_tokens(messages)
        error = ""
        if node.lower() in self.exclude:
            error = f"box {node} excluded"
        elif node in self.stateful:
            error = f"{STATEFUL}: box {node}"
        elif prompt is not None and prompt > STATEFUL_RATIO * estimate and prompt - estimate > 128:
            error = f"{STATEFUL}: box {node} counted {prompt:,} prompt tokens for ~{estimate:,} estimated"
            if node not in ("", "unknown"):
                self.flag_stateful(node, error)
        if not error and capped:
            error = CUT if plain_text(text) else SPENT

        rec = {
            "stage": stage,
            "ok": not error,
            "node": node,
            "model": str(attr.get("model") or hdrs.get("x-ct-model") or body.get("model") or model),
            "latency_s": round(elapsed, 3),
            "prompt_tokens": prompt,
            "completion_tokens": completion,
            "error": error,
        }
        self._record(rec)
        return {**rec, "text": text if error in ("", CUT) else ""}

    def generate_image(
        self,
        prompt: str,
        model: str = "",
        size: str = "1024x1024",
        steps: int = 8,
        box: str | None = None,
    ) -> tuple[dict[str, Any], bytes, str]:
        target_box = box or self.pick_image_box()
        if not target_box:
            rec = self._failed("image", "image box unavailable", "", model or "image")
            return rec, b"", ""
        use_model = model or (self.image_boxes.get(target_box) or ["z-image-turbo"])[0]
        url, extra = self.box_route(target_box) or (self.base_url, {})
        payload = json.dumps(
            {"model": use_model, "prompt": prompt, "n": 1, "size": size, "steps": steps, "response_format": "b64_json"}
        ).encode("utf-8")
        headers = self._headers({"Content-Type": "application/json", **extra})
        try:
            raw, hdrs, elapsed = self._request("POST", url + "/images/generations", payload, headers, timeout=300)
        except Exception as err:
            with self.lock:
                self.failing[target_box] += 1
            return self._failed("image", str(err), target_box, use_model), b"", ""
        with self.lock:
            self.failing[target_box] = 0

        ct = hdrs.get("content-type", "")
        img_bytes = b""
        mime = "image/png"
        attr: dict[str, Any] = {}
        if ct.startswith("image/"):
            img_bytes = raw
            mime = ct.split(";")[0].strip()
        else:
            data = load_json_reply(raw)
            attr = data.get("communitytokens") if isinstance(data.get("communitytokens"), dict) else {}
            items = data.get("data") or []
            if items and isinstance(items[0], dict):
                b64 = items[0].get("b64_json")
                if isinstance(b64, str) and b64:
                    img_bytes = base64.b64decode(b64)
                    mime = "image/jpeg" if img_bytes[:2] == b"\xff\xd8" else "image/png"
        if not img_bytes:
            return self._failed("image", "image response contained empty image bytes", target_box, use_model), b"", ""

        node = str(attr.get("node") or hdrs.get("x-ct-box") or target_box)
        rec = {
            "stage": "image",
            "ok": True,
            "node": node,
            "model": str(attr.get("model") or hdrs.get("x-ct-model") or use_model),
            "latency_s": round(elapsed, 3),
            "prompt_tokens": None,
            "completion_tokens": None,
            "media_kind": "image",
            "media_qty": 1,
            "error": "",
        }
        self._record(rec)
        return rec, img_bytes, mime


def compress_plate_to_data_uri(raw: bytes, max_kb: int = 85) -> tuple[str, int]:
    """Compress raw image bytes to a data URI <= max_kb (via Pillow, ffmpeg fallback, or raw)."""
    max_bytes = max(16, max_kb) * 1024
    if HAS_PIL and Image is not None:
        try:
            im = Image.open(io.BytesIO(raw)).convert("RGB")
            best = b""
            for max_dim in (768, 640, 512, 420):
                working = im.copy()
                if max(working.size) > max_dim:
                    working.thumbnail((max_dim, max_dim))
                for quality in (82, 74, 66, 58, 48):
                    buf = io.BytesIO()
                    working.save(buf, format="JPEG", quality=quality, optimize=True)
                    out = buf.getvalue()
                    best = out
                    if len(out) <= max_bytes:
                        return "data:image/jpeg;base64," + base64.b64encode(out).decode("ascii"), len(out)
            if best:
                return "data:image/jpeg;base64," + base64.b64encode(best).decode("ascii"), len(best)
        except Exception:
            pass

    ffmpeg = shutil.which("ffmpeg")
    if ffmpeg:
        try:
            with tempfile.TemporaryDirectory(prefix="ct-plate-") as td:
                src = Path(td) / "in.img"
                dst = Path(td) / "out.jpg"
                src.write_bytes(raw)
                subprocess.run(
                    [
                        ffmpeg,
                        "-hide_banner",
                        "-loglevel",
                        "error",
                        "-y",
                        "-i",
                        str(src),
                        "-vf",
                        "scale='min(640,iw)':'min(640,ih)':force_original_aspect_ratio=decrease",
                        "-q:v",
                        "6",
                        str(dst),
                    ],
                    check=True,
                )
                out = dst.read_bytes()
                return "data:image/jpeg;base64," + base64.b64encode(out).decode("ascii"), len(out)
        except Exception:
            pass

    mime = "image/jpeg" if raw[:2] == b"\xff\xd8" else "image/png"
    return f"data:{mime};base64," + base64.b64encode(raw).decode("ascii"), len(raw)


# ---------------------------------------------------------------------------------------------
# Prompts & Pipeline Stages (Author, Verify, Translate, Image)
# ---------------------------------------------------------------------------------------------

AUTHOR_SYSTEM = (
    "FIELD-GUIDE AUTHOR. You are a Pacific Northwest cultural naturalist writing a concise illustrated "
    "field-guide plate for a City of Vancouver public artwork. Ground every single fact, year, artist, "
    "material, site, and neighbourhood strictly in the provided City of Vancouver Open Data record. "
    "Do not invent dates, years, dimensions, or neighbourhood names absent from the source record. "
    "Use Canadian spelling (neighbourhood, colour, centre). Avoid em dashes. "
    "Reply with JSON ONLY matching this exact schema:\n"
    '{"headline": "crisp 4-9 word editorial plate title", '
    '"story": "exactly 2 vivid sentences grounded in the source record describing the work and setting.", '
    '"why_it_matters": "1-2 sentences explaining the civic or artistic context grounded in the record.", '
    '"walking_tip": "1 practical sentence telling a walker how to spot or view the work at its site.", '
    '"palette_note": "short 6-14 word note on materials and colours from the record.", '
    '"image_prompt": "vivid 1-2 sentence subject brief for a vintage Pacific Northwest woodblock field-guide '
    'plate depicting the artwork and surrounding neighbourhood architecture or coastal trees, strictly zero text"}'
)

VERIFY_SYSTEM = (
    "FIELD-GUIDE PEER VERIFIER. You are an independent fact checker on a separate community computer. "
    "Compare the AUTHORED FIELD-GUIDE ENTRY against the CITY OF VANCOUVER SOURCE RECORD. "
    "Verify three things: (1) any installation year or historical date matches the source record, "
    "(2) the neighbourhood, site, and materials are accurate and uncontradicted, and "
    "(3) the story stays faithful to the source record without invented claims. "
    "Use verdict 'verified' if accurate, 'revised' if a small correction fixes an inaccuracy (supplying "
    "corrected story/why_it_matters/walking_tip), or 'held' if the draft has major unsupported claims. "
    "Reply with JSON ONLY:\n"
    '{"verdict": "verified" | "revised" | "held", '
    '"note": "1 concise sentence explaining your verification decision", '
    '"revised_story": "optional corrected 2-sentence story if verdict is revised", '
    '"revised_why_it_matters": "optional corrected why_it_matters if verdict is revised", '
    '"revised_walking_tip": "optional corrected walking_tip if verdict is revised"}'
)

TRANSLATE_SYSTEM_TMPL = (
    "FIELD-GUIDE TRANSLATOR. Translate this verified Vancouver public art field-guide entry into {lang_name}. "
    "Keep the tone warm, concise, and faithful to the English entry. Keep all years and place names accurate "
    "without adding unstated dates. {extra_rule}"
    'Reply with JSON ONLY: {{"headline": "translated headline", '
    '"story": "translated 2-sentence story ending in full punctuation", '
    '"walking_tip": "translated 1-sentence walking tip"}}'
)


def _record_prompt_block(record: dict[str, Any]) -> str:
    lines = [
        f"TITLE: {record.get('title')}",
        f"NEIGHBOURHOOD: {record.get('neighbourhood')}",
        f"YEAR OF INSTALLATION: {record.get('year') or 'Not listed'}",
        f"ARTIST(S): {record.get('artists') or 'Not listed'}",
        f"TYPE: {record.get('art_type') or 'Public Art'}",
        f"PRIMARY MATERIAL: {record.get('material') or 'Not listed'}",
        f"SITE NAME: {record.get('site_name') or 'Not listed'}",
        f"SITE ADDRESS: {record.get('site_address') or 'Not listed'}",
        f"LOCATION ON SITE: {record.get('location_on_site') or 'Not listed'}",
        f"DESCRIPTION OF WORK: {record.get('description')}",
    ]
    if record.get("artist_statement"):
        lines.append(f"ARTIST STATEMENT: {record['artist_statement'][:1200]}")
    return "\n".join(lines)


def author_specimen(pool: Pool, item: dict[str, Any], max_tokens: int = 800) -> dict[str, Any]:
    """Stage 2: Author one field-guide specimen entry on an online chat box with 1 retry on code-guard fail."""
    record = item["record"]
    tried: set[str] = set()
    critique = ""
    last_err = ""
    for attempt in range(1, 3):
        box = pool.pick_chat_box(frozenset(tried))
        user_msg = _record_prompt_block(record)
        if critique:
            user_msg += f"\n\nPREVIOUS DRAFT FAILED FACT GUARD: {critique}\nFix the draft strictly using the record."
        res = pool.chat(
            "author",
            [{"role": "system", "content": AUTHOR_SYSTEM}, {"role": "user", "content": user_msg}],
            max_tokens=max_tokens,
            box=box,
            avoid=frozenset(tried),
        )
        node = str(res.get("node") or box or "unknown")
        if node:
            tried.add(node)
        parsed = parse_json_object(res.get("text") or "") if res.get("ok") else {}
        err = res.get("error") or ("" if parsed else "invalid or empty JSON") or guard_entry(parsed, record)
        if not err:
            item["authored"] = {
                "headline": clean_text(parsed.get("headline")),
                "story": clean_text(parsed.get("story")),
                "why_it_matters": clean_text(parsed.get("why_it_matters")),
                "walking_tip": clean_text(parsed.get("walking_tip")),
                "palette_note": clean_text(parsed.get("palette_note")),
                "image_prompt": clean_text(parsed.get("image_prompt")),
            }
            item["author_box"] = node
            item["author_model"] = str(res.get("model") or "")
            item["author_latency_s"] = res.get("latency_s")
            item["author_tokens"] = {
                "prompt": res.get("prompt_tokens"),
                "completion": res.get("completion_tokens"),
            }
            item["author_error"] = ""
            log(f"[author] #{record['specimen_no']} {record['title']} -> {node} ({res.get('latency_s')}s)")
            return item
        critique = err
        last_err = err
        log(f"[author] #{record['specimen_no']} attempt {attempt} on {node} rejected: {err}")

    item["authored"] = {}
    item["author_error"] = last_err
    item["verdict"] = "held"
    item["verification_note"] = f"Authoring guard failed: {last_err}"
    return item


def verify_specimen(pool: Pool, item: dict[str, Any]) -> dict[str, Any]:
    """Stage 3: Deterministic fact guard plus cross-box peer verification on a distinct chat box."""
    record = item["record"]
    authored = item.get("authored") or {}
    if not authored:
        item["verdict"] = "held"
        item["verification_note"] = item.get("author_error") or "Authoring step produced empty entry."
        return item

    guard_err = guard_entry(authored, record)
    if guard_err:
        item["verdict"] = "held"
        item["verification_mode"] = "code-guard"
        item["cross_box"] = False
        item["verification_note"] = f"Fact guard failed: {guard_err}"
        return item

    author_box = str(item.get("author_box") or "")
    peer_box = pool.pick_chat_box({author_box}) if author_box else pool.pick_chat_box()
    if peer_box is None:
        peer_box = author_box or pool.pick_chat_box()

    verify_user = (
        "CITY OF VANCOUVER SOURCE RECORD:\n"
        + _record_prompt_block(record)
        + "\n\nAUTHORED FIELD-GUIDE ENTRY:\n"
        + json.dumps(authored, ensure_ascii=False, indent=2)
    )
    res = pool.chat(
        "verify",
        [{"role": "system", "content": VERIFY_SYSTEM}, {"role": "user", "content": verify_user}],
        max_tokens=550,
        box=peer_box,
        temperature=0.1,
    )
    vnode = str(res.get("node") or peer_box or "unknown")
    is_cross = bool(vnode and author_box and vnode != author_box and vnode != "unknown")
    vobj = parse_json_object(res.get("text") or "") if res.get("ok") else {}
    verdict = str(vobj.get("verdict") or "").strip().lower()
    note = clean_text(vobj.get("note") or res.get("error") or "")

    if verdict not in ("verified", "revised", "held"):
        verdict = "held"
        note = note or "Verifier returned invalid rubric JSON."

    if verdict == "revised":
        candidate = dict(authored)
        for src_k, dst_k in (
            ("revised_story", "story"),
            ("revised_why_it_matters", "why_it_matters"),
            ("revised_walking_tip", "walking_tip"),
        ):
            val = clean_text(vobj.get(src_k))
            if val:
                candidate[dst_k] = val
        rev_err = guard_entry(candidate, record)
        if rev_err:
            verdict = "held"
            note = f"Revision failed fact guard: {rev_err}"
        else:
            item["authored"] = candidate

    item["verifier_box"] = vnode
    item["verifier_model"] = str(res.get("model") or "")
    item["verifier_latency_s"] = res.get("latency_s")
    item["cross_box"] = is_cross
    item["verification_mode"] = "cross-box" if is_cross else "same-box"
    item["verdict"] = verdict
    item["verification_note"] = note or "Peer verification completed."
    log(
        f"[verify] #{record['specimen_no']} {record['title']} -> {vnode} "
        f"({item['verification_mode']}, {verdict})"
    )
    return item


def translate_specimen(pool: Pool, item: dict[str, Any], lang: str) -> dict[str, Any]:
    """Stage 4: Translate one verified entry into one BC community language."""
    authored = item.get("authored") or {}
    record = item["record"]
    lang_name = LANGUAGE_LABELS.get(lang, lang)
    extra_rule = ""
    if lang == "zh-Hant":
        extra_rule = "Use standard written Traditional Chinese only, avoiding Simplified Chinese and written Cantonese. "
    elif lang == "pa":
        extra_rule = "Use Gurmukhi script only. "
    elif lang == "fr":
        extra_rule = "Use clear Canadian French. "

    sys_prompt = TRANSLATE_SYSTEM_TMPL.format(lang_name=lang_name, extra_rule=extra_rule)
    en_payload = {
        "headline": authored.get("headline", ""),
        "story": authored.get("story", ""),
        "walking_tip": authored.get("walking_tip", ""),
    }
    tried: set[str] = set()
    last_err = ""
    for _ in range(2):
        box = pool.pick_chat_box(frozenset(tried))
        res = pool.chat(
            "translate",
            [{"role": "system", "content": sys_prompt}, {"role": "user", "content": json.dumps(en_payload, ensure_ascii=False)}],
            max_tokens=600,
            box=box,
            avoid=frozenset(tried),
            temperature=0.2,
        )
        node = str(res.get("node") or box or "unknown")
        if node:
            tried.add(node)
        parsed = parse_json_object(res.get("text") or "") if res.get("ok") else {}
        err = res.get("error") or ("" if parsed else "invalid JSON") or guard_translation(lang, parsed, authored, record)
        if not err:
            return {
                "lang": lang,
                "lang_label": lang_name,
                "status": "ok",
                "headline": clean_text(parsed.get("headline")),
                "story": clean_text(parsed.get("story")),
                "walking_tip": clean_text(parsed.get("walking_tip")),
                "translator_box": node,
                "translator_model": str(res.get("model") or ""),
                "latency_s": res.get("latency_s"),
            }
        last_err = err

    return {
        "lang": lang,
        "lang_label": lang_name,
        "status": "held",
        "error": last_err[:240],
    }


def illustrate_specimen(
    pool: Pool,
    item: dict[str, Any],
    media_dir: Path,
    image_model: str,
    image_size: str,
    image_steps: int,
    max_plate_kb: int,
) -> dict[str, Any]:
    """Stage 5: Generate and compress a Pacific Northwest woodblock illustration plate."""
    record = item["record"]
    authored = item.get("authored") or {}
    subject = clean_text(authored.get("image_prompt") or f"{record['title']} in {record['neighbourhood']}, Vancouver")
    full_prompt = f"{subject}. {WOODBLOCK_STYLE}"

    if not pool.image_boxes:
        item["image"] = {"status": "typographic_fallback", "reason": "image box offline", "prompt": full_prompt}
        return item

    rec, img_bytes, mime = pool.generate_image(
        full_prompt,
        model=image_model,
        size=image_size,
        steps=image_steps,
    )
    if rec.get("ok") and img_bytes:
        media_dir.mkdir(parents=True, exist_ok=True)
        ext = ".jpg" if "jpeg" in mime else ".png"
        out_path = media_dir / f"plate-{record['specimen_no']:02d}-{record['slug']}{ext}"
        out_path.write_bytes(img_bytes)
        data_uri, comp_bytes = compress_plate_to_data_uri(img_bytes, max_kb=max_plate_kb)
        item["image"] = {
            "status": "ok",
            "node": rec["node"],
            "model": rec["model"],
            "latency_s": rec["latency_s"],
            "file": str(out_path),
            "sha256": sha256_bytes(img_bytes),
            "compressed_bytes": comp_bytes,
            "data_uri": data_uri,
            "prompt": full_prompt,
        }
        log(
            f"[image] #{record['specimen_no']} {record['title']} -> {rec['node']} "
            f"({rec['latency_s']}s, {comp_bytes // 1024} KB embedded)"
        )
    else:
        item["image"] = {
            "status": "typographic_fallback",
            "reason": rec.get("error") or "image generation failed",
            "prompt": full_prompt,
        }
    return item


# ---------------------------------------------------------------------------------------------
# Measured Telemetry & Showcase Payload Builder
# ---------------------------------------------------------------------------------------------


def compute_run_metrics(state: dict[str, Any]) -> dict[str, Any]:
    """Aggregate strictly measured compute, token, box, and verification metrics."""
    items = state.get("items") or []
    calls = state.get("calls") or []
    ok_calls = [c for c in calls if c.get("ok")]

    compute_s = round(sum(float(c.get("latency_s") or 0.0) for c in ok_calls), 2)
    wall_raw = state.get("wall_seconds")
    wall_s = round(float(wall_raw), 2) if isinstance(wall_raw, (int, float)) and float(wall_raw) > 0 else None
    speedup = round(compute_s / wall_s, 2) if (wall_s and compute_s > 0) else None

    tok_vals = [
        c[k] for c in ok_calls for k in ("prompt_tokens", "completion_tokens") if isinstance(c.get(k), int)
    ]
    total_tokens = sum(tok_vals) if tok_vals else None

    verified_count = sum(1 for it in items if it.get("verdict") in ("verified", "revised"))
    cross_box_count = sum(1 for it in items if it.get("verdict") in ("verified", "revised") and it.get("cross_box"))
    illustrated_count = sum(1 for it in items if (it.get("image") or {}).get("status") == "ok")

    boxes: dict[str, dict[str, Any]] = {}
    for c in ok_calls:
        b = str(c.get("node") or "").strip()
        if not b or b == "unknown":
            continue
        slot = boxes.setdefault(b, {"box": b, "models": set(), "roles": set(), "calls": 0, "compute_s": 0.0})
        if c.get("model"):
            slot["models"].add(str(c["model"]))
        if c.get("stage"):
            slot["roles"].add(str(c["stage"]))
        slot["calls"] += 1
        slot["compute_s"] += float(c.get("latency_s") or 0.0)

    box_rows = [
        {
            "box": s["box"],
            "models": sorted(s["models"]),
            "roles": sorted(s["roles"]),
            "calls": s["calls"],
            "compute_s": round(s["compute_s"], 2),
        }
        for s in sorted(boxes.values(), key=lambda x: (-x["calls"], x["box"]))
    ]
    neighbourhoods = sorted({(it.get("record") or {}).get("neighbourhood") or "" for it in items} - {""})

    return {
        "item_count": len(items),
        "verified_count": verified_count,
        "cross_box_count": cross_box_count,
        "illustrated_count": illustrated_count,
        "neighbourhood_count": len(neighbourhoods),
        "box_count": len(box_rows),
        "boxes": box_rows,
        "wall_s": wall_s,
        "compute_s": compute_s if compute_s > 0 else None,
        "speedup": speedup,
        "total_tokens": total_tokens,
    }


def build_showcase_payload(state: dict[str, Any], html_text: str, slug: str) -> dict[str, Any]:
    """Build JSON payload matching internal/gateway/showcase.go POST /api/showcase."""
    clean_slug = slug.strip().lower()
    if not valid_showcase_slug(clean_slug):
        raise ValueError(f"invalid showcase slug {clean_slug!r}: must be 3-40 lowercase letters, digits, or hyphens")

    metrics = compute_run_metrics(state)
    nodes: list[dict[str, str]] = []
    code_box = ""
    code_model = ""
    image_box = ""
    image_model = ""

    for row in metrics["boxes"]:
        b = row["box"].lower()
        if not valid_box_name(b):
            continue
        model = (row["models"][0] if row["models"] else "")[:MAX_SHOWCASE_MODEL]
        role = ",".join(row["roles"][:2])[:MAX_SHOWCASE_ROLE]
        nodes.append({"box": b, "model": model, "role": role})
        if not code_box and any(r in ("author", "verify", "translate") for r in row["roles"]):
            code_box = b
            code_model = model
        if not image_box and "image" in row["roles"]:
            image_box = b
            image_model = model
        if len(nodes) >= MAX_SHOWCASE_NODES:
            break

    title = "FieldGuide.exe: Pacific Northwest Illustrated Public Art Guide"[:MAX_SHOWCASE_TITLE]
    summary = (
        f"Illustrated Vancouver public art field guide across {metrics['neighbourhood_count']} neighbourhoods: "
        f"{metrics['verified_count']}/{metrics['item_count']} peer-verified across {metrics['box_count']} community boxes."
    )[:MAX_SHOWCASE_SUMMARY]

    payload: dict[str, Any] = {
        "slug": clean_slug,
        "title": title,
        "summary": summary,
        "nodes": nodes,
        "item_count": metrics["item_count"],
        "html": html_text,
    }
    if code_box:
        payload["code_box"] = code_box
        payload["code_model"] = code_model
    if image_box:
        payload["image_box"] = image_box
        payload["image_model"] = image_model
    return payload


# ---------------------------------------------------------------------------------------------
# Stage 6: Self-Contained Script-Free Naturalist HTML Renderer
# ---------------------------------------------------------------------------------------------

FIELD_GUIDE_CSS = """
:root{
  --parchment:#f6f1e6;
  --paper:#fbf8f1;
  --ink:#1f2421;
  --muted:#515a54;
  --cedar:#1c3b2c;
  --slate:#2c4a52;
  --copper:#b3542d;
  --rule:#d6cbb7;
  --pill:#ece4d3;
}
*{box-sizing:border-box}
html,body{margin:0;padding:0;background:var(--parchment);color:var(--ink)}
body{
  font:15px/1.6 Georgia,"Iowan Old Style","Palatino Linotype","Book Antiqua",Palatino,serif;
  padding:24px 16px 40px;
}
.page{max-width:1120px;margin:0 auto}
.masthead{
  background:var(--cedar);
  color:#f6f1e6;
  border:2px solid #13281d;
  padding:26px 28px 22px;
  position:relative;
  margin-bottom:18px;
}
.masthead-kicker{
  font:700 11px/1.2 -apple-system,BlinkMacSystemFont,"Segoe UI",system-ui,sans-serif;
  letter-spacing:1.8px;
  text-transform:uppercase;
  color:#d9b589;
  margin-bottom:8px;
}
.masthead h1{
  margin:0 0 8px;
  font-size:32px;
  line-height:1.15;
  letter-spacing:.2px;
  font-weight:700;
}
.masthead p{
  margin:0;
  max-width:780px;
  color:#e4ece6;
  font-size:15.5px;
}
.masthead-meta{
  margin-top:14px;
  padding-top:12px;
  border-top:1px solid rgba(246,241,230,.24);
  font:500 12px/1.4 -apple-system,BlinkMacSystemFont,"Segoe UI",system-ui,sans-serif;
  color:#d7e3dc;
  display:flex;
  flex-wrap:wrap;
  gap:8px 18px;
}
.compute-strip{
  background:var(--paper);
  border:1.5px solid var(--rule);
  border-top:4px solid var(--copper);
  padding:14px 16px;
  margin-bottom:22px;
}
.strip-head{
  display:flex;
  justify-content:space-between;
  align-items:baseline;
  flex-wrap:wrap;
  gap:8px;
  margin-bottom:10px;
}
.strip-title{
  font:700 11.5px/1.2 -apple-system,BlinkMacSystemFont,"Segoe UI",system-ui,sans-serif;
  text-transform:uppercase;
  letter-spacing:1.4px;
  color:var(--slate);
}
.strip-sub{
  font:400 12px/1.3 -apple-system,BlinkMacSystemFont,"Segoe UI",system-ui,sans-serif;
  color:var(--muted);
}
.metrics-grid{
  display:grid;
  grid-template-columns:repeat(auto-fit,minmax(145px,1fr));
  gap:10px;
}
.metric{
  background:var(--parchment);
  border:1px solid var(--rule);
  padding:9px 11px;
}
.metric-val{
  font:700 20px/1.15 -apple-system,BlinkMacSystemFont,"Segoe UI",system-ui,sans-serif;
  color:var(--cedar);
}
.metric-lbl{
  margin-top:3px;
  font:500 11.5px/1.3 -apple-system,BlinkMacSystemFont,"Segoe UI",system-ui,sans-serif;
  color:var(--muted);
}
.gallery{
  display:grid;
  grid-template-columns:repeat(2,minmax(0,1fr));
  gap:22px;
}
@media(max-width:820px){
  body{padding:14px 10px 28px}
  .masthead{padding:20px 18px}
  .masthead h1{font-size:25px}
  .gallery{grid-template-columns:1fr}
}
.plate-card{
  background:var(--paper);
  border:1.5px solid var(--rule);
  display:flex;
  flex-direction:column;
  box-shadow:0 2px 0 rgba(28,59,44,.08);
}
.plate-frame{
  background:#ede5d5;
  border-bottom:1.5px solid var(--rule);
  position:relative;
  aspect-ratio:4/3;
  overflow:hidden;
  display:flex;
  align-items:center;
  justify-content:center;
}
.plate-frame img{
  width:100%;
  height:100%;
  object-fit:cover;
  display:block;
}
.plate-typo{
  width:100%;
  height:100%;
  padding:22px;
  display:flex;
  flex-direction:column;
  justify-content:space-between;
  background:
    radial-gradient(circle at top right,rgba(179,84,45,.08),transparent 52%),
    linear-gradient(160deg,#f3ecdc 0%,#e9dfc9 100%);
  border:10px solid var(--paper);
  outline:1px solid var(--rule);
  outline-offset:-15px;
  text-align:center;
}
.plate-typo-num{
  font:700 11px/1.2 -apple-system,BlinkMacSystemFont,"Segoe UI",system-ui,sans-serif;
  letter-spacing:2px;
  text-transform:uppercase;
  color:var(--copper);
}
.plate-typo-title{
  font-size:21px;
  line-height:1.25;
  color:var(--cedar);
  margin:6px 0;
}
.plate-typo-meta{
  font:500 12px/1.4 -apple-system,BlinkMacSystemFont,"Segoe UI",system-ui,sans-serif;
  color:var(--slate);
}
.plate-typo-note{
  font:500 11px/1.3 -apple-system,BlinkMacSystemFont,"Segoe UI",system-ui,sans-serif;
  color:var(--muted);
  border-top:1px solid var(--rule);
  padding-top:8px;
}
.plate-body{
  padding:16px 18px 14px;
  display:flex;
  flex-direction:column;
  gap:10px;
  flex:1;
}
.pills{
  display:flex;
  flex-wrap:wrap;
  gap:6px;
  align-items:center;
  font:600 11px/1.2 -apple-system,BlinkMacSystemFont,"Segoe UI",system-ui,sans-serif;
}
.pill{
  padding:3px 8px;
  border:1px solid var(--rule);
  background:var(--pill);
  color:var(--cedar);
  letter-spacing:.3px;
}
.pill-num{background:var(--cedar);border-color:var(--cedar);color:#f6f1e6}
.pill-slate{background:#e3ecee;border-color:#b8cdd1;color:var(--slate)}
.pill-copper{background:#f8e6dd;border-color:#dfb29c;color:#8c3c1b}
.pill-ok{background:#e2f0e6;border-color:#9fc5ab;color:#184a2c}
.pill-warn{background:#fbf0d9;border-color:#dcc188;color:#724d0c}
.pill-held{background:#f9e2e0;border-color:#d9a29d;color:#82231c}
.plate-title{
  margin:0;
  font-size:22px;
  line-height:1.22;
  color:var(--cedar);
}
.plate-headline{
  margin:-4px 0 0;
  font-size:14px;
  font-style:italic;
  color:var(--copper);
}
.artist-line{
  font:500 12.5px/1.45 -apple-system,BlinkMacSystemFont,"Segoe UI",system-ui,sans-serif;
  color:var(--slate);
  padding-bottom:8px;
  border-bottom:1px solid var(--rule);
}
.story{margin:0;font-size:15px;color:var(--ink)}
.why{
  margin:0;
  font-size:14px;
  color:#343d37;
}
.tip-box{
  background:var(--parchment);
  border-left:3.5px solid var(--slate);
  padding:8px 11px;
  font:400 13px/1.45 -apple-system,BlinkMacSystemFont,"Segoe UI",system-ui,sans-serif;
  color:#28363a;
}
.tip-box strong{color:var(--slate)}
.palette-line{
  font:500 12px/1.4 -apple-system,BlinkMacSystemFont,"Segoe UI",system-ui,sans-serif;
  color:var(--muted);
}
.held-box{
  background:#f9e9e7;
  border:1px solid #d9a29d;
  padding:10px 12px;
  font:400 13px/1.45 -apple-system,BlinkMacSystemFont,"Segoe UI",system-ui,sans-serif;
  color:#7a211a;
}
details.lang-reader{
  border-top:1px solid var(--rule);
  padding-top:8px;
  font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",system-ui,sans-serif;
}
details.lang-reader summary{
  cursor:pointer;
  font-size:12.5px;
  font-weight:700;
  color:var(--cedar);
  list-style:disclosure-closed;
}
details.lang-reader[open] summary{list-style:disclosure-open;margin-bottom:8px}
.lang-list{display:flex;flex-direction:column;gap:8px}
.lang-item{
  background:var(--parchment);
  border:1px solid var(--rule);
  padding:8px 10px;
  font-size:13px;
  line-height:1.5;
}
.lang-head{
  display:flex;
  justify-content:space-between;
  gap:8px;
  font-size:11px;
  color:var(--muted);
  margin-bottom:4px;
}
.lang-head strong{color:var(--slate);font-size:12px}
.plate-foot{
  margin-top:auto;
  padding:10px 18px;
  background:#f1eadb;
  border-top:1px solid var(--rule);
  font:500 11.5px/1.45 -apple-system,BlinkMacSystemFont,"Segoe UI",system-ui,sans-serif;
  color:var(--muted);
  display:flex;
  justify-content:space-between;
  align-items:center;
  flex-wrap:wrap;
  gap:6px 12px;
}
.plate-foot a{color:var(--cedar);font-weight:700;text-decoration:underline}
.footer{
  margin-top:26px;
  padding:16px 18px;
  background:var(--paper);
  border:1.5px solid var(--rule);
  font:400 12.5px/1.55 -apple-system,BlinkMacSystemFont,"Segoe UI",system-ui,sans-serif;
  color:var(--muted);
}
.footer strong{color:var(--cedar)}
.footer a{color:var(--slate)}
.box-credits{margin-top:8px;display:flex;flex-wrap:wrap;gap:6px}
.box-chip{
  background:var(--parchment);
  border:1px solid var(--rule);
  padding:3px 8px;
  font-size:11.5px;
  color:var(--ink);
}
@media print{
  @page{size:letter portrait;margin:11mm}
  body{background:#fff;color:#000;padding:0;font-size:10.5pt;line-height:1.4}
  .masthead{
    background:#1c3b2c !important;
    color:#fff !important;
    border:1.5px solid #000;
    padding:14px 16px;
    margin-bottom:10px;
    -webkit-print-color-adjust:exact;
    print-color-adjust:exact;
  }
  .masthead h1{font-size:20pt}
  .compute-strip{
    background:#fff;
    border:1px solid #000;
    border-top:3px solid #000;
    padding:8px 10px;
    margin-bottom:12px;
    break-inside:avoid;
    page-break-inside:avoid;
  }
  .metric{background:#fff;border:1px solid #666;padding:5px 7px}
  .metric-val{font-size:13pt;color:#000}
  .gallery{grid-template-columns:repeat(2,minmax(0,1fr));gap:12px}
  .plate-card{
    background:#fff;
    border:1px solid #222;
    box-shadow:none;
    break-inside:avoid;
    page-break-inside:avoid;
  }
  .plate-frame{border-bottom:1px solid #222;background:#f4f4f4}
  .plate-body{padding:10px 12px;gap:6px}
  .plate-title{font-size:13.5pt;color:#000}
  .story,.why,.tip-box{font-size:9.5pt;color:#000}
  .tip-box{background:#f8f8f8;border-left:2.5px solid #000}
  .plate-foot{background:#fff;border-top:1px solid #999;padding:6px 12px;font-size:8.5pt;color:#111}
  details.lang-reader{display:none}
  .footer{background:#fff;border:1px solid #000;color:#111;margin-top:12px;break-inside:avoid}
}
"""


def render_html(state: dict[str, Any]) -> str:
    """Render the self-contained, zero-script Pacific Northwest Illustrated Field Guide HTML."""
    items = state.get("items") or []
    metrics = compute_run_metrics(state)
    gen_ts = esc(state.get("generated_at") or now_iso())

    metric_cards: list[str] = [
        f'<div class="metric"><div class="metric-val">{metrics["item_count"]}</div>'
        f'<div class="metric-lbl">Artworks Catalogued ({metrics["neighbourhood_count"]} neighbourhoods)</div></div>',
        f'<div class="metric"><div class="metric-val">{metrics["verified_count"]}/{metrics["item_count"]}</div>'
        f'<div class="metric-lbl">Peer-Verified ({metrics["cross_box_count"]} cross-box)</div></div>',
        f'<div class="metric"><div class="metric-val">{metrics["box_count"]}</div>'
        f'<div class="metric-lbl">Volunteer Boxes Credited</div></div>',
    ]
    if metrics["wall_s"] is not None and metrics["compute_s"] is not None and metrics["speedup"] is not None:
        metric_cards.append(
            f'<div class="metric"><div class="metric-val">{metrics["speedup"]:.1f}&times;</div>'
            f'<div class="metric-lbl">Parallel Speedup ({metrics["compute_s"]:.1f}s compute / {metrics["wall_s"]:.1f}s wall)</div></div>'
        )
    elif metrics["compute_s"] is not None:
        metric_cards.append(
            f'<div class="metric"><div class="metric-val">{metrics["compute_s"]:.1f}s</div>'
            f'<div class="metric-lbl">Sum-of-Box Compute Time</div></div>'
        )
    if metrics["total_tokens"] is not None:
        metric_cards.append(
            f'<div class="metric"><div class="metric-val">{metrics["total_tokens"]:,}</div>'
            f'<div class="metric-lbl">Engine-Reported Tokens</div></div>'
        )

    parts: list[str] = [
        "<!doctype html>",
        '<html lang="en"><head><meta charset="utf-8">',
        '<meta name="viewport" content="width=device-width,initial-scale=1">',
        "<title>FieldGuide.exe: Pacific Northwest Illustrated Public Art Guide</title>",
        f"<style>{FIELD_GUIDE_CSS}</style></head><body>",
        '<main class="page">',
        '<header class="masthead">',
        '<div class="masthead-kicker">FieldGuide.exe &middot; CommunityTokens.org Distributed Public AI</div>',
        "<h1>Pacific Northwest Illustrated Field Guide</h1>",
        "<p>An editorial walking guide to Vancouver civic public art, grounded in City of Vancouver Open Data, "
        "authored and peer-verified across volunteer community computers, and illustrated in woodblock print plates.</p>",
        '<div class="masthead-meta">'
        f"<span>Compiled {gen_ts}</span>"
        f"<span>Data: City of Vancouver Open Data (Open Government Licence - Vancouver)</span>"
        "<span>Offline &amp; Print-Ready &middot; Zero Scripts</span>"
        "</div>",
        "</header>",
        '<section class="compute-strip" aria-label="Measured Distributed Compute">',
        '<div class="strip-head">'
        '<span class="strip-title">Measured Distributed Compute</span>'
        '<span class="strip-sub">Recorded directly from participating CommunityTokens.org boxes</span>'
        "</div>",
        f'<div class="metrics-grid">{"".join(metric_cards)}</div>',
        "</section>",
        '<section class="gallery" aria-label="Field Guide Plates">',
    ]

    for idx, item in enumerate(items, start=1):
        rec = item.get("record") or {}
        authored = item.get("authored") or {}
        img = item.get("image") or {}
        trs = item.get("translations") or {}
        verdict = str(item.get("verdict") or "pending")
        vmode = str(item.get("verification_mode") or "")
        spec_no = int(rec.get("specimen_no") or idx)

        if verdict == "verified" and item.get("cross_box"):
            v_pill = '<span class="pill pill-ok">Cross-Box Verified</span>'
        elif verdict == "revised" and item.get("cross_box"):
            v_pill = '<span class="pill pill-ok">Cross-Box Revised</span>'
        elif verdict in ("verified", "revised"):
            v_pill = '<span class="pill pill-warn">Same-Box Verified</span>'
        elif verdict == "held":
            v_pill = '<span class="pill pill-held">Held by Audit</span>'
        else:
            v_pill = f'<span class="pill">{esc(verdict.title())}</span>'

        parts.append(f'<article class="plate-card" id="plate-{spec_no:02d}">')
        parts.append('<div class="plate-frame">')
        if img.get("status") == "ok" and img.get("data_uri"):
            parts.append(
                f'<img src="{img["data_uri"]}" alt="Woodblock illustration plate for {esc(rec.get("title"))}">'
            )
        else:
            mat_line = clean_text(rec.get("material") or rec.get("art_type") or "Civic Public Art")
            parts.append(
                '<div class="plate-typo">'
                f'<div class="plate-typo-num">Specimen Plate {spec_no:02d} &middot; {esc(rec.get("neighbourhood"))}</div>'
                f'<div><div class="plate-typo-title">{esc(rec.get("title"))}</div>'
                f'<div class="plate-typo-meta">{esc(mat_line)}{(" &middot; " + esc(rec.get("year"))) if rec.get("year") else ""}</div></div>'
                '<div class="plate-typo-note">Typographic Specimen Plate (image box offline during this build)</div>'
                "</div>"
            )
        parts.append("</div>")

        parts.append('<div class="plate-body">')
        year_pill = f'<span class="pill pill-copper">{esc(rec.get("year"))}</span>' if rec.get("year") else ""
        parts.append(
            '<div class="pills">'
            f'<span class="pill pill-num">PLATE {spec_no:02d}</span>'
            f'<span class="pill pill-slate">{esc(rec.get("neighbourhood"))}</span>'
            f"{year_pill}{v_pill}"
            "</div>"
        )
        parts.append(f'<h2 class="plate-title">{esc(rec.get("title"))}</h2>')
        if authored.get("headline"):
            parts.append(f'<div class="plate-headline">{esc(authored["headline"])}</div>')

        artist_bits = []
        if rec.get("artists"):
            artist_bits.append(f"Artist: {rec['artists']}")
        if rec.get("material"):
            artist_bits.append(f"Material: {rec['material']}")
        elif rec.get("art_type"):
            artist_bits.append(rec["art_type"])
        site_bits = [b for b in (rec.get("site_name"), rec.get("site_address")) if b]
        if site_bits:
            artist_bits.append("Site: " + ", ".join(site_bits))
        parts.append(f'<div class="artist-line">{esc(" · ".join(artist_bits) or rec.get("neighbourhood"))}</div>')

        if verdict == "held":
            parts.append(
                '<div class="held-box"><strong>Held from edition:</strong> '
                f'{esc(item.get("verification_note") or "Failed deterministic fact guard or peer verification.")}</div>'
            )
        elif authored:
            parts.append(f'<p class="story">{esc(authored.get("story"))}</p>')
            if authored.get("why_it_matters"):
                parts.append(f'<p class="why">{esc(authored["why_it_matters"])}</p>')
            if authored.get("walking_tip"):
                parts.append(f'<div class="tip-box"><strong>Walking Tip:</strong> {esc(authored["walking_tip"])}</div>')
            if authored.get("palette_note"):
                parts.append(f'<div class="palette-line"><strong>Plate Palette:</strong> {esc(authored["palette_note"])}</div>')

        ok_trs = [tr for tr in trs.values() if isinstance(tr, dict) and tr.get("status") == "ok"]
        if ok_trs:
            parts.append(
                f'<details class="lang-reader"><summary>Read in Fran&ccedil;ais / &#2602;&#2672;&#2588;&#2622;&#2604;&#2624; / &#32321;&#39636;&#20013;&#25991; ({len(ok_trs)} languages)</summary>'
                '<div class="lang-list">'
            )
            for lang in DEFAULT_LANGUAGES:
                tr = trs.get(lang)
                if not isinstance(tr, dict) or tr.get("status") != "ok":
                    continue
                parts.append(
                    '<div class="lang-item">'
                    f'<div class="lang-head"><strong>{esc(tr.get("lang_label") or lang)}</strong>'
                    f'<span>Box: {esc(tr.get("translator_box") or "-")}</span></div>'
                    f'<div><strong>{esc(tr.get("headline"))}</strong></div>'
                    f'<div>{esc(tr.get("story"))}</div>'
                    f'<div style="margin-top:4px;color:#515a54"><em>{esc(tr.get("walking_tip"))}</em></div>'
                    "</div>"
                )
            parts.append("</div></details>")
        parts.append("</div>")

        prov_bits = []
        if item.get("author_box"):
            prov_bits.append(f"Authored: {item['author_box']}")
        if item.get("verifier_box"):
            tag = "cross-box" if item.get("cross_box") else (vmode or "same-box")
            prov_bits.append(f"Verified: {item['verifier_box']} ({tag})")
        if img.get("status") == "ok" and img.get("node"):
            prov_bits.append(f"Illustrated: {img['node']}")
        prov_str = " · ".join(prov_bits) or "Pending community compute"
        src_url = rec.get("source_url") or VANCOUVER_PORTAL_URL
        parts.append(
            '<footer class="plate-foot">'
            f"<span>{esc(prov_str)}</span>"
            f'<a href="{esc(src_url)}" target="_blank" rel="noopener noreferrer">Vancouver Open Data</a>'
            "</footer>"
        )
        parts.append("</article>")

    parts.append("</section>")

    box_chips = "".join(
        f'<span class="box-chip"><strong>{esc(row["box"])}</strong> '
        f'({esc(", ".join(row["roles"]))}; {row["calls"]} calls, {row["compute_s"]:.1f}s)</span>'
        for row in metrics["boxes"]
    )
    parts.append(
        '<footer class="footer">'
        "<div><strong>Source Data &amp; Licence:</strong> Contains information licensed under the "
        f'<a href="{VANCOUVER_LICENCE_URL}" target="_blank" rel="noopener noreferrer">Open Government Licence - Vancouver</a> '
        f'from the <a href="{VANCOUVER_PORTAL_URL}" target="_blank" rel="noopener noreferrer">City of Vancouver Public Art Registry</a>. '
        "Illustrations are AI-generated woodblock style plates built on CommunityTokens.org volunteer hardware.</div>"
        + (f'<div class="box-credits">{box_chips}</div>' if box_chips else "")
        + "</footer>"
    )
    parts.append("</main></body></html>")
    return "\n".join(parts)


def write_outputs(out_dir: Path, state: dict[str, Any], slug: str) -> tuple[Path, Path, Path]:
    """Write field-guide.json, field-guide.html, and showcase_payload.json."""
    out_dir.mkdir(parents=True, exist_ok=True)
    state["generated_at"] = now_iso()
    state["metrics"] = compute_run_metrics(state)

    html_text = render_html(state)
    html_bytes = html_text.encode("utf-8")
    if len(html_bytes) > MAX_SHOWCASE_HTML_BYTES:
        warn(f"[render] HTML size {len(html_bytes):,} bytes exceeds {MAX_SHOWCASE_HTML_BYTES:,} byte showcase limit")

    json_path = out_dir / "field-guide.json"
    html_path = out_dir / "field-guide.html"
    payload_path = out_dir / "showcase_payload.json"

    json_path.write_text(json.dumps(state, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    html_path.write_text(html_text, encoding="utf-8")
    payload = build_showcase_payload(state, html_text, slug)
    payload_path.write_text(json.dumps(payload, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    return json_path, html_path, payload_path


def publish_showcase(payload_path: Path, showcase_url: str, api_key: str) -> dict[str, Any]:
    """Validate size limits and publish showcase_payload.json to POST /api/showcase."""
    payload = json.loads(payload_path.read_text(encoding="utf-8"))
    html_bytes = str(payload.get("html") or "").encode("utf-8")
    if len(html_bytes) > MAX_SHOWCASE_HTML_BYTES:
        raise RuntimeError(
            f"HTML size {len(html_bytes):,} bytes exceeds gateway 4 MiB limit ({MAX_SHOWCASE_HTML_BYTES:,} bytes)"
        )
    body = json.dumps(payload, ensure_ascii=False).encode("utf-8")
    if len(body) > MAX_SHOWCASE_BODY_BYTES:
        raise RuntimeError(
            f"JSON payload {len(body):,} bytes exceeds gateway 5 MiB limit ({MAX_SHOWCASE_BODY_BYTES:,} bytes)"
        )
    req = urllib.request.Request(
        showcase_url,
        data=body,
        headers={
            "Authorization": f"Bearer {api_key}",
            "Content-Type": "application/json",
            "User-Agent": "ct-field-guide/1.0",
        },
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=60, context=SSL_CTX) as resp:
        raw = resp.read().decode("utf-8", errors="replace")
        log(f"[publish] HTTP {resp.status}: {raw[:300]}")
        try:
            obj = json.loads(raw)
            return obj if isinstance(obj, dict) else {"status": resp.status, "raw": raw}
        except Exception:
            return {"status": resp.status, "raw": raw}


# ---------------------------------------------------------------------------------------------
# CLI Pipeline
# ---------------------------------------------------------------------------------------------


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    p = argparse.ArgumentParser(
        description="Build FieldGuide.exe (Pacific Northwest Illustrated Public Art Guide) on CommunityTokens.org"
    )
    p.add_argument("--out", default="./pnw-field-guide", help="Output directory (default: ./pnw-field-guide)")
    p.add_argument("--base-url", default=os.environ.get("CT_BASE_URL", DEFAULT_BASE_URL), help="Gateway /v1 URL")
    p.add_argument("--boxes-url", default=DEFAULT_BOXES_URL, help="Public /api/boxes URL for box discovery")
    p.add_argument("--showcase-url", default=DEFAULT_SHOWCASE_URL, help="POST /api/showcase URL for --publish")
    p.add_argument("--slug", "--id", dest="slug", default="pnw-field-guide", help="Showcase slug (default: pnw-field-guide)")
    p.add_argument("--dataset-url", default=DEFAULT_DATASET_URL, help="City of Vancouver Public Art Open Data endpoint")
    p.add_argument("--input-json", default="", help="Local JSON file of public art records for offline or custom runs")
    p.add_argument("--limit", type=int, default=6, help="Number of artworks to include (default: 6)")
    p.add_argument("--model", default="auto", help="Chat model name or auto (default: auto)")
    p.add_argument("--image-model", default="", help="Override image generation model name")
    p.add_argument("--image-size", default="1024x1024", help="Image generation size (default: 1024x1024)")
    p.add_argument("--image-steps", type=int, default=8, help="Image generation steps (default: 8)")
    p.add_argument("--max-plate-kb", type=int, default=85, help="Max compressed plate size in KB (default: 85)")
    p.add_argument("--languages", default=",".join(DEFAULT_LANGUAGES), help="Comma-separated languages (default: fr,pa,zh-Hant)")
    p.add_argument("--workers", type=int, default=0, help="Concurrent workers (0 auto-sizes from online chat boxes)")
    p.add_argument("--exclude-box", action="append", default=[], help="Box name to exclude (repeatable)")
    p.add_argument("--stages", default="all", help="Comma-separated stages: fetch,author,verify,translate,image,render or all")
    p.add_argument("--resume", action="store_true", help="Resume from existing <out>/field-guide.json")
    p.add_argument("--render-json", default="", help="Rebuild HTML and showcase_payload.json offline from an existing JSON file")
    p.add_argument("--publish", action="store_true", help="Validate and upload showcase_payload.json to POST /api/showcase")
    return p.parse_args(argv)


def main(argv: list[str] | None = None) -> int:
    args = parse_args(argv)
    if not valid_showcase_slug(args.slug.strip().lower()):
        warn(f"Invalid --slug {args.slug!r}: must be 3-40 lowercase letters, digits, or hyphens.")
        return 2

    out_dir = Path(args.out).expanduser().resolve()
    out_dir.mkdir(parents=True, exist_ok=True)

    if args.render_json:
        src = Path(args.render_json).expanduser().resolve()
        state = json.loads(src.read_text(encoding="utf-8"))
        jp, hp, pp = write_outputs(out_dir, state, args.slug)
        log(f"[render-json] rebuilt {hp} ({hp.stat().st_size:,} bytes), {jp}, {pp}")
        return 0

    all_stages = set(STAGE_ORDER)
    wanted = all_stages if args.stages.strip().lower() == "all" else {
        s.strip().lower() for s in args.stages.split(",") if s.strip()
    }

    ckpt_path = out_dir / "field-guide.json"
    if args.resume and ckpt_path.exists():
        state = json.loads(ckpt_path.read_text(encoding="utf-8"))
        log(f"[resume] loaded {ckpt_path} ({len(state.get('items') or [])} artworks)")
    else:
        state = {
            "schema_version": 1,
            "created_at": now_iso(),
            "generated_at": now_iso(),
            "wall_seconds": 0.0,
            "pool_snapshot": {},
            "stateful_boxes": [],
            "calls": [],
            "items": [],
        }

    # Stage 1: Fetch and cache City of Vancouver Public Art records
    records_path = out_dir / "records.json"
    if "fetch" in wanted and not state.get("items"):
        records = fetch_vancouver_records(args.dataset_url, limit=max(1, args.limit), input_json=args.input_json)
        if not records:
            warn("[fetch] City of Vancouver Open Data returned zero qualifying records.")
            return 1
        records_path.write_text(json.dumps(records, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
        state["items"] = [
            {
                "record": rec,
                "authored": {},
                "verdict": "pending",
                "translations": {},
                "image": {},
            }
            for rec in records
        ]
        log(f"[fetch] cached {len(records)} Vancouver public artworks in {records_path}")

    needs_gateway = bool(wanted & {"author", "verify", "translate", "image"}) or args.publish
    api_key = (os.environ.get("CT_KEY") or os.environ.get("CT_API_KEY") or "").strip()
    if needs_gateway and not api_key:
        warn("Set CT_KEY (or CT_API_KEY) in the environment to call the CommunityTokens gateway.")
        return 2

    pool = Pool(
        base_url=args.base_url,
        boxes_url=args.boxes_url,
        api_key=api_key,
        chat_model=args.model,
        exclude=args.exclude_box,
    )
    pool.calls = list(state.get("calls") or [])
    pool.stateful = set(state.get("stateful_boxes") or [])

    t_compute_start = time.perf_counter()
    if wanted & {"author", "verify", "translate", "image"}:
        state["pool_snapshot"] = pool.probe()

    workers = args.workers if args.workers > 0 else max(1, min(len(pool.chat_boxes) or 1, 6))

    def checkpoint() -> None:
        state["calls"] = list(pool.calls)
        state["stateful_boxes"] = sorted(pool.stateful)
        write_outputs(out_dir, state, args.slug)

    # Stage 2: Parallel Authoring across chat boxes
    if "author" in wanted:
        pending = [it for it in state["items"] if not it.get("authored")]
        if pending and pool.chat_boxes:
            with ThreadPoolExecutor(max_workers=min(workers, len(pending))) as ex:
                futs = [ex.submit(author_specimen, pool, it) for it in pending]
                for fut in as_completed(futs):
                    fut.result()
            checkpoint()
        elif pending:
            warn("[author] chat boxes offline; skipped authoring")

    # Stage 3: Cross-Box Peer Verification + Deterministic Fact Guard
    if "verify" in wanted:
        pending = [it for it in state["items"] if it.get("authored") and it.get("verdict") == "pending"]
        if pending and pool.chat_boxes:
            with ThreadPoolExecutor(max_workers=min(workers, len(pending))) as ex:
                futs = [ex.submit(verify_specimen, pool, it) for it in pending]
                for fut in as_completed(futs):
                    fut.result()
            checkpoint()
        elif pending:
            warn("[verify] chat boxes offline; skipped verification")

    # Stage 4: Parallel Multilingual Translations (fr, pa, zh-Hant)
    langs = [x.strip() for x in args.languages.split(",") if x.strip()]
    if "translate" in wanted and langs:
        jobs: list[tuple[dict[str, Any], str]] = []
        for it in state["items"]:
            if it.get("verdict") not in ("verified", "revised"):
                continue
            it.setdefault("translations", {})
            for lang in langs:
                if (it["translations"].get(lang) or {}).get("status") == "ok":
                    continue
                jobs.append((it, lang))
        if jobs and pool.chat_boxes:
            with ThreadPoolExecutor(max_workers=min(workers, len(jobs))) as ex:
                fut_map = {ex.submit(translate_specimen, pool, it, lg): (it, lg) for it, lg in jobs}
                for fut in as_completed(fut_map):
                    it, lg = fut_map[fut]
                    it["translations"][lg] = fut.result()
            checkpoint()

    # Stage 5: Vintage Woodblock Plate Illustrations on Community Image Boxes
    if "image" in wanted:
        media_dir = out_dir / "media"
        for it in state["items"]:
            if it.get("verdict") not in ("verified", "revised"):
                continue
            if (it.get("image") or {}).get("status") == "ok" and (it.get("image") or {}).get("data_uri"):
                continue
            illustrate_specimen(
                pool,
                it,
                media_dir=media_dir,
                image_model=args.image_model,
                image_size=args.image_size,
                image_steps=args.image_steps,
                max_plate_kb=args.max_plate_kb,
            )
            checkpoint()

    if wanted & {"author", "verify", "translate", "image"}:
        elapsed = time.perf_counter() - t_compute_start
        prev_wall = float(state.get("wall_seconds") or 0.0)
        state["wall_seconds"] = round(prev_wall + elapsed, 2)

    # Stage 6: Final Render & Optional Publish
    state["calls"] = list(pool.calls)
    state["stateful_boxes"] = sorted(pool.stateful)
    jp, hp, pp = write_outputs(out_dir, state, args.slug)
    log(f"[done] wrote {hp} ({hp.stat().st_size:,} bytes), {jp}, {pp}")

    if args.publish:
        publish_showcase(pp, args.showcase_url, api_key)

    return 0


if __name__ == "__main__":
    sys.exit(main())
