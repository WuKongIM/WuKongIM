import { t, type WhiteboardMessageKey } from './i18n';

export class LocalizedWsError extends Error {
  constructor(
    readonly key: WhiteboardMessageKey,
    readonly params?: Record<string, string | number>,
  ) {
    super(t(key, params));
  }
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
  header?: {
    syncOnce?: boolean | number;
    sync_once?: boolean | number;
    noPersist?: boolean | number;
    no_persist?: boolean | number;
    redDot?: boolean | number;
    red_dot?: boolean | number;
  };
}

export interface SendAck {
  accepted: boolean;
  reasonCode: number;
  messageId: string;
  messageSeq: number;
  clientMsgNo: string;
}

export function decodePayloadJSON(raw: unknown): Record<string, unknown> {
  if (raw && typeof raw === 'object') return raw as Record<string, unknown>;
  if (typeof raw === 'string') {
    try {
      const bin = atob(raw);
      const bytes = Uint8Array.from(bin, (ch) => ch.charCodeAt(0));
      const text = new TextDecoder().decode(bytes);
      const parsed = JSON.parse(text);
      if (parsed && typeof parsed === 'object') return parsed as Record<string, unknown>;
      return { content: text };
    } catch {
      return { content: raw };
    }
  }
  return {};
}

export function headerFlag(
  header: RecvFrame['header'],
  camel: 'syncOnce' | 'noPersist' | 'redDot',
  snake: 'sync_once' | 'no_persist' | 'red_dot',
): boolean {
  if (!header) return false;
  const v = header[camel] ?? header[snake];
  return v === true || v === 1;
}

export class WhiteboardWSClient {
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
      deviceId: string;
      deviceFlag: number;
      onStatus: (status: 'connecting' | 'connected' | 'disconnected') => void;
      onRecv: (frame: RecvFrame) => void;
    },
  ) {}

  get isConnected(): boolean {
    return !this.closed && this.ws?.readyState === WebSocket.OPEN;
  }

  async connect(): Promise<void> {
    this.closed = false;
    this.opts.onStatus('connecting');
    await new Promise<void>((resolve, reject) => {
      const ws = new WebSocket(this.opts.wsUrl);
      this.ws = ws;
      const timer = window.setTimeout(() => {
        ws.close();
        reject(new LocalizedWsError('errWsTimeout'));
      }, 6000);
      ws.onopen = () => {
        window.clearTimeout(timer);
        resolve();
      };
      ws.onerror = () => {
        window.clearTimeout(timer);
        reject(new LocalizedWsError('errWsFailed'));
      };
      ws.onmessage = (ev) => this.handleMessage(String(ev.data));
      ws.onclose = () => {
        this.opts.onStatus('disconnected');
        this.failPending(new LocalizedWsError('errWsDisconnected'));
        if (this.pingTimer !== null) {
          window.clearInterval(this.pingTimer);
          this.pingTimer = null;
        }
      };
    });

    const rep = await this.call('connect', {
      uid: this.opts.uid,
      token: this.opts.token,
      deviceId: this.opts.deviceId,
      deviceFlag: this.opts.deviceFlag,
      clientTimestamp: Date.now(),
    });
    if (rep.error) {
      const err = rep.error as { code?: number; message?: string };
      throw new LocalizedWsError('errAuthFailed', {
        code: err.code ?? 0,
        message: err.message || 'unknown',
      });
    }
    this.opts.onStatus('connected');
    this.pingTimer = window.setInterval(() => {
      if (!this.closed && this.ws?.readyState === WebSocket.OPEN) {
        void this.call('ping', {}).catch(() => {});
      }
    }, 25000);
  }

  async send(
    channelId: string,
    channelType: number,
    payload: Record<string, unknown>,
    opts: { noPersist?: boolean } = {},
  ): Promise<SendAck> {
    const clientMsgNo = `wb-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 7)}`;
    const rep = await this.call('send', {
      channelId,
      channelType,
      header: {
        noPersist: Boolean(opts.noPersist),
        redDot: false,
      },
      clientMsgNo,
      payload,
    });
    if (rep.error) {
      const err = rep.error as { code?: number };
      return {
        accepted: false,
        reasonCode: Number(err.code || 0),
        messageId: '',
        messageSeq: 0,
        clientMsgNo,
      };
    }
    const res = (rep.result || {}) as { messageId?: string; messageSeq?: number; reasonCode?: number };
    const rc = Number(res.reasonCode ?? 1);
    return {
      accepted: rc === 1,
      reasonCode: rc,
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
    this.failPending(new LocalizedWsError('errConnClosed'));
    if (this.ws) {
      try {
        this.ws.close();
      } catch {}
      this.ws = null;
    }
  }

  private call(method: string, params: Record<string, unknown>): Promise<Record<string, unknown>> {
    if (!this.ws || this.ws.readyState !== WebSocket.OPEN) {
      return Promise.reject(new LocalizedWsError('errWsNotConnected'));
    }
    const id = `wb-${++this.seq}`;
    return new Promise((resolve, reject) => {
      const timer = window.setTimeout(() => {
        this.pending.delete(id);
        reject(new LocalizedWsError('errRpcTimeout', { method }));
      }, 10000);
      this.pending.set(id, {
        resolve: (v) => {
          window.clearTimeout(timer);
          resolve(v);
        },
        reject: (e) => {
          window.clearTimeout(timer);
          reject(e);
        },
      });
      this.ws!.send(JSON.stringify({ jsonrpc: '2.0', id, method, params }));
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
          params: { messageId: String(p.messageId || ''), messageSeq: Number(p.messageSeq || 0) },
        }));
      }
      this.opts.onRecv(p);
    }
  }
}
