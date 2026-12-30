from __future__ import annotations

import asyncio
import base64
import gzip
import hashlib
import hmac
import json
import threading
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from wukongim_ai_backend import (
    WuKongBackendClient,
    WuKongHttpError,
    WuKongSendRejectedError,
    decode_offline_recipients,
    verify_webhook_signature,
)


class _MockServer:
    def __init__(self, handler_fn):
        self._handler_fn = handler_fn
        outer = self

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self):  # noqa: N802
                length = int(self.headers.get("Content-Length", "0"))
                raw = self.rfile.read(length).decode("utf-8")
                status, headers, body = outer._handler_fn("POST", self.path, raw)
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                for k, v in (headers or {}).items():
                    self.send_header(k, v)
                self.end_headers()
                self.wfile.write(body.encode("utf-8"))

            def do_GET(self):  # noqa: N802
                status, headers, body = outer._handler_fn("GET", self.path, "")
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                for k, v in (headers or {}).items():
                    self.send_header(k, v)
                self.end_headers()
                self.wfile.write(body.encode("utf-8"))

            def log_message(self, fmt, *args):
                return

        self._httpd = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.api_url = f"http://127.0.0.1:{self._httpd.server_address[1]}"
        self._thread = threading.Thread(target=self._httpd.serve_forever, daemon=True)

    def __enter__(self):
        self._thread.start()
        return self

    def __exit__(self, exc_type, exc, tb):
        self._httpd.shutdown()
        self._httpd.server_close()


class AiStreamBackendTests(unittest.TestCase):
    def test_send_message_base64_63bit_id_503_idempotent_retry_and_error_hint(self):
        calls = []

        def handle(method, path, raw):
            parsed = json.loads(raw)
            calls.append((path, parsed))
            if len(calls) == 1:
                return 503, {}, '{"error":"retry required"}'
            if len(calls) == 2:
                return (
                    200,
                    {},
                    f'{{"client_msg_no":"{parsed["client_msg_no"]}","message_id":2138152361024032769,"message_seq":9,"reason":1}}',
                )
            return (
                400,
                {"X-WK-Error-Hint": "provide non-empty channel_id and channel_type"},
                '{"error":"invalid request"}',
            )

        with _MockServer(handle) as srv:
            client = WuKongBackendClient(api_url=srv.api_url, retry_base_delay_ms=5)
            ack = client.send_message(
                from_uid="bot",
                channel_id="room-1",
                channel_type=12,
                payload={"type": 1, "content": "Hello Python"},
                wake_uids=["agent-coder"],
            )
            self.assertEqual(len(calls), 2)
            self.assertEqual(calls[0][1]["client_msg_no"], calls[1][1]["client_msg_no"])
            decoded_payload = json.loads(
                base64.b64decode(calls[1][1]["payload"]).decode("utf-8")
            )
            self.assertEqual(decoded_payload, {"type": 1, "content": "Hello Python"})
            self.assertEqual(calls[1][1]["agent_routing"], {"wake_uids": ["agent-coder"]})
            self.assertEqual(ack.message_id, "2138152361024032769")
            self.assertEqual(ack.message_seq, 9)
            self.assertEqual(ack.reason_code, 1)

            with self.assertRaises(WuKongHttpError) as ctx:
                client.send_message(
                    from_uid="bot",
                    channel_id="",
                    channel_type=0,
                    payload="bad",
                )
            self.assertEqual(ctx.exception.status, 400)
            self.assertIn("channel_id", ctx.exception.hint)
            self.assertIn("X-WK-Error-Hint", str(ctx.exception))

    def test_async_stream_coalescing_cancel_error_and_reason_rejection(self):
        requests = []
        reject_next_send = False

        def handle(method, path, raw):
            parsed = json.loads(raw)
            requests.append((path, parsed))
            if path == "/message/send":
                reason = 31 if reject_next_send else 1
                return (
                    200,
                    {},
                    f'{{"client_msg_no":"{parsed["client_msg_no"]}","message_id":9007199254740993,"message_seq":1,"reason":{reason}}}',
                )
            return (
                200,
                {},
                json.dumps(
                    {
                        "status": 200,
                        "data": {
                            "client_msg_no": parsed["client_msg_no"],
                            "event_key": parsed.get("event_key", "main"),
                            "event_id": parsed["event_id"],
                            "msg_event_seq": len(requests),
                            "stream_status": "closed"
                            if parsed["event_type"] == "stream.finish"
                            else "open",
                        },
                    }
                ),
            )

        async def run_cases(api_url: str):
            nonlocal reject_next_send
            client = WuKongBackendClient(api_url=api_url)

            async def fast_tokens():
                for part in ["Fast ", "async ", "Python ", "stream!"]:
                    yield part

            res = await client.pipe_text_stream_async(
                from_uid="planner",
                channel_id="swarm-1",
                channel_type=12,
                stream=fast_tokens(),
                flush_interval_ms=50,
                wake_uids=["reviewer"],
            )
            self.assertEqual(res.status, "completed")
            self.assertEqual(res.text, "Fast async Python stream!")
            self.assertEqual(res.message_id, "9007199254740993")
            deltas = [
                body
                for p, body in requests
                if p == "/message/event" and body["event_type"] == "stream.delta"
            ]
            self.assertEqual(len(deltas), 1)
            self.assertEqual(deltas[0]["payload"]["delta"], "Fast async Python stream!")
            finishes = [
                body
                for p, body in requests
                if p == "/message/event" and body["event_type"] == "stream.finish"
            ]
            self.assertEqual(finishes[0]["wake_uids"], ["reviewer"])
            self.assertNotIn("agent_routing", finishes[0])

            # Cancellation closes stream cleanly with stream.cancel -> stream.finish
            requests.clear()
            cancel_ev = threading.Event()

            async def cancellable():
                yield "Halfway "
                cancel_ev.set()
                yield "ignored"

            cancelled = await client.pipe_text_stream_async(
                from_uid="bot",
                channel_id="alice",
                channel_type=1,
                stream=cancellable(),
                cancel_event=cancel_ev,
                flush_interval_ms=0,
            )
            self.assertEqual(cancelled.status, "cancelled")
            self.assertEqual(cancelled.text, "Halfway ")
            self.assertEqual(
                [b["event_type"] for p, b in requests if p == "/message/event"],
                ["stream.open", "stream.delta", "stream.cancel", "stream.finish"],
            )

            # Exception closes stream cleanly with stream.error -> stream.finish
            requests.clear()

            async def broken():
                yield "Partial"
                raise RuntimeError("llm rate limit")

            with self.assertRaisesRegex(RuntimeError, "llm rate limit"):
                await client.pipe_text_stream_async(
                    from_uid="bot",
                    channel_id="alice",
                    channel_type=1,
                    stream=broken(),
                    flush_interval_ms=0,
                )
            self.assertEqual(
                [b["event_type"] for p, b in requests if p == "/message/event"],
                ["stream.open", "stream.delta", "stream.error", "stream.finish"],
            )

            # Reason != 1 fails closed before any /message/event call
            requests.clear()
            reject_next_send = True
            with self.assertRaises(WuKongSendRejectedError) as rej:
                await client.pipe_text_stream_async(
                    from_uid="planner",
                    channel_id="swarm-1",
                    channel_type=12,
                    stream=fast_tokens(),
                )
            self.assertEqual(rej.exception.reason_code, 31)
            self.assertEqual(
                len([1 for p, _ in requests if p == "/message/event"]), 0
            )

        with _MockServer(handle) as srv:
            asyncio.run(run_cases(srv.api_url))

    def test_webhook_hmac_verification_and_offline_gzip_recipients(self):
        secret = "wk-py-secret"
        raw_body = '{"event":"msg.offline","message_idstr":"2138152361024032769"}'
        ts = "1767000000"
        sig = "sha256=" + hmac.new(
            secret.encode("utf-8"),
            f"{ts}.{raw_body}".encode("utf-8"),
            hashlib.sha256,
        ).hexdigest()

        self.assertTrue(
            verify_webhook_signature(
                raw_body=raw_body,
                timestamp_header=ts,
                signature_header=sig,
                secret=secret,
                now_seconds=1767000050,
            )
        )
        self.assertFalse(
            verify_webhook_signature(
                raw_body=raw_body,
                timestamp_header=ts,
                signature_header=sig,
                secret=secret,
                now_seconds=1767001000,
            )
        )
        self.assertFalse(
            verify_webhook_signature(
                raw_body=raw_body + "x",
                timestamp_header=ts,
                signature_header=sig,
                secret=secret,
                now_seconds=1767000010,
            )
        )

        compressed = base64.b64encode(
            gzip.compress(json.dumps(["u1", "u2"]).encode("utf-8"))
        ).decode("ascii")
        self.assertEqual(
            decode_offline_recipients({"compress_to_uids": compressed}), ["u1", "u2"]
        )
        self.assertEqual(
            decode_offline_recipients({"to_uids": ["bob"]}), ["bob"]
        )
        # Edge cases: Unicode superscript digits, non-string headers, negative skew, invalid base64
        self.assertFalse(
            verify_webhook_signature(
                raw_body=raw_body,
                timestamp_header="176700000²",
                signature_header=sig,
                secret=secret,
                now_seconds=1767000010,
            )
        )
        self.assertFalse(
            verify_webhook_signature(
                raw_body=raw_body,
                timestamp_header=1767000000,  # type: ignore[arg-type]
                signature_header=sig,
                secret=secret,
                now_seconds=1767000010,
            )
        )
        self.assertFalse(
            verify_webhook_signature(
                raw_body=raw_body,
                timestamp_header=ts,
                signature_header=sig,
                secret=secret,
                max_skew_seconds=-1,
                now_seconds=1767000010,
            )
        )
        with self.assertRaises(ValueError):
            decode_offline_recipients({"compress_to_uids": "not!valid!base64!!!"})

    def test_slow_cancel_reason_zero_bare_str_and_multilane_sync(self):
        events = []

        def handle(method, path, raw):
            parsed = json.loads(raw)
            if path == "/message/event":
                events.append(parsed)
            if path == "/message/send":
                reason = 0 if parsed.get("client_msg_no") == "reason-zero" else 1
                return (
                    200,
                    {},
                    f'{{"client_msg_no":"{parsed["client_msg_no"]}","message_id":303,"message_seq":4,"reason":{reason}}}',
                )
            if path == "/channel/messagesync":
                return (
                    200,
                    {},
                    '{"more":0,"messages":[{"message_id":9007199254740997,"message_seq":4,"client_msg_no":"m-multi","from_uid":"bot","timestamp":1,"payload":"","event_meta":{"completed":true,"events":[{"event_key":"analysis","snapshot":{"kind":"text","text":"Hidden"}},{"event_key":"main","snapshot":{"kind":"text","text":"Main lane answer"}}]}}]}',
                )
            return (
                200,
                {},
                '{"status":200,"data":{"client_msg_no":"m","event_id":"e","event_key":"main","msg_event_seq":1,"stream_status":"open"}}',
            )

        async def run_cases(api_url: str):
            client = WuKongBackendClient(api_url=api_url)

            # 1. reason=0 must not be coerced into reason=1
            ack_zero = client.send_message(
                from_uid="bot",
                channel_id="alice",
                channel_type=1,
                client_msg_no="reason-zero",
                payload="hello",
            )
            self.assertEqual(ack_zero.reason_code, 0)

            # 2. cancel_event firing while awaiting a slow 10s token must abort promptly
            cancel_ev = threading.Event()

            async def slow_stream():
                yield "Fast "
                await asyncio.sleep(10)
                yield "never"

            loop = asyncio.get_running_loop()
            started = loop.time()
            loop.call_later(0.05, cancel_ev.set)
            res = await client.pipe_text_stream_async(
                from_uid="bot",
                channel_id="alice",
                channel_type=1,
                stream=slow_stream(),
                cancel_event=cancel_ev,
                flush_interval_ms=5,
            )
            elapsed = loop.time() - started
            self.assertEqual(res.status, "cancelled")
            self.assertEqual(res.text, "Fast ")
            self.assertLess(elapsed, 1.5)
            self.assertEqual(
                [e["event_type"] for e in events],
                ["stream.open", "stream.delta", "stream.cancel", "stream.finish"],
            )

            # 3. Bare string must be sent as one chunk, not split character-by-character
            events.clear()
            bare = await client.pipe_text_stream_async(
                from_uid="bot",
                channel_id="alice",
                channel_type=1,
                stream="Hello",
                flush_interval_ms=0,
            )
            deltas = [e["payload"]["delta"] for e in events if e["event_type"] == "stream.delta"]
            self.assertEqual(bare.text, "Hello")
            self.assertEqual(deltas, ["Hello"])

            # 4. Multi-lane sync prefers event_key == "main" and falls back to message_id
            synced = client.sync_channel_messages(
                login_uid="alice", channel_id="bot", channel_type=1
            )
            self.assertEqual(synced.messages[0].stream_text, "Main lane answer")
            self.assertEqual(synced.messages[0].message_id, "9007199254740997")

        with _MockServer(handle) as srv:
            asyncio.run(run_cases(srv.api_url))


if __name__ == "__main__":
    unittest.main()
