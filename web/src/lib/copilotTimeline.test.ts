import { describe, expect, it } from 'vitest';
import {
  blocksText,
  finalizeBlocks,
  initialRunState,
  reduceRunEvent,
  setProposalStatus,
  type ProcessItem,
  type RunEffect,
  type RunState,
  type TimelineBlock,
} from './copilotTimeline';

type Ev = [event: string, data: unknown];

function fold(events: Ev[], state: RunState = initialRunState()): { state: RunState; effects: RunEffect[] } {
  let s = state;
  const effects: RunEffect[] = [];
  events.forEach(([event, data], i) => {
    const r = reduceRunEvent(s, { event, data: typeof data === 'string' ? data : JSON.stringify(data) }, 1000 + i * 100);
    s = r.state;
    effects.push(...r.effects);
  });
  return { state: s, effects };
}

function items(s: RunState): ProcessItem[] {
  return s.blocks.flatMap((b) => (b.kind === 'process' ? [b.item] : []));
}

function item(s: RunState, id: string): ProcessItem {
  const found = items(s).find((i) => i.id === id);
  if (!found) throw new Error(`no row ${id}`);
  return found;
}

function proposals(blocks: TimelineBlock[]): Array<Extract<TimelineBlock, { kind: 'proposal' }>> {
  return blocks.flatMap((b) => (b.kind === 'proposal' ? [b] : []));
}

const proposalDTO = (id: string, extra: Record<string, unknown> = {}) => ({
  proposalId: id,
  status: 'pending',
  engineMode: 'tokeny_gateway',
  payloadHash: `hash_${id}`,
  expiresAtMs: 99_999,
  promptSummary: '新增上线验收阶段',
  confirmToken: `tok_${id}`,
  dryRunDiff: {
    baseProjectRev: 7,
    addedTaskCount: 3,
    updatedTaskCount: 1,
    deletedTaskCount: 0,
    addedDepCount: 2,
    criticalPathChanged: true,
    projectEndSlotBefore: 100,
    projectEndSlotAfter: 106,
    projectEndDeltaHalfDays: 6,
    projectEndDeltaWorkDaysText: '+3 个工作日',
    milestoneImpacts: [{ idOrTempId: 'mls_1', name: '上线', isNew: false, predictedSlot: 104, deltaHalfDays: 6, invertedRisk: true }],
    previewTasks: [{ tempId: 't1', title: '验收' }],
  },
  changes: [
    { op: 'add_tasks', summary: '新增「上线验收」等 3 项任务' },
    { op: 'link_dependencies', summary: '「联调」→「上线验收」' },
  ],
  ...extra,
});

describe('reduceRunEvent', () => {
  it('streams reasoning into a thinking row that the first reply text closes', () => {
    const { state } = fold([
      ['ai.reasoning', { turn: 1, text: '  先看' }],
      ['ai.reasoning', { turn: 1, text: '关键路径' }],
      ['ai.delta', { text: '我来' }],
      ['ai.delta', { text: '分析。' }],
    ]);
    expect(item(state, 'think_1')).toMatchObject({ kind: 'thinking', status: 'done', bodyText: '先看关键路径', durationMs: 200 });
    expect(state.blocks.map((b) => b.kind)).toEqual(['process', 'text']);
    expect(blocksText(state.blocks)).toBe('我来分析。');
  });

  it('keeps text and tool rows in event order', () => {
    const { state } = fold([
      ['ai.delta', { text: '先读取任务。' }],
      ['ai.tool_delta', { turn: 1, toolCallId: 'c1', tool: 'list_tasks', title: '读取任务', kind: 'read', detail: '阶段一' }],
      ['ai.tool_start', { turn: 1, toolCallId: 'c1', tool: 'list_tasks', title: '读取任务', kind: 'read' }],
      ['ai.tool_end', { turn: 1, toolCallId: 'c1', tool: 'list_tasks', title: '读取任务', kind: 'read', detail: '24 项任务', durationMs: 40 }],
      ['ai.delta', { text: '已读取。' }],
    ]);
    expect(state.blocks.map((b) => b.kind)).toEqual(['text', 'process', 'text']);
    expect(item(state, 'call_c1')).toMatchObject({
      kind: 'tool',
      toolKind: 'read',
      title: '读取任务',
      subtitle: '24 项任务',
      status: 'done',
      durationMs: 40,
    });
    expect(blocksText(state.blocks)).toBe('先读取任务。\n\n已读取。');
  });

  it('marks a failed tool call as a warning and maps unknown kinds to the generic tool icon', () => {
    const { state } = fold([
      ['ai.tool_start', { toolCallId: 'x', tool: 'mystery', title: '神秘工具', kind: 'teleport' }],
      ['ai.tool_end', { toolCallId: 'x', tool: 'mystery', kind: 'teleport', isError: true, detail: '参数错误' }],
    ]);
    expect(item(state, 'call_x')).toMatchObject({ toolKind: 'tool', status: 'warning', subtitle: '参数错误', title: '神秘工具' });
  });

  it('merges a check call and its react_verify result into one row', () => {
    const { state } = fold([
      ['ai.tool_start', { toolCallId: 'k1', tool: 'schedule_check', title: '排期检查', kind: 'check' }],
      ['ai.step', { stage: 'react_verify', toolCallId: 'k1', score: 60, passed: false, issues: ['存在循环依赖'] }],
      ['ai.tool_end', { toolCallId: 'k1', tool: 'schedule_check', title: '排期检查', kind: 'check', detail: '检查完成' }],
    ]);
    expect(items(state)).toHaveLength(1);
    expect(item(state, 'call_k1')).toMatchObject({
      kind: 'verify',
      title: '检查未通过 · 1 项问题',
      status: 'warning',
      score: 60,
      issues: ['存在循环依赖'],
    });
  });

  it('adds an ai.proposal card after its tool row and hands the confirm token to the caller only', () => {
    const { state, effects } = fold([
      ['ai.tool_start', { toolCallId: 'p1', tool: 'propose_changes', title: '生成变更提案', kind: 'propose' }],
      ['ai.proposal', { callId: 'p1', proposal: proposalDTO('prp_1') }],
      ['ai.tool_end', { toolCallId: 'p1', tool: 'propose_changes', title: '生成变更提案', kind: 'propose', durationMs: 30 }],
      ['ai.delta', { text: '请确认提案。' }],
    ]);
    expect(state.blocks.map((b) => b.kind)).toEqual(['process', 'proposal', 'text']);
    expect(effects).toEqual([{ type: 'proposal', proposalId: 'prp_1', confirmToken: 'tok_prp_1' }]);
    const [card] = proposals(state.blocks);
    expect(card.status).toBe('pending');
    expect(card.proposal).toEqual({
      proposalId: 'prp_1',
      payloadHash: 'hash_prp_1',
      expiresAtMs: 99_999,
      promptSummary: '新增上线验收阶段',
      changes: [
        { op: 'add_tasks', summary: '新增「上线验收」等 3 项任务' },
        { op: 'link_dependencies', summary: '「联调」→「上线验收」' },
      ],
      diff: {
        baseProjectRev: 7,
        addedTaskCount: 3,
        updatedTaskCount: 1,
        deletedTaskCount: 0,
        addedDepCount: 2,
        addedMilestoneCount: 0,
        criticalPathChanged: true,
        projectEndSlotBefore: 100,
        projectEndSlotAfter: 106,
        projectEndDeltaHalfDays: 6,
        projectEndDeltaWorkDaysText: '+3 个工作日',
        milestoneImpacts: [{ name: '上线', isNew: false, predictedSlot: 104, deltaHalfDays: 6, invertedRisk: true }],
      },
    });
    // The token is a credential: it must never reach the (persisted) transcript.
    expect(JSON.stringify(state.blocks)).not.toContain('tok_prp_1');
  });

  it('supersedes an earlier pending proposal of the run and replaces a repeated one in place', () => {
    const { state } = fold([
      ['ai.proposal', { callId: 'a', proposal: proposalDTO('prp_1') }],
      ['ai.proposal', { callId: 'b', proposal: proposalDTO('prp_2', { confirmToken: undefined }) }],
      ['ai.proposal', { callId: 'b', proposal: proposalDTO('prp_2', { status: 'expired' }) }],
    ]);
    expect(proposals(state.blocks).map((p) => [p.proposal.proposalId, p.status])).toEqual([
      ['prp_1', 'superseded'],
      ['prp_2', 'expired'],
    ]);
  });

  it('ignores an ai.proposal without a proposal id', () => {
    const { state, effects } = fold([['ai.proposal', { callId: 'a', proposal: { status: 'pending' } }]]);
    expect(state.blocks).toEqual([]);
    expect(effects).toEqual([]);
  });

  it('on ai.retry drops the text the broken attempt streamed and restarts its thinking', () => {
    const { state } = fold([
      ['ai.delta', { text: '第一轮回答。' }],
      ['ai.reasoning', { turn: 2, text: '想法' }],
      ['ai.delta', { text: '半截' }],
      ['ai.retry', { turn: 2, message: '模型连接中断，正在重新请求...' }],
      ['ai.delta', { text: '完整回答' }],
    ]);
    expect(blocksText(state.blocks)).toBe('第一轮回答。\n\n完整回答');
    expect(item(state, 'think_2')).toMatchObject({ status: 'done', bodyText: '' });
    expect(state.blocks.map((b) => b.kind)).toEqual(['text', 'process', 'text']);
  });

  it('reports done (with its proposal id) and stream errors as effects', () => {
    const { state, effects } = fold([
      ['ai.reasoning', { turn: 1, text: '思考' }],
      ['ai.done', { summary: '完成', proposalId: 'prp_9', usage: { totalTokens: 10, model: 'm' }, warnings: ['里程碑延期'] }],
      ['ai.error', { code: 'INSUFFICIENT_CREDITS', message: '余额不足' }],
      ['error', 'plain text failure'],
    ]);
    expect(item(state, 'think_1').status).toBe('done');
    expect(effects).toEqual([
      {
        type: 'done',
        payload: { summary: '完成', proposalId: 'prp_9', usage: { totalTokens: 10, model: 'm' }, warnings: ['里程碑延期'] },
      },
      { type: 'error', code: 'INSUFFICIENT_CREDITS', message: '余额不足' },
      { type: 'error', message: 'plain text failure' },
    ]);
  });
});

describe('setProposalStatus', () => {
  it('updates only the matching card and keeps the array when the proposal is absent', () => {
    const { state } = fold([
      ['ai.proposal', { proposal: proposalDTO('prp_1') }],
      ['ai.delta', { text: '好' }],
    ]);
    const next = setProposalStatus(state.blocks, 'prp_1', 'applied')!;
    expect(proposals(next)[0].status).toBe('applied');
    expect(next[1]).toBe(state.blocks[1]);
    expect(setProposalStatus(state.blocks, 'nope', 'applied')).toBe(state.blocks);
  });
});

describe('finalizeBlocks', () => {
  it('closes running rows, timing a running thinking row', () => {
    const { state } = fold([
      ['ai.reasoning', { turn: 1, text: '想' }],
      ['ai.tool_start', { turn: 1, toolCallId: 'x', title: '查询负载', kind: 'data' }],
      ['ai.reasoning', { turn: 2, text: '再想' }],
    ]);
    const done = finalizeBlocks(state.blocks, 'error', 5000)!;
    const byId = Object.fromEntries(done.flatMap((b) => (b.kind === 'process' ? [[b.item.id, b.item]] : [])));
    expect(byId.call_x.status).toBe('error');
    expect(byId.think_2).toMatchObject({ status: 'done', durationMs: 5000 - 1200 });
  });
});
