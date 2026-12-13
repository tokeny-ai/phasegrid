import { describe, expect, it } from 'vitest';
import {
  MAX_STORED_SESSIONS,
  MAX_STORED_TURNS,
  appendTurn,
  branchSession,
  clearSession,
  copilotScopeKey,
  createSession,
  deleteSession,
  loadBucket,
  newBucket,
  patchTurn,
  sanitizeForStorage,
  saveBucket,
  type ChatTurn,
  type CopilotSession,
  type SessionBucket,
  type SessionStorage,
} from './copilotSessions';
import { setProposalStatus, type TimelineBlock } from './copilotTimeline';

const PREFIX = 'phg_copilot_sessions_v1:';

function memoryStorage(quotaChars = Infinity): SessionStorage & { data: Map<string, string> } {
  const data = new Map<string, string>();
  return {
    data,
    getItem: (k) => data.get(k) ?? null,
    setItem: (k, v) => {
      if (v.length > quotaChars) throw new Error('QuotaExceededError');
      data.set(k, v);
    },
    removeItem: (k) => void data.delete(k),
  };
}

function turn(id: string, extra: Partial<ChatTurn> = {}): ChatTurn {
  return { id, role: 'user', text: id, timestamp: 1, status: 'done', ...extra };
}

function session(id: string, turns: ChatTurn[] = []): CopilotSession {
  return { id, title: id, createdAt: 1, updatedAt: 1, turns };
}

const proposalBlock: TimelineBlock = {
  id: 'prop_prp_1',
  kind: 'proposal',
  status: 'pending',
  proposal: {
    proposalId: 'prp_1',
    payloadHash: 'h',
    expiresAtMs: 10,
    promptSummary: '',
    changes: [{ op: 'add_tasks', summary: '新增 2 项任务' }],
    diff: {
      baseProjectRev: 1,
      addedTaskCount: 2,
      updatedTaskCount: 0,
      deletedTaskCount: 0,
      addedDepCount: 0,
      addedMilestoneCount: 0,
      criticalPathChanged: false,
      projectEndSlotBefore: 10,
      projectEndSlotAfter: 10,
      projectEndDeltaHalfDays: 0,
      projectEndDeltaWorkDaysText: '',
      milestoneImpacts: [],
    },
  },
};

describe('sanitizeForStorage', () => {
  it('bounds sessions and turns, keeping the newest turns', () => {
    const turns = Array.from({ length: MAX_STORED_TURNS + 5 }, (_, i) => turn(`t${i}`));
    const sessions = Array.from({ length: MAX_STORED_SESSIONS + 3 }, (_, i) => session(`s${i}`, i === 0 ? turns : []));
    const out = sanitizeForStorage({ sessions, activeId: 's0' });
    expect(out.sessions).toHaveLength(MAX_STORED_SESSIONS);
    expect(out.sessions[0].turns).toHaveLength(MAX_STORED_TURNS);
    expect(out.sessions[0].turns[0].id).toBe('t5');
  });

  it('keeps image thumbnails only, closes live rows, truncates long reasoning and keeps proposal cards', () => {
    const live: ChatTurn = turn('a', {
      role: 'assistant',
      text: '',
      status: 'streaming',
      blocks: [
        {
          id: 'p',
          kind: 'process',
          item: { id: 'think_1', kind: 'thinking', title: '思考', status: 'running', startedAt: 1000, bodyText: 'x'.repeat(5000) },
        },
        proposalBlock,
      ],
    });
    const user = turn('u', { images: [{ thumbUrl: 'thumb', dataUrl: 'data:image/jpeg;base64,FULL' }] });
    const out = sanitizeForStorage({ sessions: [session('s', [user, live])], activeId: 's' }, 5000);
    const [u, a] = out.sessions[0].turns;
    expect(u.images).toEqual([{ thumbUrl: 'thumb' }]);
    expect(a.status).toBe('aborted');
    expect(a.text).not.toBe('');
    const row = a.blocks![0];
    expect(row.kind === 'process' && row.item).toMatchObject({ status: 'done', durationMs: 4000 });
    expect(row.kind === 'process' && row.item.bodyText!.length).toBe(4001);
    expect(a.blocks![1]).toEqual(proposalBlock);
    expect(JSON.stringify(out)).not.toContain('FULL');
  });
});

describe('loadBucket / saveBucket', () => {
  it('round-trips and repairs a dangling active id', () => {
    const storage = memoryStorage();
    saveBucket(storage, 'k', { sessions: [session('s1', [turn('t')]), session('s2')], activeId: 's2' });
    expect(loadBucket(storage, 'k')).toMatchObject({ activeId: 's2', sessions: [{ id: 's1' }, { id: 's2' }] });

    storage.data.set(`${PREFIX}k`, JSON.stringify({ sessions: [session('s1'), { bogus: true }], activeId: 'gone' }));
    const repaired = loadBucket(storage, 'k');
    expect(repaired.sessions.map((s) => s.id)).toEqual(['s1']);
    expect(repaired.activeId).toBe('s1');
  });

  it('starts fresh on unreadable data', () => {
    const storage = memoryStorage();
    storage.data.set(`${PREFIX}k`, '{not json');
    const b = loadBucket(storage, 'k');
    expect(b.sessions).toHaveLength(1);
    expect(b.sessions[0].turns).toEqual([]);
  });

  it('drops older sessions until the bucket fits the quota, keeping the active one', () => {
    const big = 'x'.repeat(400);
    const sessions = Array.from({ length: 8 }, (_, i) => session(`s${i}`, [turn(`t${i}`, { text: big })]));
    const storage = memoryStorage(1500);
    saveBucket(storage, 'k', { sessions, activeId: 's7' });
    const saved = JSON.parse(storage.data.get(`${PREFIX}k`)!) as SessionBucket;
    expect(saved.sessions.length).toBeLessThan(8);
    expect(saved.sessions.some((s) => s.id === 's7')).toBe(true);
    expect(saved.activeId).toBe('s7');
  });
});

describe('session operations', () => {
  it('titles a conversation from its first user message', () => {
    const b = newBucket();
    const id = b.activeId;
    const next = appendTurn(appendTurn(b, id, turn('q1', { text: '拆解企业级单点登录与权限重构排期' })), id, turn('q2', { text: '再加验收' }));
    expect(next.sessions[0].title).toBe('拆解企业级单点登录与权限重构排期');
  });

  it('reuses an empty conversation and always keeps one after deleting the last', () => {
    const b = newBucket();
    expect(createSession(b)).toBe(b);
    const withTurn = appendTurn(b, b.activeId, turn('q'));
    const two = createSession(withTurn);
    expect(two.sessions).toHaveLength(2);
    expect(two.activeId).not.toBe(b.activeId);
    const one = deleteSession(two, two.activeId);
    expect(one.activeId).toBe(b.activeId);
    const fresh = deleteSession(one, one.activeId);
    expect(fresh.sessions).toHaveLength(1);
    expect(fresh.sessions[0].turns).toEqual([]);
  });

  it('patches a proposal card of a turn and branches a conversation with fresh turn ids', () => {
    const b = newBucket();
    const id = b.activeId;
    const withTurns = appendTurn(
      appendTurn(b, id, turn('q', { text: '加验收阶段' })),
      id,
      turn('a', { role: 'assistant', text: '请确认', blocks: [proposalBlock] }),
    );
    const applied = patchTurn(withTurns, id, 'a', (t) => ({ ...t, blocks: setProposalStatus(t.blocks, 'prp_1', 'applied') }));
    const block = applied.sessions[0].turns[1].blocks![0];
    expect(block.kind === 'proposal' && block.status).toBe('applied');

    const branched = branchSession(applied, id, 'q');
    expect(branched.sessions).toHaveLength(2);
    expect(branched.activeId).toBe(branched.sessions[0].id);
    expect(branched.sessions[0].turns.map((t) => t.text)).toEqual(['加验收阶段']);
    expect(branched.sessions[0].turns[0].id).not.toBe('q');

    const cleared = clearSession(applied, id);
    expect(cleared.sessions[0]).toMatchObject({ title: '新对话', turns: [] });
  });

  it('scopes conversations per owner and project', () => {
    expect(copilotScopeKey('wsp_1/usr_1', 'prj_1')).toBe('wsp_1/usr_1:prj_1');
    expect(copilotScopeKey('', 'prj_1')).toBe('local:prj_1');
    expect(copilotScopeKey('wsp_1', '')).toBe('wsp_1:none');
  });
});
