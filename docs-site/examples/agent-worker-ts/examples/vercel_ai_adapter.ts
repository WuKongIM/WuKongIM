import {
  AgentWorker,
  LoopLimitError,
  type AgentWakeupContext,
} from '../src/index.mjs';

/**
 * Minimal adapter connecting any streaming LLM runner (for example Vercel AI SDK
 * `streamText({ model, messages }).textStream`) into a WuKongIM AgentGroup (12).
 *
 * Replace `runStreamingModel` with:
 *   import { streamText } from 'ai';
 *   import { openai } from '@ai-sdk/openai';
 *   const result = streamText({ model: openai('gpt-4o-mini'), messages });
 *   return { textStream: result.textStream, nextAgentUid: 'agent:reviewer' };
 */
export interface StreamingLLMResult {
  textStream: AsyncIterable<string>;
  nextAgentUid?: string;
}

export type StreamingLLMRunner = (input: {
  prompt: string;
  history: Array<{ role: 'user' | 'assistant'; content: string }>;
  channelId: string;
  traceId: string;
}) => Promise<StreamingLLMResult>;

export function attachStreamingLLMAdapter(
  worker: AgentWorker,
  runner: StreamingLLMRunner,
): () => void {
  return worker.onWakeup(async (ctx: AgentWakeupContext) => {
    // Pull missed room/thread context on demand (targeted agents skip unrelated chatter).
    const synced = await ctx.syncHistory({ limit: 30, includeEventMeta: true });
    const history = synced.messages
      .filter((m) => m.text.trim() !== '')
      .map((m) => ({
        role: (m.fromUid === worker.uid ? 'assistant' : 'user') as 'user' | 'assistant',
        content: `[${m.fromUid}] ${m.text}`,
      }));

    const { textStream, nextAgentUid } = await runner({
      prompt: ctx.event.text,
      history,
      channelId: ctx.event.channelId,
      traceId: ctx.traceId,
    });

    try {
      // Human and wake_mode=always members see live stream.delta tokens;
      // nextAgentUid is woken atomically ONLY after stream.finish commits.
      await ctx.streamReply(textStream, {
        wakeUids: nextAgentUid ? [nextAgentUid] : undefined,
      });
    } catch (err: unknown) {
      if (err instanceof LoopLimitError) {
        // Mandatory guardrail: never auto-retry on reason_code=31.
        console.warn(`[${worker.uid}] anti-loop guard triggered on ${ctx.event.channelId}; awaiting human turn`);
        return;
      }
      throw err;
    }
  });
}
