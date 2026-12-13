import type { SSEMessage } from './copilotSSE';

/** Tool kinds the agent reports (`ai.tool_*` events); they pick the row icon. */
export type ToolKind =
  | 'skill'
  | 'script'
  | 'read'
  | 'edit'
  | 'check'
  | 'data'
  | 'report'
  | 'propose'
  | 'tool';

export type ProcessKind = 'thinking' | 'tool' | 'verify' | 'compact' | 'notice';
export type ProcessStatus = 'running' | 'done' | 'warning' | 'error';

export interface ProcessItem {
  id: string;
  kind: ProcessKind;
  toolKind?: ToolKind;
  title: string;
  subtitle?: string;
  status: ProcessStatus;
  /** Streamed reasoning of a thinking row. */
  bodyText?: string;
  /** Check issues (react_verify). */
  issues?: string[];
  score?: number;
  passed?: boolean;
  startedAt?: number;
  durationMs?: number;
}

/** One staged operation of a proposal, as the agent describes it. */
export interface ProposalChange {
  op: string;
  summary: string;
}

export interface ProposalMilestoneImpact {
  name: string;
  isNew: boolean;
  predictedSlot: number;
  deltaHalfDays: number;
  invertedRisk: boolean;
}

/** The parts of the CPM dry-run diff the proposal card shows (preview task lists are dropped). */
export interface ProposalDiff {
  baseProjectRev: number;
  addedTaskCount: number;
  updatedTaskCount: number;
  deletedTaskCount: number;
  addedDepCount: number;
  addedMilestoneCount: number;
  criticalPathChanged: boolean;
  projectEndSlotBefore: number;
  projectEndSlotAfter: number;
  projectEndDeltaHalfDays: number;
  projectEndDeltaWorkDaysText: string;
  milestoneImpacts: ProposalMilestoneImpact[];
}

/**
 * A staged change set awaiting human confirmation (`ai.proposal`). The confirm token is not part of
 * it: tokens stay in memory and are re-claimed after a reload.
 */
export interface AgentProposal {
  proposalId: string;
  payloadHash: string;
  expiresAtMs: number;
  promptSummary: string;
  changes: ProposalChange[];
  diff: ProposalDiff;
}

/** Card state: `superseded` when a later proposal of the same run replaced it, `stale` when the
 * project changed before it was applied (HTTP 409). */
export type ProposalStatus = 'pending' | 'applied' | 'rejected' | 'expired' | 'superseded' | 'stale';

export type TimelineBlock =
  | { id: string; kind: 'text'; text: string }
  | { id: string; kind: 'process'; item: ProcessItem }
  | { id: string; kind: 'proposal'; proposal: AgentProposal; status: ProposalStatus };

export interface UsageMeta {
  model?: string;
  promptTokens?: number;
  completionTokens?: number;
  totalTokens?: number;
  elapsedMs?: number;
}

/** The `ai.done` payload. */
export interface DonePayload {
  summary: string;
  proposalId?: string;
  usage?: UsageMeta;
  warnings?: string[];
}

/** Side effects of an event that the panel performs outside the transcript. */
export type RunEffect =
  | { type: 'proposal'; proposalId: string; confirmToken?: string }
  | { type: 'done'; payload: DonePayload }
  | { type: 'error'; code?: string; message: string };

interface ReasoningTrack {
  text: string;
  startedAt: number;
  done: boolean;
}

/** Transcript of one agent run being built from its SSE events. */
export interface RunState {
  blocks: TimelineBlock[];
  headline: string;
  /** Model turn of the latest event that carried one (`ai.delta` has none of its own). */
  currentTurn: number;
  reasoning: Record<number, ReasoningTrack>;
  /** Text characters streamed so far, and that count before each turn's first delta (for `ai.retry`). */
  streamedChars: number;
  textStartByTurn: Record<number, number>;
  seq: number;
}

export function initialRunState(headline = ''): RunState {
  return { blocks: [], headline, currentTurn: 1, reasoning: {}, streamedChars: 0, textStartByTurn: {}, seq: 0 };
}

/** Replaces the process row `id` with `build(prev)`, or appends it when absent. */
function upsertItem(
  blocks: TimelineBlock[],
  id: string,
  build: (prev: ProcessItem | undefined) => ProcessItem,
): TimelineBlock[] {
  const idx = blocks.findIndex((b) => b.kind === 'process' && b.item.id === id);
  if (idx < 0) return [...blocks, { id: `proc_${id}`, kind: 'process', item: build(undefined) }];
  const next = blocks.slice();
  const prev = (blocks[idx] as Extract<TimelineBlock, { kind: 'process' }>).item;
  next[idx] = { id: blocks[idx].id, kind: 'process', item: build(prev) };
  return next;
}

function appendText(state: RunState, text: string): RunState {
  const blocks = state.blocks.slice();
  const last = blocks[blocks.length - 1];
  let seq = state.seq;
  if (last && last.kind === 'text') {
    blocks[blocks.length - 1] = { ...last, text: last.text + text };
  } else {
    seq += 1;
    blocks.push({ id: `txt_${seq}`, kind: 'text', text });
  }
  return { ...state, blocks, seq };
}

/**
 * Drops the last `chars` streamed text characters (a model call the server is retrying): trims
 * text blocks from the end, keeping process rows and proposals.
 */
export function rewindText(blocks: TimelineBlock[], chars: number): TimelineBlock[] {
  const out = blocks.slice();
  let left = chars;
  for (let i = out.length - 1; i >= 0 && left > 0; i--) {
    const block = out[i];
    if (block.kind !== 'text') continue;
    if (block.text.length > left) {
      out[i] = { ...block, text: block.text.slice(0, block.text.length - left) };
      left = 0;
    } else {
      left -= block.text.length;
      out.splice(i, 1);
    }
  }
  return out;
}

/** The reply text of a transcript: its text blocks joined as paragraphs. */
export function blocksText(blocks: TimelineBlock[] | undefined): string {
  let text = '';
  for (const block of blocks ?? []) {
    if (block.kind !== 'text') continue;
    text = text.length > 0 && !text.endsWith('\n') ? `${text}\n\n${block.text}` : text + block.text;
  }
  return text;
}

function finishThinking(state: RunState, turn: number, now: number): RunState {
  const track = state.reasoning[turn];
  if (!track || track.done) return state;
  return {
    ...state,
    reasoning: { ...state.reasoning, [turn]: { ...track, done: true } },
    blocks: upsertItem(state.blocks, `think_${turn}`, (prev) => ({
      ...(prev ?? { id: `think_${turn}`, kind: 'thinking', title: '思考' }),
      status: 'done',
      startedAt: track.startedAt,
      durationMs: Math.max(200, now - track.startedAt),
      bodyText: track.text.trim(),
    })),
  };
}

function finishAllThinking(state: RunState, now: number): RunState {
  let next = state;
  for (const key of Object.keys(state.reasoning)) next = finishThinking(next, Number(key), now);
  return next;
}

const TOOL_KINDS: Record<ToolKind, true> = {
  skill: true,
  script: true,
  read: true,
  edit: true,
  check: true,
  data: true,
  report: true,
  propose: true,
  tool: true,
};

function toolKindOf(v: unknown): ToolKind {
  return typeof v === 'string' && Object.hasOwn(TOOL_KINDS, v) ? (v as ToolKind) : 'tool';
}

function str(v: unknown): string {
  return typeof v === 'string' ? v : '';
}

function num(v: unknown): number | undefined {
  return typeof v === 'number' && Number.isFinite(v) ? v : undefined;
}

function obj(v: unknown): Record<string, unknown> | undefined {
  return v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : undefined;
}

/** Reads a ProposalDTO (`ai.proposal` payload) defensively; undefined without a proposal id. */
export function parseProposal(v: unknown): { proposal: AgentProposal; status: string; confirmToken?: string } | undefined {
  const p = obj(v);
  const proposalId = p ? str(p.proposalId) : '';
  if (!p || !proposalId) return undefined;
  const d = obj(p.dryRunDiff) ?? {};
  const changes = Array.isArray(p.changes)
    ? (p.changes as unknown[])
        .map(obj)
        .filter((c): c is Record<string, unknown> => Boolean(c))
        .map((c) => ({ op: str(c.op), summary: str(c.summary) }))
        .filter((c) => c.summary || c.op)
    : [];
  const impacts = Array.isArray(d.milestoneImpacts)
    ? (d.milestoneImpacts as unknown[])
        .map(obj)
        .filter((m): m is Record<string, unknown> => Boolean(m))
        .map((m) => ({
          name: str(m.name),
          isNew: m.isNew === true,
          predictedSlot: num(m.predictedSlot) ?? 0,
          deltaHalfDays: num(m.deltaHalfDays) ?? 0,
          invertedRisk: m.invertedRisk === true,
        }))
    : [];
  const confirmToken = str(p.confirmToken);
  return {
    status: str(p.status) || 'pending',
    ...(confirmToken ? { confirmToken } : {}),
    proposal: {
      proposalId,
      payloadHash: str(p.payloadHash),
      expiresAtMs: num(p.expiresAtMs) ?? 0,
      promptSummary: str(p.promptSummary),
      changes,
      diff: {
        baseProjectRev: num(d.baseProjectRev) ?? 0,
        addedTaskCount: num(d.addedTaskCount) ?? 0,
        updatedTaskCount: num(d.updatedTaskCount) ?? 0,
        deletedTaskCount: num(d.deletedTaskCount) ?? 0,
        addedDepCount: num(d.addedDepCount) ?? 0,
        addedMilestoneCount: num(d.addedMilestoneCount) ?? 0,
        criticalPathChanged: d.criticalPathChanged === true,
        projectEndSlotBefore: num(d.projectEndSlotBefore) ?? 0,
        projectEndSlotAfter: num(d.projectEndSlotAfter) ?? 0,
        projectEndDeltaHalfDays: num(d.projectEndDeltaHalfDays) ?? 0,
        projectEndDeltaWorkDaysText: str(d.projectEndDeltaWorkDaysText),
        milestoneImpacts: impacts,
      },
    },
  };
}

function proposalStatusOf(dtoStatus: string): ProposalStatus {
  switch (dtoStatus) {
    case 'applied':
    case 'rejected':
    case 'expired':
    case 'superseded':
      return dtoStatus;
  }
  return 'pending';
}

/** Sets the card status of proposal `proposalId`; returns `blocks` itself when it is absent. */
export function setProposalStatus(
  blocks: TimelineBlock[] | undefined,
  proposalId: string,
  status: ProposalStatus,
): TimelineBlock[] | undefined {
  if (!blocks || !blocks.some((b) => b.kind === 'proposal' && b.proposal.proposalId === proposalId)) return blocks;
  return blocks.map((b) => (b.kind === 'proposal' && b.proposal.proposalId === proposalId ? { ...b, status } : b));
}

/**
 * Folds one SSE event of `POST /api/v1/projects/{id}/ai/agent` into the run transcript. Pure:
 * returns the next state plus the effects (proposal token, done, error) the caller performs.
 */
export function reduceRunEvent(
  state: RunState,
  msg: SSEMessage,
  now: number,
): { state: RunState; effects: RunEffect[] } {
  let data: Record<string, unknown>;
  try {
    const parsed: unknown = JSON.parse(msg.data);
    if (!parsed || typeof parsed !== 'object') return { state, effects: [] };
    data = parsed as Record<string, unknown>;
  } catch {
    if (msg.event === 'error' || msg.event === 'ai.error') {
      return { state, effects: [{ type: 'error', message: msg.data }] };
    }
    return { state, effects: [] };
  }

  let s = state;
  const turnField = num(data.turn);
  if (turnField !== undefined) s = { ...s, currentTurn: turnField };
  const turn = s.currentTurn;
  const callId = str(data.toolCallId);

  switch (msg.event) {
    case 'ai.reasoning': {
      const delta = str(data.text);
      if (!delta) return { state: s, effects: [] };
      const track = s.reasoning[turn];
      const startedAt = track?.startedAt ?? now;
      const text = track?.text ? track.text + delta : delta.trimStart();
      if (!text) return { state: s, effects: [] };
      s = {
        ...s,
        headline: '正在思考...',
        reasoning: { ...s.reasoning, [turn]: { text, startedAt, done: false } },
        blocks: upsertItem(s.blocks, `think_${turn}`, () => ({
          id: `think_${turn}`,
          kind: 'thinking',
          title: '思考',
          status: 'running',
          startedAt,
          bodyText: text,
        })),
      };
      return { state: s, effects: [] };
    }

    case 'ai.delta': {
      const text = str(data.text);
      s = finishThinking(s, turn, now);
      if (!text) return { state: s, effects: [] };
      if (s.textStartByTurn[turn] === undefined) {
        s = { ...s, textStartByTurn: { ...s.textStartByTurn, [turn]: s.streamedChars } };
      }
      s = appendText({ ...s, streamedChars: s.streamedChars + text.length }, text);
      return { state: s, effects: [] };
    }

    case 'ai.tool_delta':
    case 'ai.tool_start': {
      s = finishThinking(s, turn, now);
      if (!callId) return { state: s, effects: [] };
      const toolKind = toolKindOf(data.kind);
      const title = str(data.title) || str(data.tool) || '执行工具';
      const detail = str(data.detail);
      const starting = msg.event === 'ai.tool_start';
      s = {
        ...s,
        headline: detail ? `${title} · ${detail}` : `${title}...`,
        blocks: upsertItem(s.blocks, `call_${callId}`, (prev) => {
          // A check result already owns the row.
          if (prev && prev.kind === 'verify' && prev.score !== undefined) return prev;
          return {
            id: `call_${callId}`,
            kind: toolKind === 'check' ? 'verify' : 'tool',
            toolKind,
            title,
            subtitle: detail || prev?.subtitle,
            status: 'running',
            startedAt: prev?.startedAt ?? (starting ? now : undefined),
          };
        }),
      };
      return { state: s, effects: [] };
    }

    case 'ai.tool_end': {
      if (!callId) return { state: s, effects: [] };
      const isError = data.isError === true;
      const detail = str(data.detail);
      const durationMs = num(data.durationMs);
      s = {
        ...s,
        blocks: upsertItem(s.blocks, `call_${callId}`, (prev) => {
          const owned = Boolean(prev && prev.kind === 'verify' && prev.score !== undefined);
          return {
            ...(prev ?? {
              id: `call_${callId}`,
              kind: data.kind === 'check' ? 'verify' : 'tool',
              toolKind: toolKindOf(data.kind),
              title: str(data.title) || str(data.tool) || '执行工具',
            }),
            title: owned && prev ? prev.title : str(data.title) || prev?.title || str(data.tool) || '执行工具',
            subtitle: isError ? detail || '执行失败' : owned ? prev?.subtitle : detail || prev?.subtitle,
            status: isError ? 'warning' : prev?.status === 'warning' ? 'warning' : 'done',
            ...(durationMs !== undefined ? { durationMs } : {}),
          };
        }),
      };
      return { state: s, effects: [] };
    }

    case 'ai.proposal': {
      const parsed = parseProposal(data.proposal);
      if (!parsed) return { state: s, effects: [] };
      const { proposal, confirmToken } = parsed;
      const id = `prop_${proposal.proposalId}`;
      // One run ends with one proposal to confirm: an earlier pending one is replaced by this one.
      const blocks = s.blocks
        .filter((b) => b.id !== id)
        .map((b) => (b.kind === 'proposal' && b.status === 'pending' ? { ...b, status: 'superseded' as const } : b));
      s = {
        ...s,
        headline: '已生成变更提案，等待确认',
        blocks: [...blocks, { id, kind: 'proposal', proposal, status: proposalStatusOf(parsed.status) }],
      };
      return {
        state: s,
        effects: [{ type: 'proposal', proposalId: proposal.proposalId, ...(confirmToken ? { confirmToken } : {}) }],
      };
    }

    case 'ai.step': {
      const stage = str(data.stage);
      const message = str(data.message);
      if (stage === 'react_verify') {
        const passed = data.passed === true;
        const issues = Array.isArray(data.issues) ? (data.issues as unknown[]).map(String).filter(Boolean) : [];
        const n = issues.length;
        const rowId = callId ? `call_${callId}` : `verify_final_${turn}`;
        s = {
          ...s,
          headline: message || '排期检查',
          blocks: upsertItem(s.blocks, rowId, (prev) => ({
            ...(prev ?? {}),
            id: rowId,
            kind: 'verify',
            toolKind: 'check',
            title: passed
              ? n > 0 ? `检查通过 · ${n} 项建议` : '检查通过'
              : n > 0 ? `检查未通过 · ${n} 项问题` : '检查未通过',
            subtitle: undefined,
            status: passed ? (prev?.status === 'running' ? 'running' : 'done') : 'warning',
            score: num(data.score),
            passed,
            issues,
          })),
        };
      } else if (stage === 'react_compact' || stage === 'react_compacted') {
        const compacting = stage === 'react_compact';
        s = {
          ...s,
          headline: message || '正在压缩上下文...',
          blocks: upsertItem(s.blocks, `compact_${turn}`, (prev) => ({
            id: `compact_${turn}`,
            kind: 'compact',
            title: '压缩上下文',
            subtitle: compacting ? undefined : message,
            status: compacting ? 'running' : 'done',
            startedAt: prev?.startedAt ?? now,
          })),
        };
      } else if (stage === 'react_interrupted') {
        s = {
          ...s,
          headline: message,
          blocks: upsertItem(s.blocks, `interrupted_${turn}`, () => ({
            id: `interrupted_${turn}`,
            kind: 'notice',
            title: message || '模型中断',
            status: 'warning',
          })),
        };
      } else if (message) {
        s = { ...s, headline: message };
      }
      return { state: s, effects: [] };
    }

    case 'ai.retry': {
      // The server repeats this turn's model call: drop what the broken attempt streamed.
      const textStart = s.textStartByTurn[turn];
      if (textStart !== undefined) {
        const textStartByTurn = { ...s.textStartByTurn };
        delete textStartByTurn[turn];
        s = {
          ...s,
          blocks: rewindText(s.blocks, s.streamedChars - textStart),
          streamedChars: textStart,
          textStartByTurn,
        };
      }
      if (s.reasoning[turn]) {
        s = {
          ...s,
          reasoning: { ...s.reasoning, [turn]: { text: '', startedAt: now, done: false } },
          blocks: upsertItem(s.blocks, `think_${turn}`, () => ({
            id: `think_${turn}`,
            kind: 'thinking',
            title: '思考',
            status: 'running',
            startedAt: now,
            bodyText: '',
          })),
        };
      }
      const message = str(data.message);
      if (message) s = { ...s, headline: message };
      return { state: s, effects: [] };
    }

    case 'ai.done': {
      s = finishAllThinking(s, now);
      const usage = obj(data.usage) as UsageMeta | undefined;
      const proposalId = str(data.proposalId);
      const payload: DonePayload = {
        summary: str(data.summary),
        ...(proposalId ? { proposalId } : {}),
        ...(usage ? { usage } : {}),
        ...(Array.isArray(data.warnings) ? { warnings: (data.warnings as unknown[]).map(String) } : {}),
      };
      return { state: s, effects: [{ type: 'done', payload }] };
    }

    case 'error':
    case 'ai.error':
      return {
        state: s,
        effects: [{ type: 'error', code: str(data.code) || undefined, message: str(data.message) || '智能体执行失败' }],
      };
  }
  return { state: s, effects: [] };
}

/** Closes rows still running when a run ends (done, stopped or failed). */
export function finalizeBlocks(
  blocks: TimelineBlock[] | undefined,
  outcome: 'done' | 'error',
  now: number,
): TimelineBlock[] | undefined {
  if (!blocks || !blocks.some((b) => b.kind === 'process' && b.item.status === 'running')) return blocks;
  return blocks.map((b) => {
    if (b.kind !== 'process' || b.item.status !== 'running') return b;
    const item = b.item;
    return {
      ...b,
      item: {
        ...item,
        status: outcome === 'error' && item.kind !== 'thinking' ? 'error' : 'done',
        ...(item.kind === 'thinking' && item.startedAt !== undefined
          ? { durationMs: Math.max(200, now - item.startedAt) }
          : {}),
      },
    };
  });
}
