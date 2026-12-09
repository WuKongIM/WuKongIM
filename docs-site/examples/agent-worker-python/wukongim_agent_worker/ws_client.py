"""Pure-stdlib RFC 6455 asyncio WebSocket client (zero external dependencies)."""

from __future__ import annotations

import asyncio
import base64
import hashlib
import os
import ssl
import struct
from urllib.parse import urlparse

_WS_GUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
_OP_CONT = 0x0
_OP_TEXT = 0x1
_OP_BINARY = 0x2
_OP_CLOSE = 0x8
_OP_PING = 0x9
_OP_PONG = 0xA


def compute_accept_key(sec_websocket_key: str) -> str:
    """Compute the RFC 6455 Sec-WebSocket-Accept header value."""
    digest = hashlib.sha1((sec_websocket_key + _WS_GUID).encode("ascii")).digest()
    return base64.b64encode(digest).decode("ascii")


def encode_client_frame(opcode: int, payload: bytes, mask_key: bytes | None = None) -> bytes:
    """Encode a single FIN client-to-server WebSocket frame (always masked per RFC 6455)."""
    mask = mask_key if mask_key is not None else os.urandom(4)
    if len(mask) != 4:
        raise ValueError("mask_key must be exactly 4 bytes")
    length = len(payload)
    header = bytearray()
    header.append(0x80 | (opcode & 0x0F))
    if length < 126:
        header.append(0x80 | length)
    elif length <= 0xFFFF:
        header.append(0x80 | 126)
        header.extend(struct.pack("!H", length))
    else:
        header.append(0x80 | 127)
        header.extend(struct.pack("!Q", length))
    header.extend(mask)
    masked = bytes(b ^ mask[i & 3] for i, b in enumerate(payload))
    return bytes(header) + masked


async def read_server_frame(
    reader: asyncio.StreamReader,
    max_frame_bytes: int = 2 * 1024 * 1024,
) -> tuple[bool, int, bytes]:
    """Read one WebSocket frame from reader, enforcing max_frame_bytes."""
    head = await reader.readexactly(2)
    b1, b2 = head[0], head[1]
    fin = (b1 & 0x80) != 0
    opcode = b1 & 0x0F
    masked = (b2 & 0x80) != 0
    length = b2 & 0x7F
    if length == 126:
        length = struct.unpack("!H", await reader.readexactly(2))[0]
    elif length == 127:
        length = struct.unpack("!Q", await reader.readexactly(8))[0]
    if length > max_frame_bytes:
        raise ValueError(f"WebSocket frame size {length} exceeds max_frame_bytes={max_frame_bytes}")
    mask_key = await reader.readexactly(4) if masked else None
    payload = await reader.readexactly(length) if length > 0 else b""
    if mask_key is not None:
        payload = bytes(b ^ mask_key[i & 3] for i, b in enumerate(payload))
    return fin, opcode, payload


class AsyncWebSocketClient:
    """Minimal RFC 6455 asyncio WebSocket client supporting ws:// and wss://."""

    def __init__(
        self,
        reader: asyncio.StreamReader,
        writer: asyncio.StreamWriter,
        max_frame_bytes: int = 2 * 1024 * 1024,
    ) -> None:
        self._reader = reader
        self._writer = writer
        self._max_frame_bytes = max_frame_bytes
        self._write_lock = asyncio.Lock()
        self._closed = False

    @property
    def closed(self) -> bool:
        return self._closed

    @classmethod
    async def connect(
        cls,
        url: str,
        timeout: float = 15.0,
        max_frame_bytes: int = 2 * 1024 * 1024,
    ) -> "AsyncWebSocketClient":
        parsed = urlparse(url)
        if parsed.scheme not in ("ws", "wss") or not parsed.hostname:
            raise ValueError(f"invalid WebSocket URL: {url!r}")
        use_tls = parsed.scheme == "wss"
        port = parsed.port or (443 if use_tls else 80)
        path = parsed.path or "/"
        if parsed.query:
            path = f"{path}?{parsed.query}"
        default_port = 443 if use_tls else 80
        host_header = parsed.hostname if port == default_port else f"{parsed.hostname}:{port}"

        ssl_ctx = ssl.create_default_context() if use_tls else None
        reader, writer = await asyncio.wait_for(
            asyncio.open_connection(parsed.hostname, port, ssl=ssl_ctx, limit=max_frame_bytes),
            timeout=timeout,
        )
        try:
            key = base64.b64encode(os.urandom(16)).decode("ascii")
            req = (
                f"GET {path} HTTP/1.1\r\n"
                f"Host: {host_header}\r\n"
                "Upgrade: websocket\r\n"
                "Connection: Upgrade\r\n"
                f"Sec-WebSocket-Key: {key}\r\n"
                "Sec-WebSocket-Version: 13\r\n"
                "\r\n"
            ).encode("ascii")
            writer.write(req)
            await asyncio.wait_for(writer.drain(), timeout=timeout)

            raw_headers = await asyncio.wait_for(reader.readuntil(b"\r\n\r\n"), timeout=timeout)
            lines = raw_headers.decode("latin-1").split("\r\n")
            if not lines or " 101 " not in lines[0]:
                raise ConnectionError(f"WebSocket handshake failed: {lines[0] if lines else 'empty response'}")
            headers: dict[str, str] = {}
            for line in lines[1:]:
                if ":" in line:
                    k, v = line.split(":", 1)
                    headers[k.strip().lower()] = v.strip()
            expected_accept = compute_accept_key(key)
            if headers.get("sec-websocket-accept") != expected_accept:
                raise ConnectionError("WebSocket handshake rejected: invalid Sec-WebSocket-Accept header")
            return cls(reader, writer, max_frame_bytes=max_frame_bytes)
        except Exception:
            writer.close()
            try:
                await writer.wait_closed()
            except Exception:
                pass
            raise

    async def send_text(self, text: str) -> None:
        if self._closed:
            raise ConnectionError("WebSocket is closed")
        frame = encode_client_frame(_OP_TEXT, text.encode("utf-8"))
        async with self._write_lock:
            self._writer.write(frame)
            await self._writer.drain()

    async def recv_text(self) -> str | None:
        """Receive the next complete text message, or None on clean close/EOF."""
        fragments: list[bytes] = []
        total_len = 0
        while True:
            try:
                fin, opcode, payload = await read_server_frame(self._reader, max_frame_bytes=self._max_frame_bytes)
            except (asyncio.IncompleteReadError, ConnectionError, OSError):
                self._closed = True
                return None

            if opcode == _OP_PING:
                async with self._write_lock:
                    self._writer.write(encode_client_frame(_OP_PONG, payload))
                    await self._writer.drain()
                continue
            if opcode == _OP_PONG:
                continue
            if opcode == _OP_CLOSE:
                if not self._closed:
                    self._closed = True
                    try:
                        async with self._write_lock:
                            self._writer.write(encode_client_frame(_OP_CLOSE, b""))
                            await self._writer.drain()
                    except Exception:
                        pass
                return None

            if opcode in (_OP_TEXT, _OP_BINARY, _OP_CONT):
                total_len += len(payload)
                if total_len > self._max_frame_bytes:
                    raise ValueError(f"fragmented WebSocket message exceeds max_frame_bytes={self._max_frame_bytes}")
                fragments.append(payload)
                if fin:
                    return b"".join(fragments).decode("utf-8", errors="replace")

    async def close(self) -> None:
        if self._closed:
            return
        self._closed = True
        try:
            async with self._write_lock:
                self._writer.write(encode_client_frame(_OP_CLOSE, b""))
                await self._writer.drain()
        except Exception:
            pass
        try:
            self._writer.close()
            await self._writer.wait_closed()
        except Exception:
            pass
