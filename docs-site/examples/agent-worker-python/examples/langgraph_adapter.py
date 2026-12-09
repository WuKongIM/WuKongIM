"""~55-line adapter bridging LangGraph (or OpenAI Agents SDK) into WuKongIM AgentGroup (12).

Real LangGraph usage:
    from langgraph.graph import StateGraph
    graph = builder.compile()

    async def run_langgraph(prompt: str, history: list[dict], thread_id: str):
        async for chunk, _meta in graph.astream(
            {"messages": history + [{"role": "user", "content": prompt}]},
            config={"configurable": {"thread_id": thread_id}},
            stream_mode="messages",
        ):
            if getattr(chunk, "content", None):
                yield str(chunk.content)

Real OpenAI Agents SDK usage:
    from agents import Runner
    async def run_openai_agent(prompt: str, history: list[dict], thread_id: str):
        stream = Runner.run_streamed(my_agent, input=prompt)
        async for ev in stream.stream_events():
            if ev.type == "raw_response_event" and getattr(ev.data, "delta", None):
                yield ev.data.delta
"""

from __future__ import annotations

from typing import AsyncIterable, Callable

from wukongim_agent_worker import AgentWorker, LoopLimitError, WakeupContext

GraphStreamRunner = Callable[[str, list[dict[str, str]], str], AsyncIterable[str]]


def attach_langgraph_worker(
    worker: AgentWorker,
    stream_runner: GraphStreamRunner,
    *,
    next_agent_uid: str | None = None,
    history_limit: int = 30,
) -> None:
    """Wire any async token-streaming LangGraph / OpenAI Agents runner to a WuKongIM AgentWorker."""

    @worker.on_wakeup
    async def _handle(ctx: WakeupContext) -> None:
        # Targeted agents skip unrelated room chatter, so pull durable history on demand.
        synced = await ctx.sync_history(limit=history_limit, include_event_meta=True)
        history = [
            {
                "role": "assistant" if m["from_uid"] == worker.uid else "user",
                "content": f"[{m['from_uid']}] {m['text']}",
            }
            for m in synced
            if str(m.get("text") or "").strip()
        ]

        # Key LangGraph checkpointing / memory cleanly by WuKongIM channel_id (room or derived thread).
        token_stream = stream_runner(ctx.event.text, history, ctx.event.channel_id)
        try:
            # Humans & wake_mode=always members see live stream.delta tokens;
            # next_agent_uid is woken atomically ONLY when stream.finish commits.
            await ctx.stream_reply(
                token_stream,
                wake_uids=[next_agent_uid] if next_agent_uid else None,
            )
        except LoopLimitError:
            # Mandatory guardrail: never auto-retry on reason_code=31.
            print(f"[{worker.uid}] anti-loop guard triggered on {ctx.event.channel_id}; awaiting human turn")
