"""Runnable loopback webhook server for msg.offline cold-start wakeups and agent.loop_limit alerts."""

from __future__ import annotations

import asyncio
import os
import signal

from wukongim_agent_worker import (
    ColdStartWebhookEvent,
    ColdStartWebhookServer,
    LoopLimitWebhookEvent,
)


async def main() -> None:
    host = os.environ.get("WK_WEBHOOK_HOST", "127.0.0.1")
    port = int(os.environ.get("WK_WEBHOOK_PORT", "8091"))

    async def on_offline(event: ColdStartWebhookEvent) -> None:
        # WuKongIM fires msg.offline when a targeted agent UID has no active WebSocket session.
        # Launch a container, Celery/Temporal task, or ephemeral AgentWorker here.
        print(
            f"[cold-start] msg.offline channel={event.channel_id} from={event.from_uid} "
            f"msg={event.message_id} wake_offline={event.to_uids}",
            flush=True,
        )

    async def on_loop(event: LoopLimitWebhookEvent) -> None:
        # Opt-in soft-freeze alert when webhook.focus_events includes "agent.loop_limit".
        print(
            f"[alert] agent.loop_limit channel={event.channel_id} from={event.from_uid} "
            f"turns={event.consecutive_agent_turns}/{event.max_consecutive_agent_turns} "
            f"hop={event.effective_hop}/{event.max_hop_depth}",
            flush=True,
        )

    srv = ColdStartWebhookServer(
        host=host,
        port=port,
        path="/webhook",
        on_offline_wakeup=on_offline,
        on_loop_limit=on_loop,
    )
    url = await srv.start()
    print(f"WuKongIM Agent cold-start webhook listening on {url}", flush=True)

    stop_event = asyncio.Event()
    loop = asyncio.get_running_loop()
    for sig in (signal.SIGINT, signal.SIGTERM):
        try:
            loop.add_signal_handler(sig, stop_event.set)
        except NotImplementedError:
            pass
    await stop_event.wait()
    await srv.close()


if __name__ == "__main__":
    asyncio.run(main())
