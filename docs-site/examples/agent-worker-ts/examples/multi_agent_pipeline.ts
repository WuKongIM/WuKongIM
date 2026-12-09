import {
  AgentGroupControlClient,
  AgentWorker,
  LoopLimitError,
  type AgentWakeupContext,
} from '../src/index.mjs';

const apiUrl = process.env.WK_API_URL || 'http://127.0.0.1:5001';
const roomId = process.env.WK_ROOM_ID || 'ts-demo-room-1';

async function* mockPlanStream(prompt: string): AsyncGenerator<string> {
  yield `Plan for "${prompt}":\n`;
  await new Promise((r) => setTimeout(r, 80));
  yield '1. Add per-IP sliding-window middleware.\n';
  await new Promise((r) => setTimeout(r, 80));
  yield '2. Hand off to agent:coder for implementation.';
}

async function main(): Promise<void> {
  const control = new AgentGroupControlClient({ apiUrl });
  await control.registerToken({ uid: 'alice', token: 'tok-alice' });
  await control.createAgentGroup({
    channelId: roomId,
    reset: true,
    policy: { maxConsecutiveAgentTurns: 6, maxHopDepth: 4 },
    memberSpecs: [
      { uid: 'alice', role: 'human' },
      { uid: 'agent:planner', role: 'agent' },
      { uid: 'agent:coder', role: 'agent' },
    ],
  });

  const planner = new AgentWorker({
    apiUrl,
    uid: 'agent:planner',
    token: 'tok-planner',
    registerToken: true,
    channelFilter: roomId,
  });
  const coder = new AgentWorker({
    apiUrl,
    uid: 'agent:coder',
    token: 'tok-coder',
    registerToken: true,
    channelFilter: roomId,
  });

  planner.onWakeup(async (ctx: AgentWakeupContext) => {
    if (ctx.event.fromUid !== 'alice') {
      return;
    }
    try {
      await ctx.streamReply(mockPlanStream(ctx.event.text), {
        wakeUids: ['agent:coder'],
      });
    } catch (err: unknown) {
      if (err instanceof LoopLimitError) {
        console.warn('[planner] soft-frozen (reason=31), waiting for human reset');
        return;
      }
      throw err;
    }
  });

  coder.onWakeup(async (ctx: AgentWakeupContext) => {
    const history = await ctx.syncHistory({ limit: 20 });
    console.log(`[coder] woken by ${ctx.event.fromUid} (${ctx.event.kind}:${ctx.event.eventType}), synced ${history.messages.length} msgs`);
    try {
      await ctx.replyInThread('Implemented login IP rate limiter and verified unit tests.', {
        wakeUids: ['alice'],
      });
    } catch (err: unknown) {
      if (err instanceof LoopLimitError) {
        console.warn('[coder] soft-frozen (reason=31), waiting for human reset');
        return;
      }
      throw err;
    }
  });

  await Promise.all([planner.start(), coder.start()]);
  await control.sendMessage({
    fromUid: 'alice',
    channelId: roomId,
    text: 'Add IP rate limiting to /login.',
    agentRouting: { wakeUids: ['agent:planner'], traceId: 'trace-ts-demo-1' },
  });

  await new Promise((r) => setTimeout(r, 1500));
  await Promise.all([planner.close(), coder.close()]);
}

main().catch((err: unknown) => {
  console.error(err);
  process.exitCode = 1;
});
