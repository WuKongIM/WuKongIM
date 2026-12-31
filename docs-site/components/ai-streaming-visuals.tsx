export type AiStreamingLocale = 'zh' | 'en';
export type AiStreamingStack = 'vercel' | 'fastapi';
type TimelineTone = 'neutral' | 'sky' | 'amber' | 'rose' | 'emerald';

export interface AiStreamingVisualProps {
  locale?: AiStreamingLocale;
  stack?: AiStreamingStack;
}

interface LocalizedText {
  zh: string;
  en: string;
}

interface StackCopy {
  rawHeader: LocalizedText;
  wkHeader: LocalizedText;
  pipeDesc: LocalizedText;
  pipeChip: string;
  cancelPrimitive: string;
  msgNoField: string;
}

const STACK_CONFIG: Record<AiStreamingStack, StackCopy> = {
  vercel: {
    rawHeader: { zh: '原生 Next.js SSE', en: 'Raw Next.js SSE' },
    wkHeader: { zh: 'WuKongIM v3 持久化流式', en: 'WuKongIM v3 Durable' },
    pipeDesc: {
      zh: 'streamText 文本流直连持久化通道',
      en: 'Pipe streamText into durable events',
    },
    pipeChip: 'pipeTextStream({ stream: result.textStream })',
    cancelPrimitive: 'AbortController',
    msgNoField: 'clientMsgNo',
  },
  fastapi: {
    rawHeader: { zh: '原生 FastAPI SSE', en: 'Raw FastAPI SSE' },
    wkHeader: { zh: 'WuKongIM v3 持久化流式', en: 'WuKongIM v3 Durable' },
    pipeDesc: {
      zh: 'LangGraph / Agents 异步流直连通道',
      en: 'Pipe async graph / agent deltas',
    },
    pipeChip: 'pipe_text_stream_async(stream=...)',
    cancelPrimitive: 'asyncio.Event',
    msgNoField: 'client_msg_no',
  },
};

const TONE_CLASS: Record<TimelineTone, string> = {
  neutral:
    'border-[var(--color-fd-border)] bg-[var(--color-fd-accent)]/50 text-[var(--color-fd-foreground)]',
  sky: 'border-sky-500/35 bg-sky-500/10 text-sky-700 dark:text-sky-300',
  amber: 'border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300',
  rose: 'border-rose-500/40 bg-rose-500/10 text-rose-700 dark:text-rose-300',
  emerald: 'border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300',
};

function pick(locale: AiStreamingLocale, text: LocalizedText): string {
  return text[locale];
}

/** Side-by-side visual comparison contrasting raw HTTP SSE with WuKongIM v3 durable streaming. */
export function SseVsWuKongComparison({
  locale = 'zh',
  stack = 'vercel',
}: AiStreamingVisualProps) {
  const zh = locale === 'zh';
  const cfg = STACK_CONFIG[stack];

  const rawChips = zh
    ? ['刷新即断流', '仅单标签可见', '换端无法 Stop', '另搭 Redis + 历史表']
    : ['Breaks on reload', 'Single-tab only', 'No cross-tab Stop', 'Needs Redis + DB glue'];
  const wkChips = zh
    ? ['单 Go 二进制 · 256 槽', '刷新快照无缝续传', '多端实时打字机', 'Stop 保留已生成快照']
    : ['1 Go binary · 256 slots', 'Zero-loss reload resume', 'Multi-device sync', 'Stop keeps snapshot'];

  const rawBullets = zh
    ? [
        '模型生成与浏览器单次 HTTP 连接强绑定，刷新、切后台或网关超时直接中断。',
        '多端同步、历史回看和断线续传需要额外维护 Redis Pub/Sub、数据库表和轮询。',
      ]
    : [
        'Generation is bound to one HTTP socket; reloads, mobile backgrounding, or proxy timeouts break it.',
        'History, multi-tab sync, and reconnect recovery require extra Redis Pub/Sub, DB tables, and polling.',
      ];
  const wkBullets = zh
    ? [
        '大模型生成在受信后端持续写入 WuKongIM 频道（setting=2 + POST /message/event），与客户端连接彻底解耦。',
        '内置 Pebble 存储 + Multi-Raft，零 Redis / Kafka / MySQL，单次 /channel/messagesync 还原完整会话与快照。',
      ]
    : [
        'Your trusted backend pipes tokens into a durable channel (setting=2 + POST /message/event), decoupled from browser sockets.',
        'Built-in Pebble + Multi-Raft (no Redis, Kafka, or MySQL); one /channel/messagesync hydrates messages and snapshots.',
      ];

  return (
    <div className="not-prose my-6 grid grid-cols-1 gap-4 md:grid-cols-2">
      <div className="rounded-xl border border-[var(--color-fd-border)] bg-[var(--color-fd-card)] p-5">
        <div className="flex items-center justify-between gap-2">
          <span className="text-xs font-bold tracking-wide text-[var(--color-fd-muted-foreground)] uppercase">
            {pick(locale, cfg.rawHeader)}
          </span>
          <span className="shrink-0 whitespace-nowrap rounded bg-rose-500/15 px-2 py-0.5 font-mono text-xs font-bold text-rose-600 dark:text-rose-400">
            {zh ? '连接强绑定' : 'Socket-Bound'}
          </span>
        </div>
        <div className="mt-3 flex flex-wrap gap-1.5">
          {rawChips.map((chip) => (
            <span
              key={chip}
              className="rounded-md border border-[var(--color-fd-border)] bg-[var(--color-fd-accent)] px-2.5 py-1 text-[11px] font-medium text-[var(--color-fd-muted-foreground)]"
            >
              {chip}
            </span>
          ))}
        </div>
        <ul className="mt-4 space-y-1.5 text-xs leading-relaxed text-[var(--color-fd-muted-foreground)]">
          {rawBullets.map((line) => (
            <li key={line}>• {line}</li>
          ))}
        </ul>
      </div>

      <div className="rounded-xl border-2 border-emerald-500/50 bg-gradient-to-br from-emerald-500/10 via-[var(--color-fd-card)] to-sky-500/5 p-5 shadow-xs">
        <div className="flex items-center justify-between gap-2">
          <span className="text-xs font-bold tracking-wide text-emerald-600 uppercase dark:text-emerald-400">
            {pick(locale, cfg.wkHeader)}
          </span>
          <span className="shrink-0 whitespace-nowrap rounded bg-emerald-500 px-2.5 py-0.5 font-mono text-xs font-bold text-white">
            {zh ? '零中间件' : 'Single Binary'}
          </span>
        </div>
        <div className="mt-3 flex flex-wrap gap-1.5">
          {wkChips.map((chip) => (
            <span
              key={chip}
              className="rounded-md border border-emerald-500/35 bg-emerald-500/10 px-2.5 py-1 text-[11px] font-semibold text-[var(--color-fd-foreground)]"
            >
              {chip}
            </span>
          ))}
        </div>
        <ul className="mt-4 space-y-1.5 text-xs leading-relaxed text-[var(--color-fd-foreground)]">
          {wkBullets.map((line) => (
            <li key={line}>✓ {line}</li>
          ))}
        </ul>
      </div>
    </div>
  );
}

/** Four-step visual integration pipeline strip summarizing the end-to-end flow at a glance. */
export function AiStreamingStepStrip({
  locale = 'zh',
  stack = 'vercel',
}: AiStreamingVisualProps) {
  const cfg = STACK_CONFIG[stack];

  const steps = [
    {
      num: '1',
      title: pick(locale, { zh: '拉起沙盒', en: 'Boot Sandbox' }),
      desc: pick(locale, {
        zh: '零配置 256 槽单节点集群',
        en: 'Zero-config 256-slot single-node cluster',
      }),
      chip: 'wukongim dev --output json',
      accent: 'border-sky-500/30 bg-sky-500/5',
      badge: 'bg-sky-500 text-white',
    },
    {
      num: '2',
      title: pick(locale, { zh: '签发会话', en: 'Issue Session' }),
      desc: pick(locale, {
        zh: '受信后端签发 Token + 频道 + 路由',
        en: 'Trusted BFF token, channel & route',
      }),
      chip: 'POST /user/token · POST /channel · GET /route',
      accent: 'border-indigo-500/30 bg-indigo-500/5',
      badge: 'bg-indigo-500 text-white',
    },
    {
      num: '3',
      title: pick(locale, { zh: '一行桥接流', en: 'Pipe Token Stream' }),
      desc: pick(locale, cfg.pipeDesc),
      chip: cfg.pipeChip,
      accent: 'border-emerald-500/35 bg-emerald-500/5',
      badge: 'bg-emerald-500 text-white',
    },
    {
      num: '4',
      title: pick(locale, { zh: '续传与停止', en: 'Resume & Stop' }),
      desc: pick(locale, {
        zh: '经 BFF 拉取快照 · 中途一键中止',
        en: 'BFF snapshot sync · instant cancel',
      }),
      chip: `${cfg.cancelPrimitive} · POST /channel/messagesync`,
      accent: 'border-amber-500/35 bg-amber-500/5',
      badge: 'bg-amber-500 text-white',
    },
  ];

  return (
    <div className="not-prose my-6 grid grid-cols-1 gap-3 sm:grid-cols-2">
      {steps.map((step) => (
        <div
          key={step.num}
          className={`flex flex-col justify-between rounded-xl border p-4 shadow-xs ${step.accent} bg-[var(--color-fd-card)]`}
        >
          <div>
            <div className="flex items-center gap-2">
              <span
                className={`inline-flex h-5 w-5 shrink-0 items-center justify-center rounded-full font-mono text-[11px] font-bold ${step.badge}`}
              >
                {step.num}
              </span>
              <span className="text-sm font-bold text-[var(--color-fd-foreground)]">
                {step.title}
              </span>
            </div>
            <p className="mt-1.5 text-xs leading-relaxed text-[var(--color-fd-muted-foreground)]">
              {step.desc}
            </p>
          </div>
          <code className="mt-3 block break-all rounded-md border border-[var(--color-fd-border)] bg-[var(--color-fd-background)] px-2.5 py-1 font-mono text-[11px] text-[var(--color-fd-foreground)]">
            {step.chip}
          </code>
        </div>
      ))}
    </div>
  );
}

interface TimelineNode {
  tag: string;
  label: LocalizedText;
  detail: LocalizedText;
  tone: TimelineTone;
}

/** Dual visual timeline illustrating mid-stream reload recovery and Stop Generating cancellation. */
export function StreamRecoveryVisual({
  locale = 'zh',
  stack = 'vercel',
}: AiStreamingVisualProps) {
  const cfg = STACK_CONFIG[stack];

  const panels: Array<{ title: LocalizedText; nodes: TimelineNode[] }> = [
    {
      title: {
        zh: '场景 A：生成中途刷新页面（零丢失续传）',
        en: 'Scenario A: Mid-Stream Reload (Zero-Loss Resume)',
      },
      nodes: [
        {
          tag: 'T1',
          label: { zh: '发送提问', en: 'Send Prompt' },
          detail: { zh: 'POST /api/chat/send → 202', en: 'POST /api/chat/send → 202' },
          tone: 'neutral',
        },
        {
          tag: 'T2',
          label: { zh: '实时打字机', en: 'Live Typewriter' },
          detail: {
            zh: 'WKIMEvent.CustomEvent (stream.delta)',
            en: 'WKIMEvent.CustomEvent (stream.delta)',
          },
          tone: 'sky',
        },
        {
          tag: '⚡',
          label: { zh: '页面刷新 / 切后台', en: 'Reload / Background' },
          detail: {
            zh: '连接断开，受信后端继续写 POST /message/event',
            en: 'Socket drops; backend keeps writing POST /message/event',
          },
          tone: 'amber',
        },
        {
          tag: '✓',
          label: { zh: '重连零丢失续传', en: 'Zero-Loss Resume' },
          detail: {
            zh: 'BFF /api/chat/history → /channel/messagesync (full)',
            en: 'BFF /api/chat/history → /channel/messagesync (full)',
          },
          tone: 'emerald',
        },
      ],
    },
    {
      title: {
        zh: '场景 B：中途点击 Stop（中止并保留快照）',
        en: 'Scenario B: Mid-Stream Stop (Cancel + Snapshot)',
      },
      nodes: [
        {
          tag: 'T1',
          label: { zh: '生成进行中', en: 'Generating' },
          detail: {
            zh: `前端记录活跃 ${cfg.msgNoField}`,
            en: `Client tracks active ${cfg.msgNoField}`,
          },
          tone: 'neutral',
        },
        {
          tag: '⏹',
          label: { zh: '点击 Stop', en: 'Click Stop' },
          detail: {
            zh: `POST /api/chat/stop → 触发 ${cfg.cancelPrimitive}`,
            en: `POST /api/chat/stop → triggers ${cfg.cancelPrimitive}`,
          },
          tone: 'rose',
        },
        {
          tag: 'T3',
          label: { zh: '关闭模型流', en: 'Abort LLM' },
          detail: {
            zh: '串行提交 stream.cancel → stream.finish',
            en: 'Commits stream.cancel → stream.finish',
          },
          tone: 'amber',
        },
        {
          tag: '✓',
          label: { zh: '快照持久保留', en: 'Snapshot Saved' },
          detail: {
            zh: '状态定格 cancelled，刷新仍见半段回复',
            en: 'Bubble settles as cancelled; survives reload',
          },
          tone: 'emerald',
        },
      ],
    },
  ];

  return (
    <div className="not-prose my-6 grid grid-cols-1 gap-4 md:grid-cols-2">
      {panels.map((panel) => {
        const title = pick(locale, panel.title);
        return (
          <div
            key={title}
            className="rounded-xl border border-[var(--color-fd-border)] bg-[var(--color-fd-card)] p-4 shadow-xs"
          >
            <div className="mb-3 text-xs font-bold tracking-wide text-[var(--color-fd-foreground)]">
              {title}
            </div>
            <ol className="space-y-2">
              {panel.nodes.map((node, idx) => (
                <li
                  key={node.tag + idx}
                  className={`flex items-start gap-2.5 rounded-lg border px-3 py-2 ${TONE_CLASS[node.tone]}`}
                >
                  <span className="mt-0.5 inline-flex min-w-6 shrink-0 items-center justify-center rounded bg-[var(--color-fd-background)]/80 px-1.5 py-0.5 font-mono text-[10px] font-bold text-[var(--color-fd-foreground)]">
                    {node.tag}
                  </span>
                  <div className="min-w-0 flex-1">
                    <div className="text-xs font-bold text-[var(--color-fd-foreground)]">
                      {pick(locale, node.label)}
                    </div>
                    <div className="mt-0.5 font-mono text-[11px] leading-snug text-[var(--color-fd-muted-foreground)]">
                      {pick(locale, node.detail)}
                    </div>
                  </div>
                  {idx < panel.nodes.length - 1 ? (
                    <span
                      className="self-center font-mono text-xs text-[var(--color-fd-muted-foreground)]"
                      aria-hidden="true"
                    >
                      ↓
                    </span>
                  ) : null}
                </li>
              ))}
            </ol>
          </div>
        );
      })}
    </div>
  );
}
