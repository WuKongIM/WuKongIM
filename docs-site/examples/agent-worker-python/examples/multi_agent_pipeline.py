"""Runnable 2-agent (planner -> coder) streaming handoff + Thread reply demo."""

from __future__ import annotations

import asyncio
import os

from wukongim_agent_worker import (
    AgentGroupControlClient,
    AgentWorker,
    LoopLimitError,
    WakeupContext,
)


async def mock_plan_stream(prompt: str):
    yield f'Plan for "{prompt}":\n'
    await asyncio.sleep(0.08)
    yield "1. Add per-IP sliding-window middleware.\n"
    await asyncio.sleep(0.08)
    yield "2. Hand off to agent:coder for implementation."


async def main() -> None:
    api_url = os.environ.get("WK_API_URL", "http://127.0.0.1:5001")
    room_id = os.environ.get("WK_ROOM_ID", "py-demo-room-1")

    control = AgentGroupControlClient(api_url=api_url)
    await control.register_token("alice", "tok-alice")
    await control.create_agent_group(
        room_id,
        reset=True,
        max_consecutive_agent_turns=6,
        max_hop_depth=4,
        member_specs=[
            {"uid": "alice", "role": "human"},
            {"uid": "agent:planner", "role": "agent"},
            {"uid": "agent:coder", "role": "agent"},
        ],
    )

    planner = AgentWorker(
        "agent:planner",
        api_url=api_url,
        token="tok-planner",
        register_token=True,
        channel_filter=room_id,
    )
    coder = AgentWorker(
        "agent:coder",
        api_url=api_url,
        token="tok-coder",
        register_token=True,
        channel_filter=room_id,
    )

    @planner.on_wakeup
    async def on_planner_wakeup(ctx: WakeupContext) -> None:
        if ctx.event.from_uid != "alice":
            return
        try:
            await ctx.stream_reply(mock_plan_stream(ctx.event.text), wake_uids=["agent:coder"])
        except LoopLimitError:
            print("[planner] anti-loop guard triggered (reason=31), awaiting human reset")

    @coder.on_wakeup
    async def on_coder_wakeup(ctx: WakeupContext) -> None:
        history = await ctx.sync_history(limit=20)
        print(
            f"[coder] woken by {ctx.event.from_uid} ({ctx.event.kind}:{ctx.event.event_type}), "
            f"synced {len(history)} msgs"
        )
        try:
            await ctx.reply_in_thread(
                "Implemented login IP rate limiter and verified unit tests.",
                wake_uids=["alice"],
            )
        except LoopLimitError:
            print("[coder] anti-loop guard triggered (reason=31), awaiting human reset")

    await asyncio.gather(planner.start(), coder.start())
    await control.send_message(
        from_uid="alice",
        channel_id=room_id,
        text="Add IP rate limiting to /login.",
        wake_uids=["agent:planner"],
        trace_id="trace-py-demo-1",
    )

    await asyncio.sleep(1.5)
    await asyncio.gather(planner.close(), coder.close())


if __name__ == "__main__":
    asyncio.run(main())
