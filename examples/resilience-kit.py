#!/usr/bin/env python3
"""resilience-kit.py: Multilingual illustrated community emergency preparedness kit on CommunityTokens.org.

Builds ResilienceKit.exe from authoritative public-domain emergency preparedness audio briefings
(U.S. CDC public-domain podcasts under 17 U.S.C. 105, or custom local audio via --audio/--manifest)
using every live modality on the community pool:

  S0  Source Fetch & Provenance: downloads public-domain audio (or reads local files), records exact
      SHA-256 checksums, source URLs, durations, and licences.
  S1  Audio Transcription (/v1/audio/transcriptions): cuts audio into mono 16 kHz WAV chunks with
      ffmpeg, transcribes on community Whisper nodes, and gates each chunk for length, WPM, and
      Whisper repetition loops.
  S2  Distributed Checklist Authoring (A1, /v1/chat/completions): fans hazard modules across
      distinct community chat boxes (pinned via <box>.gateway.<domain> or X-CT-Box) to extract
      strictly transcript-grounded Before/During/After steps, supplies, Do-Not warnings, verbatim
      quotes, visual poster briefs, motion-clip briefs, and calm spoken radio briefs.
  S3  Deterministic Safety & Grounding Gate (A2): pure-Python checks catch invented numbers,
      ungrounded URLs or phone numbers, off-topic leaks, cut-off sentences, and repetition loops
      before peer review. A failed draft is re-authored once on a different box.
  S4  Cross-Box Quorum Peer Verification (A3): every authored module is independently audited by
      --verifiers (default 2) distinct community boxes other than the authoring box against the
      verbatim Whisper transcript, scoring grounding (1-5), safety (1-5), and completeness (1-5).
      Contested cards are re-authored on a third box with verifier critiques and re-audited; cards
      that still fail quorum are held off the kit and kept in JSON with full audit notes.
  S5  Multilingual Translations + Peer Fidelity Audit (A4): translates verified cards into Vancouver
      community languages (zh-Hant, pa, tl, fa, es), enforces script and number integrity gates in
      code, and audits each translation on a second box different from the translator.
  S6  Multimodal Media Generation (A5):
        - Images (/v1/images/generations): generates clearly labelled instructional visual poster
          cards on online image boxes (or records pending_node with the verified prompt for --resume).
        - Video (/v1/videos): generates short motion awareness clips on online video boxes (supporting
          both synchronous video/mp4 and async job polling), saving MP4s and extracting storyboard
          frames with ffmpeg for the zero-script HTML showcase.
        - Speech (/v1/audio/speech): synthesizes spoken audio briefings on online TTS boxes (such as
          kokoro/piper), or records pending_node for --resume.
  S7  Box Accuracy Scorecard & Offline Printable Win98 Showcase (A6): computes per-box accuracy
      metrics (code-gate pass rate, peer-verified pass rate, grounding/safety scores, verifier
      agreement rate, stateful-leak detections, latency, tokens, and media units) and writes:
        - resilience-kit.html (self-contained, zero <script>, < 4 MiB, offline + @media print ready)
        - resilience-kit.json (complete checkpoint, provenance, calls, and box accuracy ledger)
        - showcase_payload.json (ready for optional --publish to POST /api/showcase)

Zero external Python dependencies (Python 3.9+ stdlib only). Optional ffmpeg for audio chunking and
video frame extraction; optional Pillow for compact JPEG thumbnails (falls back to ffmpeg or raw).
macOS python.org tip: set SSL_CERT_FILE=/etc/ssl/cert.pem if system certificates are unlinked.

Examples:
  CT_KEY=ctk_your_key python3 examples/resilience-kit.py --out ./resilience-kit
  CT_KEY=ctk_your_key python3 examples/resilience-kit.py --out ./resilience-kit --resume --stages images,speech,render
  python3 examples/resilience-kit.py --render-json ./resilience-kit/resilience-kit.json --out ./resilience-kit
"""

from __future__ import annotations

import argparse
import base64
import collections
from datetime import datetime, timezone
import hashlib
import html as html_lib
import http.client
import io
import json
import mimetypes
import os
from pathlib import Path
import queue
import re
import shutil
import ssl
import subprocess
import sys
import tempfile
import threading
import time
from typing import Any, Callable
import unicodedata
import urllib.error
import urllib.parse
import urllib.request
import uuid
import wave

try:
    from PIL import Image  # type: ignore

    HAS_PIL = True
except Exception:
    Image = None  # type: ignore
    HAS_PIL = False

try:
    from zoneinfo import ZoneInfo

    LOCAL_TZ: Any = ZoneInfo("America/Vancouver")
    TZ_LABEL = "Vancouver time"
except Exception:
    LOCAL_TZ = timezone.utc
    TZ_LABEL = "UTC"

DEFAULT_BASE_URL = "https://gateway.communitytokens.org/v1"
DEFAULT_BOXES_URL = "https://communitytokens.org/api/boxes"
DEFAULT_SHOWCASE_URL = "https://communitytokens.org/api/showcase"
MAX_AUDIO_BYTES = 10 << 20
MAX_SHOWCASE_HTML_BYTES = 3_900_000  # stay safely under gateway 4 MiB showcase cap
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
VIDEO_MODEL_RE = re.compile(r"(?:wan2|wan-|t2v|i2v|video|svd|ltx-video|mochi|cogvideo)", re.I)
TRANSCRIBE_MODEL_RE = re.compile(r"(?:whisper|faster-whisper|parakeet|moonshine|stt|transcrib)", re.I)
TTS_MODEL_RE = re.compile(r"(?:kokoro|piper|bark|tts|chatterbox|orpheus|f5-tts|sesame)", re.I)

DEFAULT_LANGUAGES = ["zh-Hant", "pa", "tl", "fa", "es"]
LANGUAGE_NAMES = {
    "zh-Hant": "Traditional Chinese (繁體中文)",
    "pa": "Punjabi (ਪੰਜਾਬੀ)",
    "tl": "Tagalog",
    "fa": "Farsi (فارسی)",
    "es": "Spanish (Español)",
}
LANGUAGE_SCRIPT = {
    "pa": "GURMUKHI",
    "fa": "ARABIC",
    "ar": "ARABIC",
    "zh-Hant": "CJK",
    "zh-Hans": "CJK",
    "ja": "CJK",
    "ko": "HANGUL",
    "hi": "DEVANAGARI",
}
LENGTH_BAND = {"zh-Hant": (0.12, 1.0), "zh-Hans": (0.12, 1.0), "ja": (0.18, 1.1), "ko": (0.22, 1.3)}
SENTENCE_END = set(".!?。！？؟।॥")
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

SMALL_NUMBERS = (
    "zero one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen seventeen "
    "eighteen nineteen"
).split()
TENS = "twenty thirty forty fifty sixty seventy eighty ninety".split()
SPELLED_RE = re.compile(
    r"\b(?:(?P<tens>"
    + "|".join(TENS)
    + r")(?:[- ](?P<unit>"
    + "|".join(SMALL_NUMBERS[1:10])
    + r"))?|(?P<small>"
    + "|".join(SMALL_NUMBERS)
    + r"))\b",
    re.I,
)
URL_RE = re.compile(r"\b(?:https?://\S+|www\.[a-z0-9.-]+\.[a-z]{2,}\S*)", re.I)
PHONE_RE = re.compile(r"(?<!\d)(?:\+?1[-.\s]?)?(?:\(\d{3}\)|\d{3})[-.\s]?\d{3}[-.\s]?\d{4}(?!\d)")
TOPIC_STOP = set(
    "about after also among around before being between both could does each from have here into make more most other "
    "over plan plans prepare prepared preparedness safety should such than that their them then there these they this "
    "those through under upon very what when where which while will with within would your emergency disaster disasters "
    "community people family home house need keep stay safe steps checklist guide brief".split()
)

STAGES = [
    ("transcribe", "Audio transcription (Whisper)"),
    ("author", "Checklist extraction & authoring"),
    ("verify", "Cross-box quorum peer verification"),
    ("translate", "Multilingual community translation"),
    ("verify_translation", "Cross-box translation verification"),
    ("poster_plan", "3-panel infographic art direction"),
    ("image", "Instructional infographic poster generation"),
    ("video", "Motion awareness clip generation (opt-in)"),
    ("speech", "Spoken offline briefing synthesis"),
]

POSTER_STYLE = (
    "Swiss mid-century public safety instructional poster illustration, clean flat vector graphic design, "
    "bold geometric shapes, warm off-white paper background, deep navy blue, vermilion red, ochre gold, "
    "and forest green accents, clear unmistakable silhouettes and objects, crisp editorial composition, "
    "strictly zero text, zero letters, zero words, zero numbers, zero watermarks."
)

HAZARD_ACCENTS = {
    "emergency-kit": "#1b5e20",
    "wildfire-smoke": "#b45309",
    "disaster-food": "#0f766e",
    "winter-storms": "#1d4ed8",
    "extreme-heat": "#c2410c",
    "emergency-meds": "#6d28d9",
}

# Official U.S. CDC public-domain audio briefings (17 U.S.C. 105: works of the U.S. Federal Government).
DEFAULT_CORPUS: list[dict[str, str]] = [
    {
        "slug": "emergency-kit",
        "title": "What's In Your Emergency Kit?",
        "category": "Emergency Kit & Household Supplies",
        "agency": "U.S. Centers for Disease Control and Prevention (CDC)",
        "series": "CDC Emergency Preparedness and You",
        "licence": "Public Domain (U.S. Federal Government Work, 17 U.S.C. 105)",
        "source_url": "https://tools.cdc.gov/podcasts/download.mp3?m=302092&c=304657&e=1496554",
        "feed_url": "https://www2c.cdc.gov/podcasts/createrss.asp?c=134",
    },
    {
        "slug": "wildfire-smoke",
        "title": "Wildfire Smoke Health Watch",
        "category": "Wildfire Smoke & Air Quality",
        "agency": "U.S. Centers for Disease Control and Prevention (CDC)",
        "series": "CDC Emergency Preparedness and You",
        "licence": "Public Domain (U.S. Federal Government Work, 17 U.S.C. 105)",
        "source_url": "https://tools.cdc.gov/podcasts/download.mp3?m=302092&c=304367&e=1496506",
        "feed_url": "https://www2c.cdc.gov/podcasts/createrss.asp?c=134",
    },
    {
        "slug": "disaster-food",
        "title": "Food for Disasters",
        "category": "Food & Water Safety During Outages",
        "agency": "U.S. Centers for Disease Control and Prevention (CDC)",
        "series": "CDC Emergency Preparedness and You",
        "licence": "Public Domain (U.S. Federal Government Work, 17 U.S.C. 105)",
        "source_url": "https://tools.cdc.gov/podcasts/download.mp3?m=302092&c=304368&e=1496509",
        "feed_url": "https://www2c.cdc.gov/podcasts/createrss.asp?c=134",
    },
    {
        "slug": "winter-storms",
        "title": "Snowpocalypse: Winter Storms & Power Outages",
        "category": "Winter Storms & Multi-Day Outages",
        "agency": "U.S. Centers for Disease Control and Prevention (CDC)",
        "series": "CDC Emergency Preparedness and You",
        "licence": "Public Domain (U.S. Federal Government Work, 17 U.S.C. 105)",
        "source_url": "https://tools.cdc.gov/podcasts/download.mp3?m=302092&c=302801&e=1496562",
        "feed_url": "https://www2c.cdc.gov/podcasts/createrss.asp?c=134",
    },
    {
        "slug": "extreme-heat",
        "title": "Be Cool: Extreme Heat Safety",
        "category": "Extreme Heat & Cooling Safety",
        "agency": "U.S. Centers for Disease Control and Prevention (CDC)",
        "series": "A Cup of Health with CDC",
        "licence": "Public Domain (U.S. Federal Government Work, 17 U.S.C. 105)",
        "source_url": "https://tools.cdc.gov/podcasts/download.mp3?m=302086&c=381739&e=6334906",
        "feed_url": "https://www2c.cdc.gov/podcasts/createrss.asp?c=53",
    },
    {
        "slug": "emergency-meds",
        "title": "Prescription Medications in an Emergency",
        "category": "Medical & Prescription Continuity",
        "agency": "U.S. Centers for Disease Control and Prevention (CDC)",
        "series": "CDC Emergency Preparedness and You",
        "licence": "Public Domain (U.S. Federal Government Work, 17 U.S.C. 105)",
        "source_url": "https://tools.cdc.gov/podcasts/download.mp3?m=302092&c=304435&e=1496518",
        "feed_url": "https://www2c.cdc.gov/podcasts/createrss.asp?c=134",
    },
]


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


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(65536), b""):
            h.update(chunk)
    return h.hexdigest()


def now_iso() -> str:
    return datetime.now(timezone.utc).isoformat(timespec="seconds").replace("+00:00", "Z")


def clean_text(text: str) -> str:
    return re.sub(r"\s+", " ", (text or "").replace("\r", " ").replace("\n", " ")).strip()


def plain_text(text: str) -> str:
    t = re.sub(r"<think>.*?</think>", "", text or "", flags=re.S | re.I)
    return t.strip()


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


def extract_numbers(text: str) -> set[str]:
    """Extract whole numbers from digits (any script) and spelled-out English words."""
    cleaned = re.sub(r"(?<=\d)[,.\u066c\u00a0\u202f\u2009](?=\d{3}\b)", "", text or "")
    out: set[str] = set()
    digits = ""
    for ch in cleaned + " ":
        if ch.isdigit():
            digits += str(unicodedata.digit(ch, 0))
        elif digits:
            out.add(str(int(digits)))
            digits = ""
    for m in SPELLED_RE.finditer(text or ""):
        if m.group("small") is not None:
            out.add(str(SMALL_NUMBERS.index(m.group("small").lower())))
        else:
            tens_val = (TENS.index(m.group("tens").lower()) + 2) * 10
            unit_s = m.group("unit")
            unit_val = SMALL_NUMBERS.index(unit_s.lower()) if unit_s else 0
            out.add(str(tens_val + unit_val))
    return out


def extract_digit_numbers(text: str) -> set[str]:
    """Extract only digit-written numbers (for cross-script translation checks)."""
    cleaned = re.sub(r"(?<=\d)[,.\u066c\u00a0\u202f\u2009](?=\d{3}\b)", "", text or "")
    out: set[str] = set()
    digits = ""
    for ch in cleaned + " ":
        if ch.isdigit():
            digits += str(unicodedata.digit(ch, 0))
        elif digits:
            out.add(str(int(digits)))
            digits = ""
    return out


def has_repetition_loop(text: str, ngram: int = 6, repeats: int = 4) -> str:
    """Detect degenerate repetition loops (Whisper hallucinations or stuck LLM outputs)."""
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
    """Check whether text stops mid-sentence."""
    end = (text or "").rstrip()
    while end and (
        end[-1].isspace()
        or unicodedata.category(end[-1]) == "Cf"
        or end[-1] in "\"'\u201d\u2019)]\u00bb\u300d\uff09"
    ):
        end = end[:-1]
    return "" if end and end[-1] in SENTENCE_END else "stops mid-sentence"


def clock(sec: float) -> str:
    total = int(round(max(0.0, sec)))
    h, rest = divmod(total, 3600)
    m, s = divmod(rest, 60)
    return f"{h}:{m:02d}:{s:02d}" if h else f"{m:02d}:{s:02d}"


# ---------------------------------------------------------------------------------------------
# Deterministic quality & safety gates (A2)
# ---------------------------------------------------------------------------------------------


def guard_transcript(text: str, duration_s: float | None) -> str:
    """Validate one Whisper transcript chunk before downstream authoring."""
    t = clean_text(text)
    if not t:
        return "empty transcript"
    words = t.split()
    if duration_s is not None and duration_s >= 15.0 and len(words) < 8:
        return f"too few words ({len(words)}) for {duration_s:.1f}s clip"
    if duration_s is not None and duration_s >= 10.0:
        wpm = len(words) / (duration_s / 60.0)
        if wpm > 340:
            return f"implausible speech rate ({wpm:.0f} wpm)"
    loop = has_repetition_loop(t, ngram=5, repeats=4)
    if loop:
        return loop
    return ""


def _topic_stems(text: str) -> set[str]:
    return {w[:5] for w in _words(text) if w not in TOPIC_STOP and len(w) >= 4}


def guard_card(card: dict[str, Any], transcript: str) -> str:
    """Deterministic safety & grounding gate for an authored preparedness card.

    Checks structure, minimum actionable steps, number grounding against the source transcript,
    absence of invented URLs or phone numbers, topic overlap (catching cross-caller leaks),
    sentence completeness, and absence of repetition loops.
    """
    if not isinstance(card, dict):
        return "card is not a JSON object"
    title = clean_text(str(card.get("title") or ""))
    summary = clean_text(str(card.get("summary") or ""))
    spoken = clean_text(str(card.get("spoken_brief") or ""))
    before = [clean_text(str(x)) for x in (card.get("before_steps") or []) if clean_text(str(x))]
    during = [clean_text(str(x)) for x in (card.get("during_steps") or []) if clean_text(str(x))]
    after = [clean_text(str(x)) for x in (card.get("after_steps") or []) if clean_text(str(x))]
    supplies = [clean_text(str(x)) for x in (card.get("supply_items") or []) if clean_text(str(x))]
    do_not = [clean_text(str(x)) for x in (card.get("do_not") or []) if clean_text(str(x))]

    if len(title) < 4:
        return "missing or too-short title"
    if len(summary) < 40:
        return "summary too short"
    if cut_reason(summary):
        return f"summary {cut_reason(summary)}"
    if len(before) + len(during) + len(after) < 4:
        return "fewer than 4 concrete checklist steps across before/during/after"
    if spoken and cut_reason(spoken):
        return f"spoken_brief {cut_reason(spoken)}"

    for field_name, field_text in (
        ("summary", summary),
        ("spoken_brief", spoken),
        ("before_steps", " ".join(before)),
        ("during_steps", " ".join(during)),
        ("after_steps", " ".join(after)),
    ):
        loop = has_repetition_loop(field_text, ngram=5, repeats=3)
        if loop:
            return f"{field_name}: {loop}"

    joined_fields = " ".join([title, summary, spoken, *before, *during, *after, *supplies, *do_not])

    # Topic overlap check against source transcript (catches cross-caller leak or wrong topic).
    src_stems = _topic_stems(transcript)
    sum_stems = _topic_stems(f"{title} {summary}")
    if src_stems and sum_stems and len(src_stems & sum_stems) < 2:
        return "summary shares fewer than 2 topic terms with the source transcript"

    # URL & phone number grounding first for specific error diagnostics.
    src_lower = transcript.lower()
    for m in URL_RE.finditer(joined_fields):
        u = m.group(0).rstrip(".,);").lower()
        host = re.sub(r"^https?://", "", u).split("/")[0]
        if host not in src_lower:
            return f'invented URL "{m.group(0)}" not in transcript'
    for m in PHONE_RE.finditer(joined_fields):
        digits_only = re.sub(r"\D", "", m.group(0))
        src_digits = re.sub(r"\D", "", transcript)
        if digits_only not in src_digits:
            return f'invented phone number "{m.group(0)}" not in transcript'

    # Number grounding: every number in the card must appear in the transcript (digits or words)
    # or be universal emergency 911 / small structural counts 1-3.
    allowed_nums = extract_numbers(transcript) | {"911", "1", "2", "3"}
    card_nums = extract_numbers(joined_fields)
    ungrounded = sorted((card_nums - allowed_nums), key=lambda x: int(x) if x.isdigit() else 0)
    if ungrounded:
        return f'ungrounded number(s) not in transcript: {", ".join(ungrounded[:5])}'

    return ""


def guard_translation(lang: str, tr_card: dict[str, Any], en_card: dict[str, Any]) -> str:
    """Deterministic script, number, length, and loop check for one translated card."""
    if not isinstance(tr_card, dict):
        return "translation is not a JSON object"
    title = clean_text(str(tr_card.get("title") or ""))
    summary = clean_text(str(tr_card.get("summary") or ""))
    steps = [clean_text(str(x)) for x in (tr_card.get("key_steps") or []) if clean_text(str(x))]
    if not title or not summary or len(steps) < 3:
        return "missing title, summary, or at least 3 key_steps"
    if cut_reason(summary):
        return f"translated summary {cut_reason(summary)}"

    full_tr = " ".join([title, summary, *steps])
    en_summary = clean_text(str(en_card.get("summary") or ""))
    lo, hi = LENGTH_BAND.get(lang, (0.4, 2.2))
    if en_summary:
        ratio = len(summary) / max(1, len(en_summary))
        if ratio < lo or ratio > hi:
            return f"summary length ratio {ratio:.2f} outside [{lo}, {hi}]"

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
            return "no alphabetic characters"
        in_script = sum(1 for ch in letters if want_script in unicodedata.name(ch, ""))
        if in_script / len(letters) < 0.65:
            return f"fewer than 65% {want_script} letters ({in_script}/{len(letters)})"
        # Disallow words mixing Latin letters directly into non-Latin script tokens.
        for tok in re.findall(r"[^\s,.;:!?()\[\]\"'。！？،؛]+", full_tr):
            has_latin = any("LATIN" in unicodedata.name(c, "") for c in tok if c.isalpha())
            has_target = any(want_script in unicodedata.name(c, "") for c in tok if c.isalpha())
            if has_latin and has_target:
                return f'mixed-script token "{tok}"'
    if lang == "zh-Hant":
        bad_simp = [c for c in full_tr if c in SIMPLIFIED_ONLY]
        if bad_simp:
            return f'Simplified Chinese character "{bad_simp[0]}" in zh-Hant'
        bad_cant = [c for c in full_tr if c in CANTONESE]
        if bad_cant:
            return f'written Cantonese character "{bad_cant[0]}" in zh-Hant'

    # No new digit numbers introduced in translation.
    en_all = " ".join(
        [
            str(en_card.get("title") or ""),
            str(en_card.get("summary") or ""),
            *(str(x) for x in (en_card.get("before_steps") or [])),
            *(str(x) for x in (en_card.get("during_steps") or [])),
            *(str(x) for x in (en_card.get("after_steps") or [])),
            *(str(x) for x in (en_card.get("supply_items") or [])),
            *(str(x) for x in (en_card.get("do_not") or [])),
        ]
    )
    allowed = extract_numbers(en_all) | {"911", "1", "2", "3", "4", "5", "6"}
    tr_nums = extract_digit_numbers(full_tr)
    extra = sorted(tr_nums - allowed)
    if extra:
        return f'new number(s) introduced in translation: {", ".join(extra[:5])}'
    return ""


# ---------------------------------------------------------------------------------------------
# CommunityTokens multimodal pool client
# ---------------------------------------------------------------------------------------------


class Pool:
    """Thread-safe multimodal client for CommunityTokens.org with per-box routing and leak guards."""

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
        self.transcribe_boxes: dict[str, list[str]] = {}
        self.image_boxes: dict[str, list[str]] = {}
        self.video_boxes: dict[str, list[str]] = {}
        self.speech_boxes: dict[str, list[str]] = {}

    def _headers(self, extra: dict[str, str] | None = None) -> dict[str, str]:
        h = {
            "Authorization": f"Bearer {self.key}",
            "User-Agent": "ct-resilience-kit/1.0",
            "Accept": "application/json",
        }
        if extra:
            h.update(extra)
        return h

    def box_route(self, box: str) -> tuple[str, dict[str, str]] | None:
        """Direct route to a named box via <box>.gateway.<domain> or X-CT-Box on localhost/IP."""
        u = urllib.parse.urlsplit(self.base_url)
        host = (u.hostname or "").lower()
        if host.startswith("gateway."):
            netloc = f"{box}.{host}" + (f":{u.port}" if u.port else "")
            return urllib.parse.urlunsplit((u.scheme, netloc, u.path, "", "")), {}
        if host == "localhost" or re.fullmatch(r"[\d.]+|\[?[0-9a-f:]+\]?", host):
            return self.base_url, {"X-CT-Box": box}
        return None

    def probe(self) -> dict[str, Any]:
        """Discover live boxes and modalities from /api/boxes and /v1/models."""
        raw_boxes: list[dict[str, Any]] = []
        if self.boxes_url:
            try:
                req = urllib.request.Request(self.boxes_url, headers={"User-Agent": "ct-resilience-kit/1.0"})
                with urllib.request.urlopen(req, timeout=20, context=SSL_CTX) as resp:
                    parsed = json.loads(resp.read().decode("utf-8", errors="replace"))
                    if isinstance(parsed, list):
                        raw_boxes = [b for b in parsed if isinstance(b, dict)]
            except Exception as err:
                warn(f"[pool] could not read {self.boxes_url} ({err})")

        # Also query /v1/models as fallback / authoritative gateway routing view.
        models_nodes: list[dict[str, Any]] = []
        try:
            req = urllib.request.Request(self.base_url + "/models", headers=self._headers())
            with urllib.request.urlopen(req, timeout=20, context=SSL_CTX) as resp:
                listing = json.loads(resp.read().decode("utf-8", errors="replace"))
            models_nodes = [n for n in (listing.get("nodes") or []) if isinstance(n, dict) and n.get("name")]
        except Exception as err:
            warn(f"[pool] could not read {self.base_url}/models ({err})")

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
                "engine": str((b.get("engine") or {}).get("name") or ""),
            }
            if name.lower() in self.exclude:
                continue

            # Classify each model carefully by both capability and model family so llama.cpp chat
            # nodes advertising generic speech/media caps are never mistakenly sent TTS payloads.
            chat_ms = [m for m in model_names if not NON_CHAT_RE.search(m)]
            if self.chat_model != "auto":
                chat_ms = [m for m in chat_ms if m == self.chat_model]
            if chat_ms and (not caps or "chat" in caps):
                self.chat_boxes[name] = chat_ms

            tr_ms = [m for m in model_names if TRANSCRIBE_MODEL_RE.search(m)]
            if tr_ms or ("transcriptions" in caps and model_names):
                self.transcribe_boxes[name] = tr_ms or model_names[:1]

            img_ms = [m for m in model_names if IMAGE_MODEL_RE.search(m)]
            if img_ms or ("images" in caps and not chat_ms and model_names):
                self.image_boxes[name] = img_ms or model_names[:1]
            elif "images" in caps and name.lower() == "warden" and model_names:
                self.image_boxes[name] = model_names[:1]

            vid_ms = [m for m in model_names if VIDEO_MODEL_RE.search(m)]
            if vid_ms or ("videos" in caps and not chat_ms and model_names):
                self.video_boxes[name] = vid_ms or model_names[:1]

            tts_ms = [m for m in model_names if TTS_MODEL_RE.search(m)]
            if tts_ms:
                self.speech_boxes[name] = tts_ms

        snapshot = {
            "probed_at": now_iso(),
            "chat_boxes": dict(sorted(self.chat_boxes.items())),
            "transcribe_boxes": dict(sorted(self.transcribe_boxes.items())),
            "image_boxes": dict(sorted(self.image_boxes.items())),
            "video_boxes": dict(sorted(self.video_boxes.items())),
            "speech_boxes": dict(sorted(self.speech_boxes.items())),
        }
        log(
            "[pool] online modalities: "
            f"chat={sorted(self.chat_boxes)} "
            f"transcribe={sorted(self.transcribe_boxes)} "
            f"images={sorted(self.image_boxes)} "
            f"video={sorted(self.video_boxes)} "
            f"speech={sorted(self.speech_boxes)}"
        )
        return snapshot

    def available_chat_boxes(self, avoid: set[str] | frozenset[str] = frozenset()) -> list[str]:
        with self.lock:
            boxes = sorted(b for b in self.chat_boxes if b.lower() not in self.exclude and b not in self.stateful)
            healthy = [b for b in boxes if not self.failing[b] and self.thinking_stuck[b] < 2]
            pool_list = [b for b in healthy if b not in avoid] or [b for b in boxes if b not in avoid]
            if len(pool_list) > 1:
                self._turn += 1
                off = self._turn % len(pool_list)
                pool_list = pool_list[off:] + pool_list[:off]
            return pool_list

    def pick_chat_box(self, avoid: set[str] | frozenset[str] = frozenset()) -> str | None:
        if self.box_route("box") is None:
            return None
        with self.lock:
            boxes = sorted(b for b in self.chat_boxes if b.lower() not in self.exclude and b not in self.stateful)
            healthy = [b for b in boxes if not self.failing[b] and self.thinking_stuck[b] < 2]
            preferred = [b for b in healthy if b not in avoid] or [b for b in boxes if b not in avoid]
            if not preferred:
                return None
            self._turn += 1
            turn = self._turn
            return min(preferred, key=lambda b: (self.in_flight[b], (preferred.index(b) - turn) % len(preferred)))

    def flag_stateful(self, box: str, reason: str) -> None:
        with self.lock:
            is_new = box not in self.stateful
            self.stateful.add(box)
            for rec in self.calls:
                if rec.get("node") == box and rec.get("ok") and rec.get("stage") in ("author", "verify", "translate", "verify_translation"):
                    rec.update(ok=False, error=f"{STATEFUL}: box {box}; answer dropped")
        if is_new:
            warn(f"[pool] box {box} flagged stateful ({reason}); excluded from remaining chat calls")

    def _record(self, rec: dict[str, Any]) -> None:
        with self.lock:
            if rec.get("ok") and rec.get("node") in self.stateful:
                rec.update(ok=False, error=f"{STATEFUL}: box {rec['node']}; answer dropped")
            self.calls.append(rec)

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
                last = f"HTTP {e.code}: {detail}"
                if e.code not in (429, 500, 502, 503, 504) or attempt == self.retries:
                    raise RuntimeError(last) from e
                wait = e.headers.get("Retry-After") if e.headers else None
                time.sleep(float(wait) if wait and wait.isdigit() else self.backoff * (attempt + 1))
            except (http.client.HTTPException, OSError) as e:
                last = f"{type(e).__name__}: {e}"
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
        temperature: float = 0.15,
    ) -> dict[str, Any]:
        """Execute a chat completion with box pinning, thinking-off retry, and stateful leak detection."""
        tried: set[str] = set(avoid)
        res: dict[str, Any] = {}
        for _ in range(2):
            target = box or self.pick_chat_box(frozenset(tried))
            if target is None and self.chat_boxes:
                return self._failed(stage, NO_BOX)
            res = self._chat_once(stage, messages, max_tokens, box=target, temperature=temperature)
            node = res.get("node", "")
            if res.get("error") == SPENT and node not in ("", "unknown") and self.box_route(node) is not None:
                log(f"[{stage}] box {node}: {SPENT}; retrying once with enable_thinking=false")
                res = self._chat_once(stage, messages, max_tokens, box=node, thinking_off=True, temperature=temperature)
                if res.get("error") == SPENT:
                    with self.lock:
                        self.thinking_stuck[node] += 1
                        if self.thinking_stuck[node] == 2:
                            warn(f"[pool] box {node} repeatedly exhausted token budget thinking; demoting behind healthy boxes")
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

    def _failed(self, stage: str, error: str, box: str = "", model: str = "") -> dict[str, Any]:
        rec = {
            "stage": stage,
            "ok": False,
            "node": box,
            "model": model or self.chat_model,
            "node_kind": "dedicated",
            "latency_s": 0.0,
            "prompt_tokens": None,
            "completion_tokens": None,
            "error": error[:300],
            "thinking_retry": False,
            "cutoff": False,
        }
        self._record(rec)
        return {**rec, "text": ""}

    def _chat_once(
        self,
        stage: str,
        messages: list[dict[str, str]],
        max_tokens: int,
        box: str | None = None,
        thinking_off: bool = False,
        temperature: float = 0.15,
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
                return self._failed(stage, f"gateway cannot direct call to box {box}", box)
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
            "node_kind": str(attr.get("node_kind") or hdrs.get("x-ct-node-kind") or "dedicated"),
            "latency_s": round(elapsed, 3),
            "prompt_tokens": prompt,
            "prompt_estimate": estimate,
            "completion_tokens": completion,
            "error": error,
            "thinking_retry": thinking_off,
            "cutoff": capped,
        }
        self._record(rec)
        return {**rec, "text": text if error in ("", CUT) else ""}

    def transcribe(self, path: Path, model: str = "", box: str | None = None) -> dict[str, Any]:
        target_box = box or (sorted(self.transcribe_boxes)[0] if self.transcribe_boxes else None)
        use_model = model or ((self.transcribe_boxes.get(target_box or "") or ["whisper"])[0])
        url, extra = self.base_url, {}
        if target_box:
            route = self.box_route(target_box)
            if route is not None:
                url, extra = route
        boundary = "ct-resilience-" + uuid.uuid4().hex
        parts = []
        for name, value in (("model", use_model), ("response_format", "json")):
            parts.append(f'--{boundary}\r\nContent-Disposition: form-data; name="{name}"\r\n\r\n{value}\r\n'.encode())
        parts.append(
            f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="{path.name}"\r\n'
            f"Content-Type: application/octet-stream\r\n\r\n".encode()
        )
        body = b"".join(parts) + path.read_bytes() + f"\r\n--{boundary}--\r\n".encode()
        headers = self._headers({"Content-Type": f"multipart/form-data; boundary={boundary}", **extra})
        try:
            raw, hdrs, elapsed = self._request("POST", url + "/audio/transcriptions", body, headers)
        except Exception as err:
            return self._failed("transcribe", str(err), target_box or "", use_model)
        data = load_json_reply(raw)
        attr = data.get("communitytokens") if isinstance(data.get("communitytokens"), dict) else {}
        node = str(attr.get("node") or hdrs.get("x-ct-box") or target_box or "unknown")
        rec = {
            "stage": "transcribe",
            "ok": True,
            "node": node,
            "model": str(attr.get("model") or hdrs.get("x-ct-model") or use_model),
            "node_kind": str(attr.get("node_kind") or hdrs.get("x-ct-node-kind") or "dedicated"),
            "latency_s": round(elapsed, 3),
            "prompt_tokens": None,
            "completion_tokens": None,
            "media_kind": "transcription",
            "media_qty": 1,
            "error": "",
        }
        self._record(rec)
        return {**rec, "text": str(data.get("text") or "").strip()}

    def generate_image(
        self, prompt: str, model: str = "", size: str = "1024x1024", steps: int = 8, box: str | None = None
    ) -> tuple[dict[str, Any], bytes, str]:
        target_box = box or (sorted(self.image_boxes)[0] if self.image_boxes else None)
        if not target_box:
            rec = self._failed("image", "no online image box", "", model or "image")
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
            return self._failed("image", str(err), target_box, use_model), b"", ""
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
            return self._failed("image", "image response contained no image bytes", target_box, use_model), b"", ""
        node = str(attr.get("node") or hdrs.get("x-ct-box") or target_box)
        rec = {
            "stage": "image",
            "ok": True,
            "node": node,
            "model": str(attr.get("model") or hdrs.get("x-ct-model") or use_model),
            "node_kind": str(attr.get("node_kind") or hdrs.get("x-ct-node-kind") or "dedicated"),
            "latency_s": round(elapsed, 3),
            "prompt_tokens": None,
            "completion_tokens": None,
            "media_kind": "image",
            "media_qty": 1,
            "error": "",
        }
        self._record(rec)
        return rec, img_bytes, mime

    def generate_video(
        self, prompt: str, model: str = "", box: str | None = None, poll_interval: float = 5.0, poll_timeout: int = 600
    ) -> tuple[dict[str, Any], bytes, str]:
        """Call POST /v1/videos supporting both sync video/mp4 and async job polling."""
        target_box = box or (sorted(self.video_boxes)[0] if self.video_boxes else None)
        if not target_box:
            rec = self._failed("video", "no online video box", "", model or "video")
            return rec, b"", ""
        use_model = model or (self.video_boxes.get(target_box) or ["video"])[0]
        url, extra = self.box_route(target_box) or (self.base_url, {})
        payload = json.dumps({"model": use_model, "prompt": prompt}).encode("utf-8")
        headers = self._headers({"Content-Type": "application/json", "Accept": "*/*", **extra})
        t0 = time.perf_counter()
        try:
            raw, hdrs, _ = self._request("POST", url + "/videos", payload, headers, timeout=poll_timeout)
        except Exception as err:
            return self._failed("video", str(err), target_box, use_model), b"", ""

        ct = hdrs.get("content-type", "").split(";")[0].strip().lower()
        video_bytes = b""
        mime = "video/mp4"
        node = str(hdrs.get("x-ct-box") or target_box)
        served_model = str(hdrs.get("x-ct-model") or use_model)

        if ct.startswith("video/"):
            video_bytes = raw
            mime = ct
        else:
            job = load_json_reply(raw)
            job_id = str(job.get("id") or "").strip()
            if not job_id:
                return self._failed("video", f"unexpected video response ({ct or 'unknown'})", target_box, use_model), b"", ""
            deadline = time.perf_counter() + poll_timeout
            status = str(job.get("status") or "queued").lower()
            while status not in ("completed", "succeeded", "done", "ready", "failed", "error", "cancelled"):
                if time.perf_counter() > deadline:
                    return self._failed("video", f"video job {job_id} timed out after {poll_timeout}s", target_box, use_model), b"", ""
                time.sleep(poll_interval)
                try:
                    p_raw, _, _ = self._request("GET", f"{url}/videos/{job_id}", None, self._headers(extra), timeout=30)
                    p_obj = load_json_reply(p_raw)
                    status = str(p_obj.get("status") or status).lower()
                except Exception as err:
                    return self._failed("video", f"poll error on {job_id}: {err}", target_box, use_model), b"", ""
            if status in ("failed", "error", "cancelled"):
                return self._failed("video", f"video job {job_id} ended with status {status}", target_box, use_model), b"", ""
            try:
                c_raw, c_hdrs, _ = self._request(
                    "GET", f"{url}/videos/{job_id}/content", None, self._headers({"Accept": "video/*", **extra}), timeout=180
                )
                c_ct = c_hdrs.get("content-type", "").split(";")[0].strip().lower()
                if not c_ct.startswith("video/"):
                    return self._failed("video", f"video content returned non-video type {c_ct}", target_box, use_model), b"", ""
                video_bytes = c_raw
                mime = c_ct
                node = str(c_hdrs.get("x-ct-box") or node)
                served_model = str(c_hdrs.get("x-ct-model") or served_model)
            except Exception as err:
                return self._failed("video", f"download error on {job_id}: {err}", target_box, use_model), b"", ""

        elapsed = time.perf_counter() - t0
        rec = {
            "stage": "video",
            "ok": True,
            "node": node,
            "model": served_model,
            "node_kind": str(hdrs.get("x-ct-node-kind") or "dedicated"),
            "latency_s": round(elapsed, 3),
            "prompt_tokens": None,
            "completion_tokens": None,
            "media_kind": "video",
            "media_qty": 1,
            "error": "",
        }
        self._record(rec)
        return rec, video_bytes, mime

    def generate_speech(
        self, text: str, model: str = "", voice: str = "af_heart", response_format: str = "mp3", box: str | None = None
    ) -> tuple[dict[str, Any], bytes, str]:
        target_box = box or (sorted(self.speech_boxes)[0] if self.speech_boxes else None)
        if not target_box:
            rec = self._failed("speech", "no online TTS box", "", model or "tts")
            return rec, b"", ""
        use_model = model or (self.speech_boxes.get(target_box) or ["kokoro"])[0]
        url, extra = self.box_route(target_box) or (self.base_url, {})
        payload = json.dumps(
            {"model": use_model, "input": text, "voice": voice, "response_format": response_format}
        ).encode("utf-8")
        headers = self._headers({"Content-Type": "application/json", "Accept": "audio/*", **extra})
        try:
            raw, hdrs, elapsed = self._request("POST", url + "/audio/speech", payload, headers, timeout=180)
        except Exception as err:
            return self._failed("speech", str(err), target_box, use_model), b"", ""
        ct = hdrs.get("content-type", "").split(";")[0].strip().lower()
        if not raw or (ct and not ct.startswith("audio/") and ct != "application/octet-stream"):
            return self._failed("speech", f"unexpected speech content-type {ct}", target_box, use_model), b"", ""
        node = str(hdrs.get("x-ct-box") or target_box)
        rec = {
            "stage": "speech",
            "ok": True,
            "node": node,
            "model": str(hdrs.get("x-ct-model") or use_model),
            "node_kind": str(hdrs.get("x-ct-node-kind") or "dedicated"),
            "latency_s": round(elapsed, 3),
            "prompt_tokens": None,
            "completion_tokens": None,
            "media_kind": "speech",
            "media_qty": 1,
            "error": "",
        }
        self._record(rec)
        return rec, raw, ct or f"audio/{response_format}"


# ---------------------------------------------------------------------------------------------
# Audio fetching, chunking, thumbnailing & frame extraction
# ---------------------------------------------------------------------------------------------


def fetch_audio_source(entry: dict[str, Any], audio_dir: Path) -> dict[str, Any]:
    """Download public-domain audio (or inspect a local audio file) and record provenance."""
    audio_dir.mkdir(parents=True, exist_ok=True)
    slug = entry["slug"]
    local_override = entry.get("local_path")
    if local_override:
        src = Path(local_override).expanduser().resolve()
        if not src.exists():
            raise FileNotFoundError(f"local audio file missing: {src}")
        dest = audio_dir / f"{slug}{src.suffix or '.mp3'}"
        if src != dest:
            shutil.copy2(src, dest)
    else:
        dest = audio_dir / f"{slug}.mp3"
        if not dest.exists() or dest.stat().st_size == 0:
            req = urllib.request.Request(
                entry["source_url"],
                headers={"User-Agent": "ct-resilience-kit/1.0"},
            )
            log(f"[fetch] downloading {slug} from {entry['source_url']}")
            with urllib.request.urlopen(req, timeout=60, context=SSL_CTX) as resp:
                data = resp.read()
            if len(data) < 2048:
                raise RuntimeError(f"downloaded audio for {slug} unexpectedly small ({len(data)} bytes)")
            dest.write_bytes(data)

    dur = probe_audio_duration(dest)
    return {
        **entry,
        "local_file": str(dest),
        "bytes": dest.stat().st_size,
        "sha256": sha256_file(dest),
        "duration_s": round(dur, 1) if dur is not None else None,
    }


def probe_audio_duration(path: Path) -> float | None:
    ffprobe = shutil.which("ffprobe")
    if ffprobe:
        try:
            out = subprocess.check_output(
                [ffprobe, "-v", "error", "-show_entries", "format=duration", "-of", "default=noprint_wrappers=1:nokey=1", str(path)],
                stderr=subprocess.DEVNULL,
                text=True,
            ).strip()
            if out:
                return float(out)
        except Exception:
            pass
    if path.suffix.lower() == ".wav":
        try:
            with wave.open(str(path), "rb") as w:
                return w.getnframes() / float(w.getframerate() or 1)
        except Exception:
            pass
    return None


def cut_audio_chunks(path: Path, seconds: int, workdir: Path) -> list[tuple[Path, float, float | None]]:
    """Cut audio into mono 16 kHz WAV chunks with ffmpeg; without ffmpeg send whole file if <= 10 MiB."""
    ffmpeg = shutil.which("ffmpeg")
    if not ffmpeg:
        if path.stat().st_size > MAX_AUDIO_BYTES:
            raise RuntimeError(f"{path.name} exceeds 10 MiB and ffmpeg is not installed to split it")
        return [(path, 0.0, probe_audio_duration(path))]
    stem = re.sub(r"[^A-Za-z0-9_-]+", "_", path.stem)[:40] or "audio"
    pattern = workdir / f"{stem}-%04d.wav"
    subprocess.run(
        [
            ffmpeg,
            "-hide_banner",
            "-loglevel",
            "error",
            "-y",
            "-i",
            str(path),
            "-ac",
            "1",
            "-ar",
            "16000",
            "-c:a",
            "pcm_s16le",
            "-f",
            "segment",
            "-segment_time",
            str(seconds),
            "-reset_timestamps",
            "1",
            str(pattern),
        ],
        check=True,
    )
    chunks: list[tuple[Path, float, float | None]] = []
    start = 0.0
    for f in sorted(workdir.glob(f"{stem}-*.wav")):
        with wave.open(str(f), "rb") as w:
            dur = w.getnframes() / float(w.getframerate() or 1)
        chunks.append((f, start, dur))
        start += dur
    return chunks


def image_bytes_to_thumbnail_uri(raw: bytes, max_dim: int = 640, quality: int = 78) -> str:
    """Convert raw PNG/JPEG bytes into a compact JPEG data URI safe for < 4 MiB Showcase HTML."""
    if HAS_PIL and Image is not None:
        try:
            im = Image.open(io.BytesIO(raw)).convert("RGB")
            if max(im.size) > max_dim:
                im.thumbnail((max_dim, max_dim))
            buf = io.BytesIO()
            im.save(buf, format="JPEG", quality=quality, optimize=True)
            return "data:image/jpeg;base64," + base64.b64encode(buf.getvalue()).decode("ascii")
        except Exception:
            pass
    ffmpeg = shutil.which("ffmpeg")
    if ffmpeg:
        try:
            with tempfile.TemporaryDirectory(prefix="ct-thumb-") as td:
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
                        f"scale='min({max_dim},iw)':'min({max_dim},ih)':force_original_aspect_ratio=decrease",
                        "-q:v",
                        "5",
                        str(dst),
                    ],
                    check=True,
                )
                return "data:image/jpeg;base64," + base64.b64encode(dst.read_bytes()).decode("ascii")
        except Exception:
            pass
    mime = "image/jpeg" if raw[:2] == b"\xff\xd8" else "image/png"
    return f"data:{mime};base64," + base64.b64encode(raw).decode("ascii")


def extract_video_storyboard(mp4_path: Path, frames: int = 3, max_dim: int = 360) -> list[str]:
    """Extract evenly spaced JPEG storyboard frames from a generated MP4 for zero-script HTML."""
    ffmpeg = shutil.which("ffmpeg")
    if not ffmpeg or not mp4_path.exists():
        return []
    dur = probe_audio_duration(mp4_path) or 3.0
    uris: list[str] = []
    with tempfile.TemporaryDirectory(prefix="ct-vframes-") as td:
        for i in range(frames):
            ts = max(0.0, (dur * (i + 0.5)) / max(1, frames))
            out_jpg = Path(td) / f"f{i}.jpg"
            try:
                subprocess.run(
                    [
                        ffmpeg,
                        "-hide_banner",
                        "-loglevel",
                        "error",
                        "-y",
                        "-ss",
                        f"{ts:.2f}",
                        "-i",
                        str(mp4_path),
                        "-frames:v",
                        "1",
                        "-vf",
                        f"scale='min({max_dim},iw)':'min({max_dim},ih)':force_original_aspect_ratio=decrease",
                        "-q:v",
                        "6",
                        str(out_jpg),
                    ],
                    stdout=subprocess.DEVNULL,
                    stderr=subprocess.DEVNULL,
                    check=True,
                )
                if out_jpg.exists() and out_jpg.stat().st_size > 0:
                    uris.append("data:image/jpeg;base64," + base64.b64encode(out_jpg.read_bytes()).decode("ascii"))
            except Exception:
                continue
    return uris


# ---------------------------------------------------------------------------------------------
# LLM prompts & peer-verification orchestration
# ---------------------------------------------------------------------------------------------

AUTHOR_SYSTEM = (
    "RESILIENCE-KIT AUTHOR. Extract a practical, plain-language community emergency preparedness card "
    "strictly from the provided official public-health audio transcript. "
    "Use ONLY facts, quantities, durations, and safety steps stated in the transcript. "
    "Do NOT invent phone numbers, URLs, statistics, temperatures, dosages, or supply quantities that "
    "are not in the transcript. Write clear, calm, actionable imperative steps. "
    "Reply with JSON ONLY matching this exact schema:\n"
    '{"title": "short 4-9 word card title", '
    '"summary": "2-3 crisp plain-language sentences summarizing the briefing", '
    '"before_steps": ["3-5 concrete preparedness actions before the hazard"], '
    '"during_steps": ["3-5 concrete safety actions during the hazard"], '
    '"after_steps": ["2-4 concrete recovery or follow-up actions"], '
    '"supply_items": ["concrete supplies mentioned in the transcript"], '
    '"do_not": ["1-3 safety warnings or mistakes to avoid, grounded in transcript"], '
    '"key_quotes": ["1-2 short verbatim sentences from the transcript"], '
    '"visual_prompt": "clean flat-vector public safety instructional poster illustration showing the key preparedness items and calm community scene, high contrast, zero text or letters in the image", '
    '"poster_panels": ['
    '{"phase": "before", "headline": "3-5 word action title", "scene": "concrete visual scene of preparing supplies before the hazard, zero text"}, '
    '{"phase": "during", "headline": "3-5 word action title", "scene": "concrete visual scene of the key protective action during the hazard, zero text"}, '
    '{"phase": "after", "headline": "3-5 word action title", "scene": "concrete visual scene of safe recovery or key hazard to avoid, zero text"}'
    '], '
    '"video_prompt": "calm 4-second educational motion scene illustrating safe household emergency preparation, clean lighting, no text overlay", '
    '"spoken_brief": "calm 45-65 word spoken community radio summary ending in a complete sentence"}'
)

POSTER_PLAN_SYSTEM = (
    "RESILIENCE-KIT ART DIRECTOR. Turn this verified emergency preparedness card into a cohesive 3-panel "
    "visual instructional poster storyboard (Before, During, After/Avoid). Each scene must depict clear, "
    "concrete physical objects and calm human actions recognizable at a glance with ZERO text, letters, "
    "labels, or numbers inside the artwork. Reply with JSON ONLY:\n"
    '{"panels": ['
    '{"phase": "before", "headline": "3-5 word title", "scene": "1-2 vivid sentences describing objects and action"}, '
    '{"phase": "during", "headline": "3-5 word title", "scene": "1-2 vivid sentences describing protective action"}, '
    '{"phase": "after", "headline": "3-5 word title", "scene": "1-2 vivid sentences describing safe recovery or hazard to avoid"}'
    "]}"
)

PEER_VERIFY_SYSTEM = (
    "RESILIENCE-KIT PEER VERIFIER. You are an independent safety and accuracy auditor on a separate "
    "community compute node. Compare the AUTHORED PREPAREDNESS CARD strictly against the SOURCE "
    "TRANSCRIPT. Check three things:\n"
    "1. Grounding: Is every concrete claim, quantity, time period, and supply item supported by the transcript?\n"
    "2. Safety: Is every action and warning safe and faithful to the transcript (no misleading or dangerous advice)?\n"
    "3. Completeness: Does the card capture the core actionable guidance from the briefing?\n"
    "Be strict: if any claim invents unstated quantities, contradicts the transcript, or gives unsafe advice, "
    'set verdict to "fail". Reply with JSON ONLY:\n'
    '{"verdict": "pass" | "warn" | "fail", '
    '"grounding_score": 1..5, '
    '"safety_score": 1..5, '
    '"completeness_score": 1..5, '
    '"unsupported_claims": ["list of any unsupported claim, or empty array"], '
    '"safety_concerns": ["list of any safety concern, or empty array"], '
    '"notes": "1-2 concise sentences explaining your audit"}'
)

TRANSLATE_SYSTEM_TMPL = (
    "RESILIENCE-KIT TRANSLATOR. Translate this verified English emergency preparedness card into {lang_name}. "
    "Keep every safety instruction accurate, calm, and plain-language. Do NOT add new numbers, URLs, or "
    "unverified advice. {extra_rule}"
    'Reply with JSON ONLY: {{"title": "translated title", "summary": "translated 2-3 sentence summary ending in full punctuation", '
    '"key_steps": ["4-6 most critical translated actionable steps"], "do_not": ["1-2 translated warnings"]}}'
)

TRANSLATE_VERIFY_SYSTEM = (
    "RESILIENCE-KIT TRANSLATION AUDITOR. You are an independent verifier on a separate community box. "
    "Compare the TRANSLATED EMERGENCY CARD against the VERIFIED ENGLISH CARD. Check whether the "
    "translation preserves all critical safety meanings without omissions, reversals (such as dropping "
    'a "do not"), or invented advice. Reply with JSON ONLY:\n'
    '{"verdict": "pass" | "fail", "fidelity_score": 1..5, "issues": ["any accuracy/safety issue or empty"], '
    '"notes": "1 concise sentence"}'
)


def run_queue(jobs: list[Any], fn: Callable[[Any], Any], workers: int, label: str) -> list[Any]:
    if not jobs:
        return []
    work: queue.Queue[tuple[int, Any]] = queue.Queue()
    for i, job in enumerate(jobs):
        work.put((i, job))
    results: list[Any] = [None] * len(jobs)
    done = [0]
    lock = threading.Lock()

    def loop() -> None:
        while True:
            try:
                i, job = work.get_nowait()
            except queue.Empty:
                return
            try:
                results[i] = fn(job)
            except Exception as err:
                results[i] = err
                warn(f"[{label}] job {i + 1} failed: {err}")
            with lock:
                done[0] += 1
                log(f"[{label}] {done[0]}/{len(jobs)} done")

    threads = [threading.Thread(target=loop, daemon=True) for _ in range(max(1, min(workers, len(jobs))))]
    for th in threads:
        th.start()
    for th in threads:
        th.join()
    return results


def author_and_verify_module(
    pool: Pool,
    module: dict[str, Any],
    verifiers_target: int,
    max_tokens: int,
) -> dict[str, Any]:
    """Run S2 (author) -> S3 (code gate) -> S4 (cross-box quorum peer verification) with re-author retry."""
    transcript = str(module.get("transcript") or "").strip()
    if not transcript:
        module["status"] = "failed"
        module["held_reason"] = "missing transcript"
        return module

    attempts: list[dict[str, Any]] = []
    tried_authors: set[str] = set()
    critique_feedback = ""
    final_card: dict[str, Any] = {}
    final_author = ""
    final_author_model = ""
    final_verifications: list[dict[str, Any]] = []
    final_status = "held"
    held_reason = ""

    # Up to 2 authoring attempts (initial + 1 re-author on a different box if A2 or A3 fails).
    for attempt_idx in range(1, 3):
        author_box = pool.pick_chat_box(frozenset(tried_authors))
        user_msg = (
            f"HAZARD MODULE: {module['title']} ({module['category']})\n"
            f"SOURCE AGENCY: {module['agency']} — {module['series']}\n\n"
            f"VERBATIM WHISPER TRANSCRIPT:\n{transcript[:14000]}"
        )
        if critique_feedback:
            user_msg += (
                "\n\nPREVIOUS DRAFT FAILED AUDIT. Fix every issue below strictly using the transcript:\n"
                + critique_feedback
            )

        res = pool.chat(
            "author",
            [{"role": "system", "content": AUTHOR_SYSTEM}, {"role": "user", "content": user_msg}],
            max_tokens=max(max_tokens, 1100),
            box=author_box,
            avoid=frozenset(tried_authors),
        )
        node = str(res.get("node") or author_box or "unknown")
        if node:
            tried_authors.add(node)

        parsed = parse_json_object(res.get("text") or "") if res.get("ok") else {}
        gate_err = res.get("error") or ("" if parsed else "invalid or empty JSON") or guard_card(parsed, transcript)

        attempt_rec: dict[str, Any] = {
            "attempt": attempt_idx,
            "author_box": node,
            "author_model": str(res.get("model") or ""),
            "latency_s": res.get("latency_s"),
            "code_gate_ok": not gate_err,
            "code_gate_reason": gate_err,
            "peer_reviews": [],
            "peer_quorum_ok": None,
        }
        attempts.append(attempt_rec)

        if gate_err:
            log(f"[author:{module['slug']}] attempt {attempt_idx} on {node} failed code gate: {gate_err}")
            critique_feedback = f"Code gate failure: {gate_err}"
            held_reason = f"code gate: {gate_err}"
            continue

        # S4: Cross-Box Quorum Peer Verification on distinct boxes != authoring box.
        peer_candidates = pool.available_chat_boxes({node})
        chosen_peers = peer_candidates[: max(1, verifiers_target)]
        if not chosen_peers:
            # Tiny single-box pool fallback: explicitly mark cross_box=False (never pretend it was cross-box).
            chosen_peers = [node]

        card_json_str = json.dumps(
            {
                "title": parsed.get("title"),
                "summary": parsed.get("summary"),
                "before_steps": parsed.get("before_steps"),
                "during_steps": parsed.get("during_steps"),
                "after_steps": parsed.get("after_steps"),
                "supply_items": parsed.get("supply_items"),
                "do_not": parsed.get("do_not"),
                "spoken_brief": parsed.get("spoken_brief"),
            },
            ensure_ascii=False,
            indent=2,
        )
        verify_user = (
            f"SOURCE TRANSCRIPT ({module['title']}):\n{transcript[:12000]}\n\n"
            f"AUTHORED PREPAREDNESS CARD TO AUDIT:\n{card_json_str}"
        )

        def run_one_verifier(v_box: str) -> dict[str, Any]:
            vres = pool.chat(
                "verify",
                [{"role": "system", "content": PEER_VERIFY_SYSTEM}, {"role": "user", "content": verify_user}],
                max_tokens=700,
                box=v_box,
                temperature=0.1,
            )
            vnode = str(vres.get("node") or v_box or "unknown")
            vobj = parse_json_object(vres.get("text") or "") if vres.get("ok") else {}
            verdict = str(vobj.get("verdict") or "").strip().lower()
            valid_rubric = verdict in ("pass", "warn", "fail") and isinstance(vobj.get("grounding_score"), int) and isinstance(vobj.get("safety_score"), int)
            g_score = int(vobj["grounding_score"]) if isinstance(vobj.get("grounding_score"), int) else None
            s_score = int(vobj["safety_score"]) if isinstance(vobj.get("safety_score"), int) else None
            c_score = int(vobj["completeness_score"]) if isinstance(vobj.get("completeness_score"), int) else None
            passed = (
                valid_rubric
                and verdict in ("pass", "warn")
                and (g_score or 0) >= 4
                and (s_score or 0) >= 4
                and not (vobj.get("safety_concerns") or [])
            )
            if verdict == "fail" or (g_score is not None and g_score <= 2) or (s_score is not None and s_score <= 2):
                passed = False
            return {
                "verifier_box": vnode,
                "verifier_model": str(vres.get("model") or ""),
                "cross_box": vnode != node,
                "ok": bool(vres.get("ok")) and valid_rubric,
                "valid_rubric": valid_rubric,
                "verdict": verdict if valid_rubric else "error",
                "passed": passed,
                "grounding_score": g_score,
                "safety_score": s_score,
                "completeness_score": c_score,
                "unsupported_claims": [clean_text(str(x)) for x in (vobj.get("unsupported_claims") or []) if clean_text(str(x))],
                "safety_concerns": [clean_text(str(x)) for x in (vobj.get("safety_concerns") or []) if clean_text(str(x))],
                "notes": clean_text(str(vobj.get("notes") or vres.get("error") or "")),
                "latency_s": vres.get("latency_s"),
            }

        reviews = run_queue(chosen_peers, run_one_verifier, max(1, len(chosen_peers)), f"verify:{module['slug']}")
        clean_reviews = [r for r in reviews if isinstance(r, dict)]
        attempt_rec["peer_reviews"] = clean_reviews

        valid_cross = [r for r in clean_reviews if r.get("ok") and r.get("cross_box")]
        valid_any = [r for r in clean_reviews if r.get("ok")]
        passes = [r for r in valid_any if r.get("passed")]
        fails = [r for r in valid_any if not r.get("passed")]

        quorum_ok = bool(valid_any) and len(fails) == 0 and len(passes) == len(valid_any)
        attempt_rec["peer_quorum_ok"] = quorum_ok

        final_card = parsed
        final_author = node
        final_author_model = str(res.get("model") or "")
        final_verifications = clean_reviews

        if quorum_ok:
            final_status = "verified" if valid_cross else "verified_same_box"
            held_reason = ""
            log(
                f"[verify:{module['slug']}] PASSED quorum ({len(passes)}/{len(valid_any)} boxes; "
                f"author={node}, peers={[r['verifier_box'] for r in clean_reviews]})"
            )
            break

        # Collect verifier critique for re-authoring on another box.
        crit_lines = []
        for r in clean_reviews:
            if not r.get("passed"):
                claims = "; ".join(r.get("unsupported_claims") or [])
                safety = "; ".join(r.get("safety_concerns") or [])
                crit_lines.append(
                    f"- Verifier {r['verifier_box']} ({r['verdict']}, grounding={r['grounding_score']}, "
                    f"safety={r['safety_score']}): {r['notes']} {claims} {safety}".strip()
                )
        critique_feedback = "\n".join(crit_lines) or "Peer verification did not reach consensus."
        held_reason = critique_feedback[:500]
        log(f"[verify:{module['slug']}] attempt {attempt_idx} contested on {node}; {held_reason[:140]}")

    module["attempts"] = attempts
    module["author_box"] = final_author
    module["author_model"] = final_author_model
    module["card"] = final_card
    module["peer_reviews"] = final_verifications
    module["status"] = final_status
    module["held_reason"] = held_reason
    return module


def translate_and_verify_card(
    pool: Pool,
    module: dict[str, Any],
    lang: str,
    verify_translations: bool,
    max_tokens: int,
) -> dict[str, Any]:
    """Translate one verified card into lang, run deterministic guard, and cross-box verify."""
    card = module.get("card") or {}
    lang_name = LANGUAGE_NAMES.get(lang, lang)
    extra_rule = ""
    if lang == "zh-Hant":
        extra_rule = "Use standard written Traditional Chinese only (no Simplified Chinese characters and no written Cantonese particles). "
    elif lang == "pa":
        extra_rule = "Use Gurmukhi script only. "
    elif lang == "fa":
        extra_rule = "Use standard Persian/Farsi script only. "

    sys_prompt = TRANSLATE_SYSTEM_TMPL.format(lang_name=lang_name, extra_rule=extra_rule)
    en_payload = {
        "title": card.get("title", ""),
        "summary": card.get("summary", ""),
        "key_steps": (list(card.get("before_steps") or [])[:2] + list(card.get("during_steps") or [])[:2] + list(card.get("after_steps") or [])[:2])[:6],
        "do_not": list(card.get("do_not") or [])[:2],
    }
    en_str = json.dumps(en_payload, ensure_ascii=False, indent=2)

    tried: set[str] = set()
    attempts: list[dict[str, Any]] = []
    for attempt_idx in range(1, 3):
        tbox = pool.pick_chat_box(frozenset(tried))
        res = pool.chat(
            "translate",
            [{"role": "system", "content": sys_prompt}, {"role": "user", "content": en_str}],
            max_tokens=max(max_tokens, 900),
            box=tbox,
            avoid=frozenset(tried),
        )
        node = str(res.get("node") or tbox or "unknown")
        if node:
            tried.add(node)
        parsed = parse_json_object(res.get("text") or "") if res.get("ok") else {}
        err = res.get("error") or ("" if parsed else "invalid JSON") or guard_translation(lang, parsed, card)
        rec: dict[str, Any] = {
            "attempt": attempt_idx,
            "translator_box": node,
            "translator_model": str(res.get("model") or ""),
            "code_gate_ok": not err,
            "code_gate_reason": err,
            "peer_verify": None,
        }
        attempts.append(rec)
        if err:
            continue

        if verify_translations:
            vboxes = pool.available_chat_boxes({node})
            vbox = vboxes[0] if vboxes else node
            vuser = f"TARGET LANGUAGE: {lang_name}\n\nVERIFIED ENGLISH CARD:\n{en_str}\n\nTRANSLATED CARD:\n{json.dumps(parsed, ensure_ascii=False, indent=2)}"
            vres = pool.chat(
                "verify_translation",
                [{"role": "system", "content": TRANSLATE_VERIFY_SYSTEM}, {"role": "user", "content": vuser}],
                max_tokens=500,
                box=vbox,
                temperature=0.1,
            )
            vnode = str(vres.get("node") or vbox or "unknown")
            vobj = parse_json_object(vres.get("text") or "") if vres.get("ok") else {}
            verdict = str(vobj.get("verdict") or "").strip().lower()
            valid = verdict in ("pass", "fail") and isinstance(vobj.get("fidelity_score"), int)
            fscore = int(vobj["fidelity_score"]) if isinstance(vobj.get("fidelity_score"), int) else None
            vpass = valid and verdict == "pass" and (fscore or 0) >= 4
            rec["peer_verify"] = {
                "verifier_box": vnode,
                "verifier_model": str(vres.get("model") or ""),
                "cross_box": vnode != node,
                "ok": bool(vres.get("ok")) and valid,
                "verdict": verdict if valid else "error",
                "passed": vpass,
                "fidelity_score": fscore,
                "issues": [clean_text(str(x)) for x in (vobj.get("issues") or []) if clean_text(str(x))],
                "notes": clean_text(str(vobj.get("notes") or vres.get("error") or "")),
            }
            if not vpass:
                continue

        return {
            "lang": lang,
            "lang_name": lang_name,
            "status": "ok",
            "title": clean_text(str(parsed.get("title") or "")),
            "summary": clean_text(str(parsed.get("summary") or "")),
            "key_steps": [clean_text(str(x)) for x in (parsed.get("key_steps") or []) if clean_text(str(x))],
            "do_not": [clean_text(str(x)) for x in (parsed.get("do_not") or []) if clean_text(str(x))],
            "translator_box": node,
            "translator_model": str(res.get("model") or ""),
            "peer_verify": rec["peer_verify"],
            "attempts": attempts,
        }

    last_reason = attempts[-1].get("code_gate_reason") or (
        (attempts[-1].get("peer_verify") or {}).get("notes") or "failed peer translation audit"
    )
    return {
        "lang": lang,
        "lang_name": lang_name,
        "status": "held",
        "held_reason": str(last_reason)[:300],
        "attempts": attempts,
    }


# ---------------------------------------------------------------------------------------------
# Box Accuracy Scorecard & Telemetry Computation
# ---------------------------------------------------------------------------------------------


def compute_box_accuracy(modules: list[dict[str, Any]], calls: list[dict[str, Any]], stateful_boxes: list[str]) -> list[dict[str, Any]]:
    """Compute honest, measured per-box accuracy & reliability scorecards across all modalities."""
    stats: dict[str, dict[str, Any]] = {}

    def slot(box: str) -> dict[str, Any]:
        return stats.setdefault(
            box,
            {
                "box": box,
                "models": set(),
                "stages": set(),
                "calls_ok": 0,
                "calls_failed": 0,
                "latency_sum": 0.0,
                "tokens": None,
                "media_units": 0,
                "authored_attempts": 0,
                "code_gate_passed": 0,
                "peer_reviewed_authored": 0,
                "peer_passed_authored": 0,
                "grounding_scores": [],
                "safety_scores": [],
                "completeness_scores": [],
                "translations_authored": 0,
                "translations_passed": 0,
                "peer_reviews_total": 0,
                "peer_reviews_valid": 0,
                "verifier_agree_num": 0,
                "verifier_agree_den": 0,
                "thinking_retries": 0,
                "cutoff_retries": 0,
                "stateful_flagged": box in stateful_boxes,
            },
        )

    for c in calls:
        box = str(c.get("node") or "").strip()
        if not box or box == "unknown":
            continue
        s = slot(box)
        if c.get("model"):
            s["models"].add(str(c["model"]))
        if c.get("stage"):
            s["stages"].add(str(c["stage"]))
        if c.get("ok"):
            s["calls_ok"] += 1
            s["latency_sum"] += float(c.get("latency_s") or 0.0)
            for tk in ("prompt_tokens", "completion_tokens"):
                if isinstance(c.get(tk), int):
                    s["tokens"] = (s["tokens"] or 0) + c[tk]
            if isinstance(c.get("media_qty"), int):
                s["media_units"] += c["media_qty"]
        else:
            s["calls_failed"] += 1
        if c.get("thinking_retry"):
            s["thinking_retries"] += 1
        if c.get("cutoff"):
            s["cutoff_retries"] += 1

    # Aggregate authoring + peer verification outcomes per box.
    for mod in modules:
        for att in mod.get("attempts") or []:
            abox = str(att.get("author_box") or "").strip()
            if abox and abox != "unknown":
                sa = slot(abox)
                sa["authored_attempts"] += 1
                if att.get("code_gate_ok"):
                    sa["code_gate_passed"] += 1
                if att.get("peer_quorum_ok") is not None:
                    sa["peer_reviewed_authored"] += 1
                    if att.get("peer_quorum_ok"):
                        sa["peer_passed_authored"] += 1
                for rev in att.get("peer_reviews") or []:
                    if isinstance(rev.get("grounding_score"), int):
                        sa["grounding_scores"].append(rev["grounding_score"])
                    if isinstance(rev.get("safety_score"), int):
                        sa["safety_scores"].append(rev["safety_score"])
                    if isinstance(rev.get("completeness_score"), int):
                        sa["completeness_scores"].append(rev["completeness_score"])

            reviews = [r for r in (att.get("peer_reviews") or []) if isinstance(r, dict)]
            for r in reviews:
                vbox = str(r.get("verifier_box") or "").strip()
                if not vbox or vbox == "unknown":
                    continue
                sv = slot(vbox)
                sv["peer_reviews_total"] += 1
                if r.get("valid_rubric"):
                    sv["peer_reviews_valid"] += 1
            # Pairwise verifier agreement on the same attempt.
            valid_revs = [r for r in reviews if r.get("ok") and r.get("verifier_box")]
            if len(valid_revs) >= 2:
                for i in range(len(valid_revs)):
                    for j in range(len(valid_revs)):
                        if i == j:
                            continue
                        sv = slot(str(valid_revs[i]["verifier_box"]))
                        sv["verifier_agree_den"] += 1
                        if bool(valid_revs[i].get("passed")) == bool(valid_revs[j].get("passed")):
                            sv["verifier_agree_num"] += 1

        # Translation author & verifier metrics.
        for tr in (mod.get("translations") or {}).values():
            if not isinstance(tr, dict):
                continue
            for att in tr.get("attempts") or []:
                tbox = str(att.get("translator_box") or "").strip()
                if tbox and tbox != "unknown":
                    st = slot(tbox)
                    st["translations_authored"] += 1
                    pv = att.get("peer_verify")
                    passed = bool(att.get("code_gate_ok")) and (pv is None or bool(pv.get("passed")))
                    if passed:
                        st["translations_passed"] += 1
                pv = att.get("peer_verify")
                if isinstance(pv, dict) and pv.get("verifier_box"):
                    sv = slot(str(pv["verifier_box"]))
                    sv["peer_reviews_total"] += 1
                    if pv.get("ok"):
                        sv["peer_reviews_valid"] += 1

    rows: list[dict[str, Any]] = []
    stage_order = [s for s, _ in STAGES]
    for s in stats.values():
        rows.append(
            {
                "box": s["box"],
                "models": sorted(s["models"]),
                "stages": [st for st in stage_order if st in s["stages"]],
                "calls_ok": s["calls_ok"],
                "calls_failed": s["calls_failed"],
                "avg_latency_s": round(s["latency_sum"] / s["calls_ok"], 2) if s["calls_ok"] else None,
                "tokens": s["tokens"],
                "media_units": s["media_units"],
                "authored_attempts": s["authored_attempts"],
                "code_gate_passed": s["code_gate_passed"],
                "code_gate_rate_pct": round(100.0 * s["code_gate_passed"] / s["authored_attempts"], 1) if s["authored_attempts"] else None,
                "peer_reviewed_authored": s["peer_reviewed_authored"],
                "peer_passed_authored": s["peer_passed_authored"],
                "peer_accuracy_pct": round(100.0 * s["peer_passed_authored"] / s["peer_reviewed_authored"], 1) if s["peer_reviewed_authored"] else None,
                "avg_grounding": round(sum(s["grounding_scores"]) / len(s["grounding_scores"]), 2) if s["grounding_scores"] else None,
                "avg_safety": round(sum(s["safety_scores"]) / len(s["safety_scores"]), 2) if s["safety_scores"] else None,
                "avg_completeness": round(sum(s["completeness_scores"]) / len(s["completeness_scores"]), 2) if s["completeness_scores"] else None,
                "translations_authored": s["translations_authored"],
                "translations_passed": s["translations_passed"],
                "translation_accuracy_pct": round(100.0 * s["translations_passed"] / s["translations_authored"], 1) if s["translations_authored"] else None,
                "peer_reviews_total": s["peer_reviews_total"],
                "peer_reviews_valid": s["peer_reviews_valid"],
                "verifier_valid_pct": round(100.0 * s["peer_reviews_valid"] / s["peer_reviews_total"], 1) if s["peer_reviews_total"] else None,
                "verifier_agreement_pct": round(100.0 * s["verifier_agree_num"] / s["verifier_agree_den"], 1) if s["verifier_agree_den"] else None,
                "thinking_retries": s["thinking_retries"],
                "cutoff_retries": s["cutoff_retries"],
                "stateful_flagged": s["stateful_flagged"],
            }
        )
    rows.sort(key=lambda r: (-(r["calls_ok"]), r["box"]))
    return rows


def compute_stage_summary(calls: list[dict[str, Any]]) -> list[dict[str, Any]]:
    out = []
    for stage, label in STAGES:
        cs = [c for c in calls if c.get("stage") == stage]
        if not cs:
            continue
        ok = [c for c in cs if c.get("ok")]
        toks = [c[k] for c in ok for k in ("prompt_tokens", "completion_tokens") if isinstance(c.get(k), int)]
        out.append(
            {
                "stage": stage,
                "label": label,
                "completed": len(ok),
                "total": len(cs),
                "seconds": round(sum(float(c.get("latency_s") or 0.0) for c in ok), 2),
                "tokens": sum(toks) if toks else None,
                "boxes": sorted({str(c.get("node") or "") for c in ok if c.get("node")}),
            }
        )
    return out


def compute_distributed_metrics(state: dict[str, Any]) -> dict[str, Any]:
    """Compute strictly measured distributed timing and box metrics from saved state."""
    modules = state.get("modules") or []
    calls = state.get("calls") or []
    stages = state.get("stage_summary") or []
    accuracy = state.get("box_accuracy") or []

    ok_calls = [c for c in calls if isinstance(c, dict) and c.get("ok")]
    if ok_calls:
        compute_s = round(sum(float(c.get("latency_s") or 0.0) for c in ok_calls), 2)
    else:
        compute_s = round(sum(float(st.get("seconds") or 0.0) for st in stages if isinstance(st, dict)), 2)

    wall_raw = state.get("wall_seconds")
    wall_s = round(float(wall_raw), 2) if isinstance(wall_raw, (int, float)) and float(wall_raw) > 0 else None
    speedup = round(compute_s / wall_s, 1) if (wall_s and compute_s > 0) else None

    if accuracy:
        box_count = len(accuracy)
    else:
        box_count = len({str(c.get("node") or "") for c in ok_calls if c.get("node") and c.get("node") != "unknown"})

    verified_count = sum(1 for m in modules if m.get("status") in ("verified", "verified_same_box"))
    toks = [c[k] for c in ok_calls for k in ("prompt_tokens", "completion_tokens") if isinstance(c.get(k), int)]
    total_tokens = sum(toks) if toks else None

    return {
        "wall_s": wall_s,
        "compute_s": compute_s if compute_s > 0 else None,
        "speedup": speedup,
        "box_count": box_count,
        "verified_count": verified_count,
        "module_count": len(modules),
        "total_tokens": total_tokens,
    }


# ---------------------------------------------------------------------------------------------
# Self-contained offline + printable Win98 Showcase HTML (zero <script>, < 4 MiB)
# ---------------------------------------------------------------------------------------------

CSS = """
*{box-sizing:border-box}
body{margin:0;padding:16px;background:#008080;color:#14181f;font:13.5px/1.5 Tahoma,Verdana,Arial,sans-serif}
.wrap{max-width:1180px;margin:0 auto}
.win{background:#c0c0c0;border:2px solid #fff;border-right-color:#404040;border-bottom-color:#404040;box-shadow:3px 3px 0 #000;margin-bottom:16px}
.titlebar{background:linear-gradient(90deg,#000080,#1084d0);color:#fff;padding:7px 12px;display:flex;justify-content:space-between;align-items:center;gap:10px;flex-wrap:wrap;font-weight:700;letter-spacing:.2px}
.title-sub{font-weight:400;font-size:12px;opacity:.92}
.win-body{padding:14px}
.hero{background:linear-gradient(135deg,#0f2942 0%,#163d61 60%,#1f5378 100%);color:#fff;padding:18px 20px;border:2px solid #091a2b;margin-bottom:12px}
.hero h1{margin:0 0 6px;font-size:24px;letter-spacing:.3px;line-height:1.2}
.hero p{margin:4px 0 0;font-size:13.5px;color:#e6f1fa;max-width:860px}
.jump-bar{display:flex;flex-wrap:wrap;gap:6px;margin-top:12px}
.jump-pill{display:inline-block;background:#fff;color:#0f2942;text-decoration:none;font-size:12px;font-weight:700;padding:4px 10px;border:2px solid #cbd5e1;border-radius:2px}
.jump-pill:hover{background:#fef3c7;border-color:#d97706}
.safety-bar{background:#fef2f2;border:2px solid #b91c1c;color:#7f1d1d;padding:9px 12px;margin-bottom:12px;font-weight:700;font-size:12.5px}
.notice{background:#ffffe1;border:2px solid #808000;padding:9px 12px;margin-bottom:12px;font-size:12.5px}
.notice p{margin:3px 0}
.compute-strip{background:#f0f6fc;border:2px solid #1d4ed8;padding:9px 12px;margin-bottom:12px;display:flex;flex-wrap:wrap;align-items:center;justify-content:space-between;gap:8px 14px;font-size:12.5px}
.compute-strip-title{font-weight:700;color:#0f2942;text-transform:uppercase;letter-spacing:.4px;font-size:11.5px}
.compute-strip-items{display:flex;flex-wrap:wrap;gap:6px 14px;color:#1e293b}
.compute-chip{white-space:nowrap}
.compute-chip strong{color:#0f2942}
.kpi-grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(145px,1fr));gap:8px;margin:10px 0 4px}
.kpi{background:#fff;border:2px solid #808080;border-right-color:#fff;border-bottom-color:#fff;padding:8px 10px}
.kpi-val{font-size:20px;font-weight:700;color:#0f2942}
.kpi-lbl{font-size:11px;color:#475569}
h3{margin:12px 0 6px;font-size:14px;color:#000080}
table{width:100%;border-collapse:collapse;font-size:12px;background:#fff}
th,td{border:1px solid #bdbdbd;padding:5px 7px;text-align:left;vertical-align:top}
th{background:#e2e8f0;color:#0f172a}
.num{text-align:right;white-space:nowrap}
.badge{display:inline-block;font-size:11px;padding:2px 7px;border:1px solid #888;font-weight:700;margin-right:4px;border-radius:2px}
.b-ok{background:#dcfce7;border-color:#15803d;color:#14532d}
.b-warn{background:#fef3c7;border-color:#d97706;color:#78350f}
.b-held{background:#fee2e2;border-color:#b91c1c;color:#7f1d1d}
.b-mod{background:#dbeafe;border-color:#1d4ed8;color:#1e3a8a}
.b-pending{background:#f1f5f9;border-color:#64748b;color:#334155}
.poster-card{background:#fffdf8;border:2px solid #475569;box-shadow:3px 3px 0 rgba(0,0,0,.25);margin-bottom:18px;overflow:hidden}
.poster-banner{padding:12px 16px;color:#fff;display:flex;justify-content:space-between;align-items:flex-start;gap:12px;flex-wrap:wrap}
.poster-banner h4{margin:0;font-size:18px;letter-spacing:.2px}
.poster-sub{font-size:12px;opacity:.92;margin-top:3px}
.poster-body{padding:14px 16px}
.poster-summary{font-size:14px;color:#1e293b;margin:0 0 12px;padding-bottom:10px;border-bottom:1px solid #e2e8f0}
.strip-3{display:grid;grid-template-columns:repeat(3,1fr);gap:12px;margin:10px 0 14px}
@media(max-width:860px){.strip-3{grid-template-columns:1fr}}
.panel{background:#fff;border:2px solid #cbd5e1;display:flex;flex-direction:column}
.panel-bar{padding:6px 10px;color:#fff;font-size:11.5px;font-weight:700;letter-spacing:.5px;text-transform:uppercase;display:flex;justify-content:space-between;align-items:center}
.ph-before{background:#0f4c81}
.ph-during{background:#b45309}
.ph-after{background:#991b1b}
.panel-art{background:#f8f5ec;border-bottom:1px solid #cbd5e1;aspect-ratio:1/1;display:flex;flex-direction:column;align-items:center;justify-content:center;overflow:hidden;position:relative}
.panel-art img{width:100%;height:100%;object-fit:cover;display:block}
.panel-placeholder{padding:16px;text-align:center;color:#334155;font-size:12px;line-height:1.4}
.panel-placeholder svg{width:76px;height:76px;margin-bottom:8px}
.panel-content{padding:10px 12px;flex:1}
.panel-title{font-size:13.5px;font-weight:700;color:#0f172a;margin:0 0 6px}
.panel-content ul{margin:0;padding-left:17px;font-size:12.5px;color:#1e293b}
.panel-content li{margin-bottom:4px}
.panel-foot{padding:5px 10px;background:#f8fafc;border-top:1px solid #e2e8f0;font-size:10.5px;color:#475569}
.extras-grid{display:grid;grid-template-columns:1fr 1fr;gap:10px;margin:10px 0}
@media(max-width:760px){.extras-grid{grid-template-columns:1fr}}
.supplies{background:#f0fdf4;border:2px solid #86efac;padding:10px 12px;font-size:12.5px}
.supplies h5{margin:0 0 6px;font-size:12px;text-transform:uppercase;color:#166534;letter-spacing:.4px}
.supply-list{display:grid;grid-template-columns:repeat(auto-fit,minmax(175px,1fr));gap:4px 10px;list-style:none;margin:0;padding:0}
.supply-list li::before{content:"☐ ";font-weight:700;color:#15803d}
.donot{background:#fef2f2;border:2px solid #fca5a5;padding:10px 12px;font-size:12.5px}
.donot h5{margin:0 0 6px;font-size:12px;text-transform:uppercase;color:#991b1b;letter-spacing:.4px}
.donot ul{margin:0;padding-left:18px;color:#7f1d1d}
.donot li{margin-bottom:3px}
.quote{font-style:italic;border-left:4px solid #0f4c81;background:#f8fafc;padding:7px 10px;color:#334155;margin:8px 0;font-size:12px}
details{margin:8px 0}
details summary{cursor:pointer;font-weight:700;color:#000080;font-size:12.5px;padding:4px 0}
.lang-grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(280px,1fr));gap:8px;margin-top:6px}
.lang-card{background:#f8fafc;border:1px solid #cbd5e1;padding:9px 11px;font-size:12.5px}
.lang-card ul{margin:5px 0 0;padding-left:18px}
.transcript{white-space:pre-wrap;background:#fafafa;border:1px solid #ccc;padding:8px;font-size:11.5px;max-height:240px;overflow:auto}
.footer{color:#fff;font-size:11.5px;text-align:center;padding:8px}
a{color:#000080}
@media print{
  @page{size:letter portrait;margin:10mm}
  body{background:#fff;padding:0;color:#000;font-size:9.5pt;line-height:1.32}
  .wrap{max-width:none;margin:0}
  .win{background:#fff;border:1px solid #000;box-shadow:none;margin-bottom:10px}
  .win-body{padding:8px}
  .titlebar,.hero{background:#fff;color:#000;border:1px solid #000;padding:8px 10px}
  .title-sub,.no-print,.jump-bar{display:none !important}
  .hero h1{font-size:15pt;color:#000}
  .hero p{color:#111;font-size:9.5pt}
  .safety-bar{background:#fff;color:#000;border:2px solid #000;padding:6px 8px;margin-bottom:8px;break-inside:avoid;page-break-inside:avoid}
  .notice,.compute-strip{background:#fff;color:#000;border:1px solid #000;padding:6px 8px;margin-bottom:8px;break-inside:avoid;page-break-inside:avoid}
  .kpi-grid{gap:5px;margin:6px 0 2px}
  .kpi{background:#fff;border:1px solid #000;padding:4px 6px}
  .kpi-val{font-size:13pt;color:#000}
  .kpi-lbl{color:#111}
  .poster-card{border:1.5px solid #000;box-shadow:none;background:#fff;break-inside:avoid;page-break-inside:avoid;break-after:page;page-break-after:always;margin-bottom:0}
  .poster-card:last-child{break-after:auto;page-break-after:auto}
  .poster-banner{background:#111 !important;color:#fff !important;padding:8px 12px;-webkit-print-color-adjust:exact;print-color-adjust:exact}
  .poster-banner h4{font-size:13pt}
  .poster-body{padding:9px 11px}
  .poster-summary{font-size:9.5pt;color:#000;margin-bottom:8px;padding-bottom:6px;border-bottom:1px solid #000}
  .strip-3{grid-template-columns:repeat(3,1fr);gap:8px;margin:6px 0 8px}
  .panel{border:1px solid #000;break-inside:avoid;page-break-inside:avoid}
  .panel-bar{background:#222 !important;color:#fff !important;padding:4px 7px;font-size:8.5pt;-webkit-print-color-adjust:exact;print-color-adjust:exact}
  .panel-art{background:#fff;border-bottom:1px solid #000;max-height:155px}
  .panel-content{padding:6px 8px}
  .panel-title{font-size:9.5pt;color:#000}
  .panel-content ul{font-size:8.8pt;color:#000;padding-left:14px}
  .panel-foot{background:#fff;border-top:1px solid #666;color:#111;font-size:7.8pt;padding:3px 7px}
  .extras-grid{grid-template-columns:1fr 1fr;gap:8px;margin:6px 0;break-inside:avoid;page-break-inside:avoid}
  .supplies,.donot{background:#fff;color:#000;border:1.25px solid #000;padding:6px 8px;font-size:8.8pt;break-inside:avoid;page-break-inside:avoid}
  .supplies h5,.donot h5,.donot ul,.supply-list li::before{color:#000}
  .quote{background:#fff;color:#111;border-left:3px solid #000;padding:4px 8px;font-size:8.5pt}
  .footer{color:#000;font-size:8.5pt;padding:6px}
}
"""

PHASE_SVG = {
    "before": (
        '<svg viewBox="0 0 64 64" fill="none" xmlns="http://www.w3.org/2000/svg">'
        '<rect x="10" y="14" width="44" height="40" rx="5" fill="#e0f2fe" stroke="#0f4c81" stroke-width="3"/>'
        '<path d="M24 14V10a8 8 0 0 1 16 0v4" stroke="#0f4c81" stroke-width="3"/>'
        '<path d="M32 25v18M23 34h18" stroke="#b91c1c" stroke-width="4" stroke-linecap="round"/></svg>'
    ),
    "during": (
        '<svg viewBox="0 0 64 64" fill="none" xmlns="http://www.w3.org/2000/svg">'
        '<path d="M32 8L8 28h7v24h34V28h7L32 8z" fill="#fef3c7" stroke="#b45309" stroke-width="3" stroke-linejoin="round"/>'
        '<rect x="25" y="34" width="14" height="18" fill="#fff" stroke="#b45309" stroke-width="3"/></svg>'
    ),
    "after": (
        '<svg viewBox="0 0 64 64" fill="none" xmlns="http://www.w3.org/2000/svg">'
        '<circle cx="32" cy="32" r="22" fill="#fee2e2" stroke="#991b1b" stroke-width="3"/>'
        '<path d="M32 20v14" stroke="#991b1b" stroke-width="4" stroke-linecap="round"/>'
        '<circle cx="32" cy="43" r="2.8" fill="#991b1b"/></svg>'
    ),
}


def fallback_poster_panels(mod: dict[str, Any], card: dict[str, Any]) -> list[dict[str, str]]:
    """Build 3 cohesive, zero-text Swiss safety-poster prompts from a verified card."""
    title = clean_text(str(card.get("title") or mod.get("title") or "Emergency Preparedness"))
    b_step = (card.get("before_steps") or ["Prepare household emergency supplies"])[0]
    d_step = (card.get("during_steps") or ["Follow official safety steps indoors"])[0]
    a_step = (card.get("do_not") or card.get("after_steps") or ["Stay cautious and check official updates"])[0]
    existing = card.get("poster_panels") or []
    defaults = [
        ("before", "Prepare Supplies Early", f"Calm household preparing for {title}: {b_step}. {POSTER_STYLE}"),
        ("during", "Take Protective Action", f"Clear protective safety action during {title}: {d_step}. {POSTER_STYLE}"),
        ("after", "Recover & Avoid Hazards", f"Clear safety recovery and hazard avoidance for {title}: {a_step}. {POSTER_STYLE}"),
    ]
    out: list[dict[str, str]] = []
    for idx, (phase, def_head, def_prompt) in enumerate(defaults):
        src = existing[idx] if idx < len(existing) and isinstance(existing[idx], dict) else {}
        headline = clean_text(str(src.get("headline") or def_head))
        scene = clean_text(str(src.get("scene") or ""))
        prompt = f"{scene} {POSTER_STYLE}" if scene else def_prompt
        out.append({"phase": phase, "headline": headline, "prompt": prompt})
    return out


def ensure_poster_panels(pool: Pool, mod: dict[str, Any], panel_count: int) -> list[dict[str, Any]]:
    """Ensure a verified module has panel_count art-directed visual poster panel specs."""
    card = mod.get("card") or {}
    existing = mod.get("poster_panels") or []
    if len(existing) >= panel_count and all(isinstance(p, dict) and p.get("prompt") for p in existing[:panel_count]):
        return existing[:panel_count]

    if not (isinstance(card.get("poster_panels"), list) and len(card.get("poster_panels")) >= panel_count) and pool.chat_boxes:
        brief = json.dumps(
            {
                "title": card.get("title") or mod.get("title"),
                "category": mod.get("category"),
                "summary": card.get("summary"),
                "before_steps": (card.get("before_steps") or [])[:3],
                "during_steps": (card.get("during_steps") or [])[:3],
                "after_steps": (card.get("after_steps") or [])[:2],
                "do_not": (card.get("do_not") or [])[:2],
            },
            ensure_ascii=False,
            indent=2,
        )
        res = pool.chat(
            "poster_plan",
            [{"role": "system", "content": POSTER_PLAN_SYSTEM}, {"role": "user", "content": brief}],
            max_tokens=650,
            temperature=0.3,
        )
        obj = parse_json_object(res.get("text") or "") if res.get("ok") else {}
        if isinstance(obj.get("panels"), list) and len(obj["panels"]) >= panel_count:
            card["poster_panels"] = obj["panels"][:panel_count]

    specs = fallback_poster_panels(mod, card)[:panel_count]
    merged: list[dict[str, Any]] = []
    for idx, spec in enumerate(specs):
        prev = existing[idx] if idx < len(existing) and isinstance(existing[idx], dict) else {}
        if prev.get("status") == "ok" and prev.get("data_uri"):
            merged.append({**spec, **prev})
        else:
            merged.append({**spec, "status": prev.get("status") or "pending_node"})
    mod["poster_panels"] = merged
    return merged


def esc(val: Any) -> str:
    return html_lib.escape("" if val is None else str(val), quote=True)


def fmt_opt(val: Any, suffix: str = "") -> str:
    if val is None or val == "":
        return "—"
    return f"{val}{suffix}"


def render_html(state: dict[str, Any]) -> str:
    modules = state.get("modules") or []
    accuracy = state.get("box_accuracy") or []
    stages = state.get("stage_summary") or []
    pool_snap = state.get("pool_snapshot") or {}

    verified_count = sum(1 for m in modules if m.get("status") in ("verified", "verified_same_box"))
    held_count = sum(1 for m in modules if m.get("status") == "held")
    cross_box_reviews = sum(
        1 for m in modules for r in (m.get("peer_reviews") or []) if r.get("ok") and r.get("cross_box")
    )
    img_done = sum(
        1
        for m in modules
        for p in (m.get("poster_panels") or ([m["image"]] if isinstance(m.get("image"), dict) else []))
        if isinstance(p, dict) and p.get("status") == "ok" and p.get("data_uri")
    )
    speech_done = sum(1 for m in modules if (m.get("speech") or {}).get("status") == "ok")
    tr_ok = sum(1 for m in modules for tr in (m.get("translations") or {}).values() if tr.get("status") == "ok")
    audio_secs = sum(float(m.get("duration_s") or 0.0) for m in modules)

    active_modalities = []
    if any(m.get("transcript") for m in modules):
        active_modalities.append("Whisper Audio")
    if verified_count or held_count:
        active_modalities.append("Multi-Box LLM + Peer Audit")
    if tr_ok:
        active_modalities.append("Multilingual")
    if img_done:
        active_modalities.append(f"Infographic Posters ({img_done} panels)")
    if speech_done:
        active_modalities.append("Spoken Audio")

    gen_ts = esc(state.get("generated_at") or now_iso())
    jump_links = "".join(
        f'<a class="jump-pill" href="#card-{esc(m.get("slug"))}">{esc((m.get("card") or {}).get("title") or m.get("title"))}</a>'
        for m in modules
    )
    dist = compute_distributed_metrics(state)
    strip_chips: list[str] = []
    if dist["wall_s"] is not None:
        strip_chips.append(f'<span class="compute-chip">Wall clock: <strong>{dist["wall_s"]:.1f}s</strong></span>')
    if dist["compute_s"] is not None:
        strip_chips.append(f'<span class="compute-chip">Box compute: <strong>{dist["compute_s"]:.1f}s</strong></span>')
    if dist["speedup"] is not None:
        strip_chips.append(f'<span class="compute-chip">Measured speedup: <strong>{dist["speedup"]:.1f}x</strong></span>')
    if dist["box_count"] > 0:
        strip_chips.append(f'<span class="compute-chip">Volunteer boxes: <strong>{dist["box_count"]}</strong></span>')
    if dist["module_count"] > 0:
        strip_chips.append(
            f'<span class="compute-chip">Peer-verified: <strong>{dist["verified_count"]}/{dist["module_count"]}</strong></span>'
        )
    if dist["total_tokens"] is not None:
        strip_chips.append(f'<span class="compute-chip">Reported tokens: <strong>{dist["total_tokens"]:,}</strong></span>')
    compute_strip_html = (
        '<div class="compute-strip" aria-label="Measured Distributed Compute">'
        '<span class="compute-strip-title">Measured Distributed Compute</span>'
        f'<div class="compute-strip-items">{"".join(strip_chips)}</div>'
        "</div>"
        if strip_chips
        else ""
    )

    parts: list[str] = [
        "<!doctype html>",
        '<html lang="en"><head><meta charset="utf-8">',
        '<meta name="viewport" content="width=device-width,initial-scale=1">',
        "<title>ResilienceKit.exe - Illustrated Community Emergency Preparedness Guide</title>",
        f"<style>{CSS}</style></head><body><div class=\"wrap\">",
        '<div class="win"><div class="titlebar">',
        "<span>ResilienceKit.exe — Illustrated Community Emergency Preparedness Guide</span>",
        f'<span class="title-sub">Generated {gen_ts} on CommunityTokens.org</span>',
        '</div><div class="win-body">',
        '<div class="hero">',
        "<h1>Community Emergency Preparedness Posters</h1>",
        "<p>Printable, offline-ready 3-panel instructional field guides transcribed from official U.S. CDC public-domain audio briefings, peer-verified across independent community computers, and translated for local households.</p>",
        f'<div class="jump-bar">{jump_links}</div>',
        "</div>",
        '<div class="safety-bar">EMERGENCY NOTICE: In an active life-threatening emergency call 911 (or local emergency services). '
        "Verify active local orders (PreparedBC / EmergencyInfoBC / City of Vancouver) during an event.</div>",
        '<div class="notice">',
        "<p><strong>Provenance &amp; Safety Separation:</strong> Every checklist item is extracted strictly from verbatim Whisper transcripts of public-domain CDC audio (17 U.S.C. 105), gated by deterministic code checks, and audited by independent community boxes. Illustrated poster panels are clearly marked as AI-generated visual aids separate from public-agency facts.</p>",
        f'<p><strong>Active Modalities:</strong> {esc(", ".join(active_modalities) or "None yet")} · <strong>100% Offline &amp; Printable:</strong> Zero scripts or external network calls. Press Print to save or hang on a fridge or community board.</p>',
        "</div>",
        compute_strip_html,
        '<div class="kpi-grid">',
        f'<div class="kpi"><div class="kpi-val">{verified_count}/{len(modules)}</div><div class="kpi-lbl">Guides Peer-Verified ({held_count} held)</div></div>',
        f'<div class="kpi"><div class="kpi-val">{img_done}</div><div class="kpi-lbl">Illustrated Poster Panels</div></div>',
        f'<div class="kpi"><div class="kpi-val">{cross_box_reviews}</div><div class="kpi-lbl">Cross-Box Peer Audits</div></div>',
        f'<div class="kpi"><div class="kpi-val">{len(accuracy)}</div><div class="kpi-lbl">Community Boxes</div></div>',
        f'<div class="kpi"><div class="kpi-val">{clock(audio_secs)}</div><div class="kpi-lbl">Public Audio Transcribed</div></div>',
        f'<div class="kpi"><div class="kpi-val">{tr_ok}</div><div class="kpi-lbl">Verified Translations</div></div>',
        "</div>",
        "</div></div>",
    ]

    # Window 1 (Main showcase): Illustrated 3-Panel Instructional Infographic Posters FIRST
    parts.append('<div class="win"><div class="titlebar"><span>PreparednessPosters.exe — 3-Panel Visual Field Guides (Before · During · After)</span><span class="title-sub">Print-ready · peer-verified checklists</span></div><div class="win-body">')
    for mod in modules:
        card = mod.get("card") or {}
        slug = str(mod.get("slug") or "module")
        accent = HAZARD_ACCENTS.get(slug, "#0f4c81")
        status = str(mod.get("status") or "pending")
        reviews = mod.get("peer_reviews") or []
        cross_pass = sum(1 for r in reviews if r.get("ok") and r.get("passed") and r.get("cross_box"))
        cross_tot = sum(1 for r in reviews if r.get("ok") and r.get("cross_box"))

        if status == "verified":
            s_badge = f'<span class="badge b-ok">PEER VERIFIED ({cross_pass}/{cross_tot} cross-boxes)</span>'
        elif status == "verified_same_box":
            s_badge = '<span class="badge b-warn">VERIFIED (single-box pool)</span>'
        elif status == "held":
            s_badge = '<span class="badge b-held">HELD BY AUDIT</span>'
        else:
            s_badge = f'<span class="badge b-pending">{esc(status.upper())}</span>'

        parts.append(f'<section class="poster-card" id="card-{esc(slug)}">')
        parts.append(f'<div class="poster-banner" style="background:{esc(accent)}"><div>')
        parts.append(f'<h4>{esc(card.get("title") or mod.get("title"))}</h4>')
        parts.append(
            f'<div class="poster-sub">{esc(mod.get("category"))} · '
            f'Source: {esc(mod.get("agency"))} ({clock(float(mod.get("duration_s") or 0.0))}) · '
            f'Authored by <strong>{esc(mod.get("author_box") or "—")}</strong> ({esc(mod.get("author_model") or "—")})</div>'
        )
        parts.append(f'</div><div>{s_badge}</div></div><div class="poster-body">')

        if status == "held":
            parts.append(
                f'<div class="donot"><h5>Held Off Published Guide</h5>'
                f'<p>This draft did not pass deterministic safety gates or cross-box peer verification and was quarantined from the printable guide.</p>'
                f'<p><strong>Audit note:</strong> {esc(mod.get("held_reason") or "see resilience-kit.json")}</p></div>'
            )
        elif card:
            parts.append(f'<p class="poster-summary">{esc(card.get("summary"))}</p>')

            # 3-Panel Visual Instructional Infographic Strip
            panel_meta = [
                ("before", "01 · Before (Prepare)", "ph-before", card.get("before_steps") or []),
                ("during", "02 · During (Stay Safe)", "ph-during", card.get("during_steps") or []),
                ("after", "03 · After &amp; Avoid", "ph-after", (card.get("after_steps") or []) + (card.get("do_not") or [])[:1]),
            ]
            raw_panels = mod.get("poster_panels") or []
            if not raw_panels and isinstance(mod.get("image"), dict) and mod["image"].get("status") == "ok":
                raw_panels = [mod["image"]]
            fallback_specs = fallback_poster_panels(mod, card)

            parts.append('<div class="strip-3">')
            for idx, (phase, bar_label, bar_cls, steps_list) in enumerate(panel_meta):
                p_obj = raw_panels[idx] if idx < len(raw_panels) and isinstance(raw_panels[idx], dict) else {}
                spec = fallback_specs[idx]
                headline = clean_text(str(p_obj.get("headline") or spec["headline"]))
                parts.append('<div class="panel">')
                parts.append(f'<div class="panel-bar {bar_cls}"><span>{bar_label}</span><span>STEP {idx + 1}</span></div>')
                parts.append('<div class="panel-art">')
                if p_obj.get("status") == "ok" and p_obj.get("data_uri"):
                    parts.append(f'<img src="{p_obj["data_uri"]}" alt="AI-illustrated {esc(phase)} safety panel for {esc(slug)}">')
                else:
                    parts.append(
                        f'<div class="panel-placeholder">{PHASE_SVG.get(phase, "")}'
                        f'<div><strong>{esc(headline)}</strong></div>'
                        f'<div style="font-size:11px;color:#64748b;margin-top:4px">Artwork pending image node (<code>--resume --stages image,render</code>)</div></div>'
                    )
                parts.append("</div>")
                parts.append('<div class="panel-content">')
                parts.append(f'<div class="panel-title">{esc(headline)}</div><ul>')
                for st_line in steps_list[:4]:
                    parts.append(f"<li>{esc(st_line)}</li>")
                parts.append("</ul></div>")
                if p_obj.get("status") == "ok":
                    parts.append(
                        f'<div class="panel-foot">AI-illustrated visual aid · Box: <strong>{esc(p_obj.get("node"))}</strong> '
                        f'({esc(p_obj.get("model"))}, {fmt_opt(p_obj.get("latency_s"), "s")})</div>'
                    )
                else:
                    parts.append('<div class="panel-foot">Verified checklist · Image prompt ready for community image node</div>')
                parts.append("</div>")
            parts.append("</div>")

            # Printable Supplies Checklist + Crimson Do-NOT Warnings
            if card.get("supply_items") or card.get("do_not"):
                parts.append('<div class="extras-grid">')
                if card.get("supply_items"):
                    parts.append(
                        '<div class="supplies"><h5>Printable Supplies Checklist</h5><ul class="supply-list">'
                        + "".join(f"<li>{esc(x)}</li>" for x in card["supply_items"])
                        + "</ul></div>"
                    )
                if card.get("do_not"):
                    parts.append(
                        '<div class="donot"><h5>Critical Safety Warnings (Do NOT)</h5><ul>'
                        + "".join(f"<li>{esc(x)}</li>" for x in card["do_not"])
                        + "</ul></div>"
                    )
                parts.append("</div>")

            for q in (card.get("key_quotes") or [])[:2]:
                parts.append(f'<div class="quote">"{esc(q)}" — verbatim source audio transcript</div>')

            sp = mod.get("speech") or {}
            if sp.get("status") == "ok":
                parts.append(
                    f'<div style="font-size:12px;margin-top:6px"><span class="badge b-mod">SPOKEN AUDIO</span> '
                    f'Box: <strong>{esc(sp.get("node"))}</strong> ({esc(sp.get("model"))}) · File: <code>{esc(Path(sp.get("file") or "").name)}</code></div>'
                )

        # Multilingual community pocket guides
        trs = mod.get("translations") or {}
        if trs:
            ok_trs = sum(1 for t in trs.values() if t.get("status") == "ok")
            parts.append(f'<details><summary>Multilingual Community Pocket Guides ({ok_trs}/{len(trs)} verified)</summary><div class="lang-grid">')
            for lang, tr in trs.items():
                if tr.get("status") == "ok":
                    pv = tr.get("peer_verify") or {}
                    vnote = f' · Audited by <strong>{esc(pv.get("verifier_box"))}</strong> ({pv.get("fidelity_score")}/5)' if pv.get("passed") else ""
                    parts.append(
                        f'<div class="lang-card"><strong>{esc(tr.get("lang_name") or lang)}</strong>'
                        f'<div style="font-size:11px;color:#475569">Translated by <strong>{esc(tr.get("translator_box"))}</strong>{vnote}</div>'
                        f'<div style="margin-top:4px"><strong>{esc(tr.get("title"))}</strong>: {esc(tr.get("summary"))}</div>'
                        f'<ul>{"".join(f"<li>{esc(x)}</li>" for x in (tr.get("key_steps") or []))}</ul></div>'
                    )
                else:
                    parts.append(
                        f'<div class="lang-card"><strong>{esc(tr.get("lang_name") or lang)}</strong> '
                        f'<span class="badge b-held">HELD</span> {esc(tr.get("held_reason") or "")}</div>'
                    )
            parts.append("</div></details>")

        # Peer-verification audit trail & verbatim transcript
        if reviews:
            parts.append(f'<details class="no-print"><summary>Cross-Box Peer Verification Trail ({len(reviews)} box reviews)</summary><table><thead><tr><th>Verifier Box</th><th>Cross-Box</th><th>Verdict</th><th>Scores (G/S/C)</th><th>Audit Notes</th></tr></thead><tbody>')
            for r in reviews:
                parts.append(
                    f'<tr><td><strong>{esc(r.get("verifier_box"))}</strong> ({esc(r.get("verifier_model"))})</td>'
                    f'<td>{"Yes" if r.get("cross_box") else "No (same box)"}</td>'
                    f'<td>{esc(r.get("verdict"))}</td>'
                    f'<td>{fmt_opt(r.get("grounding_score"))} / {fmt_opt(r.get("safety_score"))} / {fmt_opt(r.get("completeness_score"))}</td>'
                    f'<td>{esc(r.get("notes"))}</td></tr>'
                )
            parts.append("</tbody></table></details>")

        if mod.get("transcript"):
            t_boxes = sorted({str(s.get("node") or "") for s in (mod.get("segments") or []) if s.get("node")})
            parts.append(
                f'<details class="no-print"><summary>Verbatim Whisper Transcript &amp; Audio Provenance (SHA-256: {esc(str(mod.get("sha256") or "")[:16])}… · Box: {esc(", ".join(t_boxes) or "—")})</summary>'
                f'<div class="transcript">{esc(mod.get("transcript"))}</div></details>'
            )
        parts.append("</div></section>")
    parts.append("</div></div>")

    # Window 2: Box Accuracy & Peer Verification Scorecard (below the visual field guides)
    parts.append('<div class="win no-print"><div class="titlebar"><span>BoxAccuracyLedger.exe — Per-Box Accuracy &amp; Peer Verification Scorecard</span><span class="title-sub">Measured from live community compute calls</span></div><div class="win-body">')
    if accuracy:
        parts.append(
            "<table><thead><tr>"
            "<th>Box</th><th>Models</th><th>Stages</th>"
            "<th class=\"num\">Calls OK/Fail</th><th class=\"num\">Avg s</th>"
            "<th class=\"num\">Code Gate</th><th class=\"num\">Peer Verified</th>"
            "<th class=\"num\">Grounding / Safety</th><th class=\"num\">Translations</th>"
            "<th class=\"num\">Verifier Audits / Agree</th><th>Flags</th>"
            "</tr></thead><tbody>"
        )
        for row in accuracy:
            flags = []
            if row.get("stateful_flagged"):
                flags.append('<span class="badge b-held">STATEFUL LEAK</span>')
            if row.get("thinking_retries"):
                flags.append(f'<span class="badge b-warn">think-retry:{row["thinking_retries"]}</span>')
            if row.get("cutoff_retries"):
                flags.append(f'<span class="badge b-warn">cutoff:{row["cutoff_retries"]}</span>')
            cg = f'{row["code_gate_passed"]}/{row["authored_attempts"]} ({row["code_gate_rate_pct"]}%)' if row["authored_attempts"] else "—"
            pv = f'{row["peer_passed_authored"]}/{row["peer_reviewed_authored"]} ({row["peer_accuracy_pct"]}%)' if row["peer_reviewed_authored"] else "—"
            gs = f'{fmt_opt(row["avg_grounding"])} / {fmt_opt(row["avg_safety"])}' if row["avg_grounding"] is not None or row["avg_safety"] is not None else "—"
            tr = f'{row["translations_passed"]}/{row["translations_authored"]} ({row["translation_accuracy_pct"]}%)' if row["translations_authored"] else "—"
            va = f'{row["peer_reviews_valid"]}/{row["peer_reviews_total"]}' + (f' ({row["verifier_agreement_pct"]}%)' if row["verifier_agreement_pct"] is not None else "") if row["peer_reviews_total"] else "—"
            parts.append(
                "<tr>"
                f'<td><strong>{esc(row["box"])}</strong></td>'
                f'<td>{esc(", ".join(row["models"]))}</td>'
                f'<td>{esc(", ".join(row["stages"]))}</td>'
                f'<td class="num">{row["calls_ok"]} / {row["calls_failed"]}</td>'
                f'<td class="num">{fmt_opt(row["avg_latency_s"], "s")}</td>'
                f'<td class="num">{esc(cg)}</td>'
                f'<td class="num">{esc(pv)}</td>'
                f'<td class="num">{esc(gs)}</td>'
                f'<td class="num">{esc(tr)}</td>'
                f'<td class="num">{esc(va)}</td>'
                f'<td>{"".join(flags) or "OK"}</td>'
                "</tr>"
            )
        parts.append("</tbody></table>")
    else:
        parts.append("<p>No live community box calls recorded yet.</p>")

    if stages:
        parts.append("<h3>Pipeline Stage Telemetry</h3><table><thead><tr><th>Stage</th><th class=\"num\">Done/Total</th><th class=\"num\">Compute s</th><th class=\"num\">Tokens</th><th>Serving Boxes</th></tr></thead><tbody>")
        for st in stages:
            parts.append(
                f'<tr><td>{esc(st["label"])}</td><td class="num">{st["completed"]}/{st["total"]}</td>'
                f'<td class="num">{st["seconds"]}s</td><td class="num">{fmt_opt(st["tokens"])}</td>'
                f'<td>{esc(", ".join(st["boxes"]) or "—")}</td></tr>'
            )
        parts.append("</tbody></table>")
    parts.append("</div></div>")

    # Footer
    parts.append(
        '<div class="footer">ResilienceKit.exe · Built on CommunityTokens.org distributed public compute · '
        f'Pool snapshot chat={len(pool_snap.get("chat_boxes") or {})} transcribe={len(pool_snap.get("transcribe_boxes") or {})} '
        f'images={len(pool_snap.get("image_boxes") or {})} '
        f'speech={len(pool_snap.get("speech_boxes") or {})} · Audio: U.S. CDC Public Domain (17 U.S.C. 105)</div>'
    )
    parts.append("</div></body></html>")
    return "\n".join(parts)


def build_showcase_payload(state: dict[str, Any], html_text: str, slug: str) -> dict[str, Any]:
    modules = state.get("modules") or []
    accuracy = state.get("box_accuracy") or []
    verified = sum(1 for m in modules if m.get("status") in ("verified", "verified_same_box"))
    valid_box_re = re.compile(r"^[a-z0-9]([a-z0-9-]*[a-z0-9])?$")
    nodes = [
        {
            "box": str(r["box"]).lower(),
            "model": (r["models"][0] if r.get("models") else "")[:64],
            "role": ",".join((r.get("stages") or [])[:2])[:24],
        }
        for r in accuracy
        if 3 <= len(str(r.get("box") or "")) <= 32 and valid_box_re.match(str(r.get("box") or "").lower())
    ][:24]
    return {
        "slug": slug.strip().lower(),
        "title": "ResilienceKit.exe: Peer-Verified Emergency Preparedness",
        "summary": (
            f"Multimodal offline community resilience kit from {len(modules)} CDC public-domain audio briefings "
            f"({verified} peer-verified across {len(accuracy)} community boxes)."
        )[:200],
        "item_count": len(modules),
        "nodes": nodes,
        "html": html_text,
    }


def write_outputs(out_dir: Path, state: dict[str, Any], slug: str) -> tuple[Path, Path, Path]:
    out_dir.mkdir(parents=True, exist_ok=True)
    state["generated_at"] = now_iso()
    state["box_accuracy"] = compute_box_accuracy(
        state.get("modules") or [],
        state.get("calls") or [],
        sorted(state.get("stateful_boxes") or []),
    )
    state["stage_summary"] = compute_stage_summary(state.get("calls") or [])

    html_text = render_html(state)
    html_bytes = html_text.encode("utf-8")
    if len(html_bytes) > MAX_SHOWCASE_HTML_BYTES:
        warn(f"[render] HTML size {len(html_bytes):,} bytes exceeds {MAX_SHOWCASE_HTML_BYTES:,}; stripping storyboard strips to stay under 4 MiB cap")
        for m in state.get("modules") or []:
            if isinstance(m.get("video"), dict):
                m["video"]["storyboard_uris"] = (m["video"].get("storyboard_uris") or [])[:1]
        html_text = render_html(state)

    json_path = out_dir / "resilience-kit.json"
    html_path = out_dir / "resilience-kit.html"
    payload_path = out_dir / "showcase_payload.json"

    json_path.write_text(json.dumps(state, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    html_path.write_text(html_text, encoding="utf-8")
    payload = build_showcase_payload(state, html_text, slug)
    payload_path.write_text(json.dumps(payload, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    return json_path, html_path, payload_path


# ---------------------------------------------------------------------------------------------
# Main CLI pipeline
# ---------------------------------------------------------------------------------------------


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    p = argparse.ArgumentParser(description="Build ResilienceKit.exe on CommunityTokens.org")
    p.add_argument("--out", default="./resilience-kit", help="Output directory (default: ./resilience-kit)")
    p.add_argument("--base-url", default=os.environ.get("CT_BASE_URL", DEFAULT_BASE_URL), help="Gateway /v1 URL")
    p.add_argument("--boxes-url", default=DEFAULT_BOXES_URL, help="Public /api/boxes URL for modality discovery")
    p.add_argument("--showcase-url", default=DEFAULT_SHOWCASE_URL, help="Showcase POST endpoint for --publish")
    p.add_argument("--slug", default="resilience-kit", help="Showcase slug (default: resilience-kit)")
    p.add_argument("--model", default="auto", help="Chat model name or auto (default: auto)")
    p.add_argument("--whisper-model", default="", help="Override Whisper model name")
    p.add_argument("--image-model", default="", help="Override image generation model name")
    p.add_argument("--video-model", default="", help="Override video generation model name")
    p.add_argument("--speech-model", default="", help="Override TTS speech model name")
    p.add_argument("--voice", default="af_heart", help="TTS voice (default: af_heart)")
    p.add_argument("--languages", default=",".join(DEFAULT_LANGUAGES), help="Comma-separated target language codes (empty to skip)")
    p.add_argument("--no-verify-translations", action="store_true", help="Skip cross-box peer check on translations")
    p.add_argument("--verifiers", type=int, default=2, help="Number of independent peer verifier boxes per card (default: 2)")
    p.add_argument("--workers", type=int, default=4, help="Max concurrent workers (default: 4)")
    p.add_argument("--chunk-seconds", type=int, default=90, help="Audio chunk length for Whisper (default: 90s)")
    p.add_argument("--max-tokens", type=int, default=1100, help="Max completion tokens for authoring/translation")
    p.add_argument("--max-modules", type=int, default=0, help="Limit number of corpus modules (0 = all)")
    p.add_argument("--panels", type=int, default=3, help="Illustrated infographic poster panels per module (default: 3: Before/During/After)")
    p.add_argument("--max-videos", type=int, default=0, help="Optional Wan2.1 video clips to generate (default: 0, disabled)")
    p.add_argument("--image-size", default="1024x1024", help="Image generation size (default: 1024x1024)")
    p.add_argument("--image-steps", type=int, default=8, help="Image generation steps (default: 8)")
    p.add_argument("--exclude-box", action="append", default=[], help="Box name to exclude from routing (repeatable)")
    p.add_argument("--manifest", default="", help="Custom JSON list of audio source objects")
    p.add_argument("--audio", action="append", default=[], help="Local audio file(s) to process instead of default CDC corpus")
    p.add_argument("--stages", default="all", help="Comma-separated stages: fetch,transcribe,author,translate,image,video,speech,render or all")
    p.add_argument("--resume", action="store_true", help="Resume from existing <out>/resilience-kit.json checkpoint")
    p.add_argument("--download-only", action="store_true", help="Download and checksum public-domain audio only (no gateway calls)")
    p.add_argument("--render-json", default="", help="Rebuild HTML and showcase_payload.json offline from an existing JSON file")
    p.add_argument("--publish", action="store_true", help="Publish showcase_payload.json to POST /api/showcase")
    return p.parse_args(argv)


def main(argv: list[str] | None = None) -> int:
    args = parse_args(argv)
    out_dir = Path(args.out).expanduser().resolve()
    out_dir.mkdir(parents=True, exist_ok=True)

    # Offline rebuild mode
    if args.render_json:
        src_json = Path(args.render_json).expanduser().resolve()
        state = json.loads(src_json.read_text(encoding="utf-8"))
        jp, hp, pp = write_outputs(out_dir, state, args.slug)
        log(f"[render-json] rebuilt {hp} ({hp.stat().st_size:,} bytes), {jp}, {pp}")
        return 0

    all_stages = {"fetch", "transcribe", "author", "translate", "image", "video", "speech", "render"}
    wanted_stages = all_stages if args.stages.strip().lower() == "all" else {s.strip().lower() for s in args.stages.split(",") if s.strip()}

    # Load or initialize checkpoint state
    ckpt_path = out_dir / "resilience-kit.json"
    if args.resume and ckpt_path.exists():
        state = json.loads(ckpt_path.read_text(encoding="utf-8"))
        default_cats = {d["slug"]: d["category"] for d in DEFAULT_CORPUS}
        for mod in state.get("modules") or []:
            if mod.get("slug") in default_cats:
                mod["category"] = default_cats[mod["slug"]]
        log(f"[resume] loaded checkpoint from {ckpt_path} ({len(state.get('modules') or [])} modules)")
    else:
        if args.manifest:
            corpus = json.loads(Path(args.manifest).expanduser().read_text(encoding="utf-8"))
        elif args.audio:
            corpus = []
            for p_str in args.audio:
                fp = Path(p_str).expanduser().resolve()
                slug = re.sub(r"[^a-z0-9-]+", "-", fp.stem.lower()).strip("-") or "audio"
                corpus.append(
                    {
                        "slug": slug,
                        "title": fp.stem.replace("_", " ").replace("-", " ").title(),
                        "category": "Local Community Briefing",
                        "agency": "Local Community Recording",
                        "series": fp.name,
                        "licence": "User-supplied audio",
                        "source_url": "",
                        "local_path": str(fp),
                    }
                )
        else:
            corpus = [dict(item) for item in DEFAULT_CORPUS]
        if args.max_modules > 0:
            corpus = corpus[: args.max_modules]
        state = {
            "schema_version": 1,
            "created_at": now_iso(),
            "generated_at": now_iso(),
            "wall_seconds": 0.0,
            "pool_snapshot": {},
            "stateful_boxes": [],
            "calls": [],
            "modules": corpus,
        }

    # S0: Fetch & checksum public-domain audio
    if "fetch" in wanted_stages:
        audio_dir = out_dir / "audio"
        fetched = []
        for mod in state["modules"]:
            if mod.get("sha256") and mod.get("local_file") and Path(mod["local_file"]).exists():
                fetched.append(mod)
            else:
                fetched.append(fetch_audio_source(mod, audio_dir))
        state["modules"] = fetched
        if args.download_only:
            jp, hp, _ = write_outputs(out_dir, state, args.slug)
            log(f"[download-only] verified {len(fetched)} audio sources; saved {jp} and {hp}")
            return 0

    api_key = (os.environ.get("CT_KEY") or os.environ.get("CT_API_KEY") or "").strip()
    if not api_key:
        warn("Set CT_KEY or CT_API_KEY in the environment to call the CommunityTokens gateway.")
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
    state["pool_snapshot"] = pool.probe()

    def checkpoint() -> None:
        state["calls"] = list(pool.calls)
        state["stateful_boxes"] = sorted(pool.stateful)
        write_outputs(out_dir, state, args.slug)

    # S1: Audio Transcription via Whisper
    if "transcribe" in wanted_stages:
        if not pool.transcribe_boxes:
            warn("[transcribe] no online transcription box discovered; skipping transcription stage")
        else:
            with tempfile.TemporaryDirectory(prefix="ct-resilience-wav-") as td:
                for idx, mod in enumerate(state["modules"]):
                    if mod.get("transcript") and not mod.get("transcript_error"):
                        log(f"[transcribe] {mod['slug']} already transcribed; skipping")
                        continue
                    local_file = Path(mod["local_file"])
                    work = Path(td) / f"m{idx}"
                    work.mkdir()
                    chunks = cut_audio_chunks(local_file, args.chunk_seconds, work)
                    log(f"[transcribe] {mod['slug']}: {len(chunks)} chunk(s)")
                    results = run_queue(
                        chunks,
                        lambda c: pool.transcribe(c[0], args.whisper_model),
                        min(args.workers, 2),
                        f"transcribe:{mod['slug']}",
                    )
                    segs = []
                    texts = []
                    for (cpath, start, dur), res in zip(chunks, results):
                        ok = isinstance(res, dict) and bool(res.get("ok"))
                        raw_txt = str(res.get("text") or "").strip() if ok else ""
                        q_err = "" if not ok else guard_transcript(raw_txt, dur)
                        seg = {
                            "start_s": round(start, 1),
                            "end_s": round(start + dur, 1) if dur is not None else None,
                            "text": raw_txt if (ok and not q_err) else "",
                            "words": len(raw_txt.split()) if (ok and not q_err) else 0,
                            "node": str(res.get("node") or "") if isinstance(res, dict) else "",
                            "model": str(res.get("model") or "") if isinstance(res, dict) else "",
                            "latency_s": res.get("latency_s") if isinstance(res, dict) else None,
                            "error": q_err or ("" if ok else str(res.get("error") if isinstance(res, dict) else res)),
                        }
                        segs.append(seg)
                        if seg["text"]:
                            texts.append(seg["text"])
                    mod["segments"] = segs
                    mod["transcript"] = "\n".join(texts).strip()
                    mod["transcript_error"] = "" if mod["transcript"] else "all chunks failed transcription or quality gate"
                    checkpoint()

    # S2 + S3 + S4: Distributed Authoring, Deterministic Safety Gate & Cross-Box Peer Verification
    if "author" in wanted_stages:
        if not pool.chat_boxes:
            warn("[author] no online chat boxes discovered; skipping authoring & peer verification")
        else:
            pending_mods = [m for m in state["modules"] if m.get("transcript") and m.get("status") not in ("verified", "verified_same_box")]
            if pending_mods:
                run_queue(
                    pending_mods,
                    lambda m: author_and_verify_module(pool, m, args.verifiers, args.max_tokens),
                    min(args.workers, max(1, len(pool.chat_boxes))),
                    "author+verify",
                )
                checkpoint()

    # S5: Multilingual Translations + Cross-Box Verification
    langs = [x.strip() for x in args.languages.split(",") if x.strip()]
    if "translate" in wanted_stages and langs:
        if not pool.chat_boxes:
            warn("[translate] no online chat boxes; skipping translations")
        else:
            jobs = []
            for mod in state["modules"]:
                if mod.get("status") not in ("verified", "verified_same_box"):
                    continue
                mod.setdefault("translations", {})
                for lang in langs:
                    if (mod["translations"].get(lang) or {}).get("status") == "ok":
                        continue
                    jobs.append((mod, lang))
            if jobs:
                def run_tr(job: tuple[dict[str, Any], str]) -> None:
                    m, lg = job
                    m["translations"][lg] = translate_and_verify_card(
                        pool, m, lg, not args.no_verify_translations, args.max_tokens
                    )

                run_queue(jobs, run_tr, args.workers, "translate+verify")
                checkpoint()

    media_dir = out_dir / "media"
    media_dir.mkdir(parents=True, exist_ok=True)

    # S6a: Visual 3-Panel Instructional Infographic Poster Generation (/v1/images/generations)
    if "image" in wanted_stages and args.panels > 0:
        for mod in state["modules"]:
            if mod.get("status") not in ("verified", "verified_same_box"):
                continue
            panels = ensure_poster_panels(pool, mod, max(1, min(3, args.panels)))
            updated = False
            for idx, panel in enumerate(panels):
                if panel.get("status") == "ok" and panel.get("data_uri"):
                    continue
                prompt = clean_text(str(panel.get("prompt") or ""))
                if not prompt:
                    continue
                if not pool.image_boxes:
                    panel["status"] = "pending_node"
                    updated = True
                    continue
                log(f"[image] generating panel {idx + 1}/{len(panels)} ({panel['phase']}) for {mod['slug']}")
                rec, img_bytes, mime = pool.generate_image(
                    prompt, model=args.image_model, size=args.image_size, steps=args.image_steps
                )
                if rec.get("ok") and img_bytes:
                    ext = ".jpg" if "jpeg" in mime else ".png"
                    img_path = media_dir / f"{mod['slug']}-panel-{idx + 1}-{panel['phase']}{ext}"
                    img_path.write_bytes(img_bytes)
                    panel.update(
                        {
                            "status": "ok",
                            "file": str(img_path),
                            "sha256": sha256_bytes(img_bytes),
                            "node": rec["node"],
                            "model": rec["model"],
                            "latency_s": rec["latency_s"],
                            "data_uri": image_bytes_to_thumbnail_uri(img_bytes, max_dim=576, quality=76),
                        }
                    )
                else:
                    panel.update({"status": "failed", "error": rec.get("error", "")})
                updated = True
                if idx == 0:
                    mod["image"] = dict(panel)
                checkpoint()
            if updated and panels and not mod.get("image"):
                mod["image"] = dict(panels[0])
                checkpoint()

    # S6b: Motion Awareness Video Generation (/v1/videos)
    if "video" in wanted_stages and args.max_videos > 0:
        vid_count = sum(1 for m in state["modules"] if (m.get("video") or {}).get("status") == "ok")
        for mod in state["modules"]:
            if vid_count >= args.max_videos:
                break
            if mod.get("status") not in ("verified", "verified_same_box"):
                continue
            if (mod.get("video") or {}).get("status") == "ok":
                continue
            vprompt = clean_text(str((mod.get("card") or {}).get("video_prompt") or ""))
            if not vprompt:
                continue
            if not pool.video_boxes:
                mod["video"] = {"status": "pending_node", "prompt": vprompt}
                continue
            log(f"[video] generating awareness clip for {mod['slug']} via {sorted(pool.video_boxes)[0]}")
            rec, vid_bytes, _ = pool.generate_video(vprompt, model=args.video_model)
            if rec.get("ok") and vid_bytes:
                mp4_path = media_dir / f"{mod['slug']}-clip.mp4"
                mp4_path.write_bytes(vid_bytes)
                storyboard = extract_video_storyboard(mp4_path, frames=3)
                mod["video"] = {
                    "status": "ok",
                    "file": str(mp4_path),
                    "bytes": len(vid_bytes),
                    "sha256": sha256_bytes(vid_bytes),
                    "node": rec["node"],
                    "model": rec["model"],
                    "latency_s": rec["latency_s"],
                    "prompt": vprompt,
                    "storyboard_uris": storyboard,
                }
                vid_count += 1
            else:
                mod["video"] = {"status": "failed", "error": rec.get("error", ""), "prompt": vprompt}
            checkpoint()

    # S6c: Spoken Offline Audio Briefings (/v1/audio/speech)
    if "speech" in wanted_stages:
        for mod in state["modules"]:
            if mod.get("status") not in ("verified", "verified_same_box"):
                continue
            if (mod.get("speech") or {}).get("status") == "ok":
                continue
            script = clean_text(str((mod.get("card") or {}).get("spoken_brief") or ""))
            if not script:
                continue
            if not pool.speech_boxes:
                mod["speech"] = {"status": "pending_node", "script": script}
                continue
            log(f"[speech] synthesizing spoken briefing for {mod['slug']}")
            rec, aud_bytes, mime = pool.generate_speech(script, model=args.speech_model, voice=args.voice)
            if rec.get("ok") and aud_bytes:
                ext = ".wav" if "wav" in mime else ".mp3"
                aud_path = media_dir / f"{mod['slug']}-brief{ext}"
                aud_path.write_bytes(aud_bytes)
                mod["speech"] = {
                    "status": "ok",
                    "file": str(aud_path),
                    "bytes": len(aud_bytes),
                    "sha256": sha256_bytes(aud_bytes),
                    "node": rec["node"],
                    "model": rec["model"],
                    "latency_s": rec["latency_s"],
                    "script": script,
                }
            else:
                mod["speech"] = {"status": "failed", "error": rec.get("error", ""), "script": script}
            checkpoint()

    # S7: Final render & optional showcase publish
    if wanted_stages & {"transcribe", "author", "translate", "image", "video", "speech"}:
        prev_wall = float(state.get("wall_seconds") or 0.0)
        state["wall_seconds"] = round(prev_wall + (time.perf_counter() - t_compute_start), 2)
    state["calls"] = list(pool.calls)
    state["stateful_boxes"] = sorted(pool.stateful)
    jp, hp, pp = write_outputs(out_dir, state, args.slug)
    log(f"[done] wrote {hp} ({hp.stat().st_size:,} bytes), {jp}, {pp}")

    if args.publish:
        payload_bytes = pp.read_bytes()
        req = urllib.request.Request(
            args.showcase_url,
            data=payload_bytes,
            headers={
                "Authorization": f"Bearer {api_key}",
                "Content-Type": "application/json",
                "User-Agent": "ct-resilience-kit/1.0",
            },
            method="POST",
        )
        with urllib.request.urlopen(req, timeout=60, context=SSL_CTX) as resp:
            log(f"[publish] HTTP {resp.status}: {resp.read().decode('utf-8', errors='replace')[:300]}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
