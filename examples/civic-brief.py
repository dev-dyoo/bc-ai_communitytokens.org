#!/usr/bin/env python3
"""civic-brief.py: a Vancouver City Council brief from the City's open data, on CommunityTokens.org.

Rebuilds the CivicBrief showcase (issue #235) with every vote kept. Code decides the outcomes and
the model describes the items. The ledger comes from the City of Vancouver's council voting
records and is computed in code: rows group into votes by (meeting_id, vote_number) and votes
into agenda items by (meeting_id, agenda_description). An item with one vote shows that vote's
decision and tally. An item with several votes shows every roll call. The data does not mark
which vote is the main motion, so its outcome reads "Several votes: check the minutes", unless a
reading of the minutes (--minutes) names the vote that decided it: then the item shows that
vote's decision and tally, the reading's sentence, what each vote was and a link to the page of
the minutes, and a carried referral reads as undecided. Where the City files one motion under
two headings of a meeting that differ only in spelling or capitals, both items read the same way
and link each other.

The AI stages run through the community pool's OpenAI-compatible gateway:
  A1  a plain-English summary and A4 a category per item, in one call; every summary describes
      what was on the agenda and states no outcome or tally;
  A2  a guard in code, the gate. It holds a summary that states an outcome, a paraphrase of one
      ("voted to", "unanimously", "directed staff") or a tally; one that states an act the
      heading does not hold ("amended", "will consider", "is set to", "now includes", "Council
      extends", "reviewed and refined", "received", or any verb in the past tense outside a
      short neutral list), on any item; on an item that Lost, had several votes or is a
      referral, one that names the council, a committee or the City as its proposer ("Council
      proposed referring the report"); at a Public Hearing, one that calls the item a proposal
      to hold a hearing; one of an amendment, a referral or a call for the vote that does not
      name that kind of vote, in words of its own where the heading's title holds the kind word
      ("Text Amendment"); one that shares no word with its own heading; and one with a number,
      an address read as a span, or a capitalized name the heading and the computed facts lack,
      also at the start of a sentence. It holds a year-in-review script (--script) whose
      sentence gives an item with several votes an outcome, gives a one-vote item the outcome
      opposite its decision, calls a decision pending in any of several ways, or gives a figure,
      in digits or words, the facts do not hold as they count it. A held summary stays off the
      page and out of translations, and a held script stays off the page;
  A3  a check of each summary the guard passed against the computed facts, on a box other than
      the one that wrote it where the pool has one; a failed check holds the summary, and the page
      counts the checks on another box and on the same box. The page names a failed check with a
      fixed line; the checking model's own reason stays in the JSON;
  A5  translations (--languages) of the card summaries and the script, each checked against its
      English: its language's script (Gurmukhi for pa, Arabic for fa, Traditional Han for zh-Hant
      in standard written Chinese, Latin for es and tl), no word that mixes Latin letters into
      another script, no code point Unicode leaves unassigned, no loop, a sane length, a full last
      sentence, no new number, and no word that states an outcome on an item that Lost or had
      several votes. A translation that fails is asked for once more on another box, then held
      and left off the page;
  A6  transcription of council audio (--audio) in chunks, segment digests, one synthesis, and
      spoken briefs (--speech);
  A7  credits per serving box from X-CT-Box and the response's "communitytokens" object, with
      measured timings per stage, each box's average time per answered call, and the average
      number of calls in flight: the summed time of every call, answered or rejected, over wall
      time (a call that failed before any answer has no measured time and counts 0 s).
A work-stealing queue spreads the calls across the boxes. A call that meets a 429, a 5xx, a
network error or a body cut short is retried; summaries that still fail are asked for once more
after --retry-wait seconds, the gateway's rate window. An answer with no text that used the whole
token limit is a failed call: the model spent it thinking. The gateway turns thinking off for
Ollama models, and a request that names chat_template_kwargs leaves Ollama's native chat for its
OpenAI-compatible API, where thinking stays on, so the first ask leaves that field out. The script
then asks the same box once more with "chat_template_kwargs": {"enable_thinking": false}, which
vLLM and llama-server honour for Qwen3-family templates. An answer with text that stopped at the
token limit, or a summary, script or translation that stops mid-sentence, is asked for once more
and held when it is cut again.

A box that keeps one conversation across requests puts one caller's text in another's answer. The
script finds one by its prompt_tokens: over three times the request's own estimate. The run drops
all such a box wrote: its summaries and checks are asked for again, its translations and script
are held, and none of its calls counts in the credits, the stages, the tasks or the tokens. From
then on every chat call names its box (X-CT-Box, or <box>.gateway.<domain>) and passes it over.
--exclude-box NAME does the same from the start; it covers the chat calls, so it refuses --speech
and --audio, which go through the router. A call that names its box goes to the one with the
fewest calls in flight, asks for the box's first chat model in the agent's order when --model is
auto (the one the router picks), passes over a box whose last call failed past its retries while
another answers, and asks another box once when it fails. --no-ai builds the ledger alone.

Outputs in --out: civic-brief.html (self-contained, no script), civic-brief.json (every item with
every vote ID, each member's position and any reading of the minutes, the cards in order, the
boxes excluded or found to keep one conversation, the SHA-256 of this file, and any spoken
brief's file name) and showcase_payload.json. --publish sends the page to POST /api/showcase, and
refuses when more than one summary in twenty failed unless --publish-partial is given. Python 3.9
or later, standard library only; ffmpeg, when present, cuts audio into chunks.

--render-json FILE rebuilds the three outputs from a saved civic-brief.json, with no call to the
gateway or any model. It computes the ledger again from the saved vote data (with --minutes or
--minutes-map, from those files) and stops when that ledger differs from the saved one; it
computes the AI record's figures again from the saved calls; and it records the rebuild under
"renders" in the JSON: the SHA-256 of this file, of the JSON it read and of any hold file. An
unchanged JSON gives the same page and payload byte for byte. A JSON written before the cards
were saved takes the --top items with the most votes in opposition, as the run did.

--hold FILE is a JSON list of holds a review found, for a run or a rebuild: {"item":
"<meeting>-<vote>", "what": "summary" | "translation", "lang": "<code, for a translation>",
"reason": "<short text>"}. A held summary shows the neutral line marked "Held after review
against the City's records", and every translation of it is held too (a run asks for none); a
held translation is left off its card. The page counts these holds apart from those of code or a
check; each hold's own reason and the held text stay in the JSON only. A hold file of another
shape, or a hold with a key other than these four, stops a run before it reads or fetches the
City's data. A hold of an item the run lacks, of a translation of an item that is no card, or of a
language the run did not translate stops it before it writes anything or sends any call.
examples/civic-brief-holds-2026-12-19.json holds the review of the third run's output.

--minutes FILE is a JSON object: {"meetings": {"<meeting_id>": "<minutes PDF URL>"}, "items":
{"<item_id>": {"resolution": "decided" | "referred" | "unresolved", "deciding_vote": "<vote_number>",
"outcome_text": "<one sentence>", "page_url": "<minutes URL>#page=N", "votes": {"<vote_number>":
{"role": "...", "what": "..."}}}}}. A reading whose deciding vote is none of the item's votes, or a
referral whose deciding vote did not carry, stops the run before it writes anything.
examples/civic-brief-minutes.json holds the minutes of the five meetings issue #235 links and its
readings of the six items in its table.

The simple run:
  CT_KEY=ctk_your_key python3 examples/civic-brief.py --from 2026-01-01 --to 2026-12-15 \\
    --minutes examples/civic-brief-minutes.json --out ./civic-brief
It makes about two calls per item (517 on the 2026 export: a summary and its check), plus one
more for each answer a box spent thinking and one for each retry, within a key's default limit of
2,000 calls a day and 120 a minute. The day is a rolling 24 hours, so an earlier run with the same
key in that time leaves fewer calls. The year-in-review script and the translations are opt-in;
five languages on the 30 cards add about 150 calls.

Other uses:
  python3 examples/civic-brief.py --city-json city.json --out ./civic-brief --no-ai
  CT_KEY=ctk_your_key python3 examples/civic-brief.py --from 2026-01-01 --to 2026-12-15 \\
    --minutes examples/civic-brief-minutes.json --exclude-box warden --script \\
    --languages es,zh-Hant,pa,tl,fa --out ./civic-brief --publish
  python3 examples/civic-brief.py --render-json ./civic-brief/civic-brief.json \\
    --hold examples/civic-brief-holds-2026-12-19.json --minutes examples/civic-brief-minutes.json \\
    --out ./civic-brief-held

Data: Contains information licensed under the Open Government Licence - Vancouver.
macOS python.org tip: set SSL_CERT_FILE=/etc/ssl/cert.pem if the system certificates are unlinked.
"""

from __future__ import annotations

import argparse
import collections
from datetime import datetime, timezone
import hashlib
import html as html_lib
import http.client
import json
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
    from zoneinfo import ZoneInfo

    LOCAL_TZ: Any = ZoneInfo("America/Vancouver")
    TZ_LABEL = "Vancouver time"
except Exception:  # an install without time zone data shows UTC and says so
    LOCAL_TZ = timezone.utc
    TZ_LABEL = "UTC"

DEFAULT_BASE_URL = "https://gateway.communitytokens.org/v1"
DEFAULT_SHOWCASE_URL = "https://communitytokens.org/api/showcase"
PORTAL = "https://opendata.vancouver.ca"
DATASET = "council-voting-records"
DATASET_URL = f"{PORTAL}/explore/dataset/{DATASET}/"
EXPORT_URL = f"{PORTAL}/api/explore/v2.1/catalog/datasets/{DATASET}/exports/json"
LICENCE_NAME = "Open Government Licence - Vancouver"
LICENCE_URL = f"{PORTAL}/pages/licence/"
ATTRIBUTION = "Contains information licensed under the Open Government Licence - Vancouver."
# The fields of the query in issue #235, then the two it left out: the member and the meeting type.
FIELDS = ["vote_date", "meeting_id", "vote_number", "agenda_description", "vote_start_date_time", "vote", "decision", "vote_detail_id"]
EXTRA_FIELDS = ["council_member", "meeting_type"]
SEVERAL = "Several votes: check the minutes"
VOTE_ORDER = ["In Favour", "In Opposition", "Absent", "Abstain"]
CATEGORIES = [
    "Housing & Zoning",
    "Budget & Grants",
    "Transit & Streets",
    "Climate & Parks",
    "Governance & Ethics",
    "Community & Culture",
    "Safety & Emergency",
    "Procedural & Admin",
    "Other",
]
LANGUAGE_NAMES = {
    "es": "Español (Spanish)",
    "zh-Hant": "繁體中文 (Traditional Chinese)",
    "zh-Hans": "简体中文 (Simplified Chinese)",
    "pa": "ਪੰਜਾਬੀ (Punjabi)",
    "tl": "Tagalog",
    "fa": "فارسی (Farsi)",
    "fr": "Français (French)",
    "ko": "한국어 (Korean)",
    "vi": "Tiếng Việt (Vietnamese)",
    "hi": "हिन्दी (Hindi)",
    "ar": "العربية (Arabic)",
    "ja": "日本語 (Japanese)",
}
RTL_LANGUAGES = {"fa", "ar", "he", "ur"}
MAX_SHOWCASE_HTML = 3_900_000  # this page's own budget; the showcase takes 25 MiB
MAX_AUDIO_BYTES = 10 << 20  # the gateway's limit on one transcription upload
MAX_FAILED_SHARE = 0.05  # --publish refuses a build where more summaries than this share failed
SPENT = "the model used its whole token limit without answering"
CUT = "the answer stopped at the token limit"
STATEFUL = "the box keeps one conversation across requests"
STATEFUL_RATIO = 3  # prompt_tokens over this many times the request's own estimate mark such a box
NO_BOX = "no box is left to ask: every box serving the model is excluded or keeps one conversation across requests"
THINKING_OFF = {"chat_template_kwargs": {"enable_thinking": False}}
# Model names the gateway's router takes for speech, transcription, image or video models
# (internal/gateway/unified.go, capModelRE); its auto passes over them for chat.
NON_CHAT_RE = re.compile(
    r"whisper|transcrib|stt|asr|parakeet|moonshine|sensevoice|kokoro|tts|speech|piper|bark|chatterbox|orpheus|f5[-_]?tts|cosyvoice"
    r"|marvis|flux|sdxl|sd3|stable[-_ ]?diffusion|z[-_]?image|kolors|imagen|dall|pixart|hidream|qwen[-_]?image|\bwan\b|wan2|ltx|mochi"
    r"|hunyuan[-_]?video|cogvideo|veo|sora|video|t2v|i2v",
    re.I,
)
RESOLUTIONS = ("decided", "referred", "unresolved")
MINUTES_SITE = "https://council.vancouver.ca/"
SOURCE_HELD = "the English text is held"
# A hold from --hold: the page prints this line, and the hold's own reason stays in the JSON.
REVIEW_HELD = "Held after review against the City's records"
REVIEW_SOURCE = "its English summary is held after review"
HOLD_KINDS = ("summary", "translation")
HOLD_KEYS = ("item", "what", "lang", "reason")
STAGES = [
    ("summary", "Item summaries and categories"),
    ("check", "Checks against the computed facts"),
    ("script", "Year-in-review script"),
    ("transcribe", "Audio transcription"),
    ("digest", "Audio segment digests"),
    ("synth", "Audio synthesis"),
    ("translate", "Translations"),
    ("speech", "Spoken briefs"),
]

# Outcome words and their forms, nouns included. A summary of an item with no single outcome may
# use none of them; a one-vote summary may not use the side opposite its decision.
PASS_FORMS = (
    "pass passes passed passing passage approve approves approved approving approval approvals "
    "adopt adopts adopted adopting adoption carry carries carried carrying "
    "endorse endorses endorsed endorsing endorsement"
).split()
FAIL_FORMS = (
    "defeat defeats defeated defeating reject rejects rejected rejecting rejection rejections "
    "lose loses lost losing fail fails failed failing failure"
).split()
# "voted down", "voted it down" and "turned the rezoning down", with up to three words between;
# "voted to tear down" is no outcome.
OUTCOME_RE = re.compile(
    r"\b(?:(?P<word>" + "|".join(PASS_FORMS + FAIL_FORMS) + r")"
    r"|(?P<phrase>(?:vot(?:e|es|ed|ing)|turn(?:s|ed|ing)?)\s+(?!to\b)(?:[\w'-]+\s+){0,3}?down))\b",
    re.I,
)
# Paraphrases that state an outcome or say which vote decided an item. An item with no single
# outcome may use none of them either: a held line is the safe result there.
SEVERAL_EXTRA_RE = re.compile(
    r"\b(?:fell|falls? short|vot(?:e|es|ed|ing) (?:against|for|in favou?r)|succeed(?:s|ed)?|refus(?:e|es|ed|al)"
    r"|referred|refers? (?:\w+ )?back|sen(?:d|ds|t) (?:\w+ ){0,2}?back|went ahead|go(?:es)? ahead|agree(?:s|d)?)\b",
    re.I,
)
# Phrases that state an outcome on any item, one vote or several: "voted to host", "unanimously",
# "decided to", "directed staff to", "agreed to".
EVERY_ITEM_RE = re.compile(r"\b(?:voted\s+to|unanimous(?:ly)?|decided\s+to|directed\s+staff|agreed\s+to)\b", re.I)
# Past-tense acts, approval by implication and what will happen. On an item that Lost, or one with
# several votes, each states an outcome the page does not show: "Amended the Capital Plan", "the
# meeting was extended", "Vancouver will evaluate its waste collection system", "Vancouver is set
# to recertify", "Staff are to evaluate".
ACT_FORMS = (
    "amended extended adopted funded launched renamed approved signed authorized authorised granted awarded enacted "
    "established implemented allocated"
).split()
ACT_RE = re.compile(
    r"\b(?:" + "|".join(ACT_FORMS) + r"|will\s+(?:not\s+)?\w+|(?:is|are|was|were)\s+going\s+to|shall\s+\w+|\w+'ll"
    r"|(?:is|are|was|were)\s+(?:set|due|scheduled|expected)\s+to|(?:council|city|vancouver|staff)\s+(?:is|are)\s+to\s+\w+"
    r"|(?:mov(?:e|es|ed|ing))\s+(?:forward|ahead)|plan(?:s|ned)\s+to|now\s+(?:\w+s|is|are|has|have)|(?:is|are|was|were)\s+now)\b",
    re.I,
)
# The same acts in the present tense, with the council, the City or its staff as the subject:
# "Council extends the meeting". A proposal that "extends" something describes what it asks for.
SUBJECT_ACT_RE = re.compile(
    r"\b(?:council|city|vancouver|staff|mayor)\s+(?:also\s+|now\s+|then\s+|formally\s+|officially\s+)?"
    r"(amends|extends|adopts|funds|launches|renames|approves|signs|authori[sz]es|grants|awards|enacts|establishes|implements|allocates"
    r"|triples|recertifies|directs|decides|agrees|endorses|passes|commits|creates|expands|increases|reduces|removes|restores|ends|bans)\b",
    re.I,
)
# The council, a committee or the City named as the one who proposed, requested or sought what an
# item that Lost, had several votes or is a referral put to the vote: "Council proposed referring
# the report", "The council proposed tripling the empty homes tax". A motion, an amendment or a
# report proposes; council votes on it. The bare verb names no proposer: "The motion asked that
# the City seek funding" says what the motion asked for.
PROPOSER_RE = re.compile(
    r"\b(council|committee|city)\s+(?:also\s+|formally\s+|first\s+)?(propos(?:ed|es|ing)|request(?:ed|s|ing)|s(?:ought|eeks|eeking))\b",
    re.I,
)
# At a Public Hearing the meeting is the hearing, so a summary that calls its item a proposal to
# hold one reads the referral to the hearing in place of the decision after it.
HEARING_PROPOSAL_RE = re.compile(
    r"\bproposal\s+(?:for|to\s+hold|to\s+schedule)\s+(?:a\s+|the\s+)?public\s+hearing\b"
    r"|\b(?:hold|holding|schedul(?:e|es|ed|ing)|call(?:s|ed|ing)?\s+for)\s+(?:a\s+|the\s+)?public\s+hearing\b"
    r"|\brefer(?:s|red|ring|ral)?\s+(?:[\w,()-]+\s+){0,8}?to\s+(?:a\s+|the\s+)?public\s+hearing\b",
    re.I,
)
# On any item, any verb in the past tense states an act, apart from these words, which describe
# what was on the agenda ("a proposed motion, discussed and debated"), and a word of the heading.
ED_NEUTRAL = set(
    "considered included proposed discussed related unrelated titled entitled located situated designed presented focused "
    "associated addressed aimed intended concerned interested reviewed asked requested described outlined suggested called "
    "named listed based involved raised introduced tabled debated examined explored highlighted noted scheduled planned looked "
    "centred centered dedicated designated required needed limited detailed mixed shared united affected impacted elected "
    "registered licensed skilled advanced automated outdated unused operated connected zoned owned geared".split()
)
NOT_PAST = set("hundred sacred naked wicked kindred hatred beloved infrared rugged ragged crooked wretched".split())
IRREGULAR_PAST = set(
    "won gave given made began begun got gotten kept brought chose chosen struck built paid sold spent became upheld withdrew withdrawn ran".split()
)
# Words that may open a sentence of a summary without being a name the heading must hold.
SENTENCE_OPENERS = set(
    "the a an this that these those it its in on at for with under from by as to of after before during when while if there "
    "here also then both each all some several many most other another such residents members staff proposals proposal summary "
    "item items agenda discussion consideration motion motions public plans plan one two three four five six seven eight nine "
    "ten eleven twelve".split()
)
# The kinds of vote a heading can name, the City's way ("... - Amendment to E", "... - Referral
# Motion", "... - FINAL AMENDED REFERRAL MOTION", "... - Amendment - Add F", "Amendment - 3. CD-1
# Rezoning ..."): the words that start that segment, any word of a summary that names the kind,
# and the phrases that name the vote itself, which a summary needs when the heading's own title
# holds the kind word ("Text Amendment", "Development Plan Amendments").
VOTE_KINDS = (
    (
        "a referral",
        re.compile(r"(?:final\s+)?(?:amended\s+)?(?:referral|referred|refer)\b", re.I),
        re.compile(r"\brefer\w*", re.I),
        re.compile(r"\b(?:a|the|this)\s+referral\b|\breferral\s+(?:motion|of)\b|\brefer(?:s|red|ring)?\s+(?:the|this|it|an?)\b", re.I),
    ),
    (
        "a call for the vote",
        re.compile(r"call (?:for )?the (?:vote|question)\b", re.I),
        re.compile(r"\bcall\w*\s+(?:for\s+)?(?:the|a)\s+(?:vote|question)\b|\b(?:end|close|ending|closing)\s+(?:the\s+)?debate\b", re.I),
        re.compile(r"\bcall\w*\s+(?:for\s+)?(?:the|a)\s+(?:vote|question)\b|\b(?:end|close|ending|closing)\s+(?:the\s+)?debate\b", re.I),
    ),
    (
        "an amendment",
        re.compile(r"(?:amendment|amend|amendmed|amended amendment|another amendment|in \w+ amendment)\b", re.I),
        re.compile(r"\bamend\w*", re.I),
        re.compile(
            r"\bamendments?\s+(?:\d+\b|(?-i:[A-Z])\b|to\s+(?:the\s+|an?\s+)?(?:\w+\s+)?(?:motion|amendment|referral|clause|main|original|recommendation"
            r"|resolution|\d+\b|(?-i:[A-Z])\b)|that\b|which\b|would\b|add(?:s|ing)?\b|seeking\b|proposing\b|remov(?:e|es|ing)\b"
            r"|strik(?:e|es|ing)\b|chang(?:e|es|ing)\b|replac(?:e|es|ing)\b)|\b(?:amended|further|another|proposed)\s+amendment\b",
            re.I,
        ),
    ),
)
# Words that say nothing of which item a text is about, for the check that a summary shares a
# word with its own heading.
TOPIC_STOP = set(
    "about after also among around before being between both city council councillor councillors could does each from have here "
    "into item items agenda meeting meetings motion motions more most other over proposal proposals proposed proposes propose "
    "proposing report reports such than that their them then there these they this those through under upon very vancouver were "
    "what when where which while will with within would your considered consider considers considering discussed discuss "
    "discusses discussing regarding related include included includes including public hearing held amendment amendments "
    "rezoning street avenue plan plans".split()
)
# Street words: an address range in a heading has one within three words, and a summary may add one.
STREET_WORDS = set(
    "street st avenue ave road rd drive dr boulevard blvd way place lane crescent court highway hwy mall square mews "
    "broadway kingsway".split()
)
NAMED_STREETS = {"broadway", "kingsway"}
# Capitalized words a summary may use that no heading needs to hold.
NAME_OK = {"council", "councillor", "councillors", "city", "vancouver", "mayor", "committee", "s"} | STREET_WORDS
# Acronyms of the City's headings and the words they stand for, which a summary may spell out.
ACRONYMS = {
    "odp": "official development plan",
    "cd": "comprehensive development",
    "bia": "business improvement area areas",
    "ubcm": "union of british columbia municipalities",
    "vgh": "vancouver general hospital",
    "pne": "pacific national exhibition",
}
MONTHS = "january february march april may june july august september october november december".split()
# What ends a sentence, in each of the page's scripts.
SENTENCE_END = set(".!?。！？؟।॥")
# Words that call a decision pending in a year-in-review script.
PENDING_RE = re.compile(
    r"\b(?:pending|unresolved|undecided|unsettled|await(?:s|ing|ed)?|yet to be \w+|still to be \w+|remains? open|still open"
    r"|no (?:final )?decision|not yet (?:been )?decided|not (?:yet )?(?:been )?(?:settled|resolved|finali[sz]ed)"
    r"|under consideration|on hold|deferred|postponed|(?:come|comes|coming) later|(?:a )?later (?:meeting|date))\b",
    re.I,
)
# Numbers spelled out, up to ninety-nine, which a script's figure check reads as digits.
SMALL_NUMBERS = (
    "zero one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen seventeen "
    "eighteen nineteen"
).split()
TENS = "twenty thirty forty fifty sixty seventy eighty ninety".split()
SPELLED_RE = re.compile(
    r"\b(?:(?P<tens>" + "|".join(TENS) + r")(?:[- ](?P<unit>" + "|".join(SMALL_NUMBERS[1:10]) + r"))?"
    r"|(?P<small>" + "|".join(SMALL_NUMBERS) + r"))\b",
    re.I,
)
# The unit a figure in a script counts, by the word after it, and the facts that may give it.
UNIT_WORDS = {
    "meeting": "meetings", "meetings": "meetings", "session": "meetings", "sessions": "meetings",
    "vote": "votes", "votes": "votes", "roll": "votes", "ballot": "votes", "ballots": "votes",
    "item": "items", "items": "items", "agenda": "items", "heading": "items", "headings": "items",
    "motion": "both", "motions": "both", "decision": "both", "decisions": "both",
}  # fmt: skip
APPROX_RE = re.compile(r"\b(over|more than|nearly|almost|about|around|some|roughly|under|fewer than|less than)\s+$", re.I)
# Translations: the script each language is written in, its outcome words, and the band of its
# length against the English.
LANGUAGE_SCRIPT = {"pa": "GURMUKHI", "fa": "ARABIC", "ar": "ARABIC", "zh-Hant": "CJK", "zh-Hans": "CJK", "ja": "CJK", "ko": "HANGUL", "hi": "DEVANAGARI"}
LENGTH_BAND = {"zh-Hant": (0.15, 0.9), "zh-Hans": (0.15, 0.9), "ja": (0.2, 1.0), "ko": (0.25, 1.2)}
TRANSLATED_OUTCOME = {
    "es": r"\baprob\w*|\brechaz\w*|\badopt\w*|\bderrot\w*",
    "tl": r"\b(?:ipasa|ipinasa|pagpapasa|naipasa|pinagtibay|magpatibay|pagtibayin|aprubado|inaprubahan|tinanggihan|desisyon|inihayag|inihayak)\b",
    "zh-Hant": r"通過|否決|批准|駁回|採納|拒絕|裁決",
    "pa": r"(?<![\u0A00-\u0A7F])(?:ਪਾਸ|ਰੱਦ)(?![\u0A00-\u0A7F])|ਮਨਜ਼ੂਰ|ਮਨਜੂਰ|ਪ੍ਰਵਾਨ|ਫ਼?ੈਸਲਾ",
    "fa": r"تصویب|رد شد|رد کرد|رد شده|پذیرفته شد|تأیید شد|تایید شد",
}
# Common characters of Simplified Chinese whose Traditional forms differ, and words of written
# Cantonese, which a zh-Hant translation in standard written Chinese holds neither of.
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
# Phrases with "carry" that state no outcome: "carry out", "carrying on" a legacy, "carrying
# capacity", and "carried over" or "carried forward" from, to or into another meeting.
CARRY_PHRASE_RE = re.compile(
    r"\bcarr(?:y|ies|ied|ying) out\b|\bcarry(?:ing)? on\b|\bcarrying capacity\b"
    r"|\bcarr(?:y|ies|ied|ying) (?:over|forward)\b(?=\s+(?:from|to|into|until)\b)",
    re.I,
)
# A negation directly before the outcome word, or one word before it ("not been approved").
NEGATION_RE = re.compile(r"(?:\b(?:not|never|no|without|failed to|fails to)|n't)\s+(?:\w+\s+)?$", re.I)
NOT_ONLY_RE = re.compile(r"\bnot only\s+(?:\w+\s+)?$", re.I)
# A tally such as 7-2 or 7 to 2; a date such as 2026-12-02 or a range such as 1-30 is none.
TALLY_RE = re.compile(r"(?<![\w.,:/-])(\d{1,2})\s*(?:-|to)\s*(\d{1,2})(?![\w.,:/-]*\d)")
NUMBER_WORDS = "zero one two three four five six seven eight nine ten eleven twelve".split()
SPELLED_TALLY_RE = re.compile(r"\b(?:" + "|".join(NUMBER_WORDS) + r")\s*(?:-|to)\s*(?:" + "|".join(NUMBER_WORDS) + r")\b", re.I)
# A number pair these words follow is an address or a span of time, and one "aged" comes before is an age.
RANGE_AFTER = set(
    "street st avenue ave road rd drive dr boulevard blvd way place lane crescent court highway hwy mall square "
    "north south east west year years month months week weeks day days hour hours storey storeys percent".split()
)
RANGE_BEFORE = {"aged", "ages", "age"}
# Words that do not name an agenda item in a script sentence: council words and short words.
SCRIPT_STOP = set(
    "motion motions amendment amendments report item items council councillor city vancouver street avenue rezoning "
    "rezonings plan program policy final approved clause clauses with from that this into about their other under "
    "over after before".split()
)


def make_ssl_context() -> ssl.SSLContext:
    """Build an SSL context that also works on macOS python.org installs lacking linked certificates."""
    env_ca = os.environ.get("SSL_CERT_FILE", "").strip()
    if env_ca and os.path.exists(env_ca):
        return ssl.create_default_context(cafile=env_ca)
    ctx = ssl.create_default_context()
    if ctx.cert_store_stats().get("x509_ca", 0) == 0 and os.path.exists("/etc/ssl/cert.pem"):
        ctx.load_verify_locations(cafile="/etc/ssl/cert.pem")
    return ctx


SSL_CTX = make_ssl_context()


def log(msg: str) -> None:
    print(msg, flush=True)


def warn(msg: str) -> None:
    print(msg, file=sys.stderr, flush=True)


# ---------------------------------------------------------------------------------------------
# The ledger: computed from the City's rows, with no model.
# ---------------------------------------------------------------------------------------------


def _cp1252_bytes(chunk: str) -> bytes | None:
    """Map each character back to the one byte it was decoded from as Windows-1252, or None."""
    out = bytearray()
    for ch in chunk:
        o = ord(ch)
        if 0x80 <= o <= 0xFF:
            out.append(o)  # Latin-1 range and the C1 controls Windows-1252 leaves undefined
            continue
        try:
            b = ch.encode("cp1252")
        except UnicodeEncodeError:
            return None
        if len(b) != 1 or b[0] < 0x80:
            return None
        out.extend(b)
    return bytes(out)


def _utf8_length(ch: str) -> int:
    o = ord(ch)
    if 0xC2 <= o <= 0xDF:
        return 2
    if 0xE0 <= o <= 0xEF:
        return 3
    if 0xF0 <= o <= 0xF4:
        return 4
    return 0


def fix_mojibake(s: str) -> str:
    """Undo UTF-8 text decoded as Windows-1252, such as "Fortesâ€™" for "Fortes’"."""
    out: list[str] = []
    i = 0
    while i < len(s):
        n = _utf8_length(s[i])
        if n and i + n <= len(s):
            raw = _cp1252_bytes(s[i : i + n])
            if raw is not None:
                try:
                    out.append(raw.decode("utf-8"))
                    i += n
                    continue
                except UnicodeDecodeError:
                    pass
        out.append(s[i])
        i += 1
    return "".join(out)


def clean_text(s: str) -> str:
    """Text for display: mojibake undone, straight quotes and hyphens, a literal \\t as a space."""
    s = fix_mojibake(str(s or ""))
    s = s.replace("\\t", " ").replace("\t", " ").replace("\u00a0", " ")
    s = s.replace("\u2018", "'").replace("\u2019", "'").replace("\u201c", '"').replace("\u201d", '"')
    s = re.sub("[\u2010-\u2015]", "-", s)
    return re.sub(r"\s+", " ", s).strip()


def tally_of(counts: dict[str, int]) -> str:
    return f"{counts.get('In Favour', 0)}-{counts.get('In Opposition', 0)}"


def ordered_counts(counts: collections.Counter) -> dict[str, int]:
    out = {k: counts.get(k, 0) for k in VOTE_ORDER}
    for k in sorted(counts):
        if k not in out:
            out[k] = counts[k]
    return out


def local_parts(iso: str) -> tuple[str, str]:
    """The date and HH:MM of an ISO time in Vancouver time, or the raw text when it does not parse."""
    if not iso:
        return "", ""
    try:
        when = datetime.fromisoformat(iso.replace("Z", "+00:00"))
    except ValueError:
        return iso, ""
    if when.tzinfo is None:
        when = when.replace(tzinfo=timezone.utc)
    when = when.astimezone(LOCAL_TZ)
    return when.strftime("%Y-%m-%d"), when.strftime("%H:%M")


def records_url(meeting_id: int) -> str:
    """The meeting's rows on the open data portal, as a table."""
    return f"{DATASET_URL}table/?" + urllib.parse.urlencode({"q": f"meeting_id={meeting_id}"})


def build_ledger(rows: list[dict[str, Any]], minutes_map: dict[str, str]) -> dict[str, Any]:
    """Group rows into votes and votes into items, and count the headline figures."""
    votes: dict[tuple[int, int], dict[str, Any]] = {}
    notes: list[str] = []
    members_present = any(r.get("council_member") for r in rows)
    for r in rows:
        try:
            key = (int(r["meeting_id"]), int(r["vote_number"]))
        except (KeyError, TypeError, ValueError):
            notes.append(f"skipped a row without a numeric meeting_id and vote_number: {r.get('vote_detail_id', '?')}")
            continue
        v = votes.get(key)
        if v is None:
            v = {
                "meeting_id": key[0],
                "vote_number": str(r["vote_number"]),
                "vote_date": str(r.get("vote_date") or ""),
                "start": str(r.get("vote_start_date_time") or ""),
                "decision": str(r.get("decision") or ""),
                "agenda_raw": str(r.get("agenda_description") or ""),
                "meeting_type": str(r.get("meeting_type") or ""),
                "counts": collections.Counter(),
                "positions": [],
            }
            votes[key] = v
        else:
            for field, name in (("decision", "decision"), ("agenda_raw", "agenda_description"), ("start", "vote_start_date_time")):
                got = str(r.get(name) or "")
                if got != v[field]:
                    notes.append(f"vote {key[1]} in meeting {key[0]}: rows differ on {name} ({v[field]!r} and {got!r})")
        vote_value = str(r.get("vote") or "")
        v["counts"][vote_value] += 1
        v["positions"].append(
            {
                "member": r.get("council_member") or None,
                "vote": vote_value,
                "vote_detail_id": str(r.get("vote_detail_id") or ""),
            }
        )

    grouped: dict[tuple[int, str], list[dict[str, Any]]] = collections.defaultdict(list)
    for v in votes.values():
        grouped[(v["meeting_id"], v["agenda_raw"])].append(v)

    items: list[dict[str, Any]] = []
    for (meeting_id, agenda_raw), vs in grouped.items():
        vs.sort(key=lambda v: (v["start"], int(v["vote_number"])))
        lowest = min(int(v["vote_number"]) for v in vs)
        several = len(vs) > 1
        out_votes = []
        for v in vs:
            counts = ordered_counts(v["counts"])
            day, hhmm = local_parts(v["start"])
            out_votes.append(
                {
                    "vote_number": v["vote_number"],
                    "vote_date": v["vote_date"],
                    "start": v["start"],
                    "local_date": day,
                    "local_time": hhmm,
                    "decision": v["decision"],
                    "tally": tally_of(counts),
                    "counts": counts,
                    "positions": sorted(v["positions"], key=lambda p: (p["member"] or "", p["vote_detail_id"])),
                }
            )
        first = out_votes[0]
        mapped = minutes_map.get(str(meeting_id), "")
        items.append(
            {
                "id": f"{meeting_id}-{lowest}",
                "meeting_id": meeting_id,
                "meeting_type": clean_text(vs[0]["meeting_type"]),
                "date": first["vote_date"],
                "dates": sorted({v["vote_date"] for v in vs}),
                "heading": clean_text(agenda_raw),
                "heading_raw": agenda_raw,
                "several_votes": several,
                "outcome": SEVERAL if several else f"{first['decision']} ({first['tally']})",
                "minutes_url": mapped,
                "records_url": records_url(meeting_id),
                "max_opposed": max(v["counts"].get("In Opposition", 0) for v in out_votes),
                "same_heading_as": [],
                "minutes_reading": None,
                "votes": out_votes,
                "summary": None,
                "translations": {},
            }
        )
    items.sort(key=lambda it: (it["votes"][0]["start"], int(it["votes"][0]["vote_number"])))
    items.sort(key=lambda it: it["date"], reverse=True)

    # The City's data can file one motion under two headings of a meeting that differ only in
    # mojibake or capitals. Such items keep their own roll calls, name each other, and get no
    # single verdict; the headline counts stay those of the raw headings.
    shared: dict[tuple[int, str], list[dict[str, Any]]] = collections.defaultdict(list)
    for it in items:
        shared[(it["meeting_id"], it["heading"].casefold())].append(it)
    for group in shared.values():
        if len(group) > 1:
            for it in group:
                it["same_heading_as"] = [o["id"] for o in group if o is not it]
                it["outcome"] = SEVERAL

    decisions = collections.Counter(v["decision"] for v in votes.values())
    members: dict[str, collections.Counter] = collections.defaultdict(collections.Counter)
    if members_present:
        for v in votes.values():
            for p in v["positions"]:
                members[p["member"] or "-"][p["vote"]] += 1
    dates = sorted(v["vote_date"] for v in votes.values() if v["vote_date"])
    summary = {
        "meetings": len({v["meeting_id"] for v in votes.values()}),
        "votes": len(votes),
        "individual_votes": sum(sum(v["counts"].values()) for v in votes.values()),
        "items": len(items),
        "items_several_votes": sum(1 for it in items if it["several_votes"]),
        "items_same_heading": sum(1 for it in items if it["same_heading_as"]),
        "first_vote_date": dates[0] if dates else "",
        "last_vote_date": dates[-1] if dates else "",
        "decisions": dict(sorted(decisions.items())),
        "members_in_data": members_present,
    }
    member_rows = [
        {"member": name, "votes": sum(c.values()), **ordered_counts(c)}
        for name, c in sorted(members.items(), key=lambda kv: (-sum(kv[1].values()), kv[0]))
    ]
    return {"summary": summary, "items": items, "members": member_rows, "notes": notes}


def load_rows(path: Path) -> list[dict[str, Any]]:
    data = json.loads(path.read_text(encoding="utf-8"))
    if isinstance(data, dict) and isinstance(data.get("results"), list):
        data = data["results"]
    if not isinstance(data, list):
        raise SystemExit(f"{path}: want a JSON array of council-voting-records rows")
    return [r for r in data if isinstance(r, dict)]


def fetch_rows(date_from: str, date_to: str, timeout: int) -> tuple[list[dict[str, Any]], str]:
    """Fetch the City's export for a date range with a plain GET, as issue #235's query does."""
    for d in (date_from, date_to):
        if not re.fullmatch(r"\d{4}-\d{2}-\d{2}", d):
            raise SystemExit(f"dates are YYYY-MM-DD: {d!r}")
    params = urllib.parse.urlencode(
        {
            "where": f"vote_date>=date'{date_from}' AND vote_date<=date'{date_to}'",
            "select": ",".join(FIELDS + EXTRA_FIELDS),
        }
    )
    url = f"{EXPORT_URL}?{params}"
    req = urllib.request.Request(url, headers={"Accept": "application/json", "User-Agent": "ct-civic-brief/1.0"})
    with urllib.request.urlopen(req, timeout=timeout, context=SSL_CTX) as resp:
        data = json.loads(resp.read().decode("utf-8"))
    if not isinstance(data, list):
        raise SystemExit("the portal answered something other than a JSON array")
    return [r for r in data if isinstance(r, dict)], url


def _url_map(raw: Any, flag: str) -> dict[str, str]:
    if not isinstance(raw, dict):
        raise SystemExit(f"{flag} holds a JSON object of meeting_id to URL")
    out = {}
    for k, v in raw.items():
        url = str(v or "").strip()
        if re.match(r"^https?://", url):
            out[str(k).strip()] = url
        else:
            warn(f"[minutes] skipped meeting {k}: {url!r} is no http(s) URL")
    return out


def load_minutes_map(path: str) -> dict[str, str]:
    if not path:
        return {}
    return _url_map(json.loads(Path(path).expanduser().read_text(encoding="utf-8")), "--minutes-map")


def load_minutes(path: str) -> tuple[dict[str, str], dict[str, dict[str, Any]]]:
    """The meetings' minutes URLs and the readings of the minutes per item, from --minutes."""
    if not path:
        return {}, {}
    try:
        raw = json.loads(Path(path).expanduser().read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError) as err:
        raise SystemExit(f"--minutes: {err}") from err
    if not isinstance(raw, dict) or not isinstance(raw.get("items", {}), dict):
        raise SystemExit('--minutes holds a JSON object {"meetings": {...}, "items": {...}}')
    readings = {}
    for item_id, r in (raw.get("items") or {}).items():
        if not isinstance(r, dict):
            raise SystemExit(f"--minutes: item {item_id}: want a JSON object")
        votes = r.get("votes") or {}
        if not isinstance(votes, dict) or not all(isinstance(v, dict) for v in votes.values()):
            raise SystemExit(f'--minutes: item {item_id}: "votes" holds an object per vote number')
        readings[str(item_id).strip()] = {
            "resolution": str(r.get("resolution") or "").strip(),
            "deciding_vote": str(r.get("deciding_vote") or "").strip(),
            "outcome_text": clean_text(str(r.get("outcome_text") or "")),
            "page_url": str(r.get("page_url") or "").strip(),
            "votes": {str(n).strip(): {"role": clean_text(str(v.get("role") or "")), "what": clean_text(str(v.get("what") or ""))} for n, v in votes.items()},
        }
    return _url_map(raw.get("meetings") or {}, "--minutes meetings"), readings


def apply_readings(items: list[dict[str, Any]], readings: dict[str, dict[str, Any]]) -> None:
    """Give each item its reading of the minutes, after checking it against the item's votes. An
    item with no single outcome and a decided or referred reading takes the outcome of the vote
    the reading names, computed from the data: its decision and tally."""
    by_id = {it["id"]: it for it in items}
    for item_id, r in readings.items():
        it = by_id.get(item_id)
        if it is None:
            warn(f"[minutes] item {item_id} is not in the data; its reading is skipped")
            continue
        votes = {v["vote_number"]: v for v in it["votes"]}
        numbers = ", ".join(votes)
        where = f"--minutes: item {item_id}"
        if r["resolution"] not in RESOLUTIONS:
            raise SystemExit(f"{where}: resolution {r['resolution']!r} is none of {', '.join(RESOLUTIONS)}")
        dv = r["deciding_vote"]
        if (dv or r["resolution"] != "unresolved") and dv not in votes:
            raise SystemExit(f"{where}: deciding_vote {dv!r} is none of the item's votes ({numbers})")
        for n in r["votes"]:
            if n not in votes:
                raise SystemExit(f"{where}: vote {n!r} in its votes is none of the item's votes ({numbers})")
        if r["page_url"] and not re.match(r"^https?://", r["page_url"]):
            raise SystemExit(f"{where}: page_url {r['page_url']!r} is no http(s) URL")
        if r["resolution"] != "unresolved" and not r["outcome_text"]:
            raise SystemExit(f"{where}: a {r['resolution']} reading needs its outcome_text")
        if r["resolution"] == "referred" and not votes[dv]["decision"].startswith("Carried"):
            raise SystemExit(f"{where}: deciding_vote {dv} was {votes[dv]['decision']}; a referred reading names a referral that carried")
        it["minutes_reading"] = r
        for n, v in votes.items():
            v["role"] = r["votes"].get(n)
        if not no_single_outcome(it):
            warn(f"[minutes] item {item_id} has one vote; its outcome stays the one the data gives")
            continue
        if r["resolution"] == "decided":
            v = votes[dv]
            it["outcome"] = f"{v['decision']} ({v['tally']}) in vote {dv}"
        elif r["resolution"] == "referred":
            v = votes[dv]
            it["outcome"] = f"Referred in vote {dv} ({v['decision']} {v['tally']}): the proposal is undecided"


def read_from_minutes(item: dict[str, Any]) -> bool:
    """An item with no single outcome in the data whose outcome a reading of the minutes gives."""
    r = item.get("minutes_reading") or {}
    return no_single_outcome(item) and r.get("resolution") in ("decided", "referred")


# ---------------------------------------------------------------------------------------------
# The guard (A2): words in code, after the model.
# ---------------------------------------------------------------------------------------------


def no_single_outcome(item: dict[str, Any]) -> bool:
    """An item with several votes, or one whose motion the City also files under a second heading."""
    return bool(item["several_votes"] or item.get("same_heading_as"))


def _words(text: str) -> list[str]:
    return re.findall(r"[a-z0-9]+", text.lower())


def match_label(text: str) -> str:
    """A matched word or phrase as a held reason names it: "voted ... down" for "voted the
    rezoning down", so the reason on the page repeats none of the held draft's own words."""
    parts = text.lower().split()
    return " ".join(parts) if len(parts) <= 2 else f"{parts[0]} ... {parts[-1]}"


def outcome_words(text: str, heading: str) -> list[tuple[str, str]]:
    """Each outcome word or phrase in text with its side, "pass" or "fail", after negation. A word
    in a phrase the text copies from the item's heading (the word before it and the word itself
    appear together in the heading, such as "as Approved") does not count, nor does a phrase such
    as "carry out" or "carrying capacity"."""
    heading_words = f" {' '.join(_words(heading))} "
    scan = CARRY_PHRASE_RE.sub(lambda m: " " * len(m.group(0)), text)
    found = []
    for m in OUTCOME_RE.finditer(scan):
        matched = _words(m.group(0))
        before = _words(scan[: m.start()])[-1:]
        if before and f" {' '.join(before + matched)} " in heading_words:
            continue
        word = match_label(m.group(0))
        side = "pass" if word in PASS_FORMS else "fail"
        window = scan[max(0, m.start() - 40) : m.start()]
        if NEGATION_RE.search(window) and not NOT_ONLY_RE.search(window):
            side = "fail" if side == "pass" else "pass"
        found.append((word, side))
    return found


def tallies_in(text: str, heading: str) -> list[tuple[str, int, int]]:
    """Number pairs in text that read as a tally, such as 7-2 or 7 to 2. A pair the heading holds,
    one a street, compass or time word follows, or one "aged" comes before is an address, a span
    of time or an age."""
    in_heading = set(re.findall(r"(\d+)\s*-\s*(\d+)", heading))
    out = []
    for m in TALLY_RE.finditer(text):
        after = _words(text[m.end() :])[:1]
        before = _words(text[: m.start()])[-1:]
        if (m.group(1), m.group(2)) in in_heading or (after and after[0] in RANGE_AFTER) or (before and before[0] in RANGE_BEFORE):
            continue
        out.append((m.group(0), int(m.group(1)), int(m.group(2))))
    return out


def no_outcome_reason(item: dict[str, Any], text: str) -> str:
    """The reason text gives an item an outcome, a paraphrase of one or a tally, or "" when it gives none."""
    if item["several_votes"]:
        what = "an item with several votes"
    elif item.get("same_heading_as"):
        what = "a motion the City files under two headings"
    else:
        what = "a one-vote item, whose outcome the page shows"
    words = outcome_words(text, item["heading"])
    if words:
        return f'outcome word "{words[0][0]}" on {what}'
    scan = CARRY_PHRASE_RE.sub(lambda m: " " * len(m.group(0)), text)
    heading_words = f" {' '.join(_words(item['heading']))} "
    for m in EVERY_ITEM_RE.finditer(scan):
        if f" {' '.join(_words(m.group(0)))} " not in heading_words:
            return f'outcome word "{match_label(m.group(0))}" on {what}'
    extra = SEVERAL_EXTRA_RE.search(scan)
    if extra:
        return f'outcome word "{match_label(extra.group(0))}" on {what}'
    tallies = tallies_in(text, item["heading"])
    spelled = SPELLED_TALLY_RE.search(text)
    if tallies or spelled:
        return f'tally "{tallies[0][0] if tallies else spelled.group(0)}" on {what}'
    return ""


def decided_against(item: dict[str, Any]) -> bool:
    """An item whose computed outcome is Lost (or any decision short of Carried), or one with
    several votes: a statement that its proposal went ahead contradicts the page or goes past it."""
    return no_single_outcome(item) or not item["votes"][0]["decision"].startswith("Carried")


def item_what(item: dict[str, Any]) -> str:
    """The item as a held reason names it: "an item with several votes", "an item that Lost"."""
    return "an item with several votes" if no_single_outcome(item) else f"an item that {item['votes'][0]['decision']}"


def act_reason(item: dict[str, Any], text: str) -> str:
    """The reason text states an act or what will happen, on any item, or "": a word of ACT_RE,
    an act in the present tense with the council or the City as its subject, or any verb in the
    past tense outside ED_NEUTRAL ("reviewed and refined", "received"). On an item that Lost or
    had several votes such a text contradicts the page or goes past it; on one that Carried it
    claims more than the agenda shows. A phrase the text copies from the heading, read with the
    word before or after it ("as Amended", "amended amendment"), or a word of the heading
    ("Delegated"), does not count."""
    what = item_what(item)
    heading_words = f" {' '.join(_words(item['heading']))} "
    for m in ACT_RE.finditer(text):
        matched = _words(m.group(0))
        before = _words(text[: m.start()])[-1:]
        after = _words(text[m.end() :])[:1]
        if any(side and f" {' '.join(phrase)} " in heading_words for side, phrase in ((before, before + matched), (after, matched + after))):
            continue
        label = "going to" if "going" in matched else " ".join(matched)
        return f'"{label}" states an act on {what}'
    in_heading = set(heading_words.split())
    for m in SUBJECT_ACT_RE.finditer(text):
        if m.group(1).lower() not in in_heading:
            return f'"{m.group(1).lower()}" states an act on {what}'
    scan = CARRY_PHRASE_RE.sub(lambda m: " " * len(m.group(0)), text)  # "carried out", "carried over from"
    for m in re.finditer(r"[A-Za-z]+", scan):
        w = m.group(0).lower()
        if w in in_heading or w in ED_NEUTRAL or (w == "voted" and re.match(r"\s+on\b", scan[m.end() :], re.I)):
            continue
        if (w.endswith("ed") and len(w) >= 5 and not w.endswith("eed") and w not in NOT_PAST) or w in IRREGULAR_PAST:
            return f'"{w}" states an act on {what}'
    return ""


def proposer_reason(item: dict[str, Any], text: str) -> str:
    """The reason text names the council, a committee or the City as the one who proposed,
    requested or sought what an item that Lost, had several votes or is a referral put to the
    vote, or "". Council voted the referral of 18792-11761 down 4-7; "Council proposed referring
    the report" says the opposite of who asked."""
    kind = vote_kind(item["heading"])
    referral = bool(kind) and kind[0] == "a referral"
    if not (decided_against(item) or referral):
        return ""
    m = PROPOSER_RE.search(text)
    if not m:
        return ""
    who = m.group(1).lower()
    what = "a referral" if referral and not decided_against(item) else item_what(item)
    return f'"{who} {m.group(2).lower()}" names the {who} as the proposer of {what}'


def hearing_reason(item: dict[str, Any], text: str) -> str:
    """The reason a summary of an item of a Public Hearing calls it a proposal to hold a hearing,
    or "": the meeting is the hearing, and its vote decided the item."""
    if (item.get("meeting_type") or "").strip().lower() != "public hearing":
        return ""
    m = HEARING_PROPOSAL_RE.search(text)
    if not m:
        return ""
    return f'"{match_label(m.group(0))}": the meeting is the public hearing, and the summary calls the item a proposal to hold one'


def vote_kind(heading: str) -> tuple[str, re.Pattern[str], re.Pattern[str], str] | None:
    """The kind of vote a heading names, the City's way, in any segment after the first or in a
    first segment that reads "Amendment"; then the words that name the kind, the phrases that
    name the vote itself, and the heading's title (its other segments). Or None."""
    segments = [s.strip() for s in re.split(r"\s+-\s*|\s*-\s+", heading) if s.strip()]
    if len(segments) < 2:
        return None
    for k in range(len(segments) - 1, 0, -1):
        for name, in_heading, in_summary, naming in VOTE_KINDS:
            if in_heading.match(segments[k]):
                return name, in_summary, naming, " - ".join(segments[:k])
    if segments[0].lower() == "amendment":
        name, _, in_summary, naming = VOTE_KINDS[-1]
        return name, in_summary, naming, " - ".join(segments[1:])
    return None


def kind_reason(item: dict[str, Any], text: str) -> str:
    """The reason a summary of a referral, an amendment or a call for the vote does not say so.
    Where the heading's title holds the kind word itself ("Text Amendment", "Development Plan
    Amendments"), that word in the summary describes the title, so the summary must name the vote:
    "an amendment to the motion", "Amendment 3", "a referral of"; and a phrase the title holds
    ("text amendment") does not count."""
    kind = vote_kind(item["heading"])
    if not kind:
        return ""
    name, in_summary, naming, title = kind
    if not in_summary.search(title):
        named = bool(in_summary.search(text))
    else:
        title_before = {w[-1] for m in in_summary.finditer(title) for w in [_words(title[: m.start()])] if w}
        named = any(not (_words(text[: m.start()])[-1:] and _words(text[: m.start()])[-1] in title_before) for m in naming.finditer(text))
    return "" if named else f"the heading names {name} and the summary does not"


def _topic_words(text: str) -> set[str]:
    """Words that say which item a text is about, cut to five letters: four letters or more, or a
    number of three digits or more."""
    return {w[:5] for w in _words(text) if w not in TOPIC_STOP and (len(w) >= 3 if w.isdigit() else len(w) >= 4)}


def topic_reason(item: dict[str, Any], text: str) -> str:
    """The reason a summary is of something else: it shares no word with its own heading, as a
    box's answer to another request or another program's text does."""
    heading = _topic_words(item["heading"])
    if heading and not (_topic_words(text) & heading):
        return "it shares no word with its heading: it describes something else"
    return ""


def _numbers(text: str) -> list[str]:
    """The whole numbers in text, without thousands separators ("6,061", "6.061", "6 061") or
    leading zeros, in any script's digits."""
    text = re.sub(r"(?<=\d)[,.\u066c\u00a0\u202f\u2009](?=\d{3}\b)", "", text)
    out, digits = [], ""
    for ch in text + " ":
        if ch.isdigit():
            digits += str(unicodedata.digit(ch, 0))
        elif digits:
            out.append(str(int(digits)))
            digits = ""
    return out


def _address_ranges(heading: str) -> list[tuple[str, str]]:
    """The number ranges of a heading that are addresses: a street word follows within three words
    ("2028-2038 Barclay Street", "365-395 West Broadway"), past the word right after the range
    ("2027-2029 Street Cleaning" is a span of years)."""
    out = []
    for m in re.finditer(r"(\d+)\s*-\s*(\d+)", heading):
        after = _words(heading[m.end() :])[:3]
        if after and (after[0] in NAMED_STREETS or any(w in STREET_WORDS for w in after[1:])):
            out.append((m.group(1), m.group(2)))
    return out


def _fact_words(item: dict[str, Any]) -> set[str]:
    words = set(_words(f"{item['heading']} {item.get('meeting_type') or ''}")) | NAME_OK
    for w in list(words):
        words |= set(ACRONYMS.get(w, "").split())
    month = (item.get("date") or "")[5:7]
    if month.isdigit() and 1 <= int(month) <= 12:
        words.add(MONTHS[int(month) - 1])
    return words


def unsupported_reason(item: dict[str, Any], text: str) -> str:
    """The reason a summary carries a fact the heading and the computed facts lack: a number, an
    address range read as a span, or a capitalized name (spelled-out acronyms of the heading
    allowed)."""
    facts = f"{item['heading']} {item.get('meeting_type') or ''}"
    allowed = set(_numbers(facts)) | set(_numbers((item.get("date") or "").replace("-", " ")))
    for n in _numbers(text):
        if n not in allowed:
            return f'number "{n}" is in neither the heading nor the facts'
    for a, b in _address_ranges(item["heading"]):
        for m in re.finditer(rf"\b{a}\s*(?:-|to|and|through)\s*{b}\b", text):
            if not any(w in STREET_WORDS for w in _words(text[m.end() :])[:3]):
                return f"the address {a}-{b} reads as a span of numbers"
    known = _fact_words(item)
    for m in re.finditer(r"[A-Z][\w'-]*", text):
        if m.start() and text[m.start() - 1].isalnum():
            continue  # a capital inside a word
        before = text[: m.start()].rstrip(" \"'(")
        if (not before or before[-1] in ".!?:") and m.group(0).lower() in SENTENCE_OPENERS:
            continue  # a common word that opens a sentence; a name there is checked as anywhere else
        for part in _words(m.group(0)):
            if not part.isdigit() and not {part, part.rstrip("s"), part + "s"} & known:
                return f'name "{m.group(0)}" is in neither the heading nor the facts'
    return ""


def cut_reason(text: str) -> str:
    """The reason an answer stopped mid-sentence, or "": it ends without a full stop, a question
    mark or another script's end of sentence, after any closing quote or bracket."""
    end = text.rstrip()
    while end and (end[-1].isspace() or unicodedata.category(end[-1]) == "Cf" or end[-1] in "\"'\u201d\u2019)]\u00bb\u300d\uff09"):
        end = end[:-1]
    return "" if end and end[-1] in SENTENCE_END else "the answer stops mid-sentence"


def guard_summary(item: dict[str, Any], text: str) -> str:
    """The reason to hold a summary, or "" to let it through. Every summary describes what was on
    the agenda and states no outcome, no tally and no act the heading lacks, for one vote or
    several: the page shows the outcome code computed, or a reading of the minutes gave, beside
    it. On an item that Lost, had several votes or is a referral, it names no council, committee
    or City as the proposer; at a Public Hearing, it calls no item a proposal to hold a hearing. A
    summary of an amendment, a referral or a call for the vote names that kind of vote; it shares
    a word with its own heading; and every number and name it gives is in the heading or the
    computed facts. On an item that Carried, the act is checked last, so the reason a text gives
    for a number, a name or another item comes first, as it did before the act guard ran there."""
    rest = [proposer_reason, hearing_reason, kind_reason, topic_reason, unsupported_reason]
    checks = [no_outcome_reason, act_reason, *rest] if decided_against(item) else [no_outcome_reason, *rest, act_reason]
    for check in checks:
        reason = check(item, text)
        if reason:
            return reason
    return ""


def _item_words(text: str) -> set[str]:
    """Words that can name an agenda item: four letters or more, a number of three digits or more,
    or an ordinal ("3rd" of West 3rd Avenue)."""
    return {
        w for w in _words(text) if w not in SCRIPT_STOP and (len(w) >= 3 if w.isdigit() else len(w) >= 4 or re.fullmatch(r"\d+(?:st|nd|rd|th)", w))
    }


def undecided(item: dict[str, Any]) -> bool:
    """An item the minutes say is undecided: a carried referral."""
    return (item.get("minutes_reading") or {}).get("resolution") == "referred"


def _script_figures(facts: dict[str, Any], cards: list[dict[str, Any]]) -> tuple[dict[str, set[int]], set[str]]:
    """The counts a script may give per unit, and every number in its facts."""
    decisions = facts.get("decisions_by_roll_call") or {}
    categories = facts.get("items_by_category") or {}
    tallies = {int(n) for it in cards for v in it["votes"] for n in (v["counts"].get("In Favour", 0), v["counts"].get("In Opposition", 0))}
    votes = {facts.get("roll_call_votes"), facts.get("individual_votes"), *decisions.values()} | tallies
    votes.add(sum(n for d, n in decisions.items() if str(d).startswith("Carried")))
    items = {facts.get("agenda_items"), facts.get("items_with_several_votes"), len(cards), *categories.values()}
    units = {
        "meetings": {facts.get("meetings")},
        "votes": votes,
        "items": items,
    }
    units["both"] = units["votes"] | units["items"]
    units = {k: {int(n) for n in v if isinstance(n, int)} for k, v in units.items()}
    everything = set(_numbers(json.dumps(facts))) | {n for it in cards for n in _numbers(f"{it['heading']} {it['date']} {it['outcome']}")}
    return units, everything


def spelled_to_digits(text: str) -> str:
    """text with numbers spelled out up to ninety-nine written as digits ("forty-eight" as 48), or
    text as it is when it counts in hundreds or thousands, which this does not read."""
    if re.search(r"\b(?:hundred|thousand)s?\b", text, re.I):
        return text

    def value(m: re.Match[str]) -> str:
        if m.group("small"):
            return str(SMALL_NUMBERS.index(m.group("small").lower()))
        unit = SMALL_NUMBERS.index(m.group("unit").lower()) if m.group("unit") else 0
        return str(20 + 10 * TENS.index(m.group("tens").lower()) + unit)

    return SPELLED_RE.sub(value, text)


def figure_reason(sentence: str, facts: dict[str, Any], cards: list[dict[str, Any]], units_only: bool = False) -> str:
    """The reason a sentence gives a figure the facts do not hold, or a count of one thing called
    another (item counts called votes). "Over 500 agenda items" holds when the facts count more.
    With units_only, a figure no unit word follows is not checked."""
    units, everything = _script_figures(facts, cards)
    flat = re.sub(r"(?<=\d),(?=\d{3}\b)", "", sentence)
    for m in re.finditer(r"\b(\d+)(?:\s*(?:-|to)\s*(\d+))?", flat):
        numbers = [int(x) for x in m.groups() if x]
        after = re.split(r"[,.;:!?()]", flat[m.end() :], maxsplit=1)[0]
        unit = next((UNIT_WORDS[w] for w in _words(after)[:3] if w in UNIT_WORDS), None)
        shown = m.group(0) + (f" {next(w for w in _words(after)[:3] if w in UNIT_WORDS)}" if unit else "")
        if unit is None:
            if not units_only and any(str(n) not in everything for n in numbers):
                return f'figure "{shown}" is in none of the facts'
            continue
        known = units[unit]
        approx = APPROX_RE.search(flat[: m.start()])
        for n in numbers:
            if approx and len(numbers) == 1:
                word = approx.group(1).lower()
                if word in ("over", "more than"):
                    ok = any(k > n for k in known)
                elif word in ("under", "fewer than", "less than"):
                    ok = any(k < n for k in known)
                else:
                    ok = any(abs(k - n) <= max(1, k // 10) for k in known)
            else:
                ok = n in known
            if not ok:
                return f'figure "{shown}" is no count of {unit if unit != "both" else "votes or items"} in the facts'
    return ""


def script_facts(ledger: dict[str, Any], cards: list[dict[str, Any]]) -> dict[str, Any]:
    """What the year-in-review script may use: the ledger's counts, the model's categories and the
    card items with their outcomes and shown summaries."""
    s = ledger["summary"]
    cats = collections.Counter((it["summary"] or {}).get("category") for it in ledger["items"] if it["summary"])
    return {
        "period": f"{s['first_vote_date']} to {s['last_vote_date']}",
        "meetings": s["meetings"],
        "roll_call_votes": s["votes"],
        "individual_votes": s["individual_votes"],
        "agenda_items": s["items"],
        "items_with_several_votes": s["items_several_votes"],
        "decisions_by_roll_call": s["decisions"],
        "agenda_items_by_category": {k: v for k, v in cats.items() if k},
        "items": [
            {
                "heading": it["heading"],
                "date": it["date"],
                "outcome": it["outcome"],
                "summary": (it["summary"] or {}).get("text") if (it["summary"] or {}).get("status") == "ok" else None,
            }
            for it in cards
        ],
    }


def guard_script(text: str, cards: list[dict[str, Any]], facts: dict[str, Any]) -> str:
    """The reason to hold a year-in-review script, or "". A sentence that names an item with no
    single outcome (two of the heading's words, or its only one) gives it none, by the rule for that
    item's summary; one that names a one-vote item gives it no outcome word of the side opposite
    its decision ("approved" for an item that Lost). A sentence that calls a decision pending,
    unresolved, awaited, under consideration or deferred is held unless every item it names is one
    the minutes say is undecided. Every figure, also one spelled out, is one the facts hold,
    counted as the facts count it."""
    facts = dict(facts)
    facts.setdefault("items_by_category", facts.get("agenda_items_by_category") or {})
    named_cards = [(it, _item_words(it["heading"])) for it in cards]
    for sentence in re.split(r"(?<=[.!?;])\s+", text):
        words = _item_words(sentence)
        named = [it for it, hw in named_cards if hw and len(words & hw) >= min(2, len(hw))]
        for it in named:
            if no_single_outcome(it):
                reason = no_outcome_reason(it, sentence)
                if reason:
                    return f'a sentence on "{it["heading"][:60]}" has {reason}'
                continue
            decision = it["votes"][0]["decision"]
            side = "pass" if decision.startswith("Carried") else "fail"
            for word, said in outcome_words(sentence, it["heading"]):
                if said != side:
                    return f'a sentence on "{it["heading"][:60]}" says "{word}", and its roll call was {decision}'
        pending = PENDING_RE.search(sentence)
        if pending and not (named and all(undecided(it) for it in named)):
            what = f'"{named[0]["heading"][:60]}", decided' if named else "decisions the minutes record"
            return f'a sentence calls {what}, "{pending.group(0).lower()}"'
        reason = figure_reason(sentence, facts, cards)
        digits = spelled_to_digits(sentence)
        if not reason and digits != sentence:
            reason = figure_reason(digits, facts, cards, units_only=True)
        if reason:
            return f"a sentence has {reason}"
    return ""


def _script_of(ch: str) -> str:
    name = unicodedata.name(ch, "")
    if "LATIN" in name or "ORDINAL INDICATOR" in name:
        return "LATIN"
    if name.startswith("CJK") or name.startswith("IDEOGRAPHIC"):
        return "CJK"
    return name.split(" ")[0] if name else "UNKNOWN"


def translation_reason(source: str, text: str, lang: str, item: dict[str, Any] | None) -> str:
    """The reason a translation fails its check against the English, or "": a code point Unicode
    assigns no character; letters of a script other than the language's own and Latin, or too few
    of its own; a word that mixes Latin letters into a script other than Latin or Han ("radه");
    for zh-Hant, a Simplified character or a word of written Cantonese; a phrase repeated in a
    loop; a stop mid-sentence; a length outside the language's band; a number the English lacks;
    and, on an item that Lost or had several votes, a word of the language that states an
    outcome."""
    if not text.strip():
        return "the translation is empty"
    for ch in text:
        if unicodedata.category(ch) == "Cn":
            return f"U+{ord(ch):04X} is a code point that Unicode assigns no character"
    want = LANGUAGE_SCRIPT.get(lang, "LATIN")
    kinds = collections.Counter(_script_of(c) for c in text if c.isalpha())
    other = sorted(k for k in kinds if k not in (want, "LATIN"))
    if other:
        return f"letters of another script ({', '.join(other)}) in a {lang} translation"
    if want not in ("LATIN", "CJK"):
        for token in re.findall(r"[^\W\d_]+", text):
            letters = {_script_of(c) for c in token if c.isalpha()}
            if "LATIN" in letters and want in letters:
                return f'a word mixes Latin letters into the {lang} script ("{token}")'
    if want != "LATIN":
        tokens = [t for t in re.findall(r"[^\W\d_]+", text) if t]
        own = sum(1 for t in tokens for c in (t if want == "CJK" else t[:1]) if _script_of(c) == want)
        units = sum(len(t) if want == "CJK" and _script_of(t[0]) == "CJK" else 1 for t in tokens)
        if units and own / units < 0.5:
            return f"under half of the {lang} translation is in its own script"
    if lang == "zh-Hant":
        simplified = sorted(set(text) & SIMPLIFIED_ONLY)
        if simplified:
            return f'Simplified character "{simplified[0]}" in a Traditional Chinese translation'
        cantonese = sorted(set(text) & CANTONESE)
        if cantonese:
            return f'written Cantonese "{cantonese[0]}" in place of standard written Chinese'
    tokens = list(re.sub(r"\s+", "", text)) if want == "CJK" else text.split()
    n = 6 if want == "CJK" else 4
    grams = collections.Counter(tuple(tokens[i : i + n]) for i in range(len(tokens) - n + 1))
    top = max(grams.values()) if grams else 0
    if top >= 4 and top * n >= 0.3 * len(tokens):
        return f"a phrase repeats {top} times, a loop that fills the text"
    if cut_reason(text):
        return cut_reason(text)
    low, high = LENGTH_BAND.get(lang, (0.5, 2.5))
    ratio = len(text) / max(1, len(source))
    if not low <= ratio <= high:
        return f"its length is {ratio:.2f} times the English, outside {low} to {high}"
    extra = sorted({n for n in _numbers(text) if int(n) > 12} - set(_numbers(source)), key=int)
    if extra:
        return f'number "{extra[0]}" is not in the English'
    pattern = TRANSLATED_OUTCOME.get(lang)
    if item is not None and pattern and decided_against(item):
        m = re.search(pattern, text, re.I)
        if m:
            return f'"{m.group(0)}" states an outcome the English does not'
    return ""


def held_line(item: dict[str, Any]) -> str:
    if read_from_minutes(item):
        return "Summary held for review. The outcome shown here comes from the minutes."
    if item["several_votes"]:
        return f"Summary held for review. This item had {len(item['votes'])} votes: check the minutes for the decision."
    if item.get("same_heading_as"):
        return "Summary held for review. The City files this motion under two headings: check the minutes for the decision."
    return "Summary held for review. The roll call shown here is the City's record of the vote."


# ---------------------------------------------------------------------------------------------
# Holds after review (--hold): texts a reader checked against the City's records and found wrong.
# ---------------------------------------------------------------------------------------------


def load_holds(path: str) -> list[dict[str, str]]:
    """The holds of --hold: a JSON list of {"item": "<meeting>-<vote>", "what": "summary" |
    "translation", "lang": "<code, for a translation>", "reason": "<short text>"}. Raises
    ValueError for a file of another shape, and for a hold with any other key ("langs"), which
    would otherwise be dropped unread."""
    if not path:
        return []
    try:
        raw = json.loads(Path(path).expanduser().read_text(encoding="utf-8"))
    except (OSError, UnicodeDecodeError, json.JSONDecodeError) as err:
        raise ValueError(f"--hold: {err}") from err
    if not isinstance(raw, list):
        raise ValueError("--hold: want a JSON list of holds")
    out = []
    for n, h in enumerate(raw, 1):
        where = f"--hold: hold {n}"
        if not isinstance(h, dict):
            raise ValueError(f"{where}: want a JSON object")
        for k in h:
            if k not in HOLD_KEYS:
                raise ValueError(f"{where}: key {k!r} is none of {', '.join(HOLD_KEYS)}")
        item, what, lang = (str(h.get(k) or "").strip() for k in ("item", "what", "lang"))
        reason = clean_text(str(h.get("reason") or ""))
        if not re.fullmatch(r"\d+-\d+", item):
            raise ValueError(f'{where}: item {item!r} is no "<meeting>-<vote>" id')
        if what not in HOLD_KINDS:
            raise ValueError(f"{where}: what {what!r} is none of {', '.join(HOLD_KINDS)}")
        if what == "translation" and not lang:
            raise ValueError(f"{where}: a translation hold names its language (lang)")
        if what == "summary" and lang:
            raise ValueError(f"{where}: a summary hold holds every language, so it names no lang")
        if not reason:
            raise ValueError(f"{where}: give the hold's reason")
        out.append({"item": item, "what": what, "lang": lang, "reason": reason})
    return out


def hold_problems(holds: list[dict[str, str]], items: list[dict[str, Any]], cards: list[dict[str, Any]], langs: list[str], rendered: bool) -> list[str]:
    """What stops a run or a rebuild before it writes anything or sends any call: a hold of an
    item the run lacks, a translation of an item that is no card or in a language the run did not
    translate, and in a rebuild a hold of a text the JSON does not hold."""
    by_id = {it["id"]: it for it in items}
    card_ids = {it["id"] for it in cards}
    out = []
    for h in holds:
        it = by_id.get(h["item"])
        name = f"--hold: the {h['what']} of {h['item']}" + (f' in "{h["lang"]}"' if h["lang"] else "")
        if it is None:
            out.append(f"{name}: the run has no item {h['item']}")
        elif h["what"] == "translation" and h["item"] not in card_ids:
            out.append(f"{name}: translations are of the {len(cards)} cards, and this item is no card")
        elif h["what"] == "translation" and h["lang"] not in langs:
            out.append(f"{name}: the run translated {', '.join(langs) or 'no language'}")
        elif rendered and h["what"] == "summary" and not it["summary"]:
            out.append(f"{name}: the JSON holds no summary of it")
        elif rendered and h["what"] == "translation" and h["lang"] not in (it.get("translations") or {}):
            out.append(f"{name}: the JSON holds no such translation")
    return out


def apply_holds(items: list[dict[str, Any]], holds: list[dict[str, str]], kinds: tuple[str, ...] = HOLD_KINDS) -> None:
    """Hold what a review found wrong, for the holds of the kinds given. A held summary shows the
    neutral line marked REVIEW_HELD, and every translation of it that was written is held with
    it; a held translation is left off its card. Each held text keeps its own reason and the
    status it had under "review", and its text under "draft", in the JSON only. A text held
    again changes no further, so a rebuild of a held JSON with the same file gives the same page."""
    by_id = {it["id"]: it for it in items}
    reasons: dict[tuple[str, str, str], list[str]] = {}
    for h in holds:
        if h["what"] in kinds:
            rs = reasons.setdefault((h["item"], h["what"], h["lang"]), [])
            if h["reason"] not in rs:
                rs.append(h["reason"])
    for (item_id, what, lang), rs in sorted(reasons.items(), key=lambda kv: kv[0][1] != "summary"):
        it = by_id[item_id]
        target = it["summary"] if what == "summary" else (it.get("translations") or {}).get(lang)
        if not target:
            warn(f"[hold] {item_id} has no {what}{' in ' + lang if lang else ''} to hold")
            continue
        target["review"] = {"reason": "; ".join(rs), "status_before": (target.get("review") or {}).get("status_before", target["status"])}
        if what == "summary":
            if target["status"] != "held":
                target.update(status="held", text=held_line(it), held_reason=REVIEW_HELD)
            for tr in (it.get("translations") or {}).values():
                if tr["status"] == "ok":
                    tr.update(status="held", draft=tr["text"], text="", held_reason=SOURCE_HELD, review={"reason": REVIEW_SOURCE, "status_before": "ok"})
        elif target["status"] == "ok":
            target.update(status="held", draft=target["text"], text="", held_reason=REVIEW_HELD)


# ---------------------------------------------------------------------------------------------
# The pool: calls through the gateway, timed and credited per box.
# ---------------------------------------------------------------------------------------------


# A think block, also one the token limit cut off before its closing tag.
THINK_RE = re.compile(r"(?s)<think>.*?(?:</think>|$)")


def parse_json_object(text: str) -> dict[str, Any]:
    text = THINK_RE.sub("", text or "").strip()
    if text.startswith("```"):
        text = re.sub(r"^```[a-zA-Z0-9_-]*\s*", "", text)
        text = re.sub(r"\s*```$", "", text)
    for candidate in (text, (re.search(r"(?s)\{.*\}", text) or [None])[0]):
        if not candidate:
            continue
        try:
            obj = json.loads(candidate)
        except (json.JSONDecodeError, TypeError):
            continue
        if isinstance(obj, dict):
            return obj
    return {}


def plain_text(text: str) -> str:
    return THINK_RE.sub("", text or "").strip()


def load_json_reply(raw: bytes) -> dict[str, Any]:
    """The gateway's JSON answer, or {} when the body is empty or no JSON object."""
    try:
        obj = json.loads(raw.decode("utf-8", errors="replace")) if raw.strip() else {}
    except json.JSONDecodeError:
        return {}
    return obj if isinstance(obj, dict) else {}


def reply_field(text: str, field: str) -> str:
    """A field of a JSON reply, also from a reply cut short before its closing brace; a reply
    that is no JSON counts as the field's text."""
    parsed = parse_json_object(text)
    if parsed:
        return str(parsed.get(field) or "")
    body = plain_text(text)
    if body.startswith("{") or body.startswith("```"):
        m = re.search(r'"' + re.escape(field) + r'"\s*:\s*"((?:[^"\\]|\\.)*)', body)
        return m.group(1).replace('\\"', '"') if m else ""
    return body


def request_tokens(messages: list[dict[str, str]]) -> int:
    """A generous estimate of a request's prompt tokens: a token for every three characters, and
    some for each message's wrapping. Engines count about one for every four in English."""
    return sum(len(m.get("content") or "") for m in messages) // 3 + 16 * len(messages) + 16


class Pool:
    """Calls to the gateway. Every call is timed and credited to the box that served it. A box in
    exclude gets no request. A box found to keep one conversation across requests (stateful) gets
    none after that, and no answer of its counts: from then on, and whenever exclude is set, each
    call names its box, the one with the fewest of this run's calls in flight."""

    def __init__(
        self, base_url: str, key: str, model: str, timeout: int, retries: int, backoff: float = 2.0, exclude: tuple[str, ...] = ()
    ) -> None:
        self.base_url = base_url.rstrip("/")
        self.key = key
        self.model = model
        self.timeout = timeout
        self.retries = retries
        self.backoff = backoff
        self.calls: list[dict[str, Any]] = []
        self.lock = threading.Lock()
        self.box_models: dict[str, list[str]] = {}
        self.exclude = {b.strip().lower() for b in exclude if b.strip()}
        self.stateful: set[str] = set()
        self.in_flight: collections.Counter = collections.Counter()
        self.failing: collections.Counter = collections.Counter()  # failed calls in a row, per named box
        self._turn = 0

    def can_name_boxes(self) -> bool:
        return self.box_route("box") is not None

    def directed(self) -> bool:
        """Calls name their box: some box must get none."""
        with self.lock:
            return bool(self.exclude or self.stateful) and self.can_name_boxes()

    def allowed(self) -> list[str]:
        with self.lock:
            return sorted(b for b in self.box_models if b not in self.exclude and b not in self.stateful)

    def pick_box(self, avoid: set[str] | frozenset[str] = frozenset()) -> str | None:
        """The allowed box with the fewest of this run's calls in flight; None when the pool has no
        allowed box or the gateway cannot be told which. It passes over a box whose last call failed
        past its retries while another box answers, as the gateway's router passes over a box gone
        offline, and a box in avoid while another healthy box is left."""
        if not self.can_name_boxes():
            return None
        with self.lock:
            boxes = sorted(b for b in self.box_models if b not in self.exclude and b not in self.stateful)
            healthy = [b for b in boxes if not self.failing[b]]
            preferred = [b for b in healthy if b not in avoid] or healthy or boxes
            if not preferred:
                return None
            self._turn += 1
            turn = self._turn
            return min(preferred, key=lambda b: (self.in_flight[b], (preferred.index(b) - turn) % len(preferred)))

    def other_box(self, not_this: str) -> str | None:
        """An allowed box other than not_this, or None when the pool has none."""
        box = self.pick_box({not_this})
        return box if box and box != not_this else None

    def flag_stateful(self, box: str, reason: str) -> None:
        """Mark box as keeping one conversation across requests. Every call of its that was taken
        becomes a failed call on the record, so the credits, the stages, the task and token counts
        and the showcase's boxes leave it out."""
        with self.lock:
            new = box not in self.stateful
            self.stateful.add(box)
            for rec in self.calls:
                if rec.get("node") == box and rec["ok"]:
                    rec.update(ok=False, error=f"{STATEFUL}: box {box}; its answer is dropped")
        if new:
            warn(f"[gateway] box {box} {reason}; the run drops all it wrote and sends it no more requests")

    def _headers(self, extra: dict[str, str] | None = None) -> dict[str, str]:
        h = {"Authorization": f"Bearer {self.key}", "User-Agent": "ct-civic-brief/1.0", "Accept": "application/json"}
        h.update(extra or {})
        return h

    def probe(self) -> None:
        """Read GET /v1/models: which boxes serve a chat model, and the models each serves in the
        agent's order. A call to one box with --model auto names the box's first chat model, the
        one the gateway's router picks for auto (pickAutoModel: the first whose name is no
        speech, transcription, image or video model's)."""
        req = urllib.request.Request(self.base_url + "/models", headers=self._headers())
        try:
            with urllib.request.urlopen(req, timeout=30, context=SSL_CTX) as resp:
                listing = json.loads(resp.read().decode("utf-8"))
        except Exception as err:
            warn(f"[gateway] could not read /v1/models ({err})")
            return
        nodes = [n for n in listing.get("nodes") or [] if isinstance(n, dict) and n.get("name")]
        for n in nodes:
            if n.get("node_kind", "dedicated") != "dedicated" or "chat" not in (n.get("capabilities") or ["chat"]):
                continue
            listed = [str(m) for m in n.get("models") or [] if m]
            models = [m for m in listed if not NON_CHAT_RE.search(m)] if self.model == "auto" else [m for m in listed if m == self.model]
            if models:
                self.box_models[str(n["name"])] = models
        if not nodes:  # an older listing: the boxes of each chat model
            for entry in listing.get("data") or []:
                if not isinstance(entry, dict) or entry.get("id") in (None, "auto"):
                    continue
                caps = entry.get("capabilities") or ["chat"]
                if "chat" not in caps or (self.model != "auto" and entry.get("id") != self.model):
                    continue
                for node in entry.get("nodes") or []:
                    self.box_models.setdefault(node, []).append(str(entry["id"]))
        boxes = ", ".join(sorted(self.box_models)) or "none listed"
        log(f"[gateway] boxes serving {self.model}: {boxes}")

    def box_route(self, box: str) -> tuple[str, dict[str, str]] | None:
        """The base URL and headers that reach one box: <box>.gateway.<domain> on the public gateway,
        X-CT-Box on a gateway reached by address or localhost."""
        u = urllib.parse.urlsplit(self.base_url)
        host = (u.hostname or "").lower()
        if host.startswith("gateway."):
            netloc = f"{box}.{host}" + (f":{u.port}" if u.port else "")
            return urllib.parse.urlunsplit((u.scheme, netloc, u.path, "", "")), {}
        if host == "localhost" or re.fullmatch(r"[\d.]+|\[?[0-9a-f:]+\]?", host):
            return self.base_url, {"X-CT-Box": box}
        return None

    def _record(self, rec: dict[str, Any]) -> None:
        """Record a call. One a box answered after another thread found it keeping one
        conversation across requests fails, as flag_stateful made its earlier calls fail."""
        with self.lock:
            if rec["ok"] and rec.get("node") in self.stateful:
                rec.update(ok=False, error=f"{STATEFUL}: box {rec['node']}; its answer is dropped")
            self.calls.append(rec)

    def _post(self, url: str, body: bytes, headers: dict[str, str]) -> tuple[bytes, dict[str, str], float]:
        """POST with retries on 429, 5xx, network errors and a body cut short. The gateway closes
        the connection mid-body when a box drops mid-answer, which raises IncompleteRead, an
        HTTPException; a read timeout raises socket.timeout on Python 3.9, an OSError."""
        last = ""
        for attempt in range(self.retries + 1):
            req = urllib.request.Request(url, data=body, headers=headers, method="POST")
            t0 = time.perf_counter()
            try:
                with urllib.request.urlopen(req, timeout=self.timeout, context=SSL_CTX) as resp:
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
        self, stage: str, messages: list[dict[str, str]], max_tokens: int, box: str | None = None, avoid: frozenset[str] = frozenset()
    ) -> dict[str, Any]:
        """One chat call: to box when one is named, else to a box the pool picks while some box
        must get no request, else through the router. avoid names boxes to pass over when the pool
        has another, such as the box that wrote the text a check reads.

        An answer with no text that used the whole token limit is a failed call: the box spent it
        thinking. The script then asks that box once more with thinking off in the chat template.
        The first ask leaves the field out, because the agent sends a request that names it to
        Ollama's OpenAI-compatible API, where thinking stays on, in place of Ollama's native chat,
        where the gateway turns it off. An answer from a box that keeps one conversation across
        requests is a failed call too, and the script asks another box once. So does a call to a box
        the pool picked that fails past its retries, as one to a box gone offline does."""
        tried: set[str] = set(avoid)
        res: dict[str, Any] = {}
        for _ in range(2):
            target, picked = box, False
            if target is None and self.directed():
                target, picked = self.pick_box(frozenset(tried)), True
                if target is None:
                    return self._failed(stage, NO_BOX)
            res = self._chat_once(stage, messages, max_tokens, box=target)
            node = res["node"]
            if res["error"] == SPENT and node not in ("", "unknown") and self.box_route(node) is not None:
                log(f"[{stage}] box {node}: {SPENT}; asking it again with thinking off in the chat template")
                res = self._chat_once(stage, messages, max_tokens, box=node, thinking_off=True)
            failed_call = picked and res.get("latency_s") == 0.0 and not res["ok"]
            if not res["error"].startswith(STATEFUL) and not failed_call:
                return res
            tried.add(res["node"] or target or "")
            box = None
        return res

    def _failed(self, stage: str, error: str, box: str = "") -> dict[str, Any]:
        rec = {"stage": stage, "ok": False, "node": box, "model": self.model, "latency_s": 0.0, "error": error[:300]}
        self._record(rec)
        return {**rec, "text": ""}

    def _chat_once(
        self, stage: str, messages: list[dict[str, str]], max_tokens: int, box: str | None = None, thinking_off: bool = False
    ) -> dict[str, Any]:
        """One chat call: through the router, or to box, with thinking off in the chat template
        when asked. An answer that stopped at the token limit, one whose prompt_tokens are far above
        what the request sent, and one from an excluded box are failed calls."""
        url, extra, model = self.base_url, {}, self.model
        body_fields: dict[str, Any] = {"model": model, "messages": messages, "max_tokens": max_tokens, "temperature": 0.2, "stream": False}
        if box:
            route = self.box_route(box)
            if route is None:
                return self._failed(stage, f"this gateway cannot be told to use box {box}", box)
            url, extra = route
            if self.model == "auto":
                body_fields["model"] = model = (self.box_models.get(box) or ["auto"])[0]
            if thinking_off:
                body_fields.update(THINKING_OFF)
        payload = json.dumps(body_fields).encode("utf-8")
        headers = self._headers({"Content-Type": "application/json", **extra})
        with self.lock:
            self.in_flight[box or ""] += 1
        try:
            raw, hdrs, elapsed = self._post(url + "/chat/completions", payload, headers)
        except Exception as err:  # any failure becomes a failed call on the record, never a crash
            with self.lock:
                self.failing[box or ""] += 1
            return self._failed(stage, str(err), box or "")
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
        node = str(attr.get("node") or hdrs.get("x-ct-box") or "unknown")
        prompt = usage.get("prompt_tokens") if isinstance(usage.get("prompt_tokens"), int) else None
        completion = usage.get("completion_tokens") if isinstance(usage.get("completion_tokens"), int) else None
        capped = choice.get("finish_reason") == "length" or (completion is not None and completion >= max_tokens)
        estimate = request_tokens(messages)
        error = self._dropped(node)
        if not error and prompt is not None and prompt > STATEFUL_RATIO * estimate and prompt - estimate > 128:
            error = f"{STATEFUL}: box {node} counted {prompt:,} prompt tokens for a request of about {estimate:,}"
            if node not in ("", "unknown"):
                self.flag_stateful(node, f"counted {prompt:,} prompt tokens for a request of about {estimate:,}: it keeps one conversation across requests")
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
        }
        self._record(rec)
        return {**rec, "text": text if rec["error"] in ("", CUT) else ""}

    def _dropped(self, node: str) -> str:
        """The reason an answer from node does not count: an excluded box, or one that keeps one
        conversation across requests; or ""."""
        if node.lower() in self.exclude:
            return f"box {node} is excluded (--exclude-box)"
        if node in self.stateful:
            return f"{STATEFUL}: box {node}"
        return ""

    def transcribe(self, path: Path, model: str) -> dict[str, Any]:
        boundary = "ct-civic-brief-" + uuid.uuid4().hex
        parts = []
        for name, value in (("model", model), ("response_format", "json")):
            parts.append(f'--{boundary}\r\nContent-Disposition: form-data; name="{name}"\r\n\r\n{value}\r\n'.encode())
        parts.append(
            f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="{path.name}"\r\n'
            f"Content-Type: application/octet-stream\r\n\r\n".encode()
        )
        body = b"".join(parts) + path.read_bytes() + f"\r\n--{boundary}--\r\n".encode()
        headers = self._headers({"Content-Type": f"multipart/form-data; boundary={boundary}"})
        try:
            raw, hdrs, elapsed = self._post(self.base_url + "/audio/transcriptions", body, headers)
        except Exception as err:  # any failure becomes a failed call on the record, never a crash
            rec = {"stage": "transcribe", "ok": False, "node": "", "model": model, "latency_s": 0.0, "error": str(err)[:300]}
            self._record(rec)
            return {**rec, "text": ""}
        data = load_json_reply(raw)
        attr = data.get("communitytokens") if isinstance(data.get("communitytokens"), dict) else {}
        node = str(attr.get("node") or hdrs.get("x-ct-box") or "unknown")
        dropped = self._dropped(node)
        rec = {
            "stage": "transcribe",
            "ok": not dropped,
            "node": node,
            "model": str(attr.get("model") or hdrs.get("x-ct-model") or model),
            "node_kind": str(attr.get("node_kind") or hdrs.get("x-ct-node-kind") or "dedicated"),
            "latency_s": round(elapsed, 3),
            "prompt_tokens": None,
            "completion_tokens": None,
            "error": dropped,
        }
        self._record(rec)
        return {**rec, "text": str(data.get("text") or "").strip() if rec["ok"] else ""}

    def speech(self, text: str, model: str, voice: str) -> tuple[dict[str, Any], bytes, str]:
        payload = json.dumps({"model": model, "input": text, "voice": voice}).encode("utf-8")
        headers = self._headers({"Content-Type": "application/json", "Accept": "audio/*"})
        try:
            raw, hdrs, elapsed = self._post(self.base_url + "/audio/speech", payload, headers)
        except Exception as err:  # any failure becomes a failed call on the record, never a crash
            rec = {"stage": "speech", "ok": False, "node": "", "model": model, "latency_s": 0.0, "error": str(err)[:300]}
            self._record(rec)
            return rec, b"", ""
        node = str(hdrs.get("x-ct-box") or "unknown")
        dropped = self._dropped(node)
        rec = {
            "stage": "speech",
            "ok": not dropped,
            "node": node,
            "model": str(hdrs.get("x-ct-model") or model),
            "node_kind": str(hdrs.get("x-ct-node-kind") or "dedicated"),
            "latency_s": round(elapsed, 3),
            "prompt_tokens": None,
            "completion_tokens": None,
            "error": dropped,
        }
        self._record(rec)
        return rec, raw if rec["ok"] else b"", hdrs.get("content-type", "")


def run_queue(jobs: list[Any], fn: Callable[[Any], Any], workers: int, label: str) -> list[Any]:
    """Run fn on every job with a shared queue: each worker takes the next job when it is free, so a
    fast box serves more of them."""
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
            except Exception as err:  # one failed job leaves the others running
                results[i] = err
                warn(f"[{label}] job {i + 1} failed: {err}")
            with lock:
                done[0] += 1
                if done[0] % 25 == 0 or done[0] == len(jobs):
                    log(f"[{label}] {done[0]}/{len(jobs)} done")

    threads = [threading.Thread(target=loop, daemon=True) for _ in range(max(1, min(workers, len(jobs))))]
    for th in threads:
        th.start()
    for th in threads:
        th.join()
    return results


# ---------------------------------------------------------------------------------------------
# The AI stages.
# ---------------------------------------------------------------------------------------------


def item_facts(item: dict[str, Any]) -> dict[str, Any]:
    """What the model may use: the heading, the meeting type and the date. The facts carry no
    decision and no tally, for one vote or several: code decides the outcome, and the page shows
    it beside the summary."""
    return {
        "heading": item["heading"],
        "meeting_type": item["meeting_type"] or None,
        "date": item["date"],
    }


SUMMARY_SYSTEM = (
    "CIVIC-BRIEF SUMMARY. You write plain-English summaries of Vancouver City Council agenda items "
    "for residents. In one or two sentences, describe what was on the agenda, using only the facts "
    "given and adding nothing. Describe it as a proposal: what the motion, amendment or referral asked "
    "for. When the heading names an amendment, a referral or a call for the vote, say so. State no "
    "outcome: leave out whether anything passed, carried, failed, lost, was referred, amended, "
    "extended or approved, or will happen, and give no vote count or tally. Keep every name, number, "
    "address and acronym (such as CD-1 or ODP) as the heading writes it, and add none. The page shows "
    'the outcome beside your summary. Reply with JSON only: {"summary": "one or two sentences", "category": "one of: '
    + "; ".join(CATEGORIES)
    + '"}.'
)
CHECK_SYSTEM = (
    "CIVIC-BRIEF CHECK. You check a plain-English summary of a Vancouver City Council agenda item against "
    "facts computed from the City's voting records. Fail it when it states anything the facts do not "
    "support: an outcome or a tally, that something was approved, amended, extended, funded or will "
    "happen, a name, number, place or date the facts lack, or when it describes a different item. Pass "
    'it when it only describes what was on the agenda. Reply with JSON only: {"verdict": "pass" or "fail", '
    '"reason": "one sentence"}.'
)
SCRIPT_SYSTEM = (
    "CIVIC-BRIEF SCRIPT. Write a 60-second radio script, about 150 words, that reviews the period at "
    "Vancouver City Council for residents. Use only the facts given, and give each figure as the facts "
    "count it: agenda_items_by_category counts agenda items, and only roll_call_votes, individual_votes "
    "and decisions_by_roll_call count votes. An item's outcome is the decision the facts give it: never "
    "call an item pending, unresolved or awaiting a decision. For an item whose outcome is "
    f'"{SEVERAL}", say what was on the agenda and that the minutes hold the decision. Reply with the script only.'
)


def failed_summary(reason: str, model: str = "") -> dict[str, Any]:
    """A summary that did not come back: the page shows a dash, and the second pass asks again."""
    return {"status": "error", "text": "", "draft": "", "held_reason": reason[:300], "category": "", "node": "", "model": model, "verify": None}


def summarize(pool: Pool, item: dict[str, Any], max_tokens: int) -> dict[str, Any]:
    """A1 and A4 in one call, then the guard (A2), then the check on another box (A3). An answer
    cut at the token limit or mid-sentence is asked for once more, on another box where the pool
    names boxes, and held when the second is cut too."""
    messages = [{"role": "system", "content": SUMMARY_SYSTEM}, {"role": "user", "content": json.dumps(item_facts(item), ensure_ascii=False)}]
    res: dict[str, Any] = {}
    draft, cut = "", ""
    for attempt in range(2):
        res = pool.chat("summary", messages, max_tokens, avoid=frozenset({res["node"]}) if res else frozenset())
        if not res["ok"] and res["error"] != CUT:
            return failed_summary(res["error"], res["model"])
        draft = clean_text(reply_field(res["text"], "summary")[:900])
        if res["ok"] and not draft:
            return failed_summary("the model gave no summary", res["model"])
        cut = CUT if not res["ok"] else cut_reason(draft)
        if not cut:
            break
        if attempt == 0:
            log(f"[summary] {item['id']}: {cut}; asking once more")
    category = reply_field(res["text"], "category").strip()
    if category not in CATEGORIES:
        category = "Other"
    out = {"status": "ok", "text": draft, "draft": draft, "held_reason": "", "category": category, "node": res["node"], "model": res["model"], "verify": None}
    reason = f"{cut}, twice" if cut else guard_summary(item, draft)
    if reason:
        out.update(status="held", text=held_line(item), held_reason=reason)
        return out
    verdict = check(pool, item, draft, res["node"])
    out["verify"] = verdict
    if verdict["verdict"] == "error":
        # The check did not run: the summary is unchecked, so it stays off the page until a later pass checks it.
        out.update(status="error", text="", held_reason=f"the check did not run: {verdict['reason']}")
    elif verdict["verdict"] == "fail":
        # The page prints the held reason; the checking model's own words stay in verify.reason.
        out.update(status="held", text=held_line(item), held_reason=f"a check against the computed facts failed it, on box {verdict['node'] or '-'}")
    return out


def check_facts(item: dict[str, Any]) -> dict[str, Any]:
    """What a check reads the summary against: the summary's facts, and the outcome and the roll
    calls code computed."""
    return {
        **item_facts(item),
        "outcome": item["outcome"],
        "roll_calls": [{"vote": v["vote_number"], "decision": v["decision"], "tally_for_against": v["tally"]} for v in item["votes"]],
    }


def check(pool: Pool, item: dict[str, Any], text: str, author: str, max_tokens: int = 300) -> dict[str, Any]:
    """A3: a second call reads the summary against the computed facts and answers a fixed JSON
    verdict, on a box other than the one that wrote it where the pool has one. A call that fails or
    gives no verdict is asked again once."""
    user = json.dumps({"facts": check_facts(item), "summary": text}, ensure_ascii=False)
    messages = [{"role": "system", "content": CHECK_SYSTEM}, {"role": "user", "content": user}]
    known = author not in ("", "unknown")
    last = ""
    for _ in range(2):
        res = pool.chat("check", messages, max_tokens, box=pool.other_box(author) if known else None, avoid=frozenset({author}))
        if not res["ok"]:
            last = res["error"]
            continue
        parsed = parse_json_object(res["text"])
        verdict = str(parsed.get("verdict") or "").strip().lower()
        if verdict not in ("pass", "fail"):
            last = "the check gave no pass or fail verdict"
            continue
        node = res["node"]
        return {
            "verdict": verdict,
            "reason": clean_text(str(parsed.get("reason") or ""))[:300],
            "node": node,
            "cross_box": known and node not in ("", "unknown", author),
        }
    return {"verdict": "error", "reason": last[:300], "node": "", "cross_box": False}


def year_script(pool: Pool, ledger: dict[str, Any], cards: list[dict[str, Any]], max_tokens: int) -> dict[str, Any]:
    """The year-in-review script from the ledger's counts and the cards, then its guard. A script
    cut at the token limit or mid-sentence is asked for once more, and held when it is cut again."""
    facts = script_facts(ledger, cards)
    messages = [{"role": "system", "content": SCRIPT_SYSTEM}, {"role": "user", "content": json.dumps(facts, ensure_ascii=False)}]
    res: dict[str, Any] = {}
    draft, cut = "", ""
    for _ in range(2):
        res = pool.chat("script", messages, max_tokens)
        if not res["ok"] and res["error"] != CUT:
            return {"status": "error", "text": "", "draft": "", "node": "", "held_reason": res["error"]}
        draft = plain_text(res["text"])[:3000]
        cut = CUT if not res["ok"] else cut_reason(draft)
        if not cut:
            break
    if not draft:
        return {"status": "error", "text": "", "draft": "", "node": "", "held_reason": "the model gave no script"}
    out = {"status": "ok", "text": draft, "draft": draft, "node": res["node"], "held_reason": ""}
    reason = f"{cut}, twice" if cut else guard_script(draft, cards, facts)
    if reason:
        out.update(status="held", text="Script held for review.", held_reason=reason)
    return out


def translate(pool: Pool, text: str, lang: str, max_tokens: int, item: dict[str, Any] | None = None) -> dict[str, Any]:
    """A5: one translation, checked against its English (translation_reason). A translation that
    fails the check, or a call that fails, is asked for once more on another box where the pool
    has one; a second failure holds it, and the page leaves it off."""
    name = LANGUAGE_NAMES.get(lang, lang)
    standard = " Write standard written Chinese in Traditional characters, with no Cantonese words." if lang == "zh-Hant" else ""
    system = (
        f"CIVIC-BRIEF TRANSLATE. Translate the text into {name} (language code {lang}).{standard} Translate it "
        "faithfully and add nothing: keep names, addresses, numbers and acronyms as they are, keep what the text says "
        "was considered or discussed, and say nothing passed, was approved or was rejected unless the text says so. "
        "Reply with the translation only."
    )
    messages = [{"role": "system", "content": system}, {"role": "user", "content": text}]
    reasons: list[str] = []
    box: str | None = None
    draft = ""
    for _ in range(2):
        res = pool.chat("translate", messages, max_tokens, box=box)
        if res["ok"]:
            draft = plain_text(res["text"])[:3000]
            reason = translation_reason(text, draft, lang, item)
            if not reason:
                return {"status": "ok", "text": draft, "node": res["node"]}
        else:
            reason = res["error"]
        reasons.append(f"{res['node'] or '-'}: {reason}")
        box = pool.other_box(res["node"]) if res["node"] not in ("", "unknown") else None
    return {"status": "held", "text": "", "draft": draft, "node": "", "held_reason": "; ".join(reasons)[:600]}


def audio_chunks(path: Path, seconds: int, workdir: Path) -> list[tuple[Path, float, float | None]]:
    """Cut audio into mono 16 kHz WAV chunks with ffmpeg; without ffmpeg send the file whole."""
    ffmpeg = shutil.which("ffmpeg")
    if not ffmpeg:
        if path.stat().st_size > MAX_AUDIO_BYTES:
            raise RuntimeError(f"{path.name} is over 10 MiB and ffmpeg is not installed to cut it")
        return [(path, 0.0, None)]
    stem = re.sub(r"[^A-Za-z0-9_-]+", "_", path.stem)[:40] or "audio"
    pattern = workdir / f"{stem}-%04d.wav"
    subprocess.run(
        [ffmpeg, "-hide_banner", "-loglevel", "error", "-y", "-i", str(path), "-ac", "1", "-ar", "16000",
         "-c:a", "pcm_s16le", "-f", "segment", "-segment_time", str(seconds), "-reset_timestamps", "1", str(pattern)],
        check=True,
    )
    chunks = []
    start = 0.0
    for f in sorted(workdir.glob(f"{stem}-*.wav")):
        with wave.open(str(f), "rb") as w:
            dur = w.getnframes() / float(w.getframerate() or 1)
        chunks.append((f, start, dur))
        start += dur
    return chunks


def clock(sec: float) -> str:
    sec = int(round(sec))
    h, rest = divmod(sec, 3600)
    m, s = divmod(rest, 60)
    return f"{h}:{m:02d}:{s:02d}" if h else f"{m:02d}:{s:02d}"


def run_audio(pool: Pool, files: list[str], args: argparse.Namespace) -> list[dict[str, Any]]:
    """A6: transcription in chunks, a digest per chunk, one synthesis per file."""
    out = []
    with tempfile.TemporaryDirectory(prefix="ct-civic-audio-") as td:
        for n, name in enumerate(files):
            path = Path(name).expanduser().resolve()
            work = Path(td) / f"f{n}"
            work.mkdir()
            chunks = audio_chunks(path, args.chunk_seconds, work)
            log(f"[audio] {path.name}: {len(chunks)} chunk(s)")
            texts = run_queue(chunks, lambda c: pool.transcribe(c[0], args.whisper_model), args.workers, "transcribe")
            segs = []
            for (cpath, start, dur), res in zip(chunks, texts):
                ok = isinstance(res, dict) and res.get("ok")
                segs.append(
                    {
                        "start_s": round(start, 1),
                        "end_s": round(start + dur, 1) if dur is not None else None,
                        "text": res.get("text", "") if ok else "",
                        "words": len(res.get("text", "").split()) if ok else None,
                        "node": res.get("node", "") if ok else "",
                        "latency_s": res.get("latency_s") if ok else None,
                        "error": "" if ok else (res.get("error") if isinstance(res, dict) else str(res)),
                    }
                )

            def digest(seg: dict[str, Any]) -> dict[str, Any]:
                if not seg["text"]:
                    return {}
                system = (
                    "CIVIC-BRIEF DIGEST. Summarize this part of a Vancouver City Council meeting transcript for "
                    'residents, using only the transcript. Reply with JSON only: {"title": "a few words", '
                    '"summary": "two or three sentences", "takeaway": "one sentence for residents"}.'
                )
                res = pool.chat("digest", [{"role": "system", "content": system}, {"role": "user", "content": seg["text"]}], args.max_tokens)
                p = parse_json_object(res["text"]) if res["ok"] else {}
                return {k: clean_text(str(p.get(k) or "")) for k in ("title", "summary", "takeaway")} | {"node": res.get("node", "")}

            for seg, dg in zip(segs, run_queue(segs, digest, args.workers, "digest")):
                seg["digest"] = dg if isinstance(dg, dict) else {}
            joined = "\n".join(
                f"[{clock(s['start_s'])}] {s['digest'].get('title', '')}: {s['digest'].get('summary', '')}" for s in segs if s.get("digest")
            )
            synth: dict[str, Any] = {}
            if joined:
                system = (
                    "CIVIC-BRIEF SYNTH. Write a brief of this council meeting from the segment digests, using only "
                    'them. Reply with JSON only: {"title": "a short title", "summary": "four or five sentences", '
                    '"points": ["up to six key points"]}.'
                )
                res = pool.chat("synth", [{"role": "system", "content": system}, {"role": "user", "content": joined}], max(args.max_tokens, 800))
                p = parse_json_object(res["text"]) if res["ok"] else {}
                synth = {
                    "title": clean_text(str(p.get("title") or "")),
                    "summary": clean_text(str(p.get("summary") or "")),
                    "points": [clean_text(str(x)) for x in (p.get("points") or []) if str(x).strip()][:6],
                    "node": res.get("node", ""),
                    "translations": {},
                }
            measured = [s["end_s"] - s["start_s"] for s in segs if s["end_s"] is not None]
            out.append(
                {
                    "file": path.name,
                    "seconds": round(sum(measured), 1) if len(measured) == len(segs) else None,
                    "segments": segs,
                    "synthesis": synth,
                }
            )
    return out


def credits_of(calls: list[dict[str, Any]]) -> list[dict[str, Any]]:
    ok = [c for c in calls if c["ok"]]
    by_box: dict[str, dict[str, Any]] = {}
    for c in ok:
        row = by_box.setdefault(
            c["node"],
            {"box": c["node"], "node_kind": c.get("node_kind", ""), "tasks": 0, "models": set(), "stages": set(), "tokens": None, "seconds": 0.0},
        )
        row["tasks"] += 1
        row["models"].add(c["model"])
        row["stages"].add(c["stage"])
        row["seconds"] += float(c["latency_s"])
        for k in ("prompt_tokens", "completion_tokens"):
            if isinstance(c.get(k), int):
                row["tokens"] = (row["tokens"] or 0) + c[k]
    out = []
    for row in by_box.values():
        out.append(
            {
                "box": row["box"],
                "node_kind": row["node_kind"],
                "tasks": row["tasks"],
                "share_pct": round(100.0 * row["tasks"] / max(1, len(ok)), 1),
                "models": sorted(row["models"]),
                "stages": [s for s, _ in STAGES if s in row["stages"]],
                "tokens": row["tokens"],
                "avg_s": round(row["seconds"] / max(1, row["tasks"]), 2),
            }
        )
    out.sort(key=lambda r: (-r["tasks"], r["box"]))
    return out


def stage_rows(calls: list[dict[str, Any]]) -> list[dict[str, Any]]:
    rows = []
    for stage, label in STAGES:
        cs = [c for c in calls if c["stage"] == stage]
        if not cs:
            continue
        ok = [c for c in cs if c["ok"]]
        toks = [c[k] for c in ok for k in ("prompt_tokens", "completion_tokens") if isinstance(c.get(k), int)]
        rows.append(
            {
                "stage": stage,
                "label": label,
                "completed": len(ok),
                "total": len(cs),
                "seconds": round(sum(float(c["latency_s"]) for c in ok), 2),
                "tokens": sum(toks) if toks else None,
                "boxes": sorted({c["node"] for c in ok}),
            }
        )
    return rows


def ai_figures(calls: list[dict[str, Any]], wall_s: float, items: list[dict[str, Any]]) -> dict[str, Any]:
    """The figures of the AI record, from the calls, the wall time and the items, the same way in a
    run and in a rebuild from its JSON. The calls in flight count every call, answered or
    rejected: their summed call time over the wall time. A call that failed before any answer has
    no measured time and counts 0 s; calls_untimed counts those. Summaries held after review
    (REVIEW_HELD) count apart from those code or a failed check held."""
    ok = [c for c in calls if c["ok"]]
    compute = sum(float(c["latency_s"]) for c in ok)
    compute_all = sum(float(c["latency_s"]) for c in calls)
    toks = [c[k] for c in ok for k in ("prompt_tokens", "completion_tokens") if isinstance(c.get(k), int)]
    summaries = [it["summary"] for it in items if it["summary"]]
    ran = [x for x in summaries if (x.get("verify") or {}).get("verdict") in ("pass", "fail") and x["status"] in ("ok", "held")]
    reviewed = [x for x in summaries if x["status"] == "held" and x.get("held_reason") == REVIEW_HELD]
    translations = [tr for it in items for tr in (it.get("translations") or {}).values()]
    return {
        "tasks_completed": len(ok),
        "tasks_failed": len(calls) - len(ok),
        "wall_s": wall_s,
        "compute_s": round(compute, 2),
        "compute_all_s": round(compute_all, 2),
        "calls_untimed": sum(1 for c in calls if not c["ok"] and not float(c["latency_s"])),
        "calls_in_flight": round(compute_all / wall_s, 2) if wall_s > 0 and calls else None,
        "tokens": sum(toks) if toks else None,
        "summaries_shown": sum(1 for x in summaries if x["status"] == "ok"),
        "summaries_checked_other_box": sum(1 for x in ran if x["verify"].get("cross_box")),
        "summaries_checked_same_box": sum(1 for x in ran if not x["verify"].get("cross_box")),
        "summaries_held": sum(1 for x in summaries if x["status"] == "held") - len(reviewed),
        "summaries_held_after_review": len(reviewed),
        "summaries_failed": sum(1 for x in summaries if x["status"] == "error"),
        "translations_held_after_review": sum(1 for tr in translations if (tr.get("review") or {}).get("status_before") == "ok"),
        "credits": credits_of(calls),
        "stages": stage_rows(calls),
    }


# ---------------------------------------------------------------------------------------------
# The page: self-contained HTML with no script.
# ---------------------------------------------------------------------------------------------

CSS = """
*{box-sizing:border-box}
body{margin:0;padding:14px;background:#008080;color:#111;font:13px/1.45 Tahoma,Verdana,Arial,sans-serif}
.wrap{max-width:1140px;margin:0 auto}
.win{background:#c0c0c0;border:2px solid #fff;border-right-color:#404040;border-bottom-color:#404040;box-shadow:2px 2px 0 #000;margin-bottom:14px}
.titlebar{background:linear-gradient(90deg,#000080,#1084d0);color:#fff;padding:6px 10px;display:flex;justify-content:space-between;gap:10px;flex-wrap:wrap;font-weight:700}
.title-sub{font-weight:400;font-size:12px}
.win-body{padding:12px}
.notice{background:#ffffe1;border:2px solid #808000;padding:10px 12px;margin-bottom:12px;font-size:12.5px}
.notice p{margin:4px 0}
.kpi-grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:8px;margin:10px 0}
.kpi{background:#fff;border:2px solid #808080;border-right-color:#fff;border-bottom-color:#fff;padding:8px 10px}
.kpi-val{font-size:20px;font-weight:700;color:#000080}
.kpi-lbl{font-size:11px;color:#444}
.credit-grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(240px,1fr));gap:8px}
.credit-card{background:#f4f4f4;border:2px solid #fff;border-right-color:#808080;border-bottom-color:#808080;padding:8px}
.credit-head{display:flex;justify-content:space-between;font-weight:700}
.credit-head a{color:#000080}
.credit-meta{font-size:11.5px;color:#333}
h3{margin:10px 0 6px;font-size:13.5px;color:#000080}
table{width:100%;border-collapse:collapse;font-size:12px;background:#fff}
th,td{border:1px solid #bdbdbd;padding:4px 6px;text-align:left;vertical-align:top}
th{background:#dfdfdf}
.nowrap{white-space:nowrap}
.panel{background:#fff;border:2px solid #808080;border-right-color:#fff;border-bottom-color:#fff;padding:10px;margin-bottom:10px}
.two-col{display:grid;grid-template-columns:1fr 1fr;gap:12px}
@media(max-width:780px){.two-col{grid-template-columns:1fr}}
.outcome{font-weight:700}
.several{color:#6d4c00}
.rollcalls{margin:4px 0;font-size:11.5px}
.rollcalls td{padding:2px 5px}
.summary{margin:3px 0;color:#333}
.summary[data-status="held"]{color:#8e0000;font-style:italic}
.held{display:inline-block;font-size:11px;background:#ffe0b2;border:1px solid #ef6c00;padding:0 5px;font-weight:700}
.reading-text{font-size:11.5px;margin:2px 0}
.checked{display:inline-block;font-size:11px;background:#e1f5fe;border:1px solid #0277bd;padding:0 5px}
.cat-pill{display:inline-block;font-size:11px;background:#eef2f7;border:1px solid #a0b0c0;padding:1px 5px}
.card{background:#fff;border:2px solid #808080;border-right-color:#fff;border-bottom-color:#fff;margin-bottom:10px;padding:8px 10px}
.card h4{margin:2px 0 4px;font-size:13.5px}
.card-meta{font-size:11.5px;color:#444}
details{margin:4px 0}
details summary{cursor:pointer;font-weight:700;color:#000080}
.lang{background:#f7f9fc;border:1px solid #bbb;padding:5px 7px;margin:4px 0}
.script{white-space:pre-wrap;background:#fff;border:1px solid #bbb;padding:8px}
.footer{color:#fff;font-size:11.5px;text-align:center;padding:6px}
a{color:#000080}
"""


def esc(s: Any) -> str:
    return html_lib.escape("" if s is None else str(s), quote=True)


def num(n: Any) -> str:
    return "-" if n is None else f"{n:,}" if isinstance(n, int) else esc(n)


def kpi(figure: str, value: Any, label: str) -> str:
    return f'<div class="kpi" data-figure="{esc(figure)}"><div class="kpi-val">{num(value)}</div><div class="kpi-lbl">{esc(label)}</div></div>'


def counted(n: int, one: str, many: str) -> str:
    return f"{num(n)} {one if n == 1 else many}"


def flight_label(ai: dict[str, Any]) -> str:
    """The label of the average calls in flight: what it counts and its formula."""
    calls = ai.get("calls") or []
    label = (
        f"Average calls in flight over all {counted(len(calls), 'call', 'calls')}, answered and rejected "
        f"(summed call time {ai['compute_all_s']:.1f} s / wall time {ai['wall_s']:.1f} s)"
    )
    untimed = ai.get("calls_untimed") or 0
    if untimed:
        label += f"; the {counted(untimed, 'call that got no answer counts', 'calls that got no answer count')} 0 s"
    return label


def review_sentence(ai: dict[str, Any]) -> str:
    """The notice's sentences on the holds after review, or "" when the review held nothing."""
    n, m = ai.get("summaries_held_after_review") or 0, ai.get("translations_held_after_review") or 0
    if not (n or m):
        return ""
    held = " and ".join(counted(k, one, many) for k, one, many in ((n, "summary", "summaries"), (m, "translation", "translations")) if k)
    # The review read the summaries against the City's records and the translations for their
    # language too, so this sentence names the review alone; REVIEW_HELD marks a held summary.
    out = f" After review, {held} {'was' if n + m == 1 else 'were'} held."
    if n:
        out += f" A summary held after review shows a neutral line marked &quot;{esc(REVIEW_HELD)}&quot;"
        out += ", and stays held in every language." if ai.get("languages") else "."
    if m:
        out += " A translation held after review is left off."
    return out


def rollcall_table(item: dict[str, Any]) -> str:
    rows = []
    for v in item["votes"]:
        others = ", ".join(f"{k} {n}" for k, n in v["counts"].items() if n and k not in ("In Favour", "In Opposition")) or "-"
        when = v["local_time"] or "-"
        if v["local_date"] and v["local_date"] != item["date"]:
            when = f"{v['local_date']} {when}"
        positions = "; ".join(f"{esc(p['member'])}: {esc(p['vote'])}" for p in v["positions"] if p["member"]) or "-"
        role = v.get("role") or {}
        what = ": ".join(x for x in (role.get("role"), role.get("what")) if x) or "-"
        rows.append(
            f'<tr class="rollcall" data-vote="{esc(v["vote_number"])}"><td class="nowrap">Vote {esc(v["vote_number"])}</td>'
            f'<td class="role">{esc(what)}</td>'
            f'<td class="nowrap">{esc(when)}</td><td class="decision">{esc(v["decision"])}</td><td class="tally">{esc(v["tally"])}</td>'
            f"<td>{esc(others)}</td><td><details><summary>Members</summary>{positions}</details></td></tr>"
        )
    return (
        f'<table class="rollcalls"><tr><th>Roll call</th><th>What it was, per the minutes</th><th>Time ({esc(TZ_LABEL)})</th><th>Decision</th>'
        f"<th>For-against</th><th>Other</th><th>How each member voted</th></tr>{''.join(rows)}</table>"
    )


def outcome_cell(item: dict[str, Any]) -> str:
    if read_from_minutes(item):
        cls = "outcome minutes"
    else:
        cls = "outcome several" if no_single_outcome(item) else "outcome"
    span = f'<span class="outcome" data-item="{esc(item["id"])}">{esc(item["outcome"])}</span>'
    reading = ""
    r = item.get("minutes_reading") or {}
    if r.get("outcome_text") or r.get("page_url"):
        source = f'<a class="reading" href="{esc(r["page_url"])}">per the minutes</a>' if r.get("page_url") else "per the minutes"
        text = f"{esc(r['outcome_text'])} " if r.get("outcome_text") else ""
        reading = f'<div class="reading-text">{text}({source})</div>'
    if item["minutes_url"]:
        link = f'<a class="minutes" href="{esc(item["minutes_url"])}">Minutes</a>'
    else:
        link = f'<a class="minutes" href="{esc(item["records_url"])}">Meeting records on the open data portal</a>'
    sibling = ""
    if item.get("same_heading_as"):
        refs = ", ".join(f'<a href="#item-{esc(i)}">item {esc(i)}</a>' for i in item["same_heading_as"])
        sibling = f'<div class="card-meta">The City also files this motion as {refs}.</div>'
    return f'<div class="{cls}">{span}</div>{reading}<div>{link}</div>{sibling}'


def summary_block(item: dict[str, Any]) -> str:
    s = item["summary"]
    if not s:
        return f'<div class="summary" data-item="{esc(item["id"])}" data-status="none">-</div>'
    status = "held" if s["status"] == "held" else ("ok" if s["status"] == "ok" else "none")
    text = s["text"] if s["status"] in ("ok", "held") else "-"
    mark = ""
    if s["status"] == "held":
        # A hold after review prints its fixed line; the hold's own reason stays in the JSON.
        line = REVIEW_HELD if s["held_reason"] == REVIEW_HELD else f"Held for review: {s['held_reason']}"
        mark = f' <span class="held">{esc(line)}</span>'
    elif s["status"] == "ok" and (s.get("verify") or {}).get("verdict") == "pass":
        v = s["verify"]
        where = esc(v["node"]) if v.get("cross_box") else f"the same box ({esc(v.get('node') or '-')})"
        mark = f' <span class="checked">Checked on {where}</span>'
    # A dash, where the check did not run, credits no box with a summary.
    shows = s["status"] in ("ok", "held") and s.get("node")
    who = f" <span class=\"card-meta\">Summary by {esc(s['node'])}</span>" if shows else ""
    return f'<div class="summary" data-item="{esc(item["id"])}" data-status="{status}">{esc(text)}</div>{mark}{who}'


def translations_block(trs: dict[str, dict[str, Any]]) -> str:
    """The translations the page shows, under a label that counts them. When the English text is
    held, every language is held with it, and one line says so. A translation that failed its
    check twice, did not come back or was held after review stays off the page."""
    parts = []
    source_held = False
    for lang, tr in trs.items():
        if tr["status"] == "ok":
            name = LANGUAGE_NAMES.get(lang, lang)
            direction = ' dir="rtl"' if lang in RTL_LANGUAGES else ""
            body = f'<div lang="{esc(lang)}"{direction}>{esc(tr["text"])}</div><div class="card-meta">Box: {esc(tr.get("node"))}</div>'
            parts.append(f'<div class="lang"><strong>{esc(name)}</strong>{body}</div>')
        elif tr["status"] == "held" and tr.get("held_reason") == SOURCE_HELD:
            source_held = True
    if parts:
        return f"<details><summary>Translations ({len(parts)})</summary>{''.join(parts)}</details>"
    if source_held:
        return '<div class="card-meta"><span class="held">Translations held for review in every language</span></div>'
    return ""


def render_page(report: dict[str, Any], cards: list[dict[str, Any]], site: str, with_positions: bool = True) -> str:
    s = report["summary"]
    items = report["items"]
    ai = report.get("ai")
    period = f"{s['first_vote_date'] or '-'} to {s['last_vote_date'] or '-'}"
    out: list[str] = []
    w = out.append
    w('<!doctype html>\n<html lang="en-CA">\n<head>\n<meta charset="utf-8">\n<meta name="viewport" content="width=device-width,initial-scale=1">\n')
    w(f"<title>CivicBrief: Vancouver City Council votes, {esc(period)}</title>\n<style>{CSS}</style>\n</head>\n<body>\n<div class=\"wrap\">\n")

    w('<section class="win"><div class="titlebar"><span>CivicBrief: Vancouver City Council votes</span>')
    w(f'<span class="title-sub">{esc(period)} &middot; from the City of Vancouver Open Data Portal</span></div><div class="win-body">')
    w('<div class="notice">')
    w(
        f"<p><strong>How to read this page.</strong> Every vote, tally, date and member position comes from the City of Vancouver's "
        f'<a href="{esc(DATASET_URL)}">council voting records</a> ({num(s["individual_votes"])} records), counted in code. '
        "A value the data lacks shows a dash."
        + (" Member names and titles are as the City's data gives them, which can list two members titled Mayor in one roll call." if s.get("members_in_data") else "")
        + "</p>"
    )
    w(
        "<p>An item with one vote shows that vote's decision and tally, in favour and against. An item with several votes shows "
        "every roll call under it, with its number, time, decision and tally. The City's data does not mark which vote is the main motion. "
        "Where a reading of the minutes names the vote that decided the item, the item shows that vote's decision and tally, what each "
        "vote was, and a link to the page of the minutes; a carried referral leaves the proposal undecided. "
        f"Otherwise its outcome reads &quot;{esc(SEVERAL)}&quot;. "
        "Each item links the meeting's minutes where they are known, and the meeting's records on the open data portal otherwise. "
        f'The minutes of every meeting are on the City\'s council site, <a href="{esc(MINUTES_SITE)}">council.vancouver.ca</a>.</p>'
    )
    w(
        "<p>The decision of each roll call is the City's record. Some votes need more than a simple majority, and the tally "
        "counts only the members in favour and in opposition, so a decision can differ from what its tally suggests.</p>"
    )
    if s.get("items_same_heading"):
        w(
            f"<p>{num(s['items_same_heading'])} items share a heading with another item of the same meeting, apart from spelling or capitals. "
            f"Each of them reads &quot;{esc(SEVERAL)}&quot; and links the other, since the data does not say which roll call decided the motion.</p>"
        )
    if ai:
        checked = ai.get("summaries_checked_other_box", 0) + ai.get("summaries_checked_same_box", 0)
        check_line = ""
        if checked:
            check_line = (
                f" A second call checked {num(checked)} summaries against the facts computed from the City's data: "
                f"{num(ai['summaries_checked_other_box'])} on a box other than the one that wrote them and "
                f"{num(ai['summaries_checked_same_box'])} on the same box. Code or a failed check held {num(ai['summaries_held'])} summaries for review."
            )
        translated = bool(ai.get("languages"))
        written = "Summaries, categories and translations were" if translated else "Summaries and categories were"
        w(
            f"<p>{written} written by language models on volunteer community boxes. "
            "A summary describes what was on the agenda and states no outcome or tally: the outcome beside it is the one counted "
            "from the City's data or read from the minutes. Code reads each summary, and holds for review one that states an outcome, "
            "a paraphrase of one, a tally, or a number or name its heading lacks; a neutral line stands in its place."
            + check_line
            + (" A held summary stays held in every language, and a translation that fails its check is left off." if translated else "")
            + review_sentence(ai)
            + "</p>"
        )
    else:
        w("<p>AI stages were off for this build: the page holds the ledger alone.</p>")
    w("<p>The meeting minutes are the official record of council votes. ")
    w(f'{esc(ATTRIBUTION)} (<a href="{esc(LICENCE_URL)}">licence</a>)</p></div>')

    w('<div class="kpi-grid">')
    w(kpi("meetings", s["meetings"], "Meetings"))
    w(kpi("votes", s["votes"], "Roll-call votes"))
    w(kpi("individual_votes", s["individual_votes"], "Individual votes"))
    w(kpi("items", s["items"], "Agenda items"))
    w(kpi("items_several_votes", s["items_several_votes"], "Items with several votes"))
    if ai:
        w(kpi("ai_tasks", ai["tasks_completed"], "AI tasks completed"))
        w(kpi("boxes", len(ai["credits"]), "Community boxes"))
        if ai.get("summaries_checked_other_box", 0) + ai.get("summaries_checked_same_box", 0):
            w(kpi("checked", ai["summaries_checked_other_box"], "Summaries checked on another box"))
            if ai["summaries_checked_same_box"]:
                w(kpi("checked_same_box", ai["summaries_checked_same_box"], "Summaries checked on the box that wrote them"))
        w(kpi("held", ai["summaries_held"], "Summaries held for review"))
        if ai.get("summaries_held_after_review"):
            w(kpi("held_after_review", ai["summaries_held_after_review"], f"Summaries {REVIEW_HELD[0].lower()}{REVIEW_HELD[1:]}"))
        w(kpi("tokens", ai["tokens"], "Tokens the engines reported on answered calls"))
        flight = f"{ai['calls_in_flight']:.2f}" if ai["calls_in_flight"] is not None else None
        w(kpi("calls_in_flight", flight, flight_label(ai)))
    w("</div></div></section>")

    if ai:
        w('<section class="win"><div class="titlebar"><span>Community Compute Credits</span>')
        w(f'<span class="title-sub">{len(ai["credits"])} boxes, credited from X-CT-Box and the response attribution</span></div><div class="win-body"><div class="credit-grid">')
        for c in ai["credits"]:
            w(
                f'<div class="credit-card" data-box="{esc(c["box"])}"><div class="credit-head"><a href="{esc(site)}/hero/{esc(c["box"])}">{esc(c["box"])}</a>'
                f'<span>{c["tasks"]} tasks ({c["share_pct"]:.1f}%)</span></div><div class="credit-meta">{esc(", ".join(c["models"]))} &middot; '
                f'{esc("+".join(c["stages"]))} &middot; {num(c["tokens"])} tokens &middot; avg {c["avg_s"]:.2f} s per answered call</div></div>'
            )
        w(
            "</div><h3>Stages, as measured</h3><table><tr><th>Stage</th><th>Calls answered / made</th>"
            "<th>Call time on answered calls (s)</th><th>Tokens on answered calls</th><th>Boxes</th></tr>"
        )
        for r in ai["stages"]:
            w(
                f"<tr><td>{esc(r['label'])}</td><td>{r['completed']} / {r['total']}</td><td>{r['seconds']:.1f}</td>"
                f"<td>{num(r['tokens'])}</td><td>{esc(', '.join(r['boxes']) or '-')}</td></tr>"
            )
        w("</table></div></section>")

    for a in report.get("audio") or []:
        syn = a.get("synthesis") or {}
        w(f'<section class="win"><div class="titlebar"><span>Meeting audio: {esc(a["file"])}</span>')
        length = clock(a["seconds"]) if a.get("seconds") is not None else "-"
        w(f'<span class="title-sub">{esc(length)} &middot; {len(a["segments"])} chunks transcribed</span></div><div class="win-body">')
        if syn:
            w(f'<div class="panel"><h3>{esc(syn.get("title") or "-")}</h3><p>{esc(syn.get("summary") or "-")}</p>')
            if syn.get("points"):
                w("<ul>" + "".join(f"<li>{esc(p)}</li>" for p in syn["points"]) + "</ul>")
            w(f'<div class="card-meta">Synthesis by {esc(syn.get("node") or "-")}</div>{translations_block(syn.get("translations") or {})}</div>')
        for seg in a["segments"]:
            dg = seg.get("digest") or {}
            end = clock(seg["end_s"]) if seg.get("end_s") is not None else "-"
            w(
                f'<div class="panel"><strong>{esc(clock(seg["start_s"]))} to {esc(end)}</strong> {esc(dg.get("title") or "")}'
                f'<div class="card-meta">Transcript: {esc(seg.get("node") or "-")} &middot; Digest: {esc(dg.get("node") or "-")}</div>'
                f'<p>{esc(dg.get("summary") or "-")}</p><p><em>{esc(dg.get("takeaway") or "")}</em></p>'
                f'<details><summary>Transcript ({num(seg.get("words"))} words)</summary>{esc(seg.get("text") or "-")}</details></div>'
            )
        w("</div></section>")

    script = report.get("script")
    if script and script["status"] == "ok":  # a held script, or one that did not come back, stays off the page
        w('<section class="win"><div class="titlebar"><span>Year-in-review script</span>')
        w(f'<span class="title-sub">Script box: {esc(script.get("node") or "-")}</span></div><div class="win-body">')
        w(f'<div class="script">{esc(script["text"])}</div>')
        w(translations_block(script.get("translations") or {}))
        w("</div></section>")

    w('<section class="win"><div class="titlebar"><span>At a glance</span>')
    w(f'<span class="title-sub">{num(s["meetings"])} meetings &middot; {num(s["votes"])} roll calls &middot; {num(s["individual_votes"])} individual votes</span></div><div class="win-body"><div class="two-col">')
    w('<div class="panel"><h3>Roll calls by decision</h3><table><tr><th>Decision</th><th>Roll calls</th></tr>')
    for d, n in s["decisions"].items():
        w(f"<tr><td>{esc(d or '-')}</td><td>{n:,}</td></tr>")
    w("</table>")
    if ai:
        cats = collections.Counter((it["summary"] or {}).get("category") or "-" for it in items)
        w('<h3>Items by category (model-assigned)</h3><table><tr><th>Category</th><th>Items</th></tr>')
        for name, n in cats.most_common():
            w(f"<tr><td>{esc(name)}</td><td>{n:,}</td></tr>")
        w("</table>")
    w('</div><div class="panel"><h3>How each member voted, by roll call</h3>')
    if report["members"]:
        w("<table><tr><th>Member</th><th>Roll calls</th><th>In Favour</th><th>In Opposition</th><th>Absent</th><th>Abstain</th><th>Other</th></tr>")
        for m in report["members"]:
            other = m["votes"] - sum(m[k] for k in VOTE_ORDER)
            w(
                f"<tr><td>{esc(m['member'])}</td><td>{m['votes']:,}</td><td>{m['In Favour']:,}</td><td>{m['In Opposition']:,}</td>"
                f"<td>{m['Absent']:,}</td><td>{m['Abstain']:,}</td><td>{other:,}</td></tr>"
            )
        w("</table>")
        w('<p class="card-meta">Other counts the City\'s other values, such as Declared Conflict, Ineligible and No Vote.</p>')
    else:
        w("<p>-</p><p class=\"card-meta\">The export holds no council_member field.</p>")
    w("</div></div></div></section>")

    if cards:
        w('<section class="win"><div class="titlebar"><span>Most contested items</span>')
        w(
            f'<span class="title-sub">The {len(cards)} items with the most votes in opposition on any one roll call, newest first among ties</span>'
            '</div><div class="win-body">'
        )
        for n, it in enumerate(cards, 1):
            cat = (it["summary"] or {}).get("category") or "-"
            w(
                f'<article class="card" id="card-{esc(it["id"])}"><div class="card-meta">#{n:02d} &middot; {esc(it["date"])} &middot; '
                f'{esc(it["meeting_type"] or "-")} &middot; <span class="cat-pill">{esc(cat)}</span></div><h4>{esc(it["heading"])}</h4>'
            )
            w(outcome_cell(it))
            w(summary_block(it))
            w(rollcall_table(it))
            for v in it["votes"]:
                opposed = [p["member"] or "-" for p in v["positions"] if p["vote"] == "In Opposition"]
                if opposed:
                    w(f'<div class="card-meta">Vote {esc(v["vote_number"])}, in opposition ({len(opposed)}): {esc(", ".join(opposed))}</div>')
            w(translations_block(it.get("translations") or {}))
            w("</article>")
        w("</div></section>")

    w('<section class="win"><div class="titlebar"><span>Every item, every roll call</span>')
    w(f'<span class="title-sub">{num(s["items"])} items from {num(s["meetings"])} meetings, newest first</span></div><div class="win-body">')
    by_month: dict[str, list[dict[str, Any]]] = collections.OrderedDict()
    for it in items:
        by_month.setdefault(it["date"][:7] or "-", []).append(it)
    for month, its in by_month.items():
        several = sum(1 for it in its if it["several_votes"])
        noun = "item" if len(its) == 1 else "items"
        w(f"<details><summary>{esc(month)} &middot; {len(its)} {noun} ({several} with several votes)</summary>")
        w('<table class="ledger"><thead><tr><th>Date</th><th>Item and summary</th><th>Category</th><th>Outcome</th></tr></thead>')
        for it in its:
            cat = (it["summary"] or {}).get("category") or "-"
            votes_html = rollcall_table(it) if with_positions else re.sub(r"<td><details>.*?</details></td>", "<td>-</td>", rollcall_table(it))
            w(
                f'<tbody class="item" id="item-{esc(it["id"])}"><tr><td class="nowrap">{esc(it["date"])}</td>'
                f'<td><strong>{esc(it["heading"])}</strong>{summary_block(it)}</td><td><span class="cat-pill">{esc(cat)}</span></td>'
                f'<td>{outcome_cell(it)}</td></tr><tr><td></td><td colspan="3">{votes_html}</td></tr></tbody>'
            )
        w("</table></details>")
    w("</div></section>")

    w(
        f'<div class="footer">CivicBrief &middot; generated {esc(report["generated_utc"])} with examples/civic-brief.py on CommunityTokens.org &middot; '
        f"{esc(ATTRIBUTION)}</div>\n</div>\n</body>\n</html>"
    )
    return "".join(out)


# ---------------------------------------------------------------------------------------------
# Main.
# ---------------------------------------------------------------------------------------------


def pick_cards(items: list[dict[str, Any]], top: int) -> list[dict[str, Any]]:
    ranked = sorted(items, key=lambda it: it["date"], reverse=True)
    ranked.sort(key=lambda it: -it["max_opposed"])
    return ranked[: max(0, top)]


def card_summary(s: dict[str, Any], items: list[dict[str, Any]]) -> str:
    """The line the showcase list prints under the card. It says "link the minutes" only for the
    items a curator gave minutes; the others link the meeting's records."""
    several = [it for it in items if it["several_votes"]]
    mapped = sum(1 for it in several if it["minutes_url"])
    head = f"{s['votes']} roll calls under {s['items']} agenda items from the City's open data; "
    n = len(several)
    if n == 0:
        return head + "each item had one roll call."
    if mapped == n:
        return head + f"{n} items with several votes show every roll call and link the minutes."
    if mapped == 0:
        return head + f"{n} items with several votes show every roll call and link the meeting's records."
    return head + f"{n} items with several votes show every roll call; {mapped} link the minutes and {n - mapped} the meeting's records."


def publish(url: str, key: str, payload: dict[str, Any]) -> dict[str, Any]:
    req = urllib.request.Request(
        url,
        data=json.dumps(payload).encode("utf-8"),
        headers={"Authorization": f"Bearer {key}", "Content-Type": "application/json", "User-Agent": "ct-civic-brief/1.0"},
        method="POST",
    )
    try:
        with urllib.request.urlopen(req, timeout=120, context=SSL_CTX) as resp:
            return json.loads(resp.read().decode("utf-8") or "{}")
    except urllib.error.HTTPError as e:
        raise SystemExit(f"publish failed: HTTP {e.code}: {e.read().decode('utf-8', errors='replace')[:300]}") from e


def write_and_publish(report: dict[str, Any], cards: list[dict[str, Any]], args: argparse.Namespace, key: str) -> int:
    """Write civic-brief.json, civic-brief.html and showcase_payload.json to --out, the same way for
    a run and a rebuild, and send the payload to the showcase with --publish."""
    s = report["summary"]
    items = report["items"]
    site = "{0.scheme}://{0.netloc}".format(urllib.parse.urlsplit(args.showcase_url))
    page = render_page(report, cards, site)
    if len(page.encode("utf-8")) > MAX_SHOWCASE_HTML:
        log("[page] over the showcase limit: the full ledger drops member positions (the cards and the JSON keep them)")
        page = render_page(report, cards, site, with_positions=False)
    out_dir = Path(args.out).expanduser().resolve()
    out_dir.mkdir(parents=True, exist_ok=True)
    (out_dir / "civic-brief.json").write_text(json.dumps(report, indent=1, ensure_ascii=False) + "\n", encoding="utf-8")
    (out_dir / "civic-brief.html").write_text(page, encoding="utf-8")

    credits = (report.get("ai") or {}).get("credits") or []
    payload = {
        "slug": args.slug,
        "title": f"CivicBrief: Vancouver council votes {s['first_vote_date']} to {s['last_vote_date']}"[:80],
        "summary": card_summary(s, items)[:200],
        "nodes": [{"box": c["box"], "model": ", ".join(c["models"])[:64], "role": f"{c['tasks']} tasks"[:24]} for c in credits if c["box"] != "unknown"][:24],
        "item_count": s["items"],
        "html": page,
    }
    (out_dir / "showcase_payload.json").write_text(json.dumps(payload, ensure_ascii=False), encoding="utf-8")
    size = len(page.encode("utf-8"))
    log(f"[done] {out_dir / 'civic-brief.html'} ({size / 1024:.0f} KiB), {out_dir / 'civic-brief.json'}")
    ai = report.get("ai") or {}
    if ai:
        flight = f"{ai['calls_in_flight']:.2f}" if ai["calls_in_flight"] is not None else "-"
        log(
            f"[pool] {ai['tasks_completed']} tasks in {ai['wall_s']:.1f} s wall, {ai['compute_all_s']:.1f} s summed call time over all "
            f"{len(ai.get('calls') or [])} calls ({flight} calls in flight on average); {ai['summaries_held']} summaries held by code or a "
            f"check, {ai.get('summaries_held_after_review', 0)} after review"
        )
        if ai.get("stateful_boxes"):
            warn(f"[pool] boxes that keep one conversation across requests, whose answers were dropped: {', '.join(ai['stateful_boxes'])}")
        for c in credits:
            log(f"  - {c['box']}: {c['tasks']} tasks ({c['share_pct']}%), {num(c['tokens'])} tokens, avg {c['avg_s']:.2f} s per answered call")
    if args.publish:
        if size > MAX_SHOWCASE_HTML:
            warn("the page is over its 4 MiB budget; it was not published")
            return 1
        lost, asked = ai.get("summaries_failed", 0), ai.get("summaries_asked", 0)
        if asked and lost / asked > MAX_FAILED_SHARE and not args.publish_partial:
            warn(
                f"{lost} of {asked} summaries failed, over one in {round(1 / MAX_FAILED_SHARE)}; the page was not published. "
                "Rerun later, or pass --publish-partial to publish it with those summaries missing."
            )
            return 1
        res = publish(args.showcase_url, key, payload)
        log(f"[publish] {res.get('id', args.slug)}: {res.get('preview_url', '')}")
    return 0


# The fields of an item that the ledger gives, which a rebuild computes again from the vote data.
LEDGER_FIELDS = (
    "id", "meeting_id", "meeting_type", "date", "dates", "heading", "heading_raw", "several_votes", "outcome", "minutes_url",
    "records_url", "max_opposed", "same_heading_as", "minutes_reading", "votes",
)  # fmt: skip


def ledger_problems(report: dict[str, Any], args: argparse.Namespace) -> list[str]:
    """Where a saved JSON's ledger differs from the one its own vote data gives: the rows come
    back from each item's votes and positions, and the ledger is built again with the minutes the
    JSON holds, or with --minutes and --minutes-map when given. Empty when they agree."""
    items = report["items"]
    rows = []
    try:
        for it in items:
            for v in it["votes"]:
                for p in v["positions"]:
                    rows.append(
                        {
                            "meeting_id": it["meeting_id"],
                            "vote_number": v["vote_number"],
                            "agenda_description": it["heading_raw"],
                            "vote_date": v["vote_date"],
                            "vote_start_date_time": v["start"],
                            "vote": p["vote"],
                            "decision": v["decision"],
                            "vote_detail_id": p["vote_detail_id"],
                            "council_member": p["member"],
                            "meeting_type": it["meeting_type"],
                        }
                    )
    except (KeyError, TypeError) as err:
        return [f"the saved items lack their vote data ({type(err).__name__}: {err})"]
    if args.minutes or args.minutes_map:
        meetings, readings = load_minutes(args.minutes)
        minutes_map = {**load_minutes_map(args.minutes_map), **meetings}
    else:
        minutes_map = {str(it["meeting_id"]): it["minutes_url"] for it in items if it.get("minutes_url")}
        readings = {it["id"]: it["minutes_reading"] for it in items if it.get("minutes_reading")}
    ledger = build_ledger(rows, minutes_map)
    apply_readings(ledger["items"], readings)
    out = []
    if ledger["summary"] != report["summary"]:
        out.append("the headline counts differ from the ones the vote data gives")
    if ledger["members"] != report.get("members"):
        out.append("the members table differs from the one the vote data gives")
    if [it["id"] for it in ledger["items"]] != [it.get("id") for it in items]:
        out.append("the items differ in number or order from the ones the vote data gives")
        return out
    for got, saved in zip(ledger["items"], items):
        fields = [f for f in LEDGER_FIELDS if got.get(f) != saved.get(f)]
        if fields:
            out.append(f"item {saved['id']}: {', '.join(fields)} differ from what the vote data gives")
    return out


def read_holds(path: str) -> list[dict[str, str]] | None:
    """load_holds, with its error printed: None for a hold file of another shape. A run reads its
    hold file before it reads or fetches anything else, so a wrong file stops it first."""
    try:
        return load_holds(path)
    except ValueError as err:
        warn(str(err))
        return None


def render_json(args: argparse.Namespace, key: str, holds: list[dict[str, str]]) -> int:
    """--render-json: rebuild the page, the JSON and the showcase payload from a saved
    civic-brief.json, with no call to the gateway or any model. The ledger is computed again from
    the saved vote data and must equal the saved one. The cards are the saved ones (a JSON from
    before they were saved: the --top items with the most votes in opposition). The holds of
    --hold apply, the AI record's figures are computed again from its calls, and the JSON records
    the rebuild under "renders": this file's SHA-256, and the names and SHA-256 of the JSON and of
    the hold file. A rebuild of an unchanged JSON gives the same page and payload byte for byte."""
    path = Path(args.render_json).expanduser()
    try:
        raw = path.read_bytes()
        report = json.loads(raw.decode("utf-8"))
    except (OSError, UnicodeDecodeError, json.JSONDecodeError) as err:
        warn(f"--render-json: {err}")
        return 2
    if not isinstance(report, dict) or not isinstance(report.get("items"), list) or not isinstance(report.get("summary"), dict):
        warn(f"--render-json: {path.name} is no civic-brief.json: it lacks its items or its summary")
        return 2
    problems = ledger_problems(report, args)
    items = report["items"]
    by_id = {it["id"]: it for it in items}
    saved_cards = report.get("cards")
    if isinstance(saved_cards, list):
        problems += [f"card {i} is none of the items" for i in saved_cards if i not in by_id]
    if problems:
        for p in problems[:20]:
            warn(f"--render-json: {p}")
        return 2
    cards = [by_id[i] for i in saved_cards] if isinstance(saved_cards, list) else pick_cards(items, args.top)
    ai = report.get("ai")
    langs = list((ai or {}).get("languages") or [])
    problems = hold_problems(holds, items, cards, langs, rendered=True)
    if problems:
        for p in problems:
            warn(p)
        return 2
    apply_holds(items, holds)
    if ai:
        ai.update(ai_figures(ai.get("calls") or [], float(ai.get("wall_s") or 0), items))
        report["credits"] = ai["credits"]
    report["cards"] = [it["id"] for it in cards]
    hold_file = Path(args.hold).expanduser() if args.hold else None
    report.setdefault("renders", []).append(
        {
            "generator": {"file": "examples/civic-brief.py", "sha256": hashlib.sha256(Path(__file__).read_bytes()).hexdigest()},
            "from": {"file": path.name, "sha256": hashlib.sha256(raw).hexdigest()},
            "holds": {"file": hold_file.name, "sha256": hashlib.sha256(hold_file.read_bytes()).hexdigest()} if hold_file else None,
        }
    )
    log(f"[render] {path.name}: {len(items)} items, {len(cards)} cards, {len(holds)} holds; no call to the gateway or any model")
    return write_and_publish(report, cards, args, key)


def main() -> int:
    ap = argparse.ArgumentParser(description="Vancouver City Council brief from the City's open data, with AI stages on CommunityTokens.org.")
    src = ap.add_argument_group("data")
    src.add_argument("--city-json", default="", help="Saved export of the council-voting-records dataset (a JSON array of rows)")
    src.add_argument("--from", dest="date_from", default="", help="First vote date, YYYY-MM-DD, to fetch the export from opendata.vancouver.ca")
    src.add_argument("--to", dest="date_to", default="", help="Last vote date, YYYY-MM-DD")
    src.add_argument("--minutes-map", default="", help="JSON object of meeting_id to a minutes URL, filled by a curator")
    src.add_argument(
        "--minutes", default="", help="Readings of the minutes: a JSON object of meetings (meeting_id to minutes URL) and items (see the docstring)"
    )
    src.add_argument(
        "--render-json",
        default="",
        metavar="FILE",
        help="Rebuild the page, the JSON and the payload from a saved civic-brief.json, with no call to the gateway or any model",
    )
    ap.add_argument("--out", required=True, help="Output folder for civic-brief.html, civic-brief.json and showcase_payload.json")
    ap.add_argument("--no-ai", action="store_true", help="Build the ledger alone, with no call to the pool")
    ap.add_argument(
        "--hold",
        default="",
        metavar="FILE",
        help="Holds after review: a JSON list of {item, what (summary or translation), lang, reason}; with a run or --render-json",
    )
    pool_args = ap.add_argument_group("pool")
    pool_args.add_argument("--base-url", default=DEFAULT_BASE_URL, help=f"OpenAI-compatible base URL (default {DEFAULT_BASE_URL})")
    pool_args.add_argument("--model", default="auto", help="Chat model for every text stage (default auto: the gateway picks)")
    pool_args.add_argument(
        "--exclude-box",
        action="append",
        default=[],
        metavar="NAME",
        help="A box to send no call to (repeatable). Every chat call then names its box, which the gateway must allow; "
        "--speech and --audio, which go through the router, are refused with it",
    )
    pool_args.add_argument("--workers", type=int, default=6, help="Parallel workers on the shared queue (default 6)")
    pool_args.add_argument("--max-tokens", type=int, default=600, help="Completion cap per text call (default 600)")
    pool_args.add_argument("--timeout", type=int, default=180, help="HTTP timeout per call in seconds (default 180)")
    pool_args.add_argument("--retries", type=int, default=3, help="Retries on 429, 5xx, network errors and answers cut short (default 3)")
    pool_args.add_argument("--backoff", type=float, default=2.0, help="Seconds before the first retry, growing by as much each time (default 2)")
    pool_args.add_argument(
        "--retry-wait", type=float, default=60.0, help="Seconds to wait before asking once more for each failed summary (default 60, the gateway's rate window)"
    )
    pool_args.add_argument("--limit", type=int, default=0, help="Summarize only the first N items, newest first (0 = all)")
    pool_args.add_argument("--top", type=int, default=30, help="Cards for the most contested items, translated with --languages (default 30)")
    pool_args.add_argument("--languages", default="", help="Comma-separated language codes for translations, such as es,zh-Hant,pa,tl,fa")
    pool_args.add_argument("--script", action="store_true", help="Write a year-in-review script from the card items (one more call)")
    pool_args.add_argument("--audio", nargs="*", default=[], help="Council meeting audio files to transcribe and digest")
    pool_args.add_argument("--chunk-seconds", type=int, default=180, help="Audio chunk length in seconds (default 180)")
    pool_args.add_argument("--whisper-model", default="auto", help="Transcription model (default auto)")
    pool_args.add_argument("--speech", action="store_true", help="Spoken briefs of the script and audio synthesis through /v1/audio/speech")
    pool_args.add_argument("--speech-model", default="auto", help="Speech model (default auto)")
    pool_args.add_argument("--voice", default="af_heart", help="Voice for --speech (default af_heart)")
    pub = ap.add_argument_group("publish")
    pub.add_argument("--publish", action="store_true", help="Send the page to the showcase with the key")
    pub.add_argument("--showcase-url", default=DEFAULT_SHOWCASE_URL, help=f"Showcase endpoint (default {DEFAULT_SHOWCASE_URL})")
    pub.add_argument("--slug", default="civic-brief", help="Showcase id (default civic-brief)")
    pub.add_argument("--publish-partial", action="store_true", help="Publish even when more than one summary in twenty failed")
    args = ap.parse_args()

    key = (os.environ.get("CT_KEY") or os.environ.get("CT_API_KEY") or "").strip()
    if args.render_json:
        run_flags = (
            ("--city-json", args.city_json),
            ("--from", args.date_from),
            ("--to", args.date_to),
            ("--no-ai", args.no_ai),
            ("--languages", args.languages),
            ("--exclude-box", args.exclude_box),
            ("--script", args.script),
            ("--audio", args.audio),
            ("--speech", args.speech),
            ("--limit", args.limit),
        )
        given = [flag for flag, value in run_flags if value]
        if given:
            ap.error(f"--render-json rebuilds from the saved JSON, which holds the data and the AI text; leave out {', '.join(given)}")
        if args.publish and not key:
            warn("Set CT_KEY to a Community Tokens key (CT_API_KEY works too) for --publish.")
            return 2
        holds = read_holds(args.hold)
        return 2 if holds is None else render_json(args, key, holds)
    if bool(args.city_json) == bool(args.date_from or args.date_to):
        ap.error("give --city-json, or --from and --to")
    if not args.city_json and not (args.date_from and args.date_to):
        ap.error("--from and --to go together")
    if args.hold and args.no_ai:
        ap.error("--hold holds AI text, and --no-ai writes none")
    if (not args.no_ai or args.publish) and not key:
        warn("Set CT_KEY to a Community Tokens key (CT_API_KEY works too) for the AI stages and --publish.")
        return 2
    excluded = sorted({b.strip().lower() for x in args.exclude_box for b in x.split(",") if b.strip()})
    if excluded and not args.no_ai and (args.speech or args.audio):
        # Only chat calls name their box: speech and transcription go through the router, which can pick any box.
        flags = " and ".join(f for f, on in (("--speech", args.speech), ("--audio", args.audio)) if on)
        warn(
            f"--exclude-box covers the chat calls, which name their box; {flags} go through the gateway's router, which can pick "
            f"any box. Leave out {flags}, or --exclude-box."
        )
        return 2
    holds = read_holds(args.hold)
    if holds is None:
        return 2

    if args.city_json:
        rows = load_rows(Path(args.city_json).expanduser())
        source = {"file": Path(args.city_json).name}
    else:
        rows, url = fetch_rows(args.date_from, args.date_to, args.timeout)
        source = {"query": url}
    source.update({"dataset": DATASET_URL, "licence": LICENCE_NAME, "licence_url": LICENCE_URL, "attribution": ATTRIBUTION})
    meetings, readings = load_minutes(args.minutes)
    ledger = build_ledger(rows, {**load_minutes_map(args.minutes_map), **meetings})
    apply_readings(ledger["items"], readings)
    s = ledger["summary"]
    log(
        f"[ledger] {s['individual_votes']} individual votes, {s['votes']} roll calls, {s['items']} items "
        f"({s['items_several_votes']} with several votes) in {s['meetings']} meetings"
    )
    for note in ledger["notes"][:20]:
        warn(f"[ledger] {note}")
    items = ledger["items"]
    cards = pick_cards(items, args.top)
    langs = [x.strip() for x in args.languages.split(",") if x.strip()]
    problems = hold_problems(holds, items, cards, langs, rendered=False)
    if problems:
        for p in problems:
            warn(p)
        return 2

    report: dict[str, Any] = {
        "generated_utc": datetime.now(tz=timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "generator": {"file": "examples/civic-brief.py", "sha256": hashlib.sha256(Path(__file__).read_bytes()).hexdigest()},
        "source": source,
        "rule": "Votes group by (meeting_id, vote_number) and items by (meeting_id, agenda_description). "
        f'One vote: its decision and tally (in favour-in opposition). Several votes: every roll call and "{SEVERAL}". '
        "Items of one meeting whose cleaned headings match apart from capitals: the same, and same_heading_as names the other. "
        "A decided or referred reading of the minutes (minutes_reading) gives such an item the decision and tally of the vote it names.",
        "summary": s,
        "members": ledger["members"],
        "notes": ledger["notes"],
        "items": items,
        "cards": [it["id"] for it in cards],
        "script": None,
        "audio": [],
        "ai": None,
    }

    if not args.no_ai:
        pool = Pool(args.base_url, key, args.model, args.timeout, args.retries, args.backoff, exclude=tuple(excluded))
        pool.probe()
        if excluded:
            if not pool.can_name_boxes():
                warn(f"--exclude-box: {args.base_url} cannot be told which box to use, so a call could reach {', '.join(excluded)}")
                return 2
            if not pool.allowed():
                warn(f"--exclude-box: the gateway lists no box serving {args.model} other than {', '.join(excluded)}")
                return 2
            log(f"[gateway] every call names its box; excluded: {', '.join(excluded)}")
        wall0 = time.perf_counter()
        todo = items[: args.limit] if args.limit > 0 else items
        log(f"[summary] {len(todo)} items on {args.workers} workers via {args.base_url}")

        def one(item: dict[str, Any]) -> None:
            try:
                item["summary"] = summarize(pool, item, args.max_tokens)
            except Exception as err:  # one item's failure leaves its summary empty, and the run goes on
                item["summary"] = failed_summary(f"{type(err).__name__}: {err}")
            sm = item["summary"]
            tag = f"held: {sm['held_reason']}" if sm["status"] == "held" else sm["status"]
            log(f"[summary] {item['id']} -> {sm['node'] or '-'} | {tag}")

        def drop_stateful() -> None:
            """Every summary a box that keeps one conversation across requests wrote or checked goes
            back for another box to write, so the page holds none of its text."""
            for it in todo:
                sm = it["summary"] or {}
                by = {sm.get("node"), (sm.get("verify") or {}).get("node")} & pool.stateful
                if by and sm.get("status") in ("ok", "held"):
                    it["summary"] = failed_summary(f"box {sorted(by)[0]} keeps one conversation across requests; its answer is dropped")

        run_queue(todo, one, args.workers, "summary")
        drop_stateful()
        failed = [it for it in todo if (it["summary"] or {}).get("status") == "error"]
        if failed:
            # The gateway's per-key limit is a rolling minute with no Retry-After, so a burst of 429s
            # outlasts the backoff. One more pass after the wait asks for each failed summary again.
            log(f"[summary] {len(failed)} failed; asking for them once more in {args.retry_wait:g} s")
            time.sleep(max(0.0, args.retry_wait))
            run_queue(failed, one, args.workers, "summary")
            drop_stateful()
        # Summaries held after review go before the script and the translations, which then hold
        # them in every language and ask for none of them.
        apply_holds(items, holds, ("summary",))
        if args.script:
            try:
                report["script"] = year_script(pool, ledger, cards, max(args.max_tokens, 500))
            except Exception as err:  # the page and the JSON still get written
                warn(f"[script] failed: {type(err).__name__}: {err}")
                report["script"] = {"status": "error", "text": "", "draft": "", "node": "", "held_reason": str(err)[:300]}
        if args.audio:
            try:
                report["audio"] = run_audio(pool, args.audio, args)
            except Exception as err:  # the page and the JSON still get written
                warn(f"[audio] failed: {type(err).__name__}: {err}")
                report["audio"] = []

        if report["script"] and report["script"].get("node") in pool.stateful:
            report["script"] = {"status": "error", "text": "", "draft": "", "node": "", "held_reason": "its box keeps one conversation across requests"}

        held_source = {"status": "held", "text": "", "node": "", "held_reason": SOURCE_HELD}
        jobs: list[tuple[dict[str, Any], str, str, dict[str, Any] | None]] = []
        for it in cards:
            sm = it["summary"]
            for lang in langs:
                if sm and sm["status"] == "held":
                    it["translations"][lang] = dict(held_source)
                elif sm and sm["status"] == "ok":
                    jobs.append((it["translations"], lang, sm["text"], it))
        if report["script"]:
            report["script"]["translations"] = {}
            if report["script"]["status"] == "ok":
                for lang in langs:
                    jobs.append((report["script"]["translations"], lang, report["script"]["text"], None))
        for a in report["audio"]:
            syn = a.get("synthesis") or {}
            if syn.get("summary"):
                for lang in langs:
                    jobs.append((syn["translations"], lang, syn["summary"], None))
        if jobs:
            results = run_queue(jobs, lambda j: translate(pool, j[2], j[1], max(args.max_tokens, 800), j[3]), args.workers, "translate")
            for (target, lang, _, _), res in zip(jobs, results):
                if not isinstance(res, dict) or res.get("node") in pool.stateful:
                    res = {"status": "held", "text": "", "node": "", "held_reason": str(res)[:300] if not isinstance(res, dict) else STATEFUL}
                target[lang] = res

        if args.speech:
            out_dir = Path(args.out).expanduser().resolve()
            out_dir.mkdir(parents=True, exist_ok=True)
            texts = []
            if report["script"] and report["script"]["status"] == "ok":
                texts.append(("script", report["script"]))
            for n, a in enumerate(report["audio"]):
                if (a.get("synthesis") or {}).get("summary"):
                    texts.append((f"meeting-{n + 1}", a["synthesis"]))
            for name, holder in texts:
                rec, data, ctype = pool.speech(holder.get("text") or holder.get("summary"), args.speech_model, args.voice)
                if rec["ok"] and data:
                    ext = {"audio/mpeg": "mp3", "audio/wav": "wav", "audio/x-wav": "wav", "audio/ogg": "ogg", "audio/flac": "flac", "audio/opus": "opus"}.get(
                        ctype.split(";")[0].strip().lower(), "bin"
                    )
                    fname = f"speech-{name}.{ext}"
                    try:
                        (out_dir / fname).write_bytes(data)
                    except OSError as err:  # the page and the JSON still get written
                        warn(f"[speech] could not save {fname}: {err}")
                        continue
                    holder.setdefault("speech", []).append({"file": fname, "node": rec["node"], "latency_s": rec["latency_s"]})

        # Translations held after review leave the cards; their summaries were held above.
        apply_holds(items, holds, ("translation",))
        report["ai"] = {
            "base_url": args.base_url,
            "model": args.model,
            "workers": args.workers,
            "languages": langs,
            "excluded_boxes": excluded,
            "stateful_boxes": sorted(pool.stateful),
            "summaries_asked": len(todo),
        }
        report["ai"].update(ai_figures(pool.calls, round(time.perf_counter() - wall0, 2), items))
        report["ai"]["calls"] = pool.calls
        report["credits"] = report["ai"]["credits"]

    return write_and_publish(report, cards, args, key)


if __name__ == "__main__":
    raise SystemExit(main())
