import {
  AgentGroupControlClient,
  AgentWorker,
  CHANNEL_TYPE_AGENT_GROUP,
  LoopLimitError,
  createColdStartWebhookServer,
  encodeAgentThreadId,
  type AgentWakeupContext,
  type ColdStartWebhookEvent,
  type LoopLimitWebhookEvent,
} from '../src/index.mjs';

// Compile-time type contract verification checked by tsc --noEmit.
export async function verifyTypeContracts(): Promise<void> {
  const control = new AgentGroupControlClient({
    apiUrl: 'http://127.0.0.1:5001',
    apiToken: 'optional-bearer',
  });

  await control.registerToken({
    uid: 'agent:coder',
    token: 'secret',
    deviceFlag: 1,
    deviceLevel: 1,
  });

  await control.createAgentGroup({
    channelId: 'dev-room-42',
    reset: true,
    policy: { maxConsecutiveAgentTurns: 8, maxHopDepth: 4 },
    memberSpecs: [
      { uid: 'alice', role: 'human' },
      { uid: 'agent:coder', role: 'agent' },
    ],
  });

  const worker = new AgentWorker({
    apiUrl: 'http://127.0.0.1:5001',
    uid: 'agent:coder',
    token: 'secret',
    channelFilter: 'dev-room-42',
  });

  worker.onWakeup(async (ctx: AgentWakeupContext) => {
    const _threadId: string = encodeAgentThreadId(ctx.parentChannelId, ctx.event.messageId);
    void _threadId;
    try {
      await ctx.streamReply(['part 1 ', 'part 2'], { wakeUids: ['agent:reviewer'] });
    } catch (err: unknown) {
      if (err instanceof LoopLimitError) {
        const _code: 31 = err.reasonCode;
        void _code;
      }
    }
  });

  const webhook = createColdStartWebhookServer({
    host: '127.0.0.1',
    port: 0,
    onOfflineWakeup: (ev: ColdStartWebhookEvent) => {
      const _uids: string[] = ev.toUids;
      void _uids;
    },
    onLoopLimit: (ev: LoopLimitWebhookEvent) => {
      const _type: number = ev.channelType || CHANNEL_TYPE_AGENT_GROUP;
      void _type;
    },
  });
  void webhook;
}
