"""Zero-dependency trusted-backend client and AI text-stream bridge for WuKongIM v3."""

from __future__ import annotations

import asyncio
import base64
import binascii
import gzip
import hashlib
import hmac
import io
import json
import math
import os
import re
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
from collections.abc import AsyncIterable, Callable, Iterable
from dataclasses import dataclass
from typing import Any, Literal

CHANNEL_TYPE_PERSON = 1
CHANNEL_TYPE_GROUP = 2
CHANNEL_TYPE_VISITORS = 10
CHANNEL_TYPE_AGENT = 11
CHANNEL_TYPE_AGENT_GROUP = 12
CHANNEL_TYPE_THREAD = 13

SETTING_STREAM = 2
REASON_SUCCESS = 1
REASON_AGENT_LOOP_LIMIT_EXCEEDED = 31

_MAX_OFFLINE_GZIP_BYTES = 4 * 1024 * 1024
_MESSAGE_IDSTR_RE = re.compile(r'"message_idstr"\s*:\s*"(\d+)"')
_MESSAGE_ID_RAW_RE = re.compile(r'"message_id"\s*:\s*(\d+)')
_ITER_END = object()


class WuKongHttpError(RuntimeError):
    """Wraps non-2xx WuKongIM HTTP API responses and surfaces X-WK-Error-Hint."""

    def __init__(self, *, status: int, path: str, body: str, hint: str = "") -> None:
        suffix = f" [X-WK-Error-Hint: {hint}]" if hint else ""
        super().__init__(f"WuKongIM HTTP {status} on {path}: {body}{suffix}")
        self.status = status
        self.path = path
        self.body = body
        self.hint = hint


class WuKongSendRejectedError(RuntimeError):
    """Raised when POST /message/send returns HTTP 200 with reason != 1."""

    def __init__(
        self,
        *,
        reason_code: int,
        channel_id: str,
        channel_type: int,
        client_msg_no: str,
        message_id: str,
        message_seq: int,
    ) -> None:
        super().__init__(
            f"WuKongIM rejected message send on channel {channel_id} "
            f"(type={channel_type}, client_msg_no={client_msg_no}): reason={reason_code}"
        )
        self.reason_code = reason_code
        self.channel_id = channel_id
        self.channel_type = channel_type
        self.client_msg_no = client_msg_no
        self.message_id = message_id
        self.message_seq = message_seq


@dataclass(frozen=True)
class SendMessageAck:
    client_msg_no: str
    message_id: str
    message_seq: int
    reason_code: int
    thread_channel_id: str | None = None
    thread_channel_type: int | None = None


@dataclass(frozen=True)
class PipeTextStreamResult:
    status: Literal["completed", "cancelled"]
    channel_id: str
    channel_type: int
    client_msg_no: str
    message_id: str
    message_seq: int
    deltas_sent: int
    text: str


@dataclass(frozen=True)
class SyncedChannelMessage:
    message_id: str
    message_seq: int
    client_msg_no: str
    from_uid: str
    timestamp: int
    payload_text: str
    payload: Any
    event_meta: dict[str, Any] | None
    stream_completed: bool
    stream_text: str | None


@dataclass(frozen=True)
class SyncMessagesPage:
    more: int
    messages: list[SyncedChannelMessage]


def encode_payload_base64(payload: Any) -> str:
    """Encodes bytes, UTF-8 text, or JSON-serializable values as standard Base64."""
    if isinstance(payload, (bytes, bytearray)):
        raw = bytes(payload)
    elif isinstance(payload, str):
        raw = payload.encode("utf-8")
    else:
        raw = json.dumps(
            {} if payload is None else payload, separators=(",", ":"), ensure_ascii=False
        ).encode("utf-8")
    return base64.b64encode(raw).decode("ascii")


def extract_raw_decimal_message_id(raw_json_text: str) -> str:
    """Extracts 63-bit Snowflake message_id digits as a decimal string."""
    if not raw_json_text:
        return ""
    match_str = _MESSAGE_IDSTR_RE.search(raw_json_text)
    if match_str:
        return match_str.group(1)
    match_int = _MESSAGE_ID_RAW_RE.search(raw_json_text)
    return match_int.group(1) if match_int else ""


def verify_webhook_signature(
    *,
    raw_body: str | bytes,
    timestamp_header: str | None,
    signature_header: str | None,
    secret: str,
    max_skew_seconds: int = 300,
    now_seconds: int | None = None,
) -> bool:
    """Verifies WuKongIM X-WK-Timestamp + X-WK-Signature (sha256=<hex>) in constant time."""
    if (
        not isinstance(secret, str)
        or not secret
        or not isinstance(timestamp_header, str)
        or not isinstance(signature_header, str)
    ):
        return False
    if not isinstance(max_skew_seconds, (int, float)) or isinstance(max_skew_seconds, bool):
        return False
    if not math.isfinite(max_skew_seconds) or max_skew_seconds < 0:
        return False
    ts_text = timestamp_header.strip()
    if not ts_text or not ts_text.isascii() or not ts_text.isdigit():
        return False
    ts_val = int(ts_text)
    now_val = int(time.time()) if now_seconds is None else now_seconds
    if not isinstance(now_val, (int, float)) or isinstance(now_val, bool) or not math.isfinite(now_val):
        return False
    if abs(now_val - ts_val) > max_skew_seconds:
        return False

    body_bytes = (
        raw_body if isinstance(raw_body, (bytes, bytearray)) else str(raw_body).encode("utf-8")
    )
    mac = hmac.new(secret.encode("utf-8"), digestmod=hashlib.sha256)
    mac.update(f"{ts_text}.".encode("utf-8"))
    mac.update(body_bytes)
    expected = f"sha256={mac.hexdigest()}"
    return hmac.compare_digest(signature_header.strip(), expected)


def decode_offline_recipients(webhook_payload: dict[str, Any] | None) -> list[str]:
    """Unpacks msg.offline recipient UIDs from plain to_uids or gzipped compress_to_uids."""
    if not isinstance(webhook_payload, dict):
        return []
    compressed_b64 = webhook_payload.get("compress_to_uids")
    if isinstance(compressed_b64, str) and compressed_b64:
        try:
            compressed = base64.b64decode(compressed_b64, validate=True)
        except (binascii.Error, ValueError) as err:
            raise ValueError("invalid Base64 in compress_to_uids") from err
        with gzip.GzipFile(fileobj=io.BytesIO(compressed)) as gz:
            unzipped = gz.read(_MAX_OFFLINE_GZIP_BYTES + 1)
        if len(unzipped) > _MAX_OFFLINE_GZIP_BYTES:
            raise ValueError("compress_to_uids exceeds 4 MiB decompressed safety limit")
        parsed = json.loads(unzipped.decode("utf-8"))
        return [str(u) for u in parsed] if isinstance(parsed, list) else []
    plain = webhook_payload.get("to_uids")
    return [str(u) for u in plain] if isinstance(plain, list) else []


def _normalize_ws_url(raw_addr: str) -> str:
    trimmed = raw_addr.strip()
    if not trimmed:
        return ""
    if trimmed.startswith(("ws://", "wss://")):
        return trimmed
    return f"ws://{trimmed}"


def _pick_primary_event_lane(events: Any) -> dict[str, Any] | None:
    if not isinstance(events, list) or not events:
        return None
    for lane in events:
        if isinstance(lane, dict) and lane.get("event_key") == "main":
            return lane
    return events[0] if isinstance(events[0], dict) else None


class WuKongBackendClient:
    """Zero-dependency trusted-backend client for the WuKongIM v3 HTTP API."""

    def __init__(
        self,
        *,
        api_url: str | None = None,
        request_timeout_sec: float = 10.0,
        max_retries: int = 3,
        retry_base_delay_ms: int = 80,
        headers: dict[str, str] | None = None,
    ) -> None:
        resolved_url = api_url or os.environ.get("WK_API_URL") or "http://127.0.0.1:5001"
        self.api_url = resolved_url.rstrip("/")
        self.request_timeout_sec = request_timeout_sec
        self.max_retries = max(0, max_retries)
        self.retry_base_delay_ms = max(1, retry_base_delay_ms)
        self.default_headers = dict(headers or {})

    def _request_raw(self, method: str, path: str, body_obj: dict[str, Any] | None = None) -> str:
        payload_bytes = (
            json.dumps(body_obj, separators=(",", ":"), ensure_ascii=False).encode("utf-8")
            if body_obj is not None
            else None
        )
        req_headers = dict(self.default_headers)
        if payload_bytes is not None:
            req_headers["Content-Type"] = "application/json"

        attempt = 0
        while True:
            req = urllib.request.Request(
                url=f"{self.api_url}{path}",
                data=payload_bytes,
                headers=req_headers,
                method=method,
            )
            try:
                with urllib.request.urlopen(req, timeout=self.request_timeout_sec) as resp:
                    return resp.read().decode("utf-8")
            except urllib.error.HTTPError as err:
                err_body = err.read().decode("utf-8", errors="replace")
                if err.code == 503 and attempt < self.max_retries:
                    attempt += 1
                    time.sleep((self.retry_base_delay_ms * (2 ** (attempt - 1))) / 1000.0)
                    continue
                hint = err.headers.get("X-WK-Error-Hint", "") if err.headers else ""
                raise WuKongHttpError(
                    status=err.code,
                    path=path,
                    body=err_body,
                    hint=hint,
                ) from err

    def provision_device_token(
        self,
        *,
        uid: str,
        token: str,
        device_flag: int = 1,
        device_level: int = 1,
        device_id: str | None = None,
    ) -> dict[str, Any]:
        body: dict[str, Any] = {
            "uid": uid,
            "token": token,
            "device_flag": device_flag,
            "device_level": device_level,
        }
        if device_id:
            body["device_id"] = device_id
        raw = self._request_raw("POST", "/user/token", body)
        return json.loads(raw) if raw else {"status": 200}

    def resolve_route(self, uid: str) -> dict[str, str]:
        encoded_uid = urllib.parse.quote(uid, safe="")
        raw = self._request_raw("GET", f"/route?uid={encoded_uid}")
        parsed = json.loads(raw)
        ws_addr = str(parsed.get("ws_addr") or "")
        wss_addr = str(parsed.get("wss_addr") or "")
        return {
            "tcp_addr": str(parsed.get("tcp_addr") or ""),
            "ws_addr": ws_addr,
            "wss_addr": wss_addr,
            "ws_url": _normalize_ws_url(wss_addr or ws_addr),
        }

    def ensure_channel(
        self,
        *,
        channel_id: str,
        channel_type: int = CHANNEL_TYPE_GROUP,
        subscribers: list[str] | None = None,
        member_specs: list[dict[str, Any]] | None = None,
        agent_group_policy: dict[str, Any] | None = None,
        reset: bool = False,
    ) -> dict[str, Any]:
        body: dict[str, Any] = {
            "channel_id": channel_id,
            "channel_type": channel_type,
            "reset": 1 if reset else 0,
        }
        if subscribers is not None:
            body["subscribers"] = subscribers
        if member_specs is not None:
            body["member_specs"] = member_specs
        if agent_group_policy is not None:
            body["agent_group_policy"] = agent_group_policy
        raw = self._request_raw("POST", "/channel", body)
        return json.loads(raw) if raw else {"status": 200}

    def send_message(
        self,
        *,
        from_uid: str,
        channel_id: str,
        channel_type: int,
        payload: Any,
        client_msg_no: str | None = None,
        setting: int = 0,
        header: dict[str, int] | None = None,
        thread_root_message_id: str | None = None,
        wake_uids: list[str] | None = None,
        wake_all: bool | None = None,
        trace_id: str | None = None,
        causation_msg_id: str | None = None,
        hop_depth: int | None = None,
    ) -> SendMessageAck:
        msg_no = client_msg_no or f"msg-{uuid.uuid4()}"
        body: dict[str, Any] = {
            "from_uid": from_uid,
            "channel_id": channel_id,
            "channel_type": channel_type,
            "client_msg_no": msg_no,
            "payload": encode_payload_base64(payload),
        }
        if setting:
            body["setting"] = setting
        if header:
            body["header"] = header
        if thread_root_message_id:
            body["thread_root_message_id"] = str(thread_root_message_id)

        routing: dict[str, Any] = {}
        if wake_uids is not None:
            routing["wake_uids"] = list(wake_uids)
        if wake_all is not None:
            routing["wake_all"] = bool(wake_all)
        if trace_id:
            routing["trace_id"] = trace_id
        if causation_msg_id:
            routing["causation_msg_id"] = str(causation_msg_id)
        if hop_depth is not None:
            routing["hop_depth"] = hop_depth
        if routing:
            body["agent_routing"] = routing

        raw = self._request_raw("POST", "/message/send", body)
        message_id = extract_raw_decimal_message_id(raw)
        parsed = json.loads(raw)
        raw_reason = parsed.get("reason")
        reason_code = REASON_SUCCESS if raw_reason is None else int(raw_reason)
        return SendMessageAck(
            client_msg_no=str(parsed.get("client_msg_no") or msg_no),
            message_id=message_id,
            message_seq=int(parsed.get("message_seq") or 0),
            reason_code=reason_code,
            thread_channel_id=(
                str(parsed["thread_channel_id"]) if parsed.get("thread_channel_id") else None
            ),
            thread_channel_type=(
                int(parsed["thread_channel_type"]) if parsed.get("thread_channel_type") else None
            ),
        )

    def append_message_event(
        self,
        *,
        from_uid: str,
        channel_id: str,
        channel_type: int,
        client_msg_no: str,
        event_id: str,
        event_type: str,
        event_key: str = "main",
        visibility: str = "public",
        payload: dict[str, Any] | None = None,
        wake_uids: list[str] | None = None,
        wake_all: bool | None = None,
    ) -> dict[str, Any]:
        body: dict[str, Any] = {
            "channel_id": channel_id,
            "channel_type": channel_type,
            "from_uid": from_uid,
            "client_msg_no": client_msg_no,
            "event_id": event_id,
            "event_key": event_key,
            "event_type": event_type,
            "visibility": visibility,
            "payload": payload if payload is not None else {},
        }
        if wake_uids is not None:
            body["wake_uids"] = list(wake_uids)
        if wake_all is not None:
            body["wake_all"] = bool(wake_all)
        raw = self._request_raw("POST", "/message/event", body)
        return json.loads(raw)

    async def pipe_text_stream_async(
        self,
        *,
        from_uid: str,
        channel_id: str,
        channel_type: int,
        stream: str | AsyncIterable[str] | Iterable[str],
        client_msg_no: str | None = None,
        event_key: str = "main",
        visibility: str = "public",
        flush_interval_ms: int = 40,
        flush_max_chars: int = 512,
        cancel_event: threading.Event | asyncio.Event | None = None,
        base_payload: Any = None,
        build_snapshot: Callable[[str], dict[str, Any]] | None = None,
        thread_root_message_id: str | None = None,
        wake_uids: list[str] | None = None,
        wake_all: bool | None = None,
    ) -> PipeTextStreamResult:
        """Pipes an async or sync text stream into a durable WuKongIM v3 stream message."""
        msg_no = client_msg_no or f"stream-{uuid.uuid4()}"
        anchor_payload = {"type": 1, "content": ""} if base_payload is None else base_payload
        snapshot_fn = build_snapshot or (lambda text: {"kind": "text", "text": text})

        base_ack = await asyncio.to_thread(
            self.send_message,
            from_uid=from_uid,
            channel_id=channel_id,
            channel_type=channel_type,
            client_msg_no=msg_no,
            setting=SETTING_STREAM,
            payload=anchor_payload,
            thread_root_message_id=thread_root_message_id,
        )
        if base_ack.reason_code != REASON_SUCCESS:
            raise WuKongSendRejectedError(
                reason_code=base_ack.reason_code,
                channel_id=channel_id,
                channel_type=channel_type,
                client_msg_no=base_ack.client_msg_no,
                message_id=base_ack.message_id,
                message_seq=base_ack.message_seq,
            )

        target_channel_id = base_ack.thread_channel_id or channel_id
        target_channel_type = base_ack.thread_channel_type or channel_type

        async def send_event(
            ev_id: str,
            ev_type: str,
            ev_payload: dict[str, Any],
            w_uids: list[str] | None = None,
            w_all: bool | None = None,
        ) -> None:
            await asyncio.to_thread(
                self.append_message_event,
                from_uid=from_uid,
                channel_id=target_channel_id,
                channel_type=target_channel_type,
                client_msg_no=base_ack.client_msg_no,
                event_id=ev_id,
                event_key=event_key,
                event_type=ev_type,
                visibility=visibility,
                payload=ev_payload,
                wake_uids=w_uids,
                wake_all=w_all,
            )

        await send_event(
            f"{base_ack.client_msg_no}:{event_key}:open",
            "stream.open",
            {"kind": "text"},
        )

        full_text = ""
        pending_delta = ""
        delta_seq = 0

        async def flush_pending() -> None:
            nonlocal pending_delta, delta_seq
            if not pending_delta:
                return
            chunk_to_send = pending_delta
            pending_delta = ""
            delta_seq += 1
            await send_event(
                f"{base_ack.client_msg_no}:{event_key}:delta:{delta_seq}",
                "stream.delta",
                {"kind": "text", "delta": chunk_to_send},
            )

        def is_cancelled() -> bool:
            return bool(cancel_event is not None and cancel_event.is_set())

        async def wait_for_cancel() -> None:
            if cancel_event is None:
                return
            if isinstance(cancel_event, asyncio.Event):
                await cancel_event.wait()
                return
            while not cancel_event.is_set():
                await asyncio.sleep(0.02)

        async def as_async_gen(src: str | AsyncIterable[str] | Iterable[str]):
            if isinstance(src, str):
                if src:
                    yield src
                return
            if isinstance(src, AsyncIterable):
                async for item in src:
                    if item:
                        yield str(item)
                return
            sync_iter = iter(src)
            while True:
                item = await asyncio.to_thread(next, sync_iter, _ITER_END)
                if item is _ITER_END:
                    break
                if item:
                    yield str(item)

        aiter = as_async_gen(stream).__aiter__()
        next_task: asyncio.Task[str] | None = None
        cancel_task: asyncio.Task[None] | None = (
            asyncio.create_task(wait_for_cancel()) if cancel_event is not None else None
        )

        async def cleanup_tasks() -> None:
            nonlocal next_task, cancel_task
            tasks = [t for t in (next_task, cancel_task) if t is not None]
            for t in tasks:
                if not t.done():
                    t.cancel()
            if tasks:
                await asyncio.gather(*tasks, return_exceptions=True)
            next_task = None
            cancel_task = None
            aclose = getattr(aiter, "aclose", None)
            if callable(aclose):
                try:
                    await aclose()
                except Exception:
                    pass

        try:
            while True:
                if is_cancelled():
                    await cleanup_tasks()
                    await flush_pending()
                    await send_event(
                        f"{base_ack.client_msg_no}:{event_key}:cancel",
                        "stream.cancel",
                        {"kind": "text"},
                    )
                    await send_event(
                        f"{base_ack.client_msg_no}:{event_key}:finish",
                        "stream.finish",
                        {"snapshot": snapshot_fn(full_text)},
                    )
                    return PipeTextStreamResult(
                        status="cancelled",
                        channel_id=target_channel_id,
                        channel_type=target_channel_type,
                        client_msg_no=base_ack.client_msg_no,
                        message_id=base_ack.message_id,
                        message_seq=base_ack.message_seq,
                        deltas_sent=delta_seq,
                        text=full_text,
                    )

                if next_task is None:
                    next_task = asyncio.create_task(aiter.__anext__())

                wait_set: set[asyncio.Task[Any]] = {next_task}
                if cancel_task is not None:
                    wait_set.add(cancel_task)
                timeout = (
                    flush_interval_ms / 1000.0
                    if (pending_delta and flush_interval_ms > 0)
                    else None
                )
                done, _ = await asyncio.wait(
                    wait_set, timeout=timeout, return_when=asyncio.FIRST_COMPLETED
                )
                if not done:
                    await flush_pending()
                    continue
                if cancel_task is not None and cancel_task in done and is_cancelled():
                    continue
                if next_task not in done:
                    continue

                try:
                    chunk = next_task.result()
                except StopAsyncIteration:
                    next_task = None
                    break
                next_task = None

                if is_cancelled():
                    continue

                full_text += chunk
                pending_delta += chunk
                if flush_interval_ms <= 0 or len(pending_delta) >= flush_max_chars:
                    await flush_pending()

            await cleanup_tasks()
            await flush_pending()
            await send_event(
                f"{base_ack.client_msg_no}:{event_key}:finish",
                "stream.finish",
                {"snapshot": snapshot_fn(full_text)},
                wake_uids,
                wake_all,
            )
            return PipeTextStreamResult(
                status="completed",
                channel_id=target_channel_id,
                channel_type=target_channel_type,
                client_msg_no=base_ack.client_msg_no,
                message_id=base_ack.message_id,
                message_seq=base_ack.message_seq,
                deltas_sent=delta_seq,
                text=full_text,
            )
        except Exception as err:
            await cleanup_tasks()
            try:
                await flush_pending()
            except Exception:
                pass
            try:
                await send_event(
                    f"{base_ack.client_msg_no}:{event_key}:error",
                    "stream.error",
                    {"kind": "text", "error": str(err)},
                )
            except Exception:
                pass
            try:
                await send_event(
                    f"{base_ack.client_msg_no}:{event_key}:finish",
                    "stream.finish",
                    {"snapshot": snapshot_fn(full_text)},
                )
            except Exception:
                pass
            raise
        finally:
            await cleanup_tasks()

    def pipe_text_stream(
        self,
        *,
        from_uid: str,
        channel_id: str,
        channel_type: int,
        stream: str | Iterable[str],
        **kwargs: Any,
    ) -> PipeTextStreamResult:
        """Synchronous wrapper around pipe_text_stream_async for non-async backends."""
        return asyncio.run(
            self.pipe_text_stream_async(
                from_uid=from_uid,
                channel_id=channel_id,
                channel_type=channel_type,
                stream=stream,
                **kwargs,
            )
        )

    def sync_channel_messages(
        self,
        *,
        login_uid: str,
        channel_id: str,
        channel_type: int,
        start_message_seq: int = 0,
        end_message_seq: int = 0,
        limit: int = 50,
        pull_mode: int = 1,
        include_event_meta: bool = True,
    ) -> SyncMessagesPage:
        body: dict[str, Any] = {
            "login_uid": login_uid,
            "channel_id": channel_id,
            "channel_type": channel_type,
            "start_message_seq": start_message_seq,
            "end_message_seq": end_message_seq,
            "limit": limit,
            "pull_mode": pull_mode,
        }
        if include_event_meta:
            body["event_summary_mode"] = "full"
        raw = self._request_raw("POST", "/channel/messagesync", body)
        parsed = json.loads(raw)
        messages: list[SyncedChannelMessage] = []
        for item in parsed.get("messages") or []:
            raw_b64 = item.get("payload")
            payload_text = (
                base64.b64decode(raw_b64).decode("utf-8", errors="replace")
                if isinstance(raw_b64, str) and raw_b64
                else ""
            )
            payload_val: Any = payload_text
            if payload_text:
                try:
                    payload_val = json.loads(payload_text)
                except ValueError:
                    payload_val = payload_text

            event_meta = item.get("event_meta")
            stream_text: str | None = None
            stream_completed = False
            if isinstance(event_meta, dict):
                stream_completed = bool(event_meta.get("completed"))
                primary_lane = _pick_primary_event_lane(event_meta.get("events"))
                snap = primary_lane.get("snapshot") if isinstance(primary_lane, dict) else None
                if isinstance(snap, dict) and isinstance(snap.get("text"), str):
                    stream_text = snap["text"]

            msg_id_str = item.get("message_idstr")
            if msg_id_str is None or str(msg_id_str) == "":
                raw_msg_id = item.get("message_id")
                msg_id_str = "" if raw_msg_id is None else str(raw_msg_id)

            messages.append(
                SyncedChannelMessage(
                    message_id=str(msg_id_str),
                    message_seq=int(item.get("message_seq") or 0),
                    client_msg_no=str(item.get("client_msg_no") or ""),
                    from_uid=str(item.get("from_uid") or ""),
                    timestamp=int(item.get("timestamp") or 0),
                    payload_text=payload_text,
                    payload=payload_val,
                    event_meta=event_meta if isinstance(event_meta, dict) else None,
                    stream_completed=stream_completed,
                    stream_text=stream_text,
                )
            )
        return SyncMessagesPage(more=int(parsed.get("more") or 0), messages=messages)
