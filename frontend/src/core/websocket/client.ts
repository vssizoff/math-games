import type { EventDTO, LockInfo, TabPresence } from '@/core/api';

export type ConnectionStatus = 'connecting' | 'connected' | 'reconnecting' | 'disconnected';

export interface LockResult {
  ok: boolean;
  task_id: string;
  team_id: string;
  holder?: LockInfo | null;
  error?: string;
}

export type ServerMessage =
  | { type: 'hello'; game_id: string; role: string; tab_id: string; server_time: string }
  | { type: 'event'; event: EventDTO }
  | { type: 'presence'; tabs: TabPresence[] }
  | { type: 'locks'; locks: LockInfo[] }
  | ({ type: 'lock.result' } & LockResult)
  | { type: 'ping'; ts?: number }
  | { type: 'pong'; ts?: number }
  | { type: 'error'; code: string; message: string };

export function getTabId(): string {
  const key = 'mg_tab_id';
  let id = sessionStorage.getItem(key);
  if (!id) {
    const bytes = new Uint8Array(12);
    crypto.getRandomValues(bytes);
    id = 'tab-' + Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
    sessionStorage.setItem(key, id);
  }
  return id;
}

interface PendingLock {
  resolve: (res: LockResult) => void;
  timer: number;
}

export interface GameSocketOptions {
  gameId: string;
  role: 'class' | 'presenter';
  tabId: string;
  onMessage: (msg: ServerMessage) => void;
  onStatus: (status: ConnectionStatus) => void;
  onResync?: () => void;
}

export class GameSocket {
  private opts: GameSocketOptions;
  private ws: WebSocket | null = null;
  private closed = false;
  private reconnectAttempt = 0;
  private reconnectTimer: number | null = null;
  private heartbeatTimer: number | null = null;
  private everConnected = false;
  private pendingLocks = new Map<string, PendingLock>();

  constructor(opts: GameSocketOptions) {
    this.opts = opts;
  }

  connect(): void {
    if (this.closed) return;
    this.opts.onStatus(this.everConnected ? 'reconnecting' : 'connecting');
    const proto = window.location.protocol === 'https:' ? 'wss' : 'ws';
    const url = `${proto}://${window.location.host}/api/ws?game_id=${encodeURIComponent(this.opts.gameId)}&role=${this.opts.role}&tab_id=${encodeURIComponent(this.opts.tabId)}`;
    let ws: WebSocket;
    try {
      ws = new WebSocket(url);
    } catch {
      this.scheduleReconnect();
      return;
    }
    this.ws = ws;

    ws.onopen = () => {
      if (this.ws !== ws) return;
      const wasReconnect = this.everConnected;
      this.everConnected = true;
      this.reconnectAttempt = 0;
      this.opts.onStatus('connected');
      // Client-side keepalive ping; server also sends pings.
      this.startHeartbeat();
      if (wasReconnect) this.opts.onResync?.();
    };
    ws.onmessage = (ev) => {
      if (this.ws !== ws) return;
      let msg: ServerMessage;
      try {
        msg = JSON.parse(String(ev.data));
      } catch {
        return;
      }
      if (msg.type === 'ping') {
        this.sendRaw({ type: 'pong', ts: Date.now() });
        return;
      }
      if (msg.type === 'lock.result') {
        const key = `${msg.task_id}:${msg.team_id}`;
        const pending = this.pendingLocks.get(key);
        if (pending) {
          window.clearTimeout(pending.timer);
          this.pendingLocks.delete(key);
          pending.resolve({
            ok: msg.ok,
            task_id: msg.task_id,
            team_id: msg.team_id,
            holder: msg.holder,
            error: msg.error,
          });
        }
      }
      this.opts.onMessage(msg);
    };
    ws.onclose = () => {
      if (this.ws !== ws) return;
      this.ws = null;
      this.stopHeartbeat();
      this.failPendingLocks();
      if (!this.closed) {
        this.scheduleReconnect();
      }
    };
    ws.onerror = () => {
      // onclose handles reconnection
    };
  }

  private scheduleReconnect(): void {
    if (this.closed) return;
    this.opts.onStatus('reconnecting');
    const delay = Math.min(10000, 800 * Math.pow(1.6, this.reconnectAttempt));
    this.reconnectAttempt++;
    if (this.reconnectTimer !== null) window.clearTimeout(this.reconnectTimer);
    this.reconnectTimer = window.setTimeout(() => {
      this.reconnectTimer = null;
      this.connect();
    }, delay);
  }

  private startHeartbeat(): void {
    this.stopHeartbeat();
    this.heartbeatTimer = window.setInterval(() => {
      this.sendRaw({ type: 'ping', ts: Date.now() });
    }, 20000);
  }

  private stopHeartbeat(): void {
    if (this.heartbeatTimer !== null) {
      window.clearInterval(this.heartbeatTimer);
      this.heartbeatTimer = null;
    }
  }

  private sendRaw(payload: unknown): boolean {
    if (this.ws && this.ws.readyState === WebSocket.OPEN) {
      this.ws.send(JSON.stringify(payload));
      return true;
    }
    return false;
  }

  private failPendingLocks(): void {
    for (const [key, p] of this.pendingLocks) {
      window.clearTimeout(p.timer);
      const [task_id, team_id] = key.split(':');
      p.resolve({ ok: false, task_id, team_id, error: 'disconnected' });
    }
    this.pendingLocks.clear();
  }

  requestLock(taskId: string, teamId: string): Promise<LockResult> {
    const key = `${taskId}:${teamId}`;
    const existing = this.pendingLocks.get(key);
    if (existing) {
      window.clearTimeout(existing.timer);
      this.pendingLocks.delete(key);
    }
    return new Promise((resolve) => {
      if (!this.sendRaw({ type: 'lock.acquire', task_id: taskId, team_id: teamId })) {
        resolve({ ok: false, task_id: taskId, team_id: teamId, error: 'disconnected' });
        return;
      }
      const timer = window.setTimeout(() => {
        this.pendingLocks.delete(key);
        resolve({ ok: false, task_id: taskId, team_id: teamId, error: 'timeout' });
      }, 4000);
      this.pendingLocks.set(key, { resolve, timer });
    });
  }

  releaseLock(taskId: string, teamId: string): void {
    this.sendRaw({ type: 'lock.release', task_id: taskId, team_id: teamId });
  }

  close(): void {
    this.closed = true;
    this.stopHeartbeat();
    if (this.reconnectTimer !== null) {
      window.clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    this.failPendingLocks();
    if (this.ws) {
      const ws = this.ws;
      this.ws = null;
      ws.close();
    }
    this.opts.onStatus('disconnected');
  }
}
