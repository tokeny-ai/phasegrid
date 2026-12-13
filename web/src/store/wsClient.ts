// WebSocket Collaborative Client (D04 §5 & D07 §5.2):
// - Consumes room.welcome, room.delta / delta, ack, nack, session.perm_updated
// - Sends fixed 48 Bytes ArrayBuffer binary transient frames (0x50 magic, <= 30Hz throttled)
// - Sends flat authoritative command JSON envelopes (<= 256 Bytes, zero nested p:{}, zero sortKey)

import {
  TRANSIENT_OP_RELEASE,
  decodeTransientFrame48B,
  encodeTransientFrame48B,
  type TransientDragFrame,
} from './binaryFrame';
import { getAccessToken } from './apiClient';
import type {
  DepType,
  PeerInfo,
  ProjectEffectiveRole,
  ProjectMeta,
  TaskStatus,
} from '../types/domain';

const WS_PROJECT_ROLES = new Set<string>([
  'owner',
  'admin',
  'manager',
  'editor',
  'member',
  'commenter',
  'viewer',
]);

function parseWsProjectRole(v: unknown): ProjectEffectiveRole | undefined {
  if (typeof v !== 'string') return undefined;
  const norm = v.trim().toLowerCase();
  return WS_PROJECT_ROLES.has(norm) ? (norm as ProjectEffectiveRole) : undefined;
}

const WS_PROJECT_STATUSES = new Set<string>([
  'planning',
  'active',
  'on_hold',
  'completed',
  'archived',
]);

function parseWsProjectStatus(v: unknown): ProjectMeta['status'] | undefined {
  if (typeof v !== 'string') return undefined;
  const norm = v.trim().toLowerCase();
  return WS_PROJECT_STATUSES.has(norm) ? (norm as ProjectMeta['status']) : undefined;
}

export type WsConnectionState = 'disconnected' | 'connecting' | 'synced_live' | 'reconnecting';

export interface RoomWelcomeFrame {
  t: 'room.welcome';
  projectId: string;
  selfPeerSlot: number;
  canWrite: boolean;
  myRole?: ProjectEffectiveRole;
  currentRev: number;
  persistedRev?: number;
  syncMode?: 'incremental_delta' | 'full_reload_required';
  undoDepth?: number;
  redoDepth?: number;
  peers?: PeerInfo[];
  catchupDeltas?: RoomDeltaFrame[];
}

export interface ChangedTaskPatch {
  id: string;
  parentTaskId?: string;
  wbsDepth?: number;
  depth?: number;
  sortKey?: string;
  kanbanSortKey?: string;
  isSummary?: number | boolean;
  constraintStartSlot?: number;
  startSlot?: number;
  endSlot?: number;
  lsSlot?: number;
  lfSlot?: number;
  durationHalfDays?: number;
  totalFloatHalfDays?: number;
  freeFloatHalfDays?: number;
  isCritical?: number | boolean;
  status?: TaskStatus;
  progressPct?: number;
  title?: string;
  assigneeId?: string;
}

export interface RoomDeltaFrame {
  t: 'room.delta' | 'delta';
  projectId?: string;
  originReqId?: string;
  actorId?: string;
  causeOp?: string;
  baseRev: number;
  newRev: number;
  undoDepth?: number;
  redoDepth?: number;
  changedTasks?: ChangedTaskPatch[];
  deletedTaskIds?: string[];
  changedDeps?: Array<{
    id: string;
    predTaskId: string;
    succTaskId: string;
    depType: DepType;
    lagHalfDays: number;
  }>;
  deletedDepIds?: string[];
  criticalTaskIds?: string[];
  changedMilestones?: Array<{
    id: string;
    name: string;
    targetSlot: number;
    predictedSlot: number;
    status: 'upcoming' | 'achieved' | 'at_risk' | 'overdue';
  }>;
  rebalancedSiblings?: Array<{
    taskId: string;
    newSortKey?: string;
    sortKey?: string;
    kanbanSortKey?: string;
  }>;
  rebalancedKanban?: Array<{
    taskId: string;
    newKanbanKey?: string;
    kanbanSortKey?: string;
  }>;
  projectHealth?: 'on_track' | 'at_risk' | 'off_track';
  projectProgressPct?: number;
  projectHealthScore?: number;
  projectStartSlot?: number;
  projectEndSlot?: number;
}

export interface RoomNackFrame {
  t: 'nack';
  reqId: string;
  ok: false;
  error: {
    code: string;
    message: string;
    retryable?: boolean;
    details?: Record<string, unknown>;
  };
}

export type FlatAuthoritativeCommand =
  | {
      t: 'cmd';
      reqId: string;
      op: 'task.reschedule';
      baseRev: number;
      taskId: string;
      constraintStartSlot: number;
      durationHalfDays?: number;
    }
  | {
      t: 'cmd';
      reqId: string;
      op: 'task.move';
      baseRev: number;
      taskId: string;
      targetParentId: string;
      afterTaskId: string;
      beforeTaskId: string;
      mode?: 'wbs' | 'kanban';
      targetStatus?: TaskStatus;
    }
  | {
      t: 'cmd';
      reqId: string;
      op: 'task.status_change';
      baseRev: number;
      taskId: string;
      status: TaskStatus;
      progressPct: number;
      blockedReason?: string;
    }
  | {
      t: 'cmd';
      reqId: string;
      op: 'dependency.link';
      baseRev: number;
      predTaskId: string;
      succTaskId: string;
      depType: DepType;
      lagHalfDays: number;
    }
  | {
      t: 'cmd';
      reqId: string;
      op: 'dependency.unlink';
      baseRev: number;
      depId: string;
    }
  | {
      t: 'cmd';
      reqId: string;
      op: 'collab.undo' | 'collab.redo';
      baseRev: number;
    };

export interface WsCallbacks {
  onStateChange: (state: WsConnectionState) => void;
  onWelcome: (welcome: RoomWelcomeFrame) => void;
  onDelta: (delta: RoomDeltaFrame) => void;
  onNack: (nack: RoomNackFrame) => void;
  onTransientPeerDrag: (frame: TransientDragFrame) => void;
  onFullReloadRequired: (
    serverRev?: number,
    meta?: { undoDepth?: number; redoDepth?: number }
  ) => void;
  onPermUpdated: (
    canWrite: boolean,
    myRole?: ProjectEffectiveRole,
    projectStatus?: ProjectMeta['status']
  ) => void;
}

const BACKOFF_MS = [300, 800, 2000, 5000];

export class PhaseGridWsClient {
  private ws: WebSocket | null = null;
  private projectId = '';
  private getLatestRev: () => number;
  private callbacks: WsCallbacks;
  private reconnectAttempt = 0;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private disposed = false;

  // Reusable 48-byte buffer for zero-GC transient drag broadcasts
  private readonly transientBuf = new ArrayBuffer(48);
  private transientSeq = 0;
  private lastTransientSentMs = 0;
  private readonly lastSeqByPeer = new Map<number, number>();

  constructor(getLatestRev: () => number, callbacks: WsCallbacks) {
    this.getLatestRev = getLatestRev;
    this.callbacks = callbacks;
  }

  connect(projectId: string): void {
    this.disconnect(false);
    this.disposed = false;
    this.projectId = projectId;
    this.openSocket(false);
  }

  private openSocket(isReconnect: boolean): void {
    if (this.disposed || !this.projectId || typeof WebSocket === 'undefined') return;
    this.callbacks.onStateChange(isReconnect ? 'reconnecting' : 'connecting');

    const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    const lastRev = this.getLatestRev();
    // Security rule D04 §5.1: NEVER pass token in URL query!
    const url = `${proto}//${window.location.host}/ws/v1/projects/${encodeURIComponent(
      this.projectId
    )}?lastSeenRev=${lastRev}`;

    const token = getAccessToken();
    const protocols = token ? ['phg.collab.v1', `phg.auth.${token}`] : ['phg.collab.v1'];

    try {
      const sock = new WebSocket(url, protocols);
      sock.binaryType = 'arraybuffer';
      this.ws = sock;

      sock.onopen = () => {
        this.reconnectAttempt = 0;
      };

      sock.onmessage = (ev) => {
        if (ev.data instanceof ArrayBuffer) {
          const decoded = decodeTransientFrame48B(ev.data);
          if (!decoded) return;
          const prevSeq = this.lastSeqByPeer.get(decoded.peerSlot) ?? 0;
          if (decoded.opAndMod !== TRANSIENT_OP_RELEASE && decoded.seq <= prevSeq) {
            return;
          }
          this.lastSeqByPeer.set(decoded.peerSlot, decoded.seq);
          this.callbacks.onTransientPeerDrag(decoded);
          return;
        }

        if (typeof ev.data === 'string') {
          try {
            const msg = JSON.parse(ev.data) as Record<string, unknown>;
            const t = msg.t;
            if (t === 'room.welcome') {
              const welcome = msg as unknown as RoomWelcomeFrame;
              this.callbacks.onStateChange('synced_live');
              this.callbacks.onWelcome(welcome);
              if (welcome.syncMode === 'full_reload_required') {
                this.callbacks.onFullReloadRequired(welcome.currentRev);
              }
            } else if (t === 'room.delta' || t === 'delta') {
              this.callbacks.onDelta(msg as unknown as RoomDeltaFrame);
            } else if (t === 'nack') {
              this.callbacks.onNack(msg as unknown as RoomNackFrame);
            } else if (t === 'session.perm_updated') {
              this.callbacks.onPermUpdated(
                Boolean(msg.canWrite),
                parseWsProjectRole(msg.myRole),
                parseWsProjectStatus(msg.projectStatus)
              );
            } else if (t === 'room.resync_required') {
              const rev = typeof msg.newRev === 'number' ? msg.newRev : undefined;
              const undoDepth =
                typeof msg.undoDepth === 'number' && msg.undoDepth >= 0
                  ? msg.undoDepth
                  : undefined;
              const redoDepth =
                typeof msg.redoDepth === 'number' && msg.redoDepth >= 0
                  ? msg.redoDepth
                  : undefined;
              this.callbacks.onFullReloadRequired(rev, { undoDepth, redoDepth });
            }
          } catch {
            // Ignore malformed frame
          }
        }
      };

      sock.onclose = (ev) => {
        if (this.ws === sock) this.ws = null;
        if (this.disposed) return;
        // 4401 / 4403 indicates hard auth/permission revocation -> do not spam reconnect
        if (ev.code === 4401 || ev.code === 4403) {
          this.callbacks.onPermUpdated(false, 'viewer');
          this.callbacks.onStateChange('disconnected');
          return;
        }
        this.scheduleReconnect();
      };

      sock.onerror = () => {
        // Handled in onclose
      };
    } catch {
      this.scheduleReconnect();
    }
  }

  private scheduleReconnect(): void {
    if (this.disposed || this.reconnectTimer) return;
    this.callbacks.onStateChange('reconnecting');
    const base = BACKOFF_MS[Math.min(this.reconnectAttempt, BACKOFF_MS.length - 1)];
    const jitter = Math.floor(Math.random() * 180);
    this.reconnectAttempt++;
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      this.openSocket(true);
    }, base + jitter);
  }

  isOpen(): boolean {
    return this.ws !== null && this.ws.readyState === WebSocket.OPEN;
  }

  connectedProjectId(): string {
    return this.projectId;
  }

  /**
   * Sends fixed 48-byte binary transient drag frame (strictly <= 64 Bytes, throttled to <= 30Hz)
   */
  sendTransientDrag(
    opAndMod: number,
    taskId: string,
    previewStartSlot: number,
    previewEndSlot: number,
    forceImmediate = false
  ): boolean {
    if (!this.isOpen()) return false;
    const now = performance.now();
    if (!forceImmediate && opAndMod !== TRANSIENT_OP_RELEASE && now - this.lastTransientSentMs < 33) {
      return false;
    }
    this.lastTransientSentMs = now;
    const seq = (++this.transientSeq) >>> 0;
    encodeTransientFrame48B(
      {
        opAndMod,
        taskId,
        previewStartSlot,
        previewEndSlot,
        seq,
      },
      this.transientBuf
    );
    this.ws!.send(this.transientBuf);
    return true;
  }

  /**
   * Sends flat authoritative command JSON (asserts <= 256 Bytes and zero sortKey leak)
   */
  sendCommand(cmd: FlatAuthoritativeCommand): boolean {
    if (!this.isOpen()) return false;
    if ('sortKey' in (cmd as Record<string, unknown>)) {
      throw new Error('Client must never transmit sortKey in flat WS commands');
    }
    const raw = JSON.stringify(cmd);
    if (new TextEncoder().encode(raw).byteLength > 256) {
      return false;
    }
    this.ws!.send(raw);
    return true;
  }

  disconnect(permanent = true): void {
    if (permanent) this.disposed = true;
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    if (this.ws) {
      try {
        this.ws.close(1000, 'client_close');
      } catch {
        // Ignore
      }
      this.ws = null;
    }
    this.lastSeqByPeer.clear();
    if (permanent) {
      this.callbacks.onStateChange('disconnected');
    }
  }
}
