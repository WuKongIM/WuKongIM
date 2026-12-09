"""Zero-dependency Python 3.10+ AgentWorker SDK for WuKongIM ChannelTypeAgentGroup (12)."""

from __future__ import annotations

import asyncio
import base64
import gzip
import inspect
import json
import re
import urllib.error
import urllib.parse
import urllib.request
import uuid
from dataclasses import dataclass, field
from typing import Any, AsyncIterable, Awaitable, Callable, Iterable

from .ws_client import AsyncWebSocketClient

CHANNEL_TYPE_AGENT_GROUP = 12
CHANNEL_TYPE_THREAD = 13

REASON_SUCCESS = 1
REASON_CONNECT_KICK = 13
REASON_AGENT_LOOP_LIMIT_EXCEEDED = 31

_POSITIVE_DECIMAL_RE = re.compile(r"^[1-9]\d*$")
_MAX_WEBHOOK_BODY_BYTES = 64 * 1024


class LoopLimitError(RuntimeError):
    """Raised when WuKongIM rejects a send with ReasonAgentLoopLimitExceeded (31)."""

    def __init__(
        self,
        channel_id: str,
        client_msg_no: str = "",
        reason_text: str = "ReasonAgentLoopLimitExceeded",
    ) -> None:
        self.reason_code = REASON_AGENT_LOOP_LIMIT_EXCEEDED
        self.channel_id = channel_id
        self.client_msg_no = client_msg_no
        self.reason_text = reason_text
        super().__init__(
            f"AgentGroup anti-loop guard triggered (reason_code={REASON_AGENT_LOOP_LIMIT_EXCEEDED}) "
            f"on channel {channel_id}: {reason_text}"
        )


@dataclass(frozen=True)
class DecodedAgentThreadId:
    parent_channel_type: int
    parent_channel_id: str
    root_message_id: str


@dataclass(frozen=True)
class SendAck:
    channel_id: str
    channel_type: int
    client_msg_no: str
    message_id: str
    message_seq: int
    reason_code: int


@dataclass(frozen=True)
class StreamReplyResult:
    channel_id: str
    channel_type: int
    client_msg_no: str
    message_id: str
    message_seq: int
    chunks_sent: int
    text: str
    finish_event_id: str


@dataclass
class WakeupEvent:
    kind: str
    channel_id: str
    channel_type: int = CHANNEL_TYPE_AGENT_GROUP
    from_uid: str = ""
    message_id: str = ""
    message_seq: int = 0
    client_msg_no: str = ""
    timestamp: int = 0
    text: str = ""
    payload: Any = None
    agent_routing: dict[str, Any] | None = None
    event_type: str = ""
    event_id: str = ""
    event_data: Any = None


@dataclass(frozen=True)
class ColdStartWebhookEvent:
    channel_id: str
    channel_type: int
    from_uid: str
    message_id: str
    message_seq: int
    client_msg_no: str
    to_uids: list[str]
    raw: dict[str, Any] = field(default_factory=dict)


@dataclass(frozen=True)
class LoopLimitWebhookEvent:
    event: str
    channel_id: str
    channel_type: int
    parent_channel_id: str
    parent_channel_type: int
    from_uid: str
    consecutive_agent_turns: int
    effective_hop: int
    max_consecutive_agent_turns: int
    max_hop_depth: int
    raw: dict[str, Any] = field(default_factory=dict)


def encode_agent_thread_id(parent_channel_id: str, root_message_id: str) -> str:
    """Encode derived AgentGroup Thread channel ID: t1/12/<root>/<base64url(parent)>."""
    parent = str(parent_channel_id or "").strip()
    root = str(root_message_id or "").strip()
    if not parent:
        raise ValueError("parent_channel_id is required")
    if not _POSITIVE_DECIMAL_RE.match(root):
        raise ValueError(f"root_message_id must be a positive decimal integer string (got {root_message_id!r})")
    encoded_parent = base64.urlsafe_b64encode(parent.encode("utf-8")).decode("ascii").rstrip("=")
    return f"t1/{CHANNEL_TYPE_AGENT_GROUP}/{root}/{encoded_parent}"


def decode_agent_thread_id(channel_id: str) -> DecodedAgentThreadId | None:
    """Decode t1/<parentType>/<root>/<base64url(parent)>, returning None if not a Thread ID."""
    raw = str(channel_id or "").strip()
    if not raw.startswith("t1/"):
        return None
    parts = raw.split("/")
    if len(parts) != 4:
        return None
    try:
        parent_type = int(parts[1])
    except ValueError:
        return None
    root_id = parts[2]
    if parent_type <= 0 or not _POSITIVE_DECIMAL_RE.match(root_id):
        return None
    pad = "=" * ((4 - (len(parts[3]) % 4)) % 4)
    try:
        parent_id = base64.urlsafe_b64decode((parts[3] + pad).encode("ascii")).decode("utf-8")
    except Exception:
        return None
    if not parent_id:
        return None
    return DecodedAgentThreadId(
        parent_channel_type=parent_type,
        parent_channel_id=parent_id,
        root_message_id=root_id,
    )


def _extract_decimal_message_id(record: dict[str, Any]) -> str:
    for key in ("message_idstr", "messageId", "message_id"):
        val = record.get(key)
        if val is not None and str(val).strip() != "":
            return str(val).strip()
    return ""


def _decode_text_payload(raw: Any) -> tuple[str, Any]:
    if raw is None:
        return "", None
    if isinstance(raw, dict):
        content = raw.get("content")
        return (content if isinstance(content, str) else json.dumps(raw, ensure_ascii=False)), raw
    if isinstance(raw, str):
        try:
            parsed = json.loads(raw)
            if isinstance(parsed, dict):
                content = parsed.get("content")
                return (content if isinstance(content, str) else raw), parsed
        except Exception:
            pass
        try:
            decoded = base64.b64decode(raw).decode("utf-8")
            parsed = json.loads(decoded)
            if isinstance(parsed, dict):
                content = parsed.get("content")
                return (content if isinstance(content, str) else decoded), parsed
        except Exception:
            pass
        return raw, raw
    return str(raw), raw


def _extract_stream_event_text(parsed: Any) -> str:
    if not isinstance(parsed, dict):
        return ""
    payload = parsed.get("payload")
    if isinstance(payload, dict):
        snap = payload.get("snapshot")
        if isinstance(snap, dict) and isinstance(snap.get("text"), str):
            return snap["text"]
        if isinstance(payload.get("text"), str):
            return payload["text"]
        if isinstance(payload.get("delta"), str):
            return payload["delta"]
    snap = parsed.get("snapshot")
    if isinstance(snap, dict) and isinstance(snap.get("text"), str):
        return snap["text"]
    return ""


def _resolve_target_channel(channel_id: str, thread_root_message_id: str | None = None) -> tuple[str, int]:
    cid = str(channel_id or "").strip()
    root = str(thread_root_message_id or "").strip()
    if not cid:
        raise ValueError("channel_id is required")
    if root:
        decoded = decode_agent_thread_id(cid)
        parent_id = decoded.parent_channel_id if decoded else cid
        return encode_agent_thread_id(parent_id, root), CHANNEL_TYPE_THREAD
    if cid.startswith("t1/"):
        return cid, CHANNEL_TYPE_THREAD
    return cid, CHANNEL_TYPE_AGENT_GROUP


def should_dispatch_wakeup(
    event: WakeupEvent,
    self_uid: str = "",
    channel_filter: str = "",
    include_self: bool = False,
) -> bool:
    """Return True if an inbound event should invoke the AgentWorker wakeup handler."""
    if not include_self and self_uid and event.from_uid and event.from_uid == self_uid:
        return False
    if event.kind == "recv":
        pass
    elif event.kind == "event":
        if event.event_type != "stream.finish":
            return False
    else:
        return False

    filt = str(channel_filter or "").strip()
    if not filt:
        return True
    if event.channel_id == filt:
        return True
    if not filt.startswith("t1/"):
        decoded = decode_agent_thread_id(event.channel_id)
        if decoded is not None and decoded.parent_channel_id == filt:
            return True
    return False


class AgentGroupControlClient:
    """Trusted Product HTTP API client for AgentGroup management, sync, and streaming replies."""

    def __init__(
        self,
        api_url: str = "http://127.0.0.1:5001",
        api_token: str = "",
        request_timeout: float = 15.0,
    ) -> None:
        self.api_url = api_url.rstrip("/")
        self.api_token = api_token.strip()
        self.request_timeout = request_timeout

    def _request_sync(self, method: str, path: str, body: dict[str, Any] | None = None) -> dict[str, Any]:
        headers = {"Accept": "application/json"}
        if self.api_token:
            headers["Authorization"] = f"Bearer {self.api_token}"
        data: bytes | None = None
        if body is not None:
            headers["Content-Type"] = "application/json"
            data = json.dumps(body).encode("utf-8")
        req = urllib.request.Request(f"{self.api_url}{path}", data=data, headers=headers, method=method)
        try:
            with urllib.request.urlopen(req, timeout=self.request_timeout) as resp:
                raw = resp.read().decode("utf-8").strip()
                return json.loads(raw) if raw else {}
        except urllib.error.HTTPError as exc:
            err_body = exc.read().decode("utf-8", errors="replace")
            raise RuntimeError(f"WuKongIM HTTP {method} {path} failed ({exc.code}): {err_body}") from exc

    async def _request(self, method: str, path: str, body: dict[str, Any] | None = None) -> dict[str, Any]:
        return await asyncio.to_thread(self._request_sync, method, path, body)

    async def register_token(
        self,
        uid: str,
        token: str,
        device_flag: int = 1,
        device_level: int = 1,
    ) -> dict[str, Any]:
        return await self._request(
            "POST",
            "/user/token",
            {
                "uid": uid,
                "token": token,
                "device_flag": device_flag,
                "device_level": device_level,
            },
        )

    async def discover_ws_url(self, uid: str = "") -> str:
        query = f"?uid={urllib.parse.quote(uid)}" if uid else ""
        data = await self._request("GET", f"/route{query}")
        ws = str(data.get("ws_addr") or data.get("wss_addr") or "").strip()
        if not ws:
            raise RuntimeError(f"GET /route{query} did not return ws_addr or wss_addr")
        if ws.startswith(("ws://", "wss://")):
            return ws
        return f"ws://{ws}"

    async def create_agent_group(
        self,
        channel_id: str,
        member_specs: list[dict[str, Any]],
        *,
        reset: bool = True,
        max_consecutive_agent_turns: int | None = None,
        max_hop_depth: int | None = None,
    ) -> dict[str, Any]:
        body: dict[str, Any] = {
            "channel_id": channel_id,
            "channel_type": CHANNEL_TYPE_AGENT_GROUP,
            "reset": 1 if reset else 0,
            "member_specs": member_specs,
        }
        policy: dict[str, int] = {}
        if max_consecutive_agent_turns is not None:
            policy["max_consecutive_agent_turns"] = max_consecutive_agent_turns
        if max_hop_depth is not None:
            policy["max_hop_depth"] = max_hop_depth
        if policy:
            body["agent_group_policy"] = policy
        return await self._request("POST", "/channel", body)

    async def list_members(self, channel_id: str, *, after_uid: str = "", limit: int = 100) -> dict[str, Any]:
        params = {
            "channel_id": channel_id,
            "channel_type": str(CHANNEL_TYPE_AGENT_GROUP),
            "limit": str(limit),
        }
        if after_uid:
            params["after_uid"] = after_uid
        return await self._request("GET", f"/channel/members?{urllib.parse.urlencode(params)}")

    async def update_member_attributes(
        self,
        channel_id: str,
        updates: list[dict[str, Any]],
    ) -> dict[str, Any]:
        return await self._request(
            "POST",
            "/channel/member_attributes",
            {
                "channel_id": channel_id,
                "channel_type": CHANNEL_TYPE_AGENT_GROUP,
                "updates": updates,
            },
        )

    async def sync_messages(
        self,
        login_uid: str,
        channel_id: str,
        *,
        thread_root_message_id: str | None = None,
        start_message_seq: int = 0,
        end_message_seq: int = 0,
        limit: int = 50,
        pull_mode: int = 0,
        include_event_meta: bool = True,
    ) -> list[dict[str, Any]]:
        target_id, target_type = _resolve_target_channel(channel_id, thread_root_message_id)
        req: dict[str, Any] = {
            "login_uid": login_uid,
            "channel_id": target_id,
            "channel_type": target_type,
            "start_message_seq": start_message_seq,
            "end_message_seq": end_message_seq,
            "limit": limit,
            "pull_mode": pull_mode,
            "include_event_meta": 1 if include_event_meta else 0,
        }
        if include_event_meta:
            req["event_summary_mode"] = "full"
        data = await self._request("POST", "/channel/messagesync", req)
        out: list[dict[str, Any]] = []
        for m in data.get("messages") or []:
            text, payload = _decode_text_payload(m.get("payload"))
            if not text and isinstance(m.get("event_meta"), dict):
                text = _extract_stream_event_text(m["event_meta"])
            out.append(
                {
                    "message_id": _extract_decimal_message_id(m),
                    "message_seq": int(m.get("message_seq") or 0),
                    "client_msg_no": str(m.get("client_msg_no") or ""),
                    "from_uid": str(m.get("from_uid") or ""),
                    "timestamp": int(m.get("timestamp") or 0),
                    "text": text,
                    "payload": payload,
                    "agent_routing": m.get("agent_routing"),
                    "event_meta": m.get("event_meta"),
                }
            )
        return out

    async def thread_summaries(
        self,
        channel_id: str,
        root_message_ids: list[str],
        *,
        include_last_reply: bool = True,
    ) -> dict[str, Any]:
        return await self._request(
            "POST",
            "/channel/thread/summaries",
            {
                "channel_id": channel_id,
                "channel_type": CHANNEL_TYPE_AGENT_GROUP,
                "root_message_ids": root_message_ids,
                "include_last_reply": include_last_reply,
            },
        )

    async def send_message(
        self,
        from_uid: str,
        channel_id: str,
        *,
        thread_root_message_id: str | None = None,
        text: str = "",
        payload: dict[str, Any] | None = None,
        client_msg_no: str | None = None,
        setting: int = 0,
        wake_uids: list[str] | None = None,
        wake_all: bool = False,
        trace_id: str | None = None,
        causation_msg_id: str | None = None,
        hop_depth: int | None = None,
    ) -> SendAck:
        target_id, target_type = _resolve_target_channel(channel_id, thread_root_message_id)
        cmn = client_msg_no or f"wk-{uuid.uuid4().hex[:12]}"
        payload_obj = payload if payload is not None else {"type": 1, "content": text}
        req: dict[str, Any] = {
            "from_uid": from_uid,
            "channel_id": target_id,
            "channel_type": target_type,
            "client_msg_no": cmn,
            "setting": setting,
            "payload": base64.b64encode(json.dumps(payload_obj).encode("utf-8")).decode("ascii"),
        }
        ar: dict[str, Any] = {}
        if wake_uids:
            ar["wake_uids"] = list(wake_uids)
        if wake_all:
            ar["wake_all"] = True
        if trace_id:
            ar["trace_id"] = trace_id
        if causation_msg_id:
            ar["causation_msg_id"] = causation_msg_id
        if hop_depth is not None:
            ar["hop_depth"] = hop_depth
        if ar:
            req["agent_routing"] = ar
        resp = await self._request("POST", "/message/send", req)
        reason = int(resp.get("reason", REASON_SUCCESS))
        if reason == REASON_AGENT_LOOP_LIMIT_EXCEEDED:
            raise LoopLimitError(channel_id=target_id, client_msg_no=cmn)
        if reason != REASON_SUCCESS:
            raise RuntimeError(f"POST /message/send rejected with reason={reason}")
        thread_cid = str(resp.get("thread_channel_id") or "")
        return SendAck(
            channel_id=thread_cid or target_id,
            channel_type=CHANNEL_TYPE_THREAD if thread_cid else target_type,
            client_msg_no=cmn,
            message_id=_extract_decimal_message_id(resp),
            message_seq=int(resp.get("message_seq") or 0),
            reason_code=reason,
        )

    async def append_stream_event(
        self,
        from_uid: str,
        channel_id: str,
        client_msg_no: str,
        event_type: str,
        *,
        channel_type: int | None = None,
        event_id: str | None = None,
        payload: dict[str, Any] | None = None,
        wake_uids: list[str] | None = None,
        wake_all: bool = False,
    ) -> dict[str, Any]:
        ctype = channel_type or (CHANNEL_TYPE_THREAD if channel_id.startswith("t1/") else CHANNEL_TYPE_AGENT_GROUP)
        req: dict[str, Any] = {
            "channel_id": channel_id,
            "channel_type": ctype,
            "from_uid": from_uid,
            "client_msg_no": client_msg_no,
            "event_id": event_id or f"evt-{uuid.uuid4().hex[:12]}",
            "event_type": event_type,
            "visibility": "public",
            "payload": payload if payload is not None else {},
        }
        if wake_uids:
            req["wake_uids"] = list(wake_uids)
        if wake_all:
            req["wake_all"] = True
        return await self._request("POST", "/message/event", req)

    async def stream_reply(
        self,
        from_uid: str,
        channel_id: str,
        chunks: Iterable[str] | AsyncIterable[str],
        *,
        thread_root_message_id: str | None = None,
        client_msg_no: str | None = None,
        wake_uids: list[str] | None = None,
        wake_all: bool = False,
        trace_id: str | None = None,
        causation_msg_id: str | None = None,
    ) -> StreamReplyResult:
        """Emit setting=2 base -> stream.delta chunks -> stream.finish waking wake_uids atomically."""
        cmn = client_msg_no or f"wk-stream-{uuid.uuid4().hex[:12]}"
        base = await self.send_message(
            from_uid=from_uid,
            channel_id=channel_id,
            thread_root_message_id=thread_root_message_id,
            text="",
            client_msg_no=cmn,
            setting=2,
            trace_id=trace_id,
            causation_msg_id=causation_msg_id,
        )
        parts: list[str] = []
        count = 0

        async def _emit_delta(delta: str) -> None:
            nonlocal count
            if not delta:
                return
            count += 1
            parts.append(delta)
            await self.append_stream_event(
                from_uid=from_uid,
                channel_id=base.channel_id,
                channel_type=base.channel_type,
                client_msg_no=cmn,
                event_id=f"{cmn}-d-{count}",
                event_type="stream.delta",
                payload={"kind": "text", "delta": delta},
            )

        if hasattr(chunks, "__aiter__"):
            async for chunk in chunks:  # type: ignore[union-attr]
                await _emit_delta(str(chunk))
        else:
            for chunk in chunks:  # type: ignore[union-attr]
                await _emit_delta(str(chunk))

        full_text = "".join(parts)
        finish_id = f"{cmn}-finish"
        await self.append_stream_event(
            from_uid=from_uid,
            channel_id=base.channel_id,
            channel_type=base.channel_type,
            client_msg_no=cmn,
            event_id=finish_id,
            event_type="stream.finish",
            payload={"snapshot": {"kind": "text", "text": full_text}},
            wake_uids=wake_uids,
            wake_all=wake_all,
        )
        return StreamReplyResult(
            channel_id=base.channel_id,
            channel_type=base.channel_type,
            client_msg_no=cmn,
            message_id=base.message_id,
            message_seq=base.message_seq,
            chunks_sent=count,
            text=full_text,
            finish_event_id=finish_id,
        )


@dataclass
class WakeupContext:
    worker: "AgentWorker"
    event: WakeupEvent
    parent_channel_id: str
    thread_root_message_id: str
    trace_id: str

    async def reply(
        self,
        text: str,
        *,
        wake_uids: list[str] | None = None,
        wake_all: bool = False,
        trace_id: str | None = None,
        causation_msg_id: str | None = None,
        hop_depth: int | None = None,
        payload: dict[str, Any] | None = None,
    ) -> SendAck:
        return await self.worker.send(
            channel_id=self.event.channel_id,
            text=text,
            payload=payload,
            wake_uids=wake_uids,
            wake_all=wake_all,
            trace_id=trace_id if trace_id is not None else (self.trace_id or None),
            causation_msg_id=causation_msg_id if causation_msg_id is not None else (self.event.message_id or None),
            hop_depth=hop_depth,
        )

    async def reply_in_thread(
        self,
        text: str,
        *,
        thread_root_message_id: str | None = None,
        wake_uids: list[str] | None = None,
        trace_id: str | None = None,
        causation_msg_id: str | None = None,
    ) -> SendAck:
        root_id = thread_root_message_id or self.thread_root_message_id or self.event.message_id
        return await self.worker.send(
            channel_id=self.parent_channel_id,
            thread_root_message_id=root_id,
            text=text,
            wake_uids=wake_uids,
            trace_id=trace_id if trace_id is not None else (self.trace_id or None),
            causation_msg_id=causation_msg_id if causation_msg_id is not None else (self.event.message_id or None),
        )

    async def stream_reply(
        self,
        chunks: Iterable[str] | AsyncIterable[str],
        *,
        wake_uids: list[str] | None = None,
        wake_all: bool = False,
        trace_id: str | None = None,
        causation_msg_id: str | None = None,
        thread_root_message_id: str | None = None,
    ) -> StreamReplyResult:
        return await self.worker.stream_reply(
            channel_id=self.event.channel_id,
            chunks=chunks,
            thread_root_message_id=thread_root_message_id,
            wake_uids=wake_uids,
            wake_all=wake_all,
            trace_id=trace_id if trace_id is not None else (self.trace_id or None),
            causation_msg_id=causation_msg_id if causation_msg_id is not None else (self.event.message_id or None),
        )

    async def sync_history(
        self,
        *,
        start_message_seq: int = 0,
        end_message_seq: int = 0,
        limit: int = 50,
        pull_mode: int = 0,
        include_event_meta: bool = True,
    ) -> list[dict[str, Any]]:
        return await self.worker.sync_messages(
            channel_id=self.event.channel_id,
            start_message_seq=start_message_seq,
            end_message_seq=end_message_seq,
            limit=limit,
            pull_mode=pull_mode,
            include_event_meta=include_event_meta,
        )


WakeupHandler = Callable[[WakeupContext], Awaitable[None] | None]


class AgentWorker:
    """Persistent asyncio WuKongIM AgentWorker over Gateway JSON-RPC WebSocket + Product HTTP."""

    def __init__(
        self,
        uid: str,
        *,
        api_url: str = "http://127.0.0.1:5001",
        ws_url: str = "",
        api_token: str = "",
        token: str = "",
        device_id: str = "",
        device_flag: int = 1,
        register_token: bool = False,
        channel_filter: str = "",
        include_self: bool = False,
        ping_interval: float = 25.0,
        request_timeout: float = 15.0,
        on_error: Callable[[Exception], None] | None = None,
    ) -> None:
        if not uid or not uid.strip():
            raise ValueError("uid is required")
        self.uid = uid.strip()
        self.token = token.strip()
        self.ws_url = ws_url.strip()
        self.device_id = device_id.strip() or f"wk-agent-py-{self.uid}"
        self.device_flag = device_flag
        self.register_token_on_start = register_token
        self.channel_filter = channel_filter.strip()
        self.include_self = include_self
        self.ping_interval = ping_interval
        self.request_timeout = request_timeout
        self.on_error = on_error

        self.control = AgentGroupControlClient(api_url=api_url, api_token=api_token, request_timeout=request_timeout)
        self._handlers: list[WakeupHandler] = []
        self._ws: AsyncWebSocketClient | None = None
        self._connected = False
        self._closed = False
        self._kicked = False
        self._seq = 0
        self._pending: dict[str, asyncio.Future[dict[str, Any]]] = {}
        self._bg_tasks: set[asyncio.Task[Any]] = set()
        self._channel_queues: dict[str, asyncio.Queue[WakeupContext]] = {}
        self._channel_workers: dict[str, asyncio.Task[Any]] = {}
        self._maintain_task: asyncio.Task[Any] | None = None

    @property
    def connected(self) -> bool:
        return self._connected and self._ws is not None and not self._ws.closed

    def on_wakeup(self, handler: WakeupHandler) -> WakeupHandler:
        self._handlers.append(handler)
        return handler

    async def start(self) -> None:
        self._closed = False
        self._kicked = False
        if self.register_token_on_start:
            await self.control.register_token(self.uid, self.token, device_flag=self.device_flag, device_level=1)
        await self._connect_once()
        self._maintain_task = asyncio.create_task(self._maintain_loop())

    async def close(self) -> None:
        self._closed = True
        self._connected = False
        if self._maintain_task is not None:
            self._maintain_task.cancel()
            try:
                await self._maintain_task
            except asyncio.CancelledError:
                pass
            self._maintain_task = None
        for task in list(self._bg_tasks):
            task.cancel()
        for task in list(self._channel_workers.values()):
            task.cancel()
        if self._ws is not None:
            await self._ws.close()
            self._ws = None
        self._fail_pending(ConnectionError("AgentWorker closed"))

    async def send(
        self,
        channel_id: str,
        *,
        thread_root_message_id: str | None = None,
        text: str = "",
        payload: dict[str, Any] | None = None,
        client_msg_no: str | None = None,
        wake_uids: list[str] | None = None,
        wake_all: bool = False,
        trace_id: str | None = None,
        causation_msg_id: str | None = None,
        hop_depth: int | None = None,
    ) -> SendAck:
        if not self.connected:
            raise ConnectionError(f"AgentWorker {self.uid} is not connected")
        target_id, target_type = _resolve_target_channel(channel_id, thread_root_message_id)
        cmn = client_msg_no or f"wk-{uuid.uuid4().hex[:12]}"
        params: dict[str, Any] = {
            "channelId": target_id,
            "channelType": target_type,
            "clientMsgNo": cmn,
            "payload": payload if payload is not None else {"type": 1, "content": text},
        }
        ar: dict[str, Any] = {}
        if wake_uids:
            ar["wakeUids"] = list(wake_uids)
        if wake_all:
            ar["wakeAll"] = True
        if trace_id:
            ar["traceId"] = trace_id
        if causation_msg_id:
            ar["causationMsgId"] = causation_msg_id
        if hop_depth is not None:
            ar["hopDepth"] = hop_depth
        if ar:
            params["agentRouting"] = ar

        rep = await self._call("send", params)
        if "error" in rep and rep["error"]:
            err_obj = rep["error"]
            code = int(err_obj.get("code") or 0)
            msg = str(err_obj.get("message") or "send error")
            if code == REASON_AGENT_LOOP_LIMIT_EXCEEDED:
                raise LoopLimitError(channel_id=target_id, client_msg_no=cmn, reason_text=msg)
            raise RuntimeError(f"WS send rejected (code={code}): {msg}")
        res = rep.get("result") or {}
        rc = int(res.get("reasonCode", REASON_SUCCESS))
        if rc == REASON_AGENT_LOOP_LIMIT_EXCEEDED:
            raise LoopLimitError(channel_id=target_id, client_msg_no=cmn)
        if rc != REASON_SUCCESS:
            raise RuntimeError(f"WS send rejected with reasonCode={rc}")
        return SendAck(
            channel_id=target_id,
            channel_type=target_type,
            client_msg_no=cmn,
            message_id=str(res.get("messageId") or ""),
            message_seq=int(res.get("messageSeq") or 0),
            reason_code=rc,
        )

    async def stream_reply(
        self,
        channel_id: str,
        chunks: Iterable[str] | AsyncIterable[str],
        **kwargs: Any,
    ) -> StreamReplyResult:
        return await self.control.stream_reply(from_uid=self.uid, channel_id=channel_id, chunks=chunks, **kwargs)

    async def sync_messages(self, channel_id: str, **kwargs: Any) -> list[dict[str, Any]]:
        return await self.control.sync_messages(login_uid=self.uid, channel_id=channel_id, **kwargs)

    async def _connect_once(self) -> None:
        endpoint = self.ws_url or await self.control.discover_ws_url(self.uid)
        ws = await AsyncWebSocketClient.connect(endpoint, timeout=self.request_timeout)
        self._ws = ws
        read_task = asyncio.create_task(self._read_loop(ws))
        self._bg_tasks.add(read_task)
        read_task.add_done_callback(self._bg_tasks.discard)

        try:
            rep = await self._call(
                "connect",
                {
                    "uid": self.uid,
                    "token": self.token,
                    "deviceId": self.device_id,
                    "deviceFlag": self.device_flag,
                    "clientTimestamp": int(asyncio.get_running_loop().time() * 1000),
                },
            )
            if "error" in rep and rep["error"]:
                err_obj = rep["error"]
                raise ConnectionError(f"WS connect rejected ({err_obj.get('code')}): {err_obj.get('message')}")
            self._connected = True
            ping_task = asyncio.create_task(self._ping_loop(ws))
            self._bg_tasks.add(ping_task)
            ping_task.add_done_callback(self._bg_tasks.discard)
        except Exception:
            self._connected = False
            await ws.close()
            raise

    async def _maintain_loop(self) -> None:
        backoff = 0.25
        while not self._closed and not self._kicked:
            if self.connected:
                backoff = 0.25
                await asyncio.sleep(0.2)
                continue
            await asyncio.sleep(backoff)
            if self._closed or self._kicked:
                return
            try:
                await self._connect_once()
                backoff = 0.25
            except Exception as exc:
                if self.on_error:
                    self.on_error(exc)
                backoff = min(backoff * 2.0, 5.0)

    async def _ping_loop(self, ws: AsyncWebSocketClient) -> None:
        while not self._closed and self._ws is ws and not ws.closed:
            await asyncio.sleep(self.ping_interval)
            if self._closed or self._ws is not ws or ws.closed:
                return
            try:
                await self._call("ping", {})
            except Exception:
                await ws.close()
                return

    async def _read_loop(self, ws: AsyncWebSocketClient) -> None:
        try:
            while not self._closed:
                raw = await ws.recv_text()
                if raw is None:
                    break
                self._handle_raw(ws, raw)
        finally:
            if self._ws is ws:
                self._connected = False
                self._ws = None
                self._fail_pending(ConnectionError("WebSocket disconnected"))

    async def _call(self, method: str, params: dict[str, Any]) -> dict[str, Any]:
        ws = self._ws
        if ws is None or ws.closed:
            raise ConnectionError(f"WS not open for {self.uid}")
        self._seq += 1
        req_id = f"{self.uid}-{self._seq}"
        fut: asyncio.Future[dict[str, Any]] = asyncio.get_running_loop().create_future()
        self._pending[req_id] = fut
        try:
            await ws.send_text(json.dumps({"jsonrpc": "2.0", "id": req_id, "method": method, "params": params}))
            return await asyncio.wait_for(fut, timeout=self.request_timeout)
        finally:
            self._pending.pop(req_id, None)

    def _fail_pending(self, err: Exception) -> None:
        for req_id, fut in list(self._pending.items()):
            self._pending.pop(req_id, None)
            if not fut.done():
                fut.set_exception(err)

    def _handle_raw(self, ws: AsyncWebSocketClient, raw: str) -> None:
        try:
            msg = json.loads(raw)
        except Exception:
            return
        if not isinstance(msg, dict):
            return
        if msg.get("id") is not None and not msg.get("method"):
            fut = self._pending.get(str(msg["id"]))
            if fut is not None and not fut.done():
                fut.set_result(msg)
            return

        method = msg.get("method")
        params = msg.get("params")
        if method == "recv" and isinstance(params, dict):
            ack_params: dict[str, Any] = {
                "messageId": str(params.get("messageId") or ""),
                "messageSeq": int(params.get("messageSeq") or 0),
            }
            if params.get("header") is not None:
                ack_params["header"] = params["header"]
            ack_frame = json.dumps({"jsonrpc": "2.0", "method": "recvack", "params": ack_params})
            t = asyncio.create_task(self._send_best_effort(ws, ack_frame))
            self._bg_tasks.add(t)
            t.add_done_callback(self._bg_tasks.discard)

            text, payload = _decode_text_payload(params.get("payload"))
            ar = params.get("agentRouting")
            self._dispatch(
                WakeupEvent(
                    kind="recv",
                    channel_id=str(params.get("channelId") or ""),
                    channel_type=int(params.get("channelType") or CHANNEL_TYPE_AGENT_GROUP),
                    from_uid=str(params.get("fromUid") or ""),
                    message_id=str(params.get("messageId") or ""),
                    message_seq=int(params.get("messageSeq") or 0),
                    client_msg_no=str(params.get("clientMsgNo") or ""),
                    timestamp=int(params.get("timestamp") or 0),
                    text=text,
                    payload=payload,
                    agent_routing=ar if isinstance(ar, dict) else None,
                )
            )
            return

        if method == "event" and isinstance(params, dict):
            parsed: Any = None
            raw_data = params.get("data")
            if isinstance(raw_data, str) and raw_data.strip():
                try:
                    parsed = json.loads(raw_data)
                except Exception:
                    parsed = raw_data
            obj = parsed if isinstance(parsed, dict) else {}
            ar = obj.get("agent_routing")
            self._dispatch(
                WakeupEvent(
                    kind="event",
                    channel_id=str(obj.get("channel_id") or ""),
                    channel_type=int(obj.get("channel_type") or CHANNEL_TYPE_AGENT_GROUP),
                    from_uid=str(obj.get("from_uid") or ""),
                    message_id=_extract_decimal_message_id(obj),
                    message_seq=int(obj.get("message_seq") or 0),
                    client_msg_no=str(obj.get("client_msg_no") or ""),
                    timestamp=int(params.get("timestamp") or 0),
                    text=_extract_stream_event_text(obj),
                    agent_routing=ar if isinstance(ar, dict) else None,
                    event_type=str(obj.get("event_type") or params.get("type") or ""),
                    event_id=str(obj.get("event_id") or params.get("id") or ""),
                    event_data=parsed,
                )
            )
            return

        if method == "disconnect" and isinstance(params, dict):
            rc = int(params.get("reasonCode") or params.get("reason_code") or 0)
            if rc == REASON_CONNECT_KICK:
                self._kicked = True

    async def _send_best_effort(self, ws: AsyncWebSocketClient, payload: str) -> None:
        try:
            await ws.send_text(payload)
        except Exception:
            pass

    def _dispatch(self, event: WakeupEvent) -> None:
        if not should_dispatch_wakeup(
            event,
            self_uid=self.uid,
            channel_filter=self.channel_filter,
            include_self=self.include_self,
        ):
            return
        if not self._handlers:
            return
        decoded = decode_agent_thread_id(event.channel_id)
        parent_id = decoded.parent_channel_id if decoded else event.channel_id
        root_id = decoded.root_message_id if decoded else ""
        trace_id = ""
        if event.agent_routing:
            trace_id = str(event.agent_routing.get("traceId") or event.agent_routing.get("trace_id") or "")

        ctx = WakeupContext(
            worker=self,
            event=event,
            parent_channel_id=parent_id,
            thread_root_message_id=root_id,
            trace_id=trace_id,
        )
        key = event.channel_id or "_default"
        q = self._channel_queues.get(key)
        if q is None:
            q = asyncio.Queue(maxsize=256)
            self._channel_queues[key] = q
            self._channel_workers[key] = asyncio.create_task(self._drain_channel(key, q))
        try:
            q.put_nowait(ctx)
        except asyncio.QueueFull:
            if self.on_error:
                self.on_error(RuntimeError(f"channel queue full for {key}, dropped event {event.message_id}"))

    async def _drain_channel(self, key: str, q: asyncio.Queue[WakeupContext]) -> None:
        try:
            while not self._closed:
                ctx = await q.get()
                try:
                    for handler in list(self._handlers):
                        res = handler(ctx)
                        if inspect.isawaitable(res):
                            await res
                except Exception as exc:
                    if self.on_error:
                        self.on_error(exc)
                finally:
                    q.task_done()
        except asyncio.CancelledError:
            return
        finally:
            self._channel_workers.pop(key, None)
            self._channel_queues.pop(key, None)


def parse_offline_webhook(body: dict[str, Any]) -> ColdStartWebhookEvent:
    """Parse WuKongIM msg.offline webhook payload (both plain to_uids and gzip compress_to_uids)."""
    if not isinstance(body, dict):
        raise ValueError("offline webhook body must be a JSON object")
    to_uids: list[str] = []
    if isinstance(body.get("to_uids"), list):
        to_uids = [str(u) for u in body["to_uids"]]
    elif body.get("compress") == "gzip" and isinstance(body.get("compress_to_uids"), str):
        raw = gzip.decompress(base64.b64decode(body["compress_to_uids"])).decode("utf-8").strip()
        parsed = json.loads(raw)
        if not isinstance(parsed, list):
            raise ValueError("decompressed compress_to_uids is not a JSON array")
        to_uids = [str(u) for u in parsed]
    return ColdStartWebhookEvent(
        channel_id=str(body.get("channel_id") or ""),
        channel_type=int(body.get("channel_type") or 0),
        from_uid=str(body.get("from_uid") or ""),
        message_id=_extract_decimal_message_id(body),
        message_seq=int(body.get("message_seq") or 0),
        client_msg_no=str(body.get("client_msg_no") or ""),
        to_uids=to_uids,
        raw=body,
    )


def _is_loopback_host(host: str) -> bool:
    return host.strip().lower() in ("127.0.0.1", "::1", "localhost")


class ColdStartWebhookServer:
    """Bounded loopback-only asyncio HTTP webhook server for msg.offline and agent.loop_limit."""

    def __init__(
        self,
        *,
        host: str = "127.0.0.1",
        port: int = 8091,
        path: str = "/webhook",
        on_offline_wakeup: Callable[[ColdStartWebhookEvent], Awaitable[None] | None] | None = None,
        on_loop_limit: Callable[[LoopLimitWebhookEvent], Awaitable[None] | None] | None = None,
    ) -> None:
        if not _is_loopback_host(host):
            raise ValueError(f"ColdStartWebhookServer must bind a loopback host (127.0.0.1, ::1, localhost); got {host!r}")
        self.host = host
        self.port = port
        self.path = path
        self.on_offline_wakeup = on_offline_wakeup
        self.on_loop_limit = on_loop_limit
        self._server: asyncio.AbstractServer | None = None

    async def start(self) -> str:
        self._server = await asyncio.start_server(self._handle_conn, self.host, self.port)
        sock = self._server.sockets[0]
        bound_port = sock.getsockname()[1]
        self.port = bound_port
        display_host = f"[{self.host}]" if ":" in self.host else self.host
        return f"http://{display_host}:{bound_port}{self.path}"

    async def close(self) -> None:
        if self._server is not None:
            self._server.close()
            await self._server.wait_closed()
            self._server = None

    async def _handle_conn(self, reader: asyncio.StreamReader, writer: asyncio.StreamWriter) -> None:
        try:
            raw_head = await asyncio.wait_for(reader.readuntil(b"\r\n\r\n"), timeout=5.0)
            head_lines = raw_head.decode("latin-1").split("\r\n")
            if not head_lines:
                await self._write_resp(writer, 400, {"error": "empty request"})
                return
            req_parts = head_lines[0].split(" ")
            if len(req_parts) < 2:
                await self._write_resp(writer, 400, {"error": "malformed request line"})
                return
            method, target = req_parts[0], req_parts[1]
            parsed_url = urllib.parse.urlsplit(target)
            headers: dict[str, str] = {}
            for line in head_lines[1:]:
                if ":" in line:
                    k, v = line.split(":", 1)
                    headers[k.strip().lower()] = v.strip()

            if method == "GET" and parsed_url.path == "/healthz":
                await self._write_resp(writer, 200, {"ok": True})
                return
            if method != "POST" or parsed_url.path != self.path:
                await self._write_resp(writer, 404, {"error": "not found"})
                return

            if "chunked" in headers.get("transfer-encoding", "").lower():
                raw_body = await self._read_chunked_body(reader)
            else:
                content_len = int(headers.get("content-length") or "0")
                if content_len < 0 or content_len > _MAX_WEBHOOK_BODY_BYTES:
                    await self._write_resp(writer, 413, {"error": "payload too large"})
                    return
                raw_body = (
                    await asyncio.wait_for(reader.readexactly(content_len), timeout=5.0)
                    if content_len > 0
                    else b"{}"
                )
            body = json.loads(raw_body.decode("utf-8"))
            query = urllib.parse.parse_qs(parsed_url.query)
            event_name = (query.get("event") or [str(body.get("event") or "")])[0]

            if event_name == "msg.offline" and self.on_offline_wakeup is not None:
                res = self.on_offline_wakeup(parse_offline_webhook(body))
                if inspect.isawaitable(res):
                    await res
            elif event_name == "agent.loop_limit" and self.on_loop_limit is not None:
                ev = LoopLimitWebhookEvent(
                    event="agent.loop_limit",
                    channel_id=str(body.get("channel_id") or ""),
                    channel_type=int(body.get("channel_type") or 0),
                    parent_channel_id=str(body.get("parent_channel_id") or body.get("channel_id") or ""),
                    parent_channel_type=int(body.get("parent_channel_type") or body.get("channel_type") or 0),
                    from_uid=str(body.get("from_uid") or ""),
                    consecutive_agent_turns=int(body.get("consecutive_agent_turns") or 0),
                    effective_hop=int(body.get("effective_hop") or 0),
                    max_consecutive_agent_turns=int(body.get("max_consecutive_agent_turns") or 0),
                    max_hop_depth=int(body.get("max_hop_depth") or 0),
                    raw=body,
                )
                res = self.on_loop_limit(ev)
                if inspect.isawaitable(res):
                    await res

            await self._write_resp(writer, 200, {"ok": True})
        except Exception as exc:
            try:
                await self._write_resp(writer, 400, {"error": str(exc)})
            except Exception:
                pass
        finally:
            writer.close()
            try:
                await writer.wait_closed()
            except Exception:
                pass

    @staticmethod
    async def _read_chunked_body(reader: asyncio.StreamReader) -> bytes:
        chunks: list[bytes] = []
        total = 0
        while True:
            size_line = await asyncio.wait_for(reader.readuntil(b"\r\n"), timeout=5.0)
            size = int(size_line.split(b";", 1)[0].strip(), 16)
            if size == 0:
                await asyncio.wait_for(reader.readuntil(b"\r\n"), timeout=5.0)
                break
            total += size
            if total > _MAX_WEBHOOK_BODY_BYTES:
                raise ValueError("chunked payload exceeds max webhook body bytes")
            chunks.append(await asyncio.wait_for(reader.readexactly(size), timeout=5.0))
            await asyncio.wait_for(reader.readexactly(2), timeout=5.0)
        return b"".join(chunks)

    @staticmethod
    async def _write_resp(writer: asyncio.StreamWriter, status: int, body: dict[str, Any]) -> None:
        raw = json.dumps(body).encode("utf-8")
        reason = {200: "OK", 400: "Bad Request", 404: "Not Found", 413: "Payload Too Large"}.get(status, "Error")
        head = (
            f"HTTP/1.1 {status} {reason}\r\n"
            "Content-Type: application/json\r\n"
            f"Content-Length: {len(raw)}\r\n"
            "Connection: close\r\n\r\n"
        ).encode("ascii")
        writer.write(head + raw)
        await writer.drain()
