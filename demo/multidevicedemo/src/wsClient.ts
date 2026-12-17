import { t } from './i18n';

export interface RecvFrame {
  messageId: string;
  messageSeq: number;
  clientMsgNo: string;
  timestamp: number;
  channelId: string;
  channelType: number;
  fromUid: string;
  payload: unknown;
  header?: Record<string, unknown>;
}

export interface DisconnectFrame {
  reasonCode: number;
  reason: string;
}

export interface SendAckResult {
  accepted: boolean;
  reasonCode: number;
  reasonText: string;
  messageId?: string;
  messageSeq?: number;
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

export function reasonName(code: number): string {
  switch (code) {
    case 1: return 'ReasonSuccess';
    case 2: return 'ReasonAuthFail';
    case 11: return 'ReasonNotAllowSend';
    case 12: return 'ReasonConnectKick';
    case 20: return 'ReasonBan';
    case 25: return 'ReasonSendBan';
    default: return `Reason(${code})`;
  }
}

export class DeviceWSClient {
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
      onStatus: (status: 'connecting' | 'connected' | 'disconnected' | 'kicked' | 'auth_failed', detail?: string) => void;
      onRecv: (frame: RecvFrame) => void;
      onDisconnect: (frame: DisconnectFrame) => void;
    },
  ) {}

  async connect(): Promise<{ ok: boolean; errorCode?: number; errorMessage?: string }> {
    this.closed = false;
    let receivedDisconnect = false;
    this.opts.onStatus('connecting');
    try {
      await new Promise<void>((resolve, reject) => {
        const ws = new WebSocket(this.opts.wsUrl);
        this.ws = ws;
        const timer = window.setTimeout(() => {
          ws.close();
          reject(new Error(t('wsTimeout')));
        }, 6000);
        ws.onopen = () => {
          window.clearTimeout(timer);
          resolve();
        };
        ws.onerror = () => {
          window.clearTimeout(timer);
          reject(new Error(t('wsConnectFailed')));
        };
        ws.onmessage = (ev) => {
          if (this.handleMessage(String(ev.data))) {
            receivedDisconnect = true;
          }
        };
        ws.onclose = () => {
          this.failPending(new Error(t('wsDisconnected')));
          if (this.pingTimer !== null) {
            window.clearInterval(this.pingTimer);
            this.pingTimer = null;
          }
          if (!receivedDisconnect && !this.closed) {
            this.opts.onStatus('disconnected');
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
        const code = Number(err.code ?? 2);
        const msg = String(err.message || reasonName(code));
        this.closed = true;
        this.ws?.close();
        this.opts.onStatus('auth_failed', `${reasonName(code)} (${code}): ${msg}`);
        return { ok: false, errorCode: code, errorMessage: msg };
      }

      this.opts.onStatus('connected');
      this.pingTimer = window.setInterval(() => {
        if (!this.closed && this.ws?.readyState === WebSocket.OPEN) {
          void this.call('ping', {}).catch(() => {});
        }
      }, 25000);
      return { ok: true };
    } catch (err) {
      this.opts.onStatus('disconnected', err instanceof Error ? err.message : String(err));
      return { ok: false, errorMessage: err instanceof Error ? err.message : String(err) };
    }
  }

  async send(channelId: string, channelType: number, text: string): Promise<SendAckResult> {
    const clientMsgNo = `md-${this.opts.deviceId.slice(0, 8)}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`;
    const rep = await this.call('send', {
      channelId,
      channelType,
      header: { redDot: true },
      clientMsgNo,
      payload: { type: 1, content: text },
    });
    if (rep.error) {
      const err = rep.error as { code?: number; message?: string };
      const code = Number(err.code || 0);
      return {
        accepted: false,
        reasonCode: code,
        reasonText: String(err.message || reasonName(code)),
        clientMsgNo,
      };
    }
    const res = (rep.result || {}) as { messageId?: string; messageSeq?: number; reasonCode?: number };
    const rc = Number(res.reasonCode ?? 1);
    return {
      accepted: rc === 1,
      reasonCode: rc,
      reasonText: reasonName(rc),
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
    this.failPending(new Error(t('wsManualClose')));
    if (this.ws) {
      try { this.ws.close(); } catch {}
      this.ws = null;
    }
    this.opts.onStatus('disconnected');
  }

  private call(method: string, params: Record<string, unknown>): Promise<Record<string, unknown>> {
    if (!this.ws || this.ws.readyState !== WebSocket.OPEN) {
      return Promise.reject(new Error(t('wsNotConnected')));
    }
    const id = `d-${++this.seq}`;
    const raw = JSON.stringify({ jsonrpc: '2.0', id, method, params });
    return new Promise((resolve, reject) => {
      const timer = window.setTimeout(() => {
        this.pending.delete(id);
        reject(new Error(t('wsRpcTimeout', { method })));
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

  private handleMessage(raw: string): boolean {
    let msg: Record<string, unknown>;
    try {
      msg = JSON.parse(raw);
    } catch {
      return false;
    }
    if (msg.id !== undefined && msg.id !== null && !msg.method) {
      const entry = this.pending.get(String(msg.id));
      if (entry) {
        this.pending.delete(String(msg.id));
        entry.resolve(msg);
      }
      return false;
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
      return false;
    }
    if (msg.method === 'disconnect' && msg.params) {
      const p = msg.params as { reasonCode?: number; reason?: string };
      const frame: DisconnectFrame = {
        reasonCode: Number(p.reasonCode ?? 12),
        reason: String(p.reason || ''),
      };
      this.opts.onStatus('kicked', `${reasonName(frame.reasonCode)} (${frame.reasonCode}): ${frame.reason || 'kicked'}`);
      this.opts.onDisconnect(frame);
      return true;
    }
    return false;
  }
}
