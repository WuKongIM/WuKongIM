import {
  createColdStartWebhookServer,
  type ColdStartWebhookEvent,
  type LoopLimitWebhookEvent,
} from '../src/index.mjs';

const host = process.env.WK_WEBHOOK_HOST || '127.0.0.1';
const port = Number(process.env.WK_WEBHOOK_PORT || '8091');

async function main(): Promise<void> {
  const srv = createColdStartWebhookServer({
    host,
    port,
    path: '/webhook',
    onOfflineWakeup: async (event: ColdStartWebhookEvent) => {
      // Triggered by WuKongIM when a targeted agent UID has no active WebSocket session.
      // Spawn a serverless function, Kubernetes Job, or short-lived AgentWorker here.
      console.log(
        `[cold-start] msg.offline channel=${event.channelId} from=${event.fromUid} msg=${event.messageId} wake_offline=${JSON.stringify(event.toUids)}`,
      );
    },
    onLoopLimit: async (event: LoopLimitWebhookEvent) => {
      // Opt-in alert when webhook.focus_events includes "agent.loop_limit".
      console.warn(
        `[alert] agent.loop_limit channel=${event.channelId} from=${event.fromUid} turns=${event.consecutiveAgentTurns}/${event.maxConsecutiveAgentTurns} hop=${event.effectiveHop}/${event.maxHopDepth}`,
      );
    },
  });

  const bound = await srv.start();
  console.log(`WuKongIM Agent cold-start webhook listening on ${bound.url}`);

  const shutdown = (): void => {
    void srv.close().then(() => process.exit(0));
  };
  process.once('SIGINT', shutdown);
  process.once('SIGTERM', shutdown);
}

main().catch((err: unknown) => {
  console.error(err);
  process.exitCode = 1;
});
