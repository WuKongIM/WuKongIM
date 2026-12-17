import { t } from './i18n';

export interface AgentRoutingWire {
  wakeUids?: string[];
  wakeAll?: boolean;
  traceId?: string;
  causationMsgId?: string;
  hopDepth?: number;
}

export interface RecvFrame {
  messageId: string;
  messageSeq: number;
  clientMsgNo: string;
  timestamp: number;
  channelId: string;
  channelType: number;
  fromUid: string;
  payload: unknown;
  agentRouting?: AgentRoutingWire;
  header?: Record<string, unknown>;
}

export interface StreamEventFrame {
  id: string;
  type: string;
  timestamp: number;
  data: Record<string, unknown> | null;
}

export interface SendAckResult {
  accepted: boolean;
  reasonCode: number;
  reasonText: string;
  messageId?: string;
  messageSeq?: number;
  clientMsgNo: string;
}

export function encodeThreadChannelId(parentChannelId: string, rootMessageId: string): string {
  const bytes = new TextEncoder().encode(parentChannelId);
  let binary = '';
  for (const b of bytes) binary += String.fromCharCode(b);
  const b64url = btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  return `t1/12/${rootMessageId}/${b64url}`;
}

export function decodeMessageText(raw: unknown): string {
  if (raw && typeof raw === 'object') {
    const rec = raw as Record<string, unknown>;
    if (typeof rec.content === 'string') return rec.content;
    return JSON.stringify(rec);
  }
  if (typeof raw === 'string') {
    try {
      const bin = atob(raw);
      const bytes = Uint8Array.from(bin, (ch) => ch.charCodeAt(0));
      const text = new TextDecoder().decode(bytes);
      const parsed = JSON.parse(text);
      if (parsed && typeof parsed === 'object' && typeof (parsed as Record<string, unknown>).content === 'string') {
        return String((parsed as Record<string, unknown>).content);
      }
      return text;
    } catch {
      return raw;
    }
  }
  return '';
}

export class BrowserSwarmWS {
  private ws: WebSocket | null = null;
  private seq = 0;
  private pending = new Map<string, { resolve: (v: Record<string, unknown>) => void; reject: (e: Error) => void }>();
  private pingTimer: number | null = null;
  private closed = false;

  constructor(
    private readonly opts: {
      wsUrl: string;
      uid: string;
      token: string;
      onStatus: (status: 'connecting' | 'connected' | 'disconnected') => void;
      onRecv: (frame: RecvFrame) => void;
      onEvent: (frame: StreamEventFrame) => void;
    },
  ) {}

  async connect(): Promise<void> {
    this.opts.onStatus('connecting');
    await new Promise<void>((resolve, reject) => {
      const ws = new WebSocket(this.opts.wsUrl);
      this.ws = ws;
      const timer = window.setTimeout(() => {
        ws.close();
        reject(new Error(t('errWsTimeout')));
      }, 6000);
      ws.onopen = () => {
        window.clearTimeout(timer);
        resolve();
      };
      ws.onerror = () => {
        window.clearTimeout(timer);
        reject(new Error(t('errWsFailed')));
      };
      ws.onmessage = (ev) => this.handleMessage(String(ev.data));
      ws.onclose = () => {
        this.opts.onStatus('disconnected');
        this.failPending(new Error(t('errWsDisconnected')));
        if (this.pingTimer !== null) {
          window.clearInterval(this.pingTimer);
          this.pingTimer = null;
        }
      };
    });

    const rep = await this.call('connect', {
      uid: this.opts.uid,
      token: this.opts.token,
      deviceId: `browser-${this.opts.uid}`,
      deviceFlag: 1,
      clientTimestamp: Date.now(),
    });
    if (rep.error) {
      const err = rep.error as { code?: number; message?: string };
      throw new Error(t('errWsAuthFailed', { code: err.code ?? 0, message: err.message || 'unknown' }));
    }
    this.opts.onStatus('connected');
    this.pingTimer = window.setInterval(() => {
      if (!this.closed && this.ws?.readyState === WebSocket.OPEN) {
        void this.call('ping', {}).catch(() => {});
      }
    }, 25000);
  }

  async send(input: {
    channelId: string;
    channelType: number;
    text: string;
    agentRouting?: AgentRoutingWire;
  }): Promise<SendAckResult> {
    const clientMsgNo = `h-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`;
    const params: Record<string, unknown> = {
      channelId: input.channelId,
      channelType: input.channelType,
      clientMsgNo,
      payload: { type: 1, content: input.text },
    };
    if (input.agentRouting) {
      params.agentRouting = input.agentRouting;
    }
    const rep = await this.call('send', params);
    if (rep.error) {
      const err = rep.error as { code?: number; message?: string };
      return {
        accepted: false,
        reasonCode: Number(err.code || 0),
        reasonText: String(err.message || 'error'),
        clientMsgNo,
      };
    }
    const res = (rep.result || {}) as { messageId?: string; messageSeq?: number; reasonCode?: number };
    const rc = Number(res.reasonCode ?? 1);
    return {
      accepted: rc === 1,
      reasonCode: rc,
      reasonText: rc === 1 ? 'ReasonSuccess' : `Reason(${rc})`,
      messageId: String(res.messageId || ''),
      messageSeq: Number(res.messageSeq || 0),
      clientMsgNo,
    };
  }

  close(): void {
    this.closed = true;
    if (this.pingTimer !== null) {
      window.clearInterval(this.pingTimer);
      this.pingTimer = null;
    }
    this.failPending(new Error(t('errWsClosed')));
    if (this.ws) {
      try { this.ws.close(); } catch {}
      this.ws = null;
    }
  }

  private call(method: string, params: Record<string, unknown>): Promise<Record<string, unknown>> {
    if (!this.ws || this.ws.readyState !== WebSocket.OPEN) {
      return Promise.reject(new Error(t('errWsNotConnected')));
    }
    const id = `ui-${++this.seq}`;
    const raw = JSON.stringify({ jsonrpc: '2.0', id, method, params });
    return new Promise((resolve, reject) => {
      const timer = window.setTimeout(() => {
        this.pending.delete(id);
        reject(new Error(t('errWsRequestTimeout', { method })));
      }, 10000);
      this.pending.set(id, {
        resolve: (v) => { window.clearTimeout(timer); resolve(v); },
        reject: (e) => { window.clearTimeout(timer); reject(e); },
      });
      this.ws!.send(raw);
    });
  }

  private failPending(err: Error): void {
    for (const [id, entry] of this.pending.entries()) {
      this.pending.delete(id);
      entry.reject(err);
    }
  }

  private handleMessage(raw: string): void {
    let msg: Record<string, unknown>;
    try {
      msg = JSON.parse(raw);
    } catch {
      return;
    }
    if (msg.id !== undefined && msg.id !== null && !msg.method) {
      const entry = this.pending.get(String(msg.id));
      if (entry) {
        this.pending.delete(String(msg.id));
        entry.resolve(msg);
      }
      return;
    }
    if (msg.method === 'recv' && msg.params) {
      const p = msg.params as unknown as RecvFrame;
      if (this.ws?.readyState === WebSocket.OPEN) {
        this.ws.send(JSON.stringify({
          jsonrpc: '2.0',
          method: 'recvack',
          params: {
            messageId: String(p.messageId || ''),
            messageSeq: Number(p.messageSeq || 0),
            ...(p.header ? { header: p.header } : {}),
          },
        }));
      }
      this.opts.onRecv(p);
      return;
    }
    if (msg.method === 'event' && msg.params) {
      const p = msg.params as { id?: string; type?: string; timestamp?: number; data?: string };
      let data: Record<string, unknown> | null = null;
      if (typeof p.data === 'string') {
        try { data = JSON.parse(p.data); } catch {}
      }
      this.opts.onEvent({
        id: String(p.id || ''),
        type: String(p.type || ''),
        timestamp: Number(p.timestamp || 0),
        data,
      });
    }
  }
}
