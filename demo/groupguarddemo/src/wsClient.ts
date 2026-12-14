export interface RecvFrame {
  messageId: string;
  messageSeq: number;
  clientMsgNo: string;
  timestamp: number;
  channelId: string;
  channelType: number;
  fromUid: string;
  payload: unknown;
}

export interface SendAckResult {
  accepted: boolean;
  reasonCode: number;
  reasonName: string;
  messageId: string;
  messageSeq: number;
  clientMsgNo: string;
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

export function formatReason(code: number): string {
  switch (code) {
    case 1: return 'ReasonSuccess';
    case 3: return 'ReasonSubscriberNotExist（非群成员）';
    case 4: return 'ReasonInBlacklist（已被拉黑）';
    case 13: return 'ReasonNotInWhitelist（非白名单成员）';
    case 19: return 'ReasonBan（群已被封禁）';
    case 24: return 'ReasonDisband（群已解散）';
    case 25: return 'ReasonSendBan（全群已禁言）';
    default: return `Reason(${code})`;
  }
}

export class GuardWSClient {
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

  async connect(): Promise<void> {
    this.closed = false;
    this.opts.onStatus('connecting');
    await new Promise<void>((resolve, reject) => {
      const ws = new WebSocket(this.opts.wsUrl);
      this.ws = ws;
      const timer = window.setTimeout(() => {
        ws.close();
        reject(new Error('WebSocket 连接超时'));
      }, 6000);
      ws.onopen = () => {
        window.clearTimeout(timer);
        resolve();
      };
      ws.onerror = () => {
        window.clearTimeout(timer);
        reject(new Error('WebSocket 连接失败'));
      };
      ws.onmessage = (ev) => this.handleMessage(String(ev.data));
      ws.onclose = () => {
        this.opts.onStatus('disconnected');
        this.failPending(new Error('WebSocket 已断开'));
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
      throw new Error(`鉴权失败 (${err.code}): ${err.message || 'unknown'}`);
    }
    this.opts.onStatus('connected');
    this.pingTimer = window.setInterval(() => {
      if (!this.closed && this.ws?.readyState === WebSocket.OPEN) {
        void this.call('ping', {}).catch(() => {});
      }
    }, 25000);
  }

  async send(channelId: string, channelType: number, text: string): Promise<SendAckResult> {
    const clientMsgNo = `gg-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 7)}`;
    const rep = await this.call('send', {
      channelId,
      channelType,
      header: { redDot: true },
      clientMsgNo,
      payload: { type: 1, content: text },
    });
    if (rep.error) {
      const err = rep.error as { code?: number };
      const code = Number(err.code || 0);
      return {
        accepted: false,
        reasonCode: code,
        reasonName: formatReason(code),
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
      reasonName: formatReason(rc),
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
    this.failPending(new Error('连接关闭'));
    if (this.ws) {
      try { this.ws.close(); } catch {}
      this.ws = null;
    }
  }

  private call(method: string, params: Record<string, unknown>): Promise<Record<string, unknown>> {
    if (!this.ws || this.ws.readyState !== WebSocket.OPEN) {
      return Promise.reject(new Error('WebSocket 未连接'));
    }
    const id = `g-${++this.seq}`;
    return new Promise((resolve, reject) => {
      const timer = window.setTimeout(() => {
        this.pending.delete(id);
        reject(new Error(`${method} 请求超时`));
      }, 10000);
      this.pending.set(id, {
        resolve: (v) => { window.clearTimeout(timer); resolve(v); },
        reject: (e) => { window.clearTimeout(timer); reject(e); },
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
