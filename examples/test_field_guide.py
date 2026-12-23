#!/usr/bin/env python3
"""Unit and loopback end-to-end tests for examples/field-guide.py."""

from __future__ import annotations

import base64
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import importlib.util
import json
from pathlib import Path
import tempfile
import threading
import unittest

SCRIPT_PATH = Path(__file__).resolve().parent / "field-guide.py"
SPEC = importlib.util.spec_from_file_location("field_guide", SCRIPT_PATH)
assert SPEC and SPEC.loader
fg = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(fg)

TINY_PNG = base64.b64decode(
    "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
)

SAMPLE_VANCOUVER_PAYLOAD = {
    "total_count": 4,
    "results": [
        {
            "registryid": "101",
            "title_of_work": "A-maze-ing Laughter",
            "artists": ["Yue Minjun"],
            "descriptionofwork": (
                "Fourteen cast bronze laughing figures standing nearly three metres tall in Morton Park "
                "near English Bay, originally exhibited during the 2009 Vancouver Biennale."
            ),
            "yearofinstallation": "2009",
            "type": "Sculpture",
            "primarymaterial": "Bronze",
            "neighbourhood": "West End",
            "sitename": "Morton Park",
            "siteaddress": "1800 Morton Ave",
            "locationonsite": "South lawn facing English Bay",
            "geo_point_2d": {"lat": 49.2877, "lon": -123.1419},
            "url": "https://opendata.vancouver.ca/explore/dataset/public-art/table/?q=A-maze-ing+Laughter",
        },
        {
            "registryid": "102",
            "title_of_work": "Digital Orca",
            "artists": ["Douglas Coupland"],
            "descriptionofwork": (
                "A sculptural killer whale rendered in black and white aluminum cubes rising from Jack Poole "
                "Plaza overlooking Burrard Inlet and the North Shore mountains."
            ),
            "yearofinstallation": "2010",
            "type": "Sculpture",
            "primarymaterial": "Steel, Aluminum",
            "neighbourhood": "Downtown",
            "sitename": "Jack Poole Plaza",
            "siteaddress": "1055 Canada Place",
            "locationonsite": "Harbourfront plaza west of the Olympic Cauldron",
            "geom": {"type": "Feature", "geometry": {"type": "Point", "coordinates": [-123.1168, 49.2896]}},
            "url": "https://opendata.vancouver.ca/explore/dataset/public-art/table/?q=Digital+Orca",
        },
        {
            "registryid": "103",
            "title_of_work": "Incomplete Entry",
            "descriptionofwork": "Too short.",
            "neighbourhood": "Downtown",
        },
        {
            "registryid": "104",
            "title_of_work": "Missing Neighbourhood",
            "descriptionofwork": "Long enough description of a civic sculpture that has no neighbourhood field set.",
            "neighbourhood": "",
        },
    ],
}

VALID_ENTRY = {
    "headline": "Bronze Laughter Beside English Bay",
    "story": (
        "Fourteen cast bronze figures by Yue Minjun gather in Morton Park in the West End, standing nearly "
        "three metres tall above the lawn. Installed in 2009 after the Vancouver Biennale, their broad grins "
        "turn the seaside corner into an open-air gathering spot."
    ),
    "why_it_matters": (
        "The work anchors the entrance to English Bay and invites passersby to step directly among the bronze figures."
    ),
    "walking_tip": "Approach from Davie Street along Morton Park's south lawn to frame the figures against English Bay.",
    "palette_note": "Dark weathered bronze against cedar lawn greens and coastal bay slate.",
    "image_prompt": "Fourteen tall weathered bronze laughing figures on a grassy coastal park lawn with misty conifers behind",
}


class TestNormalizationAndGuards(unittest.TestCase):
    def test_vancouver_normalization_filters_and_diversifies(self) -> None:
        raw = fg.extract_raw_records(SAMPLE_VANCOUVER_PAYLOAD)
        selected = fg.select_diverse_records(raw, limit=6)
        self.assertEqual(len(selected), 2)
        titles = {r["title"] for r in selected}
        self.assertEqual(titles, {"A-maze-ing Laughter", "Digital Orca"})
        by_title = {r["title"]: r for r in selected}
        self.assertEqual(by_title["A-maze-ing Laughter"]["year"], "2009")
        self.assertEqual(by_title["A-maze-ing Laughter"]["artists"], "Yue Minjun")
        self.assertAlmostEqual(by_title["Digital Orca"]["lat"], 49.2896, places=4)
        self.assertAlmostEqual(by_title["Digital Orca"]["lon"], -123.1168, places=4)

        # Neighbourhood diversity: with limit=2 across 3 records (2 Downtown + 1 West End), both neighbourhoods win.
        extra = dict(SAMPLE_VANCOUVER_PAYLOAD["results"][1], registryid="105", title_of_work="Second Downtown Piece")
        diverse = fg.select_diverse_records([SAMPLE_VANCOUVER_PAYLOAD["results"][1], extra, SAMPLE_VANCOUVER_PAYLOAD["results"][0]], limit=2)
        self.assertEqual({r["neighbourhood"] for r in diverse}, {"Downtown", "West End"})

    def test_guard_entry_accepts_valid_and_catches_errors(self) -> None:
        rec = fg.normalize_vancouver_record(SAMPLE_VANCOUVER_PAYLOAD["results"][0])
        assert rec is not None
        self.assertEqual(fg.guard_entry(VALID_ENTRY, rec), "")

        bad_year = dict(VALID_ENTRY, story=VALID_ENTRY["story"].replace("2009", "1986"))
        self.assertIn("year mismatch", fg.guard_entry(bad_year, rec))

        bad_nbhd = dict(VALID_ENTRY, walking_tip="Walk through Kitsilano to see these bronze figures along the beach.")
        self.assertIn("neighbourhood contradiction", fg.guard_entry(bad_nbhd, rec))

        loop_entry = dict(VALID_ENTRY, story=("Bronze figures laugh loudly by the bay " * 5).strip() + ".")
        self.assertIn("repetition loop", fg.guard_entry(loop_entry, rec))

        cut_entry = dict(VALID_ENTRY, story="Fourteen cast bronze figures stand near English Bay without ending")
        self.assertIn("mid-sentence", fg.guard_entry(cut_entry, rec))

        unrelated = dict(
            VALID_ENTRY,
            headline="Unrelated Mountain Peak",
            story="Granite cliffs rise above alpine glaciers far outside the city limits in winter.",
            why_it_matters="Alpine ice packs supply meltwater across the interior plateau.",
        )
        self.assertIn("topic terms", fg.guard_entry(unrelated, rec))

    def test_guard_translation_checks_scripts_and_years(self) -> None:
        rec = fg.normalize_vancouver_record(SAMPLE_VANCOUVER_PAYLOAD["results"][0])
        assert rec is not None

        good_fr = {
            "headline": "Rires de bronze au bord de la baie",
            "story": "Quatorze statues de bronze installées en 2009 animent le parc Morton dans le West End.",
            "walking_tip": "Marchez sur la pelouse sud du parc Morton face à English Bay.",
        }
        self.assertEqual(fg.guard_translation("fr", good_fr, VALID_ENTRY, rec), "")

        good_pa = {
            "headline": "ਇੰਗਲਿਸ਼ ਬੇਅ ਕੋਲ ਕਾਂਸੀ ਦੀਆਂ ਮੂਰਤੀਆਂ",
            "story": "ਮੌਰਟਨ ਪਾਰਕ ਵਿੱਚ 2009 ਵਿੱਚ ਸਥਾਪਤ ਚੌਦਾਂ ਕਾਂਸੀ ਦੀਆਂ ਹੱਸਦੀਆਂ ਮੂਰਤੀਆਂ ਸੈਲਾਨੀਆਂ ਦਾ ਸਵਾਗਤ ਕਰਦੀਆਂ ਹਨ।",
            "walking_tip": "ਇੰਗਲਿਸ਼ ਬੇਅ ਵੱਲ ਮੂੰਹ ਕਰਕੇ ਮੌਰਟਨ ਪਾਰਕ ਦੇ ਦੱਖਣੀ ਲਾਅਨ ਤੋਂ ਵੇਖੋ।",
        }
        self.assertEqual(fg.guard_translation("pa", good_pa, VALID_ENTRY, rec), "")

        good_zh = {
            "headline": "英吉利灣畔的青銅笑像",
            "story": "十四座青銅笑像於2009年設置在西區莫頓公園草坪上，面向英吉利灣迎接散步民眾。",
            "walking_tip": "沿著莫頓公園南側草坪步行，即可將雕像與海灣景色一同收進眼底。",
        }
        self.assertEqual(fg.guard_translation("zh-Hant", good_zh, VALID_ENTRY, rec), "")

        bad_simp = dict(good_zh, story="十四座青铜笑像设置于西区公园草坪上，面向海湾迎接散步民众。")
        self.assertIn("Simplified Chinese", fg.guard_translation("zh-Hant", bad_simp, VALID_ENTRY, rec))

        bad_year_fr = dict(good_fr, story="Quatorze statues de bronze installées en 1974 animent le parc Morton.")
        self.assertIn("ungrounded year", fg.guard_translation("fr", bad_year_fr, VALID_ENTRY, rec))


class TestThinkingAndLimits(unittest.TestCase):
    """How the script asks for thinking off, and which answers it counts as cut."""

    def pool(self, reply: dict[str, object]) -> tuple[fg.Pool, list[tuple[str, dict[str, object]]]]:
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
        pool = fg.Pool(f"http://127.0.0.1:{srv.server_port}/v1", "", "ctk_test", timeout=10, retries=0)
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
            ("length", 100, fg.CUT),
            (None, 4096, fg.CUT),
            (None, 4095, ""),
        ):
            with self.subTest(finish=finish, completion=completion):
                pool, _ = self.pool(self.reply("hello", finish, completion))
                res = pool.chat("author", self.MESSAGES, 700)
                self.assertEqual((res["error"], res["text"]), (error, "hello"))

    def test_spent_reply_moves_on_to_another_box(self) -> None:
        pool, asked = self.pool(self.reply("", "length", 4096))
        self.assertEqual(pool.chat("author", self.MESSAGES, 700)["error"], fg.SPENT)
        self.assertEqual(sorted(box for box, _ in asked), ["box-a", "box-b"])


class TestLoopbackEndToEndPipeline(unittest.TestCase):
    def test_cross_box_verification_multilingual_images_publish_and_no_key_leak(self) -> None:
        secret_key = "ctk_test_loopback_secret_value"
        published_capture: dict[str, object] = {}

        class FakeGateway(BaseHTTPRequestHandler):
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
                            {"name": "cedar-box", "status": "online", "node_kind": "dedicated", "capabilities": ["chat"], "models": [{"name": "qwen3.5:9b"}], "slots": 2},
                            {"name": "orca-box", "status": "online", "node_kind": "dedicated", "capabilities": ["chat"], "models": [{"name": "gemma-4-e4b-it"}], "slots": 2},
                            {"name": "print-box", "status": "online", "node_kind": "dedicated", "capabilities": ["images"], "models": [{"name": "z-image-turbo"}], "slots": 1},
                        ],
                    )
                    return
                self._send_json(404, {"error": "not found"})

            def do_POST(self) -> None:  # noqa: N802
                length = int(self.headers.get("Content-Length") or 0)
                body = self.rfile.read(length)
                box = (self.headers.get("X-CT-Box") or "cedar-box").lower()

                if self.path == "/api/showcase":
                    published_capture["auth"] = self.headers.get("Authorization")
                    published_capture["payload"] = json.loads(body.decode("utf-8"))
                    self._send_json(200, {"id": published_capture["payload"]["slug"], "preview_url": "/api/showcase/pnw-field-guide/preview"})
                    return

                if self.path == "/v1/images/generations":
                    self._send_json(
                        200,
                        {
                            "data": [{"b64_json": base64.b64encode(TINY_PNG).decode("ascii")}],
                            "communitytokens": {"node": "print-box", "model": "z-image-turbo"},
                        },
                        {"X-CT-Box": "print-box", "X-CT-Model": "z-image-turbo"},
                    )
                    return

                if self.path == "/v1/chat/completions":
                    req = json.loads(body.decode("utf-8"))
                    sys_msg = str(req["messages"][0]["content"])
                    user_msg = str(req["messages"][1]["content"])

                    if "FIELD-GUIDE AUTHOR" in sys_msg:
                        if "Digital Orca" in user_msg:
                            content = json.dumps(
                                {
                                    "headline": "Pixelated Killer Whale on the Harbour",
                                    "story": (
                                        "Douglas Coupland's Digital Orca rises from Jack Poole Plaza in Downtown Vancouver "
                                        "in crisp black and white aluminum cubes. Installed in 2010, the sculpture frames "
                                        "Burrard Inlet and the North Shore mountains."
                                    ),
                                    "why_it_matters": "The sculpture blends coastal wildlife imagery with digital voxel geometry along the waterfront.",
                                    "walking_tip": "Stroll past the Olympic Cauldron at 1055 Canada Place to view the silhouette against Burrard Inlet.",
                                    "palette_note": "Matte black and bright white aluminum cubes against harbour slate.",
                                    "image_prompt": "Geometric black and white cubed killer whale sculpture on a coastal harbour plaza with mountain silhouettes",
                                }
                            )
                        else:
                            content = json.dumps(VALID_ENTRY)
                    elif "FIELD-GUIDE PEER VERIFIER" in sys_msg:
                        content = json.dumps(
                            {
                                "verdict": "verified",
                                "note": "Year, neighbourhood, materials, and setting match the City of Vancouver record.",
                            }
                        )
                    elif "FIELD-GUIDE TRANSLATOR" in sys_msg:
                        if "Français" in sys_msg:
                            content = json.dumps(
                                {
                                    "headline": "Sculpture civique de Vancouver",
                                    "story": "Cette oeuvre publique emblématique anime la promenade riveraine et accueille les passants toute l'année.",
                                    "walking_tip": "Explorez le site à pied depuis la promenade principale pour admirer les matériaux.",
                                }
                            )
                        elif "Punjabi" in sys_msg:
                            content = json.dumps(
                                {
                                    "headline": "ਵੈਨਕੂਵਰ ਦੀ ਜਨਤਕ ਕਲਾਕ੍ਰਿਤੀ",
                                    "story": "ਇਹ ਪ੍ਰਸਿੱਧ ਜਨਤਕ ਮੂਰਤੀ ਸਮੁੰਦਰੀ ਕੰਢੇ ਦੇ ਪਾਰਕ ਵਿੱਚ ਸੈਲਾਨੀਆਂ ਦਾ ਸਵਾਗਤ ਕਰਦੀ ਹੈ।",
                                    "walking_tip": "ਇਸ ਕਲਾਕ੍ਰਿਤੀ ਨੂੰ ਨੇੜਿਓਂ ਵੇਖਣ ਲਈ ਮੁੱਖ ਪੈਦਲ ਰਸਤੇ ਤੋਂ ਆਓ।",
                                }
                            )
                        else:
                            content = json.dumps(
                                {
                                    "headline": "溫哥華公共藝術地標",
                                    "story": "這座公共雕塑佇立於海岸廣場與公園之間，展現溫哥華獨特的城市風貌。",
                                    "walking_tip": "建議沿著海濱步道慢行，從開闊處欣賞雕塑與山海景致。",
                                }
                            )
                    else:
                        content = "{}"

                    self._send_json(
                        200,
                        {
                            "model": req.get("model") or "test-model",
                            "choices": [{"message": {"role": "assistant", "content": content}, "finish_reason": "stop"}],
                            "usage": {"prompt_tokens": 110, "completion_tokens": 75},
                            "communitytokens": {"node": box, "model": req.get("model") or "test-model"},
                        },
                        {"X-CT-Box": box, "X-CT-Model": req.get("model") or "test-model"},
                    )
                    return

                self._send_json(404, {"error": "unknown route"})

        srv = ThreadingHTTPServer(("127.0.0.1", 0), FakeGateway)
        port = srv.server_address[1]
        th = threading.Thread(target=srv.serve_forever, daemon=True)
        th.start()
        try:
            with tempfile.TemporaryDirectory(prefix="ct-fg-test-") as td:
                td_path = Path(td)
                in_json = td_path / "vancouver-art.json"
                in_json.write_text(json.dumps(SAMPLE_VANCOUVER_PAYLOAD), encoding="utf-8")
                out_dir = td_path / "out"

                old_key = fg.os.environ.get("CT_KEY")
                fg.os.environ["CT_KEY"] = secret_key
                try:
                    rc = fg.main(
                        [
                            "--base-url",
                            f"http://127.0.0.1:{port}/v1",
                            "--boxes-url",
                            f"http://127.0.0.1:{port}/api/boxes",
                            "--showcase-url",
                            f"http://127.0.0.1:{port}/api/showcase",
                            "--input-json",
                            str(in_json),
                            "--limit",
                            "2",
                            "--out",
                            str(out_dir),
                            "--publish",
                        ]
                    )
                finally:
                    if old_key is None:
                        fg.os.environ.pop("CT_KEY", None)
                    else:
                        fg.os.environ["CT_KEY"] = old_key

                self.assertEqual(rc, 0)
                records = json.loads((out_dir / "records.json").read_text(encoding="utf-8"))
                state = json.loads((out_dir / "field-guide.json").read_text(encoding="utf-8"))
                html_text = (out_dir / "field-guide.html").read_text(encoding="utf-8")
                payload_text = (out_dir / "showcase_payload.json").read_text(encoding="utf-8")

                # API key must never leak into any output file.
                for content in (json.dumps(records), json.dumps(state), html_text, payload_text):
                    self.assertNotIn(secret_key, content)

                # Verify cross-box verification routed to a distinct box.
                self.assertEqual(len(state["items"]), 2)
                for it in state["items"]:
                    self.assertEqual(it["verdict"], "verified")
                    self.assertTrue(it["cross_box"])
                    self.assertEqual(it["verification_mode"], "cross-box")
                    self.assertNotEqual(it["author_box"], it["verifier_box"])
                    self.assertEqual(it["image"]["status"], "ok")
                    self.assertEqual(it["image"]["node"], "print-box")
                    self.assertEqual(set(it["translations"].keys()), {"fr", "pa", "zh-Hant"})
                    self.assertTrue(all(t["status"] == "ok" for t in it["translations"].values()))

                # Verify strict zero-script HTML, print stylesheet, multilingual <details>, and Open Data licence.
                self.assertNotIn("<script", html_text.lower())
                self.assertIn("@media print", html_text)
                self.assertIn("<details class=\"lang-reader\">", html_text)
                self.assertIn("Français", html_text)
                self.assertIn("ਪੰਜਾਬੀ", html_text)
                self.assertIn("繁體中文", html_text)
                self.assertIn("Open Government Licence - Vancouver", html_text)
                self.assertIn("Measured Distributed Compute", html_text)
                self.assertLess(len(html_text.encode("utf-8")), fg.MAX_SHOWCASE_HTML_BYTES)

                # Verify --publish payload shape matches internal/gateway/showcase.go.
                self.assertEqual(published_capture.get("auth"), f"Bearer {secret_key}")
                pub_payload = published_capture.get("payload")
                assert isinstance(pub_payload, dict)
                self.assertEqual(pub_payload["slug"], "pnw-field-guide")
                self.assertEqual(pub_payload["item_count"], 2)
                self.assertTrue(len(pub_payload["nodes"]) >= 2)
                self.assertIn("html", pub_payload)
                self.assertLessEqual(len(pub_payload["title"]), fg.MAX_SHOWCASE_TITLE)
                self.assertLessEqual(len(pub_payload["summary"]), fg.MAX_SHOWCASE_SUMMARY)
        finally:
            srv.shutdown()
            srv.server_close()

    def test_single_box_labels_same_box_and_offline_image_renders_typographic_plate(self) -> None:
        class SingleBoxGateway(BaseHTTPRequestHandler):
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
                            {"name": "solo-box", "status": "online", "node_kind": "dedicated", "capabilities": ["chat"], "models": [{"name": "qwen3.5:9b"}], "slots": 1},
                        ],
                    )
                    return
                self._send_json(404, {"error": "not found"})

            def do_POST(self) -> None:  # noqa: N802
                length = int(self.headers.get("Content-Length") or 0)
                req = json.loads(self.rfile.read(length).decode("utf-8"))
                sys_msg = str(req["messages"][0]["content"])
                if "FIELD-GUIDE AUTHOR" in sys_msg:
                    content = json.dumps(VALID_ENTRY)
                else:
                    content = json.dumps({"verdict": "verified", "note": "Matches record."})
                self._send_json(
                    200,
                    {
                        "model": "qwen3.5:9b",
                        "choices": [{"message": {"role": "assistant", "content": content}, "finish_reason": "stop"}],
                        "usage": {"prompt_tokens": 90, "completion_tokens": 60},
                    },
                    {"X-CT-Box": "solo-box", "X-CT-Model": "qwen3.5:9b"},
                )

        srv = ThreadingHTTPServer(("127.0.0.1", 0), SingleBoxGateway)
        port = srv.server_address[1]
        th = threading.Thread(target=srv.serve_forever, daemon=True)
        th.start()
        try:
            with tempfile.TemporaryDirectory(prefix="ct-fg-solo-") as td:
                td_path = Path(td)
                in_json = td_path / "one.json"
                in_json.write_text(json.dumps([SAMPLE_VANCOUVER_PAYLOAD["results"][0]]), encoding="utf-8")
                out_dir = td_path / "out"

                old_key = fg.os.environ.get("CT_KEY")
                fg.os.environ["CT_KEY"] = "ctk_test_solo"
                try:
                    rc = fg.main(
                        [
                            "--base-url",
                            f"http://127.0.0.1:{port}/v1",
                            "--boxes-url",
                            f"http://127.0.0.1:{port}/api/boxes",
                            "--input-json",
                            str(in_json),
                            "--languages",
                            "",
                            "--limit",
                            "1",
                            "--out",
                            str(out_dir),
                        ]
                    )
                finally:
                    if old_key is None:
                        fg.os.environ.pop("CT_KEY", None)
                    else:
                        fg.os.environ["CT_KEY"] = old_key

                self.assertEqual(rc, 0)
                state = json.loads((out_dir / "field-guide.json").read_text(encoding="utf-8"))
                html_text = (out_dir / "field-guide.html").read_text(encoding="utf-8")
                it = state["items"][0]
                self.assertFalse(it["cross_box"])
                self.assertEqual(it["verification_mode"], "same-box")
                self.assertEqual(it["image"]["status"], "typographic_fallback")
                self.assertIn("Same-Box Verified", html_text)
                self.assertIn("Typographic Specimen Plate", html_text)
        finally:
            srv.shutdown()
            srv.server_close()

    def test_publish_rejects_oversized_html(self) -> None:
        with tempfile.TemporaryDirectory(prefix="ct-fg-size-") as td:
            p = Path(td) / "oversized.json"
            p.write_text(
                json.dumps({"slug": "pnw-field-guide", "title": "Too Big", "html": "x" * (fg.MAX_SHOWCASE_HTML_BYTES + 10)}),
                encoding="utf-8",
            )
            with self.assertRaises(RuntimeError) as ctx:
                fg.publish_showcase(p, "http://127.0.0.1:1/api/showcase", "ctk_test")
            self.assertIn("4 MiB", str(ctx.exception))


if __name__ == "__main__":
    unittest.main(verbosity=2)
