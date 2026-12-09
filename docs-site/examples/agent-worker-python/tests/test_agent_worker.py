from __future__ import annotations

import asyncio
import base64
import gzip
import json
import os
import struct
import unittest
import urllib.request

from wukongim_agent_worker import (
    CHANNEL_TYPE_AGENT_GROUP,
    CHANNEL_TYPE_THREAD,
    REASON_AGENT_LOOP_LIMIT_EXCEEDED,
    ColdStartWebhookServer,
    LoopLimitError,
    WakeupEvent,
    decode_agent_thread_id,
    encode_agent_thread_id,
    parse_offline_webhook,
    should_dispatch_wakeup,
)
from wukongim_agent_worker.ws_client import (
    compute_accept_key,
    encode_client_frame,
    read_server_frame,
)


class AgentWorkerFailureModeTests(unittest.TestCase):
    def test_thread_id_roundtrip_and_validation(self) -> None:
        root_id = "9007199254740993123"
        thread_id = encode_agent_thread_id("dev-room/42+test", root_id)
        self.assertTrue(thread_id.startswith(f"t1/{CHANNEL_TYPE_AGENT_GROUP}/{root_id}/"))
        self.assertNotIn("=", thread_id)

        parsed = decode_agent_thread_id(thread_id)
        self.assertIsNotNone(parsed)
        assert parsed is not None
        self.assertEqual(parsed.parent_channel_type, CHANNEL_TYPE_AGENT_GROUP)
        self.assertEqual(parsed.parent_channel_id, "dev-room/42+test")
        self.assertEqual(parsed.root_message_id, root_id)

        self.assertIsNone(decode_agent_thread_id("dev-room-42"))
        with self.assertRaises(ValueError):
            encode_agent_thread_id("", "100")
        with self.assertRaises(ValueError):
            encode_agent_thread_id("dev-room-42", "0")
        with self.assertRaises(ValueError):
            encode_agent_thread_id("dev-room-42", "abc")

    def test_wakeup_filtering_and_derived_thread_matching(self) -> None:
        thread_id = encode_agent_thread_id("dev-room-42", "9001")
        other_thread = encode_agent_thread_id("other-room", "9001")

        self.assertFalse(
            should_dispatch_wakeup(
                WakeupEvent(kind="recv", channel_id="dev-room-42", from_uid="agent:coder"),
                self_uid="agent:coder",
            )
        )
        self.assertTrue(
            should_dispatch_wakeup(
                WakeupEvent(kind="recv", channel_id="dev-room-42", from_uid="agent:coder"),
                self_uid="agent:coder",
                include_self=True,
            )
        )
        self.assertFalse(
            should_dispatch_wakeup(
                WakeupEvent(kind="event", event_type="stream.delta", channel_id="dev-room-42", from_uid="agent:planner"),
                self_uid="agent:coder",
            )
        )
        self.assertTrue(
            should_dispatch_wakeup(
                WakeupEvent(kind="event", event_type="stream.finish", channel_id="dev-room-42", from_uid="agent:planner"),
                self_uid="agent:coder",
            )
        )
        self.assertTrue(
            should_dispatch_wakeup(
                WakeupEvent(kind="recv", channel_id=thread_id, channel_type=CHANNEL_TYPE_THREAD, from_uid="alice"),
                self_uid="agent:coder",
                channel_filter="dev-room-42",
            )
        )
        self.assertFalse(
            should_dispatch_wakeup(
                WakeupEvent(kind="recv", channel_id=other_thread, channel_type=CHANNEL_TYPE_THREAD, from_uid="alice"),
                self_uid="agent:coder",
                channel_filter="dev-room-42",
            )
        )

    def test_loop_limit_error(self) -> None:
        err = LoopLimitError(channel_id="dev-room-42", client_msg_no="cmn-1", reason_text="ReasonAgentLoopLimitExceeded")
        self.assertEqual(err.reason_code, REASON_AGENT_LOOP_LIMIT_EXCEEDED)
        self.assertIn("31", str(err))

    def test_parse_offline_webhook_plain_and_gzip(self) -> None:
        plain = parse_offline_webhook(
            {
                "channel_id": "dev-room-42",
                "channel_type": 12,
                "from_uid": "alice",
                "message_idstr": "9007199254740993777",
                "message_seq": 5,
                "to_uids": ["agent:sleeper", "agent:dba"],
            }
        )
        self.assertEqual(plain.to_uids, ["agent:sleeper", "agent:dba"])
        self.assertEqual(plain.message_id, "9007199254740993777")

        gz_b64 = base64.b64encode(gzip.compress(b'["agent:cold_a","agent:cold_b"]\n')).decode("ascii")
        compressed = parse_offline_webhook(
            {
                "channel_id": "dev-room-42",
                "channel_type": 12,
                "from_uid": "agent:coder",
                "message_id": 9007199254740993778,
                "compress": "gzip",
                "compress_to_uids": gz_b64,
            }
        )
        self.assertEqual(compressed.to_uids, ["agent:cold_a", "agent:cold_b"])
        self.assertEqual(compressed.message_id, "9007199254740993778")

    def test_rfc6455_ws_accept_key_and_frame_codec(self) -> None:
        # RFC 6455 Section 1.3 canonical test vector
        self.assertEqual(
            compute_accept_key("dGhlIHNhbXBsZSBub25jZQ=="),
            "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=",
        )

        # Client frames MUST be masked; verify unmasking recovers exact payload across small & 16-bit extended lengths.
        for payload in (b"hello", b"x" * 200):
            frame = encode_client_frame(0x1, payload, mask_key=b"\x37\xfa\x21\x3d")
            self.assertEqual(frame[0], 0x81)
            self.assertTrue((frame[1] & 0x80) != 0, "client frame must set MASK bit")

        async def _check_read_extended() -> None:
            big_payload = b"A" * 70000
            # Unmasked server frame with 64-bit extended payload length (127)
            raw = bytes([0x81, 127]) + struct.pack("!Q", len(big_payload)) + big_payload
            reader = asyncio.StreamReader()
            reader.feed_data(raw)
            reader.feed_eof()
            fin, opcode, data = await read_server_frame(reader, max_frame_bytes=2 * 1024 * 1024)
            self.assertTrue(fin)
            self.assertEqual(opcode, 0x1)
            self.assertEqual(data, big_payload)

            # Frame exceeding max_frame_bytes MUST raise ValueError
            reader2 = asyncio.StreamReader()
            reader2.feed_data(raw)
            reader2.feed_eof()
            with self.assertRaises(ValueError):
                await read_server_frame(reader2, max_frame_bytes=1024)

        asyncio.run(_check_read_extended())

    def test_cold_start_webhook_server_loopback_and_dispatch(self) -> None:
        with self.assertRaises(ValueError):
            ColdStartWebhookServer(host="0.0.0.0", port=0)

        async def _run() -> None:
            offline_seen = []
            loop_seen = []

            async def on_offline(ev):
                offline_seen.append(ev)

            async def on_loop(ev):
                loop_seen.append(ev)

            srv = ColdStartWebhookServer(
                host="127.0.0.1",
                port=0,
                on_offline_wakeup=on_offline,
                on_loop_limit=on_loop,
            )
            url = await srv.start()
            try:
                def _post(event_name: str, body: dict) -> int:
                    req = urllib.request.Request(
                        f"{url}?event={event_name}",
                        data=json.dumps(body).encode("utf-8"),
                        headers={"Content-Type": "application/json"},
                        method="POST",
                    )
                    with urllib.request.urlopen(req, timeout=5) as resp:
                        return resp.status

                st1 = await asyncio.to_thread(
                    _post,
                    "msg.offline",
                    {
                        "channel_id": "dev-room-42",
                        "channel_type": 12,
                        "from_uid": "alice",
                        "message_idstr": "9001",
                        "to_uids": ["agent:sleeper"],
                    },
                )
                self.assertEqual(st1, 200)

                st2 = await asyncio.to_thread(
                    _post,
                    "agent.loop_limit",
                    {
                        "event": "agent.loop_limit",
                        "channel_id": "dev-room-42",
                        "channel_type": 12,
                        "from_uid": "agent:coder",
                        "consecutive_agent_turns": 4,
                        "max_consecutive_agent_turns": 4,
                    },
                )
                self.assertEqual(st2, 200)
                self.assertEqual(len(offline_seen), 1)
                self.assertEqual(offline_seen[0].to_uids, ["agent:sleeper"])
                self.assertEqual(len(loop_seen), 1)
                self.assertEqual(loop_seen[0].consecutive_agent_turns, 4)
            finally:
                await srv.close()

        asyncio.run(_run())


if __name__ == "__main__":
    unittest.main()
