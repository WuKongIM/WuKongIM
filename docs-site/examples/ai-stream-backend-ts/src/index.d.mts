export declare const CHANNEL_TYPE_PERSON: 1;
export declare const CHANNEL_TYPE_GROUP: 2;
export declare const CHANNEL_TYPE_VISITORS: 10;
export declare const CHANNEL_TYPE_AGENT: 11;
export declare const CHANNEL_TYPE_AGENT_GROUP: 12;
export declare const CHANNEL_TYPE_THREAD: 13;

export declare const SETTING_STREAM: 2;
export declare const REASON_SUCCESS: 1;
export declare const REASON_AGENT_LOOP_LIMIT_EXCEEDED: 31;

export declare class WuKongHttpError extends Error {
  readonly status: number;
  readonly path: string;
  readonly body: string;
  readonly hint: string;
  constructor(opts: { status: number; path: string; body: string; hint?: string });
}

export declare class WuKongSendRejectedError extends Error {
  readonly reasonCode: number;
  readonly channelId: string;
  readonly channelType: number;
  readonly clientMsgNo: string;
  readonly messageId: string;
  readonly messageSeq: number;
  constructor(opts: {
    reasonCode: number;
    channelId: string;
    channelType: number;
    clientMsgNo: string;
    messageId: string;
    messageSeq: number;
  });
}

export declare function encodePayloadBase64(payload: unknown): string;
export declare function extractRawDecimalMessageId(rawJsonText: string): string;

export declare function verifyWebhookSignature(opts: {
  rawBody: string | Uint8Array;
  timestampHeader: string | undefined | null;
  signatureHeader: string | undefined | null;
  secret: string;
  maxSkewSeconds?: number;
  nowSeconds?: number;
}): boolean;

export declare function decodeOfflineRecipients(
  webhookPayload: Record<string, unknown> | null | undefined,
): string[];

export interface SendMessageAck {
  clientMsgNo: string;
  messageId: string;
  messageSeq: number;
  reasonCode: number;
  threadChannelId?: string;
  threadChannelType?: number;
}

export interface PipeTextStreamResult {
  status: 'completed' | 'cancelled';
  channelId: string;
  channelType: number;
  clientMsgNo: string;
  messageId: string;
  messageSeq: number;
  deltasSent: number;
  text: string;
}

export interface SyncedChannelMessage {
  messageId: string;
  messageSeq: number;
  clientMsgNo: string;
  fromUid: string;
  timestamp: number;
  payloadText: string;
  payload: unknown;
  eventMeta: Record<string, unknown> | null;
  streamCompleted: boolean;
  streamText: string | null;
}

export declare class WuKongBackendClient {
  readonly apiUrl: string;
  constructor(opts?: {
    apiUrl?: string;
    requestTimeoutMs?: number;
    maxRetries?: number;
    retryBaseDelayMs?: number;
    headers?: Record<string, string>;
  });

  provisionDeviceToken(opts: {
    uid: string;
    token: string;
    deviceFlag?: number;
    deviceLevel?: number;
    deviceId?: string;
  }): Promise<Record<string, unknown>>;

  resolveRoute(uid: string): Promise<{
    tcpAddr: string;
    wsAddr: string;
    wssAddr: string;
    wsUrl: string;
  }>;

  ensureChannel(opts: {
    channelId: string;
    channelType?: number;
    subscribers?: string[];
    memberSpecs?: Array<{
      uid: string;
      actor_kind?: 'human' | 'agent';
      wake_mode?: 'always' | 'targeted';
      read_only?: boolean;
    }>;
    agentGroupPolicy?: {
      max_consecutive_agent_turns?: number;
      max_hop_depth?: number;
    };
    reset?: boolean;
  }): Promise<Record<string, unknown>>;

  sendMessage(opts: {
    fromUid: string;
    channelId: string;
    channelType: number;
    payload: unknown;
    clientMsgNo?: string;
    setting?: number;
    header?: { no_persist?: 0 | 1; red_dot?: 0 | 1; sync_once?: 0 | 1 };
    threadRootMessageId?: string;
    wakeUids?: string[];
    wakeAll?: boolean;
    traceId?: string;
    causationMsgId?: string;
    hopDepth?: number;
  }): Promise<SendMessageAck>;

  appendMessageEvent(opts: {
    fromUid: string;
    channelId: string;
    channelType: number;
    clientMsgNo: string;
    eventId: string;
    eventType: string;
    eventKey?: string;
    visibility?: string;
    payload?: Record<string, unknown>;
    wakeUids?: string[];
    wakeAll?: boolean;
  }): Promise<Record<string, unknown>>;

  pipeTextStream(opts: {
    fromUid: string;
    channelId: string;
    channelType: number;
    stream: AsyncIterable<string | Uint8Array> | Iterable<string> | ReadableStream<string | Uint8Array>;
    clientMsgNo?: string;
    eventKey?: string;
    visibility?: string;
    flushIntervalMs?: number;
    flushMaxChars?: number;
    signal?: AbortSignal;
    basePayload?: unknown;
    buildSnapshot?: (fullText: string) => Record<string, unknown>;
    threadRootMessageId?: string;
    wakeUids?: string[];
    wakeAll?: boolean;
  }): Promise<PipeTextStreamResult>;

  syncChannelMessages(opts: {
    loginUid: string;
    channelId: string;
    channelType: number;
    startMessageSeq?: number;
    endMessageSeq?: number;
    limit?: number;
    pullMode?: 0 | 1;
    includeEventMeta?: boolean;
  }): Promise<{
    more: number;
    messages: SyncedChannelMessage[];
  }>;
}
