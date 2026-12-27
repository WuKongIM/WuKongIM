#!/usr/bin/env python3
"""Synchronous msg.before_send HMAC-verified benchmark responder (stdlib only).

Simulates a same-AZ moderation/policy callback with deterministic latency (--delay-ms),
verifies X-WK-Timestamp + X-WK-Signature ("sha256=" + hex(HMAC-SHA256(secret, ts + "." + rawBody))),
returns {"allow": true} on valid requests (401 on forged/missing signatures when --secret is set),
and flushes request/verification counters to --stats-file on exit.
"""

from __future__ import annotations

import argparse
import hashlib
import hmac
import json
import signal
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any


def compute_signature(secret: str, timestamp: str, raw_body: bytes) -> str:
    msg = (timestamp + ".").encode("utf-8") + raw_body
    digest = hmac.new(secret.encode("utf-8"), msg, hashlib.sha256).hexdigest()
    return "sha256=" + digest


def verify_signature(secret: str, timestamp: str, signature: str, raw_body: bytes) -> bool:
    if not secret:
        return True
    if not timestamp or not signature:
        return False
    expected = compute_signature(secret, timestamp, raw_body)
    return hmac.compare_digest(expected, signature.strip())


def run_self_test() -> int:
    secret = "unit-test-secret"
    ts = "1700000000"
    body = b'{"from_uid":"u1","channel_id":"u2","channel_type":1,"payload":"aGk="}'
    good_sig = compute_signature(secret, ts, body)
    assert verify_signature(secret, ts, good_sig, body), "valid signature rejected"
    assert not verify_signature(secret, ts, "sha256=" + "0" * 64, body), "forged signature accepted"
    assert not verify_signature(secret, "", good_sig, body), "missing timestamp accepted"
    assert not verify_signature(secret, ts, "", body), "missing signature accepted"
    assert verify_signature("", "", "", body), "empty secret should allow unsigned mode"
    print("self-test ok")
    return 0


def make_handler(secret: str, delay_sec: float, stats: dict[str, int], lock: threading.Lock) -> type[BaseHTTPRequestHandler]:
    class BeforeSendHandler(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, format: str, *args: Any) -> None:
            return

        def do_POST(self) -> None:
            length = int(self.headers.get("Content-Length") or "0")
            raw_body = self.rfile.read(length) if length > 0 else b""
            ts = self.headers.get("X-WK-Timestamp", "")
            sig = self.headers.get("X-WK-Signature", "")
            ok = verify_signature(secret, ts, sig, raw_body)
            with lock:
                stats["requests"] += 1
                if ok:
                    stats["verified_signatures"] += 1
                else:
                    stats["rejected_signatures"] += 1

            if not ok:
                payload = b'{"error":"invalid_signature"}'
                self.send_response(401)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                self.wfile.write(payload)
                return

            if delay_sec > 0:
                time.sleep(delay_sec)

            payload = b'{"allow":true}'
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)

    return BeforeSendHandler


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description="HMAC-verified msg.before_send benchmark responder.")
    parser.add_argument("--listen", default="0.0.0.0:18080", help="host:port to bind")
    parser.add_argument("--path", default="/before-send", help="callback path advertised in ready-file")
    parser.add_argument("--advertise-host", default="", help="host advertised in ready-file URL (defaults to bind host)")
    parser.add_argument("--delay-ms", type=float, default=5.0, help="simulated synchronous moderation delay in milliseconds")
    parser.add_argument("--secret", default="", help="shared HMAC-SHA256 secret (empty disables signature check)")
    parser.add_argument("--ready-file", default="", help="write bound URL JSON to this path once listening")
    parser.add_argument("--stats-file", default="", help="write final request statistics JSON on shutdown")
    parser.add_argument("--self-test", action="store_true", help="run pure HMAC verification self-test and exit")
    args = parser.parse_args(argv)

    if args.self_test:
        return run_self_test()

    host, port_s = args.listen.rsplit(":", 1)
    port = int(port_s)
    stats = {"requests": 0, "verified_signatures": 0, "rejected_signatures": 0}
    lock = threading.Lock()
    handler_cls = make_handler(args.secret, max(0.0, args.delay_ms) / 1000.0, stats, lock)
    server = ThreadingHTTPServer((host, port), handler_cls)
    bound_host, bound_port = server.server_address[0], server.server_address[1]
    adv_host = args.advertise_host or ("127.0.0.1" if bound_host in ("0.0.0.0", "") else bound_host)
    url = f"http://{adv_host}:{bound_port}{args.path}"

    if args.ready_file:
        p = Path(args.ready_file)
        p.parent.mkdir(parents=True, exist_ok=True)
        tmp = p.with_suffix(p.suffix + ".tmp")
        tmp.write_text(json.dumps({"url": url, "port": bound_port}, indent=2) + "\n", encoding="utf-8")
        tmp.replace(p)

    def _shutdown(_signum: int, _frame: Any) -> None:
        threading.Thread(target=server.shutdown, daemon=True).start()

    signal.signal(signal.SIGTERM, _shutdown)
    signal.signal(signal.SIGINT, _shutdown)

    try:
        server.serve_forever(poll_interval=0.1)
    finally:
        server.server_close()
        if args.stats_file:
            sp = Path(args.stats_file)
            sp.parent.mkdir(parents=True, exist_ok=True)
            with lock:
                snapshot = dict(stats)
            sp.write_text(json.dumps(snapshot, indent=2) + "\n", encoding="utf-8")
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
