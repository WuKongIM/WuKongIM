export declare const CHANNEL_TYPE_AGENT_GROUP: 12;
export declare const CHANNEL_TYPE_THREAD: 13;
export declare const REASON_SUCCESS: 1;
export declare const REASON_CONNECT_KICK: 13;
export declare const REASON_AGENT_LOOP_LIMIT_EXCEEDED: 31;

export interface AgentRouting {
  wakeUids?: string[];
  wakeAll?: boolean;
  traceId?: string;
  causationMsgId?: string;
  hopDepth?: number;
}

export interface DecodedAgentThreadId {
  parentChannelType: number;
  parentChannelId: string;
  rootMessageId: string;
}

export interface AgentGroupPolicyInput {
  maxConsecutiveAgentTurns?: number;
  maxHopDepth?: number;
}

export interface AgentMemberSpec {
  uid: string;
  role?: 'human' | 'coordinator' | 'agent' | 'observer';
  actor_kind?: 'human' | 'agent';
  wake_mode?: 'always' | 'targeted';
  read_only?: boolean;
}

export interface SyncedMessage {
  messageId: string;
  messageSeq: number;
  clientMsgNo: string;
  fromUid: string;
  timestamp: number;
  text: string;
  payload: unknown;
  agentRouting: Record<string, unknown> | null;
  eventMeta: Record<string, unknown> | null;
}

export interface SyncMessagesResult {
  channelId: string;
  channelType: number;
  more: number;
  messages: SyncedMessage[];
}

export interface SendAck {
  channelId: string;
  channelType: number;
  clientMsgNo: string;
  messageId: string;
  messageSeq: number;
  reasonCode: number;
}

export interface StreamReplyResult {
  channelId: string;
  channelType: number;
  clientMsgNo: string;
  messageId: string;
  messageSeq: number;
  chunksSent: number;
  text: string;
  finishEventId: string;
}

export interface WakeupEvent {
  kind: 'recv' | 'event';
  channelId: string;
  channelType: number;
  fromUid: string;
  messageId: string;
  messageSeq: number;
  clientMsgNo: string;
  timestamp: number;
  text: string;
  payload: unknown;
  agentRouting: Record<string, unknown> | null;
  eventType: string;
  eventId: string;
  eventData: unknown;
}

export interface ReplyOptions {
  wakeUids?: string[];
  wakeAll?: boolean;
  traceId?: string;
  causationMsgId?: string;
  hopDepth?: number;
  clientMsgNo?: string;
  payload?: Record<string, unknown>;
}

export interface ThreadReplyOptions extends ReplyOptions {
  threadRootMessageId?: string;
}

export interface StreamReplyOptions {
  wakeUids?: string[];
  wakeAll?: boolean;
  traceId?: string;
  causationMsgId?: string;
  clientMsgNo?: string;
  threadRootMessageId?: string;
}

export interface SyncHistoryOptions {
  startMessageSeq?: number;
  endMessageSeq?: number;
  limit?: number;
  pullMode?: 0 | 1;
  includeEventMeta?: boolean;
}

export interface AgentWakeupContext {
  worker: AgentWorker;
  event: WakeupEvent;
  parentChannelId: string;
  threadRootMessageId: string;
  traceId: string;
  reply(text: string, opts?: ReplyOptions): Promise<SendAck>;
  replyInThread(text: string, opts?: ThreadReplyOptions): Promise<SendAck>;
  streamReply(chunks: Iterable<string> | AsyncIterable<string>, opts?: StreamReplyOptions): Promise<StreamReplyResult>;
  syncHistory(opts?: SyncHistoryOptions): Promise<SyncMessagesResult>;
}

export declare class LoopLimitError extends Error {
  readonly reasonCode: 31;
  readonly channelId: string;
  readonly clientMsgNo: string;
  readonly reasonText: string;
  constructor(opts: { channelId: string; clientMsgNo?: string; reasonText?: string });
}

export declare function encodeAgentThreadId(parentChannelId: string, rootMessageId: string): string;
export declare function decodeAgentThreadId(channelId: string): DecodedAgentThreadId | null;
export declare function parseJsonPreservingSnowflakeIds(rawText: string): unknown;
export declare function extractDecimalMessageId(record: Record<string, unknown> | null | undefined): string;
export declare function shouldDispatchWakeup(
  event: Partial<WakeupEvent>,
  opts?: { selfUid?: string; channelFilter?: string; includeSelf?: boolean },
): boolean;

export declare class SerialChannelQueue {
  enqueue<T>(channelId: string, task: () => Promise<T>): Promise<T>;
  drain(): Promise<void>;
}

export declare class AgentGroupControlClient {
  readonly apiUrl: string;
  constructor(opts?: { apiUrl?: string; apiToken?: string; requestTimeoutMs?: number });
  registerToken(opts: { uid: string; token: string; deviceFlag?: number; deviceLevel?: number }): Promise<Record<string, unknown>>;
  discoverWsUrl(uid?: string): Promise<string>;
  createAgentGroup(opts: {
    channelId: string;
    reset?: boolean;
    policy?: AgentGroupPolicyInput;
    memberSpecs: AgentMemberSpec[];
  }): Promise<Record<string, unknown>>;
  listMembers(opts: { channelId: string; afterUid?: string; limit?: number }): Promise<Record<string, unknown>>;
  updateMemberAttributes(opts: {
    channelId: string;
    updates: Array<{ uid: string; wake_mode?: 'always' | 'targeted'; read_only?: boolean }>;
  }): Promise<Record<string, unknown>>;
  syncMessages(opts: {
    loginUid: string;
    channelId: string;
    threadRootMessageId?: string;
    startMessageSeq?: number;
    endMessageSeq?: number;
    limit?: number;
    pullMode?: 0 | 1;
    includeEventMeta?: boolean;
  }): Promise<SyncMessagesResult>;
  threadSummaries(opts: {
    channelId: string;
    rootMessageIds: string[];
    includeLastReply?: boolean;
  }): Promise<Record<string, unknown>>;
  sendMessage(opts: {
    fromUid: string;
    channelId: string;
    threadRootMessageId?: string;
    text?: string;
    payload?: Record<string, unknown>;
    clientMsgNo?: string;
    setting?: number;
    agentRouting?: AgentRouting;
  }): Promise<SendAck>;
  appendStreamEvent(opts: {
    fromUid: string;
    channelId: string;
    channelType?: number;
    clientMsgNo: string;
    eventId?: string;
    eventType: string;
    payload?: Record<string, unknown>;
    wakeUids?: string[];
    wakeAll?: boolean;
  }): Promise<Record<string, unknown>>;
  streamReply(opts: {
    fromUid: string;
    channelId: string;
    threadRootMessageId?: string;
    chunks: Iterable<string> | AsyncIterable<string>;
    clientMsgNo?: string;
    wakeUids?: string[];
    wakeAll?: boolean;
    traceId?: string;
    causationMsgId?: string;
  }): Promise<StreamReplyResult>;
}

export declare class AgentWorker {
  readonly uid: string;
  readonly control: AgentGroupControlClient;
  readonly connected: boolean;
  constructor(opts: {
    apiUrl?: string;
    wsUrl?: string;
    apiToken?: string;
    uid: string;
    token?: string;
    deviceId?: string;
    deviceFlag?: number;
    registerToken?: boolean;
    channelFilter?: string;
    includeSelf?: boolean;
    pingIntervalMs?: number;
    requestTimeoutMs?: number;
    onError?: (err: unknown) => void;
  });
  onWakeup(handler: (ctx: AgentWakeupContext) => void | Promise<void>): () => void;
  start(): Promise<void>;
  close(): Promise<void>;
  send(opts: {
    channelId: string;
    threadRootMessageId?: string;
    text?: string;
    payload?: Record<string, unknown>;
    clientMsgNo?: string;
    wakeUids?: string[];
    wakeAll?: boolean;
    traceId?: string;
    causationMsgId?: string;
    hopDepth?: number;
  }): Promise<SendAck>;
  streamReply(opts: {
    channelId: string;
    threadRootMessageId?: string;
    chunks: Iterable<string> | AsyncIterable<string>;
    clientMsgNo?: string;
    wakeUids?: string[];
    wakeAll?: boolean;
    traceId?: string;
    causationMsgId?: string;
  }): Promise<StreamReplyResult>;
  syncMessages(opts: {
    channelId: string;
    threadRootMessageId?: string;
    startMessageSeq?: number;
    endMessageSeq?: number;
    limit?: number;
    pullMode?: 0 | 1;
    includeEventMeta?: boolean;
  }): Promise<SyncMessagesResult>;
}

export interface ColdStartWebhookEvent {
  channelId: string;
  channelType: number;
  fromUid: string;
  messageId: string;
  messageSeq: number;
  clientMsgNo: string;
  toUids: string[];
  raw: Record<string, unknown>;
}

export interface LoopLimitWebhookEvent {
  event: 'agent.loop_limit';
  channelId: string;
  channelType: number;
  parentChannelId: string;
  parentChannelType: number;
  fromUid: string;
  consecutiveAgentTurns: number;
  effectiveHop: number;
  maxConsecutiveAgentTurns: number;
  maxHopDepth: number;
  raw: Record<string, unknown>;
}

export declare function parseOfflineWebhook(body: Record<string, unknown>): ColdStartWebhookEvent;

export declare function createColdStartWebhookServer(opts?: {
  host?: string;
  port?: number;
  path?: string;
  onOfflineWakeup?: (event: ColdStartWebhookEvent) => void | Promise<void>;
  onLoopLimit?: (event: LoopLimitWebhookEvent) => void | Promise<void>;
}): {
  start(): Promise<{ host: string; port: number; url: string }>;
  close(): Promise<void>;
};
