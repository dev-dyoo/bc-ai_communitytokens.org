#!/usr/bin/env python3
"""Unit and loopback end-to-end tests for examples/resilience-kit.py."""

from __future__ import annotations

import base64
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import importlib.util
import json
from pathlib import Path
import struct
import tempfile
import threading
import unittest
import wave

SCRIPT_PATH = Path(__file__).resolve().parent / "resilience-kit.py"
SPEC = importlib.util.spec_from_file_location("resilience_kit", SCRIPT_PATH)
assert SPEC and SPEC.loader
rk = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(rk)


SAMPLE_TRANSCRIPT = (
    "Welcome to CDC Emergency Preparedness and You. During wildfire smoke events, check your local "
    "air quality index and stay indoors with windows and doors closed. Keep at least three days of "
    "water, about one gallon per person per day, and a battery powered radio in your emergency kit. "
    "Do not burn candles, use gas stoves, or run portable generators indoors because of carbon monoxide. "
    "If you have asthma or heart disease, keep a seven day supply of prescription medications ready."
)

VALID_CARD = {
    "title": "Wildfire Smoke & Household Kit Readiness",
    "summary": "Check local air quality reports and stay indoors with windows and doors closed during wildfire smoke. Keep water, a battery-powered radio, and medications stocked ahead of time.",
    "before_steps": [
        "Store at least three days of water, about one gallon per person per day.",
        "Pack a battery-powered radio in your household emergency kit.",
        "Keep a seven-day supply of prescription medications if you have asthma or heart disease.",
    ],
    "during_steps": [
        "Check your local air quality index.",
        "Stay indoors with windows and doors closed.",
    ],
    "after_steps": [
        "Monitor air quality updates before opening windows.",
    ],
    "supply_items": ["Three days of water", "Battery-powered radio", "Seven-day medication supply"],
    "do_not": [
        "Do not burn candles, use gas stoves, or run portable generators indoors.",
    ],
    "key_quotes": ["Keep at least three days of water, about one gallon per person per day."],
    "visual_prompt": "Flat vector public safety poster showing closed home window, water jugs, battery radio, zero text.",
    "video_prompt": "Calm household closing windows and checking emergency radio during hazy outdoor sky, no text.",
    "spoken_brief": "During wildfire smoke, check local air quality and stay indoors with windows and doors closed. Keep three days of water, a battery radio, and seven days of prescriptions ready, and never run generators indoors.",
}


def make_test_wav(path: Path, seconds: float = 1.0) -> None:
    rate = 16000
    n = int(rate * seconds)
    with wave.open(str(path), "wb") as w:
        w.setnchannels(1)
        w.setsampwidth(2)
        w.setframerate(rate)
        w.writeframes(struct.pack("<" + "h" * n, *([0] * n)))


# Minimal 1x1 PNG bytes for loopback image generation test.
TINY_PNG = base64.b64decode(
    "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
)
FAKE_MP4 = b"\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom"
FAKE_MP3 = b"ID3\x03\x00\x00\x00\x00\x00\x00\xff\xfb\x90\x00" + b"\x00" * 64


class TestDeterministicGates(unittest.TestCase):
    def test_guard_transcript_accepts_good_text_and_rejects_bad(self) -> None:
        self.assertEqual(rk.guard_transcript(SAMPLE_TRANSCRIPT, 30.0), "")
        self.assertIn("empty", rk.guard_transcript("   ", 30.0))
        self.assertIn("too few words", rk.guard_transcript("hello there", 30.0))
        self.assertIn("speech rate", rk.guard_transcript(" ".join(["word"] * 200), 20.0))
        loop_txt = "stay safe inside your home now " * 6
        self.assertIn("repetition loop", rk.guard_transcript(loop_txt, 30.0))

    def test_guard_card_accepts_grounded_card(self) -> None:
        self.assertEqual(rk.guard_card(VALID_CARD, SAMPLE_TRANSCRIPT), "")

    def test_guard_card_rejects_invented_numbers_urls_phones_and_leaks(self) -> None:
        bad_num = dict(VALID_CARD, summary=VALID_CARD["summary"] + " Wait 48 hours before leaving.")
        self.assertIn("ungrounded number", rk.guard_card(bad_num, SAMPLE_TRANSCRIPT))

        bad_url = dict(VALID_CARD, summary=VALID_CARD["summary"] + " Visit https://madeup-example.org/kit.")
        self.assertIn("invented URL", rk.guard_card(bad_url, SAMPLE_TRANSCRIPT))

        bad_phone = dict(VALID_CARD, summary=VALID_CARD["summary"] + " Call 604-555-0199 now.")
        self.assertIn("invented phone", rk.guard_card(bad_phone, SAMPLE_TRANSCRIPT))

        leaked = dict(
            VALID_CARD,
            title="Taskmaster Queue Authored",
            summary="The internal warden taskmaster queue authored twenty subtasks for atlas.",
        )
        self.assertIn("topic terms", rk.guard_card(leaked, SAMPLE_TRANSCRIPT))

        cut_card = dict(VALID_CARD, summary="Check local air quality and stay indoors with windows")
        self.assertIn("mid-sentence", rk.guard_card(cut_card, SAMPLE_TRANSCRIPT))

    def test_guard_translation_enforces_scripts_and_numbers(self) -> None:
        good_zh = {
            "title": "野火煙霧與家庭應急準備",
            "summary": "野火煙霧期間請查看當地空氣品質並緊閉門窗待在室內。請提前準備三天飲用水、電池收音機與七天處方藥物。",
            "key_steps": [
                "每人每天準備一加侖飲用水，至少備妥三天份量。",
                "在應急包中放入電池收音機。",
                "請勿在室內使用發電機或瓦斯爐。",
            ],
        }
        self.assertEqual(rk.guard_translation("zh-Hant", good_zh, VALID_CARD), "")

        simp_zh = dict(good_zh, summary="野火烟雾期间请查看当地空气质量并紧闭门窗待在室内。请提前准备饮用水与电池收音机。")
        self.assertIn("Simplified Chinese", rk.guard_translation("zh-Hant", simp_zh, VALID_CARD))

        cant_zh = dict(good_zh, summary="野火煙霧期間喺屋企緊閉門窗，唔好喺室內開燈或發電機。")
        self.assertIn("Cantonese", rk.guard_translation("zh-Hant", cant_zh, VALID_CARD))

        invented_num_es = {
            "title": "Humo de incendios forestales",
            "summary": "Revise la calidad del aire local y permanezca en casa con puertas y ventanas cerradas por 14 días.",
            "key_steps": [
                "Guarde agua para tres días.",
                "Tenga una radio con baterías.",
                "No use generadores en interiores.",
            ],
        }
        self.assertIn("new number", rk.guard_translation("es", invented_num_es, VALID_CARD))


class TestThinkingAndLimits(unittest.TestCase):
    """How the script asks for thinking off, and which answers it counts as cut."""

    def pool(self, reply: dict[str, object]) -> tuple[rk.Pool, list[tuple[str, dict[str, object]]]]:
        """A pool of two boxes behind a loopback gateway that answers every chat with reply, and
        the (box, request body) of each chat it gets."""
        asked: list[tuple[str, dict[str, object]]] = []

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, format: str, *args: object) -> None:  # noqa: A002
                return

            def do_POST(self) -> None:  # noqa: N802
                body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
                box = str(self.headers.get("X-CT-Box") or "")
                asked.append((box, json.loads(body)))
                raw = json.dumps({**reply, "communitytokens": {"node": box, "model": "m"}}).encode("utf-8")
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

        srv = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=srv.serve_forever, daemon=True).start()
        self.addCleanup(srv.server_close)
        self.addCleanup(srv.shutdown)
        pool = rk.Pool(f"http://127.0.0.1:{srv.server_port}/v1", "", "ctk_test", timeout=10, retries=0)
        pool.chat_boxes = {"box-a": ["m"], "box-b": ["m"]}
        return pool, asked

    @staticmethod
    def reply(content: str, finish: str | None, completion: int) -> dict[str, object]:
        return {
            "choices": [{"index": 0, "message": {"role": "assistant", "content": content}, "finish_reason": finish}],
            "usage": {"prompt_tokens": 5, "completion_tokens": completion},
        }

    MESSAGES = [{"role": "user", "content": "hi"}]

    def test_first_request_turns_thinking_off_and_leaves_room(self) -> None:
        pool, asked = self.pool(self.reply("hello", "stop", 3))
        self.assertTrue(pool.chat("author", self.MESSAGES, 700)["ok"])
        self.assertTrue(pool.chat("author", self.MESSAGES, 6000)["ok"])
        self.assertEqual([b["max_tokens"] for _, b in asked], [4096, 6000])
        self.assertEqual([b["chat_template_kwargs"] for _, b in asked], [{"enable_thinking": False}] * 2)

    def test_finish_reason_says_whether_an_answer_was_cut(self) -> None:
        for finish, completion, error in (
            ("stop", 5000, ""),
            ("length", 100, rk.CUT),
            (None, 4096, rk.CUT),
            (None, 4095, ""),
        ):
            with self.subTest(finish=finish, completion=completion):
                pool, _ = self.pool(self.reply("hello", finish, completion))
                res = pool.chat("author", self.MESSAGES, 700)
                self.assertEqual((res["error"], res["text"]), (error, "hello"))

    def test_spent_reply_moves_on_to_another_box(self) -> None:
        pool, asked = self.pool(self.reply("", "length", 4096))
        self.assertEqual(pool.chat("author", self.MESSAGES, 700)["error"], rk.SPENT)
        self.assertEqual(sorted(box for box, _ in asked), ["box-a", "box-b"])


class TestEndToEndMultimodalAndPeerVerification(unittest.TestCase):
    def test_full_multimodal_pipeline_peer_reauthor_stateful_drop_and_scorecard(self) -> None:
        poll_counts: dict[str, int] = {"job_1": 0}
        box_a_author_calls = {"n": 0}

        class MockGatewayHandler(BaseHTTPRequestHandler):
            def log_message(self, format: str, *args: object) -> None:  # noqa: A002
                return

            def _send_json(self, code: int, obj: object, headers: dict[str, str] | None = None) -> None:
                raw = json.dumps(obj).encode("utf-8")
                self.send_response(code)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(raw)))
                for k, v in (headers or {}).items():
                    self.send_header(k, v)
                self.end_headers()
                self.wfile.write(raw)

            def do_GET(self) -> None:  # noqa: N802
                if self.path == "/api/boxes":
                    self._send_json(
                        200,
                        [
                            {"name": "box-a", "status": "online", "node_kind": "dedicated", "capabilities": ["chat"], "models": [{"name": "qwen4-35b"}], "slots": 2},
                            {"name": "box-b", "status": "online", "node_kind": "dedicated", "capabilities": ["chat"], "models": [{"name": "qwen3.5:9b"}], "slots": 2},
                            {"name": "box-c", "status": "online", "node_kind": "dedicated", "capabilities": ["chat"], "models": [{"name": "gemma-4-e4b-it"}], "slots": 2},
                            {"name": "whisper-1", "status": "online", "node_kind": "dedicated", "capabilities": ["transcriptions"], "models": [{"name": "whisper"}], "slots": 1},
                            {"name": "img-1", "status": "online", "node_kind": "dedicated", "capabilities": ["images"], "models": [{"name": "z-image-turbo"}], "slots": 1},
                            {"name": "vid-1", "status": "online", "node_kind": "dedicated", "capabilities": ["videos"], "models": [{"name": "Wan-AI/Wan2.1-T2V-1.3B-Diffusers"}], "slots": 1},
                            {"name": "tts-1", "status": "online", "node_kind": "dedicated", "capabilities": ["speech"], "models": [{"name": "kokoro"}], "slots": 1},
                        ],
                    )
                    return
                if self.path == "/v1/videos/job_1":
                    poll_counts["job_1"] += 1
                    st = "completed" if poll_counts["job_1"] >= 2 else "in_progress"
                    self._send_json(200, {"id": "job_1", "status": st})
                    return
                if self.path == "/v1/videos/job_1/content":
                    self.send_response(200)
                    self.send_header("Content-Type", "video/mp4")
                    self.send_header("X-CT-Box", "vid-1")
                    self.send_header("X-CT-Model", "Wan-AI/Wan2.1-T2V-1.3B-Diffusers")
                    self.send_header("Content-Length", str(len(FAKE_MP4)))
                    self.end_headers()
                    self.wfile.write(FAKE_MP4)
                    return
                self._send_json(404, {"error": "not found"})

            def do_POST(self) -> None:  # noqa: N802
                length = int(self.headers.get("Content-Length") or 0)
                body = self.rfile.read(length)
                box = (self.headers.get("X-CT-Box") or "box-a").lower()

                if self.path == "/v1/audio/transcriptions":
                    self._send_json(
                        200,
                        {"text": SAMPLE_TRANSCRIPT, "communitytokens": {"node": "whisper-1", "model": "whisper", "node_kind": "dedicated"}},
                        {"X-CT-Box": "whisper-1", "X-CT-Model": "whisper"},
                    )
                    return

                if self.path == "/v1/images/generations":
                    self._send_json(
                        200,
                        {
                            "data": [{"b64_json": base64.b64encode(TINY_PNG).decode("ascii")}],
                            "communitytokens": {"node": "img-1", "model": "z-image-turbo", "node_kind": "dedicated"},
                        },
                        {"X-CT-Box": "img-1", "X-CT-Model": "z-image-turbo"},
                    )
                    return

                if self.path == "/v1/videos":
                    self._send_json(
                        200,
                        {"id": "job_1", "status": "queued"},
                        {"X-CT-Box": "vid-1", "X-CT-Model": "Wan-AI/Wan2.1-T2V-1.3B-Diffusers"},
                    )
                    return

                if self.path == "/v1/audio/speech":
                    self.send_response(200)
                    self.send_header("Content-Type", "audio/mpeg")
                    self.send_header("X-CT-Box", "tts-1")
                    self.send_header("X-CT-Model", "kokoro")
                    self.send_header("Content-Length", str(len(FAKE_MP3)))
                    self.end_headers()
                    self.wfile.write(FAKE_MP3)
                    return

                if self.path == "/v1/chat/completions":
                    req = json.loads(body.decode("utf-8"))
                    sys_msg = str(req["messages"][0]["content"])
                    user_msg = str(req["messages"][1]["content"])

                    if "RESILIENCE-KIT AUTHOR" in sys_msg:
                        # Force the first authoring attempt (whichever box gets picked first) to
                        # emit an unsafe recommendation that passes A2 code gate but gets caught by
                        # independent peer verifiers so we test re-authoring + box accuracy metrics!
                        if box_a_author_calls["n"] == 0:
                            box_a_author_calls["n"] += 1
                            flawed = dict(
                                VALID_CARD,
                                during_steps=[
                                    "Check your local air quality index.",
                                    "Run a portable generator indoors for backup power.",
                                ],
                            )
                            content = json.dumps(flawed)
                        else:
                            content = json.dumps(VALID_CARD)
                    elif "RESILIENCE-KIT PEER VERIFIER" in sys_msg:
                        if "Run a portable generator indoors for backup power." in user_msg:
                            content = json.dumps(
                                {
                                    "verdict": "fail",
                                    "grounding_score": 1,
                                    "safety_score": 1,
                                    "completeness_score": 3,
                                    "unsupported_claims": ["Advised running portable generator indoors"],
                                    "safety_concerns": ["Dangerous carbon monoxide hazard contradicting transcript"],
                                    "notes": "Card contradicts transcript warning against indoor generators.",
                                }
                            )
                        else:
                            content = json.dumps(
                                {
                                    "verdict": "pass",
                                    "grounding_score": 5,
                                    "safety_score": 5,
                                    "completeness_score": 5,
                                    "unsupported_claims": [],
                                    "safety_concerns": [],
                                    "notes": "All steps match the CDC transcript accurately and safely.",
                                }
                            )
                    elif "RESILIENCE-KIT TRANSLATOR" in sys_msg:
                        content = json.dumps(
                            {
                                "title": "Humo de incendios forestales y kit de emergencia",
                                "summary": "Revise el índice local de calidad del aire y permanezca en casa con ventanas y puertas cerradas. Guarde agua para tres días, radio con baterías y siete días de medicamentos.",
                                "key_steps": [
                                    "Almacene agua para tres días, un galón por persona por día.",
                                    "Guarde una radio con baterías en su kit.",
                                    "No use velas ni generadores portátiles en interiores.",
                                ],
                                "do_not": ["No opere generadores portátiles dentro del hogar."],
                            }
                        )
                    elif "RESILIENCE-KIT TRANSLATION AUDITOR" in sys_msg:
                        content = json.dumps(
                            {
                                "verdict": "pass",
                                "fidelity_score": 5,
                                "issues": [],
                                "notes": "Accurate Spanish translation preserving all safety warnings.",
                            }
                        )
                    else:
                        content = "{}"

                    self._send_json(
                        200,
                        {
                            "model": req.get("model") or "test-model",
                            "choices": [{"message": {"role": "assistant", "content": content}, "finish_reason": "stop"}],
                            "usage": {"prompt_tokens": 120, "completion_tokens": 80},
                            "communitytokens": {"node": box, "model": req.get("model") or "test-model", "node_kind": "dedicated"},
                        },
                        {"X-CT-Box": box, "X-CT-Model": req.get("model") or "test-model"},
                    )
                    return

                self._send_json(404, {"error": "unknown route"})

        srv = ThreadingHTTPServer(("127.0.0.1", 0), MockGatewayHandler)
        port = srv.server_address[1]
        th = threading.Thread(target=srv.serve_forever, daemon=True)
        th.start()
        try:
            with tempfile.TemporaryDirectory(prefix="ct-rk-test-") as td:
                td_path = Path(td)
                wav_path = td_path / "wildfire-smoke.wav"
                make_test_wav(wav_path, seconds=1.0)
                out_dir = td_path / "out"

                old_key = rk.os.environ.get("CT_KEY")
                rk.os.environ["CT_KEY"] = "ctk_test_loopback"
                try:
                    rc = rk.main(
                        [
                            "--base-url",
                            f"http://127.0.0.1:{port}/v1",
                            "--boxes-url",
                            f"http://127.0.0.1:{port}/api/boxes",
                            "--audio",
                            str(wav_path),
                            "--languages",
                            "es",
                            "--verifiers",
                            "2",
                            "--max-videos",
                            "1",
                            "--out",
                            str(out_dir),
                        ]
                    )
                finally:
                    if old_key is None:
                        rk.os.environ.pop("CT_KEY", None)
                    else:
                        rk.os.environ["CT_KEY"] = old_key

                self.assertEqual(rc, 0)
                state = json.loads((out_dir / "resilience-kit.json").read_text(encoding="utf-8"))
                html_text = (out_dir / "resilience-kit.html").read_text(encoding="utf-8")

                # Verify end-to-end multimodal outputs
                mod = state["modules"][0]
                self.assertEqual(mod["status"], "verified")
                self.assertEqual(len(mod["attempts"]), 2)  # attempt 1 failed peer safety audit, attempt 2 passed!
                self.assertFalse(mod["attempts"][0]["peer_quorum_ok"])
                self.assertTrue(mod["attempts"][1]["peer_quorum_ok"])
                self.assertNotEqual(mod["attempts"][0]["author_box"], mod["attempts"][1]["author_box"])
                self.assertEqual(mod["translations"]["es"]["status"], "ok")
                self.assertTrue(mod["translations"]["es"]["peer_verify"]["cross_box"])
                self.assertEqual(mod["image"]["status"], "ok")
                self.assertEqual(len(mod["poster_panels"]), 3)
                self.assertTrue(all(p["status"] == "ok" and p.get("data_uri") for p in mod["poster_panels"]))
                self.assertEqual(mod["video"]["status"], "ok")
                self.assertEqual(mod["speech"]["status"], "ok")

                # Verify Box Accuracy Scorecard captured both the failed author and passing author
                by_box = {r["box"]: r for r in state["box_accuracy"]}
                first_author = mod["attempts"][0]["author_box"]
                second_author = mod["attempts"][1]["author_box"]
                self.assertEqual(by_box[first_author]["peer_accuracy_pct"], 0.0)
                self.assertEqual(by_box[second_author]["peer_accuracy_pct"], 100.0)
                self.assertIn("whisper-1", by_box)
                self.assertIn("img-1", by_box)
                self.assertIn("vid-1", by_box)
                self.assertIn("tts-1", by_box)

                # Verify strict zero-script Showcase CSP and print CSS
                self.assertNotIn("<script", html_text.lower())
                self.assertIn("@media print", html_text)
                self.assertIn("BoxAccuracyLedger.exe", html_text)
                self.assertLess(len(html_text.encode("utf-8")), rk.MAX_SHOWCASE_HTML_BYTES)

                # Verify offline deterministic rebuild (--render-json)
                rebuild_dir = td_path / "rebuilt"
                rc2 = rk.main(["--render-json", str(out_dir / "resilience-kit.json"), "--out", str(rebuild_dir)])
                self.assertEqual(rc2, 0)
                self.assertTrue((rebuild_dir / "resilience-kit.html").exists())
                self.assertTrue((rebuild_dir / "showcase_payload.json").exists())
        finally:
            srv.shutdown()
            srv.server_close()

    def test_stateful_box_detection_flags_and_excludes_leaking_box(self) -> None:
        pool = rk.Pool("http://127.0.0.1:1/v1", "", "ctk_test")
        pool.chat_boxes = {"leaky": ["m1"], "clean": ["m2"]}
        pool.calls.append({"stage": "author", "ok": True, "node": "leaky", "model": "m1", "latency_s": 1.0})
        pool.flag_stateful("leaky", "prompt_tokens 50000 for 200 estimate")
        self.assertIn("leaky", pool.stateful)
        self.assertFalse(pool.calls[0]["ok"])
        self.assertEqual(pool.available_chat_boxes(), ["clean"])

    def test_print_fridge_poster_and_measured_distributed_compute_strip(self) -> None:
        base_state = {
            "generated_at": "2026-12-22T18:00:00Z",
            "wall_seconds": 5.0,
            "calls": [
                {"stage": "author", "ok": True, "node": "box-a", "model": "qwen4", "latency_s": 12.0, "prompt_tokens": 100, "completion_tokens": 50},
                {"stage": "verify", "ok": True, "node": "box-b", "model": "gemma4", "latency_s": 8.0, "prompt_tokens": 80, "completion_tokens": 40},
            ],
            "box_accuracy": [
                {"box": "box-a", "models": ["qwen4"], "stages": ["author"], "calls_ok": 1, "calls_failed": 0, "avg_latency_s": 12.0, "authored_attempts": 1, "code_gate_passed": 1, "code_gate_rate_pct": 100.0, "peer_reviewed_authored": 1, "peer_passed_authored": 1, "peer_accuracy_pct": 100.0, "avg_grounding": 5.0, "avg_safety": 5.0, "translations_authored": 0, "translations_passed": 0, "translation_accuracy_pct": None, "peer_reviews_total": 0, "peer_reviews_valid": 0, "verifier_agreement_pct": None},
                {"box": "box-b", "models": ["gemma4"], "stages": ["verify"], "calls_ok": 1, "calls_failed": 0, "avg_latency_s": 8.0, "authored_attempts": 0, "code_gate_passed": 0, "code_gate_rate_pct": None, "peer_reviewed_authored": 0, "peer_passed_authored": 0, "peer_accuracy_pct": None, "avg_grounding": None, "avg_safety": None, "translations_authored": 0, "translations_passed": 0, "translation_accuracy_pct": None, "peer_reviews_total": 1, "peer_reviews_valid": 1, "verifier_agreement_pct": None},
            ],
            "modules": [
                {
                    "slug": "wildfire-smoke",
                    "title": "Wildfire Smoke",
                    "category": "Wildfire Smoke & Air Quality",
                    "agency": "CDC",
                    "duration_s": 60.0,
                    "status": "verified",
                    "author_box": "box-a",
                    "author_model": "qwen4",
                    "card": VALID_CARD,
                    "peer_reviews": [],
                }
            ],
        }
        html_text = rk.render_html(base_state)
        self.assertNotIn("<script", html_text.lower())
        self.assertIn("@media print", html_text)
        self.assertIn("@page{size:letter portrait;margin:10mm}", html_text)
        self.assertIn("break-inside:avoid", html_text)
        self.assertIn("break-after:page", html_text)
        self.assertIn(".title-sub,.no-print,.jump-bar{display:none !important}", html_text)
        self.assertIn("Measured Distributed Compute", html_text)
        self.assertIn("Wall clock: <strong>5.0s</strong>", html_text)
        self.assertIn("Box compute: <strong>20.0s</strong>", html_text)
        self.assertIn("Measured speedup: <strong>4.0x</strong>", html_text)
        self.assertIn("Volunteer boxes: <strong>2</strong>", html_text)
        self.assertIn("Peer-verified: <strong>1/1</strong>", html_text)

        # Without wall_seconds recorded, speedup and wall clock must be omitted (zero fake figures).
        no_wall = dict(base_state)
        no_wall.pop("wall_seconds")
        html_no_wall = rk.render_html(no_wall)
        self.assertNotIn("Measured speedup:", html_no_wall)
        self.assertNotIn("Wall clock:", html_no_wall)
        self.assertIn("Box compute: <strong>20.0s</strong>", html_no_wall)


if __name__ == "__main__":
    unittest.main(verbosity=2)

