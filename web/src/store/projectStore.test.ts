import { describe, expect, it, vi } from 'vitest';
import { NormalizedProjectStoreController } from './projectStore';
import type { RoomDeltaFrame } from './wsClient';

function createFreshStore(): NormalizedProjectStoreController {
  return new NormalizedProjectStoreController();
}

describe('ProjectStore — Sandbox Parity, Undo/Redo, Online Delta & Rollback', () => {
  it('enforces backend status transition parity in sandbox mode (progress reset, reopen to 90%, blockedReason clear)', async () => {
    const store = createFreshStore();
    const leaf = store.getState().orderedTasks.find((t) => !t.isSummary);
    expect(leaf).toBeDefined();
    if (!leaf) return;

    // Move to in_progress with progressPct = 55
    await store.updateTaskFields(leaf.id, { status: 'in_progress', progressPct: 55 });
    expect(store.getState().tasksById[leaf.id].status).toBe('in_progress');
    expect(store.getState().tasksById[leaf.id].progressPct).toBe(55);

    // Moving in_progress -> todo resets stale progressPct to 0
    await store.updateTaskFields(leaf.id, { status: 'todo' });
    expect(store.getState().tasksById[leaf.id].status).toBe('todo');
    expect(store.getState().tasksById[leaf.id].progressPct).toBe(0);

    // Move to blocked with blockedReason, then resume -> blockedReason cleared
    await store.updateTaskFields(leaf.id, { status: 'blocked', blockedReason: '等待网关审批' });
    expect(store.getState().tasksById[leaf.id].status).toBe('blocked');
    expect(store.getState().tasksById[leaf.id].blockedReason).toBe('等待网关审批');

    await store.updateTaskFields(leaf.id, { status: 'in_progress' });
    expect(store.getState().tasksById[leaf.id].status).toBe('in_progress');
    expect(store.getState().tasksById[leaf.id].blockedReason).toBe('');

    // Move to done (100% + actualEndSlot), then reopen to in_progress -> progressPct 90 and actualEndSlot cleared
    await store.updateTaskFields(leaf.id, { status: 'done' });
    expect(store.getState().tasksById[leaf.id].progressPct).toBe(100);
    expect(store.getState().tasksById[leaf.id].actualEndSlot).toBeDefined();

    await store.updateTaskFields(leaf.id, { status: 'in_progress' });
    expect(store.getState().tasksById[leaf.id].status).toBe('in_progress');
    expect(store.getState().tasksById[leaf.id].progressPct).toBe(90);
    expect(store.getState().tasksById[leaf.id].actualEndSlot).toBeUndefined();

    // Moving in_progress -> backlog also resets progressPct to 0
    await store.updateTaskFields(leaf.id, { status: 'backlog' });
    expect(store.getState().tasksById[leaf.id].status).toBe('backlog');
    expect(store.getState().tasksById[leaf.id].progressPct).toBe(0);
  });

  it('deep-clones deliverables/collaborators and pushes sandbox undo snapshots for custom fields, WBS config & calendar', async () => {
    const store = createFreshStore();
    const leaf = store.getState().orderedTasks.find((t) => !t.isSummary);
    expect(leaf).toBeDefined();
    if (!leaf) return;

    const initialDeliverables = (leaf.deliverableUrls ?? []).map((d) => ({ ...d }));
    const initialCollabs = [...(leaf.collaborators ?? [])];

    // 1. Mutate deliverableUrls, then verify caller mutation does NOT corrupt state or undo history
    const urls = [{ label: '设计文档', url: 'https://docs.example.com/spec-v1' }];
    await store.updateTaskFields(leaf.id, { deliverableUrls: urls });
    urls.push({ label: '篡改链接', url: 'https://evil.example.com/mutated' });
    urls[0].label = '已被篡改';
    // Also mutate collaborators array in-place on the live task entity after snapshot capture
    store.getState().tasksById[leaf.id].collaborators.push({
      userId: 'usr_mutated',
      allocationPct: 50,
    });

    expect(store.getState().tasksById[leaf.id].deliverableUrls).toEqual([
      { label: '设计文档', url: 'https://docs.example.com/spec-v1' },
    ]);

    store.undo();
    expect(store.getState().tasksById[leaf.id].deliverableUrls).toEqual(initialDeliverables);
    expect(store.getState().tasksById[leaf.id].collaborators).toEqual(initialCollabs);

    store.redo();
    expect(store.getState().tasksById[leaf.id].deliverableUrls).toEqual([
      { label: '设计文档', url: 'https://docs.example.com/spec-v1' },
    ]);

    // 2. WBS table config + custom field undo/redo
    const prevCustomCols = store.getState().projectMeta.wbsTable?.customColumns?.length ?? 0;
    await store.saveWBSTableConfig({
      ...(store.getState().projectMeta.wbsTable ?? {}),
      customColumns: [
        ...(store.getState().projectMeta.wbsTable?.customColumns ?? []),
        { id: 'col_env', title: '部署环境', type: 'text', width: 120 },
      ],
    });
    expect(store.getState().projectMeta.wbsTable?.customColumns?.length).toBe(prevCustomCols + 1);

    const updatedOk = await store.updateTaskCustomField(leaf.id, 'col_env', '核心模块');
    expect(updatedOk).toBe(true);
    expect(store.getState().projectMeta.wbsCustomValues?.[leaf.id]?.col_env).toBe('核心模块');
    store.undo();
    expect(store.getState().projectMeta.wbsCustomValues?.[leaf.id]?.col_env).toBeUndefined();
    store.redo();
    expect(store.getState().projectMeta.wbsCustomValues?.[leaf.id]?.col_env).toBe('核心模块');
    store.undo(); // revert field value
    store.undo(); // revert column creation
    expect(store.getState().projectMeta.wbsTable?.customColumns?.length ?? 0).toBe(prevCustomCols);

    // 3. Sandbox calendar undo/redo
    const prevOverrideCount = store.getState().calendarConfig.overrides.length;
    await store.addCalendarOverride(
      [{ date: '2026-08-18', mode: 'off', label: '测试休假' }],
      '设为休息日'
    );
    expect(
      store.getState().calendarConfig.overrides.some((o) => o.date === '2026-08-18')
    ).toBe(true);
    store.undo();
    expect(store.getState().calendarConfig.overrides.length).toBe(prevOverrideCount);
    expect(
      store.getState().calendarConfig.overrides.some((o) => o.date === '2026-08-18')
    ).toBe(false);
  });

  it('applies room.delta rebalance keys (newSortKey, newKanbanKey) & project range/health without losing server healthScore', () => {
    const store = createFreshStore();
    const st = store.getState();
    const leaf = st.orderedTasks.find((t) => !t.isSummary);
    expect(leaf).toBeDefined();
    if (!leaf) return;

    const delta: RoomDeltaFrame = {
      t: 'room.delta',
      projectId: st.projectMeta.id,
      baseRev: st.projectMeta.rev,
      newRev: st.projectMeta.rev + 1,
      projectStartSlot: st.projectMeta.anchorStartSlot + 4,
      projectEndSlot: st.projectMeta.anchorStartSlot + 80,
      projectHealth: 'at_risk',
      projectHealthScore: 67,
      projectProgressPct: 42,
      undoDepth: 3,
      redoDepth: 1,
      rebalancedSiblings: [{ taskId: leaf.id, newSortKey: 'a0_rebalanced' }],
      rebalancedKanban: [{ taskId: leaf.id, newKanbanKey: 'k0_rebalanced' }],
    };

    // Invoke internal delta applier directly to test exact wire contract
    (store as unknown as { applyRoomDelta: (d: RoomDeltaFrame) => void }).applyRoomDelta(delta);

    const next = store.getState();
    expect(next.tasksById[leaf.id].sortKey).toBe('a0_rebalanced');
    expect(next.tasksById[leaf.id].kanbanSortKey).toBe('k0_rebalanced');
    expect(next.projectMeta.calcStartSlot).toBe(st.projectMeta.anchorStartSlot + 4);
    expect(next.projectMeta.calcEndSlot).toBe(st.projectMeta.anchorStartSlot + 80);
    expect(next.projectMeta.healthScore).toBe(67);
    expect(next.projectMeta.healthStatus).toBe('at_risk');
    expect(next.projectMeta.progressPct).toBe(42);
    expect(next.undoDepth).toBe(3);
    expect(next.redoDepth).toBe(1);
  });

  it('restores tasksById, depsById, depsList and milestones on rollbackOnline', () => {
    const store = createFreshStore();
    const internal = store as unknown as {
      recordOnlineRollback: (reqId: string) => void;
      rollbackOnline: (reqId: string) => void;
      patchState: (partial: Record<string, unknown>) => void;
    };

    const before = store.getState();
    const origTaskCount = Object.keys(before.tasksById).length;
    const origDepCount = before.depsList.length;
    const origMilestoneCount = before.milestones.length;
    const origFirstMilestoneName = before.milestones[0]?.name;

    internal.recordOnlineRollback('req_rb_1');

    // Simulate optimistic mutation touching tasks, deps, and milestones
    internal.patchState({
      tasksById: {},
      depsById: {},
      depsList: [],
      milestones: [],
    });
    expect(Object.keys(store.getState().tasksById).length).toBe(0);
    expect(store.getState().depsList.length).toBe(0);
    expect(store.getState().milestones.length).toBe(0);

    internal.rollbackOnline('req_rb_1');

    const after = store.getState();
    expect(Object.keys(after.tasksById).length).toBe(origTaskCount);
    expect(after.depsList.length).toBe(origDepCount);
    expect(Object.keys(after.depsById).length).toBe(origDepCount);
    expect(after.milestones.length).toBe(origMilestoneCount);
    expect(after.milestones[0]?.name).toBe(origFirstMilestoneName);
  });

  it('handles PHG_CLB_UNDO_EMPTY, PHG_CLB_REDO_EMPTY, PHG_CLB_UNDO_SUPERSEDED and PHG_PRJ_REV_CONFLICT NACKs cleanly', () => {
    const store = createFreshStore();
    const internal = store as unknown as {
      patchState: (partial: Record<string, unknown>) => void;
      handleOnlineNack: (
        reqId: string,
        code: string,
        message: string,
        details: Record<string, unknown>
      ) => void;
      loadOnlineProjectSnapshot: (id: string) => Promise<void>;
    };

    const reloadSpy = vi.fn().mockResolvedValue(undefined);
    internal.loadOnlineProjectSnapshot = reloadSpy;
    internal.patchState({ runtimeMode: 'online', undoDepth: 4, redoDepth: 2 });

    // 1. PHG_CLB_UNDO_EMPTY -> undoDepth=0 + info toast
    internal.handleOnlineNack('req_u1', 'PHG_CLB_UNDO_EMPTY', 'empty', {});
    expect(store.getState().undoDepth).toBe(0);
    expect(store.getState().toasts.at(-1)?.kind).toBe('info');

    // 2. PHG_CLB_REDO_EMPTY -> redoDepth=0 + info toast
    internal.handleOnlineNack('req_r1', 'PHG_CLB_REDO_EMPTY', 'empty', {});
    expect(store.getState().redoDepth).toBe(0);
    expect(store.getState().toasts.at(-1)?.kind).toBe('info');

    // 3. PHG_CLB_UNDO_SUPERSEDED -> updates depth from details & triggers resync
    internal.handleOnlineNack('req_s1', 'PHG_CLB_UNDO_SUPERSEDED', 'superseded', {
      undoDepth: 2,
      redoDepth: 1,
    });
    expect(store.getState().undoDepth).toBe(2);
    expect(store.getState().redoDepth).toBe(1);
    expect(reloadSpy).toHaveBeenCalledTimes(1);

    // 4. PHG_PRJ_REV_CONFLICT -> triggers resync
    internal.handleOnlineNack('req_c1', 'PHG_PRJ_REV_CONFLICT', 'conflict', {});
    expect(reloadSpy).toHaveBeenCalledTimes(2);
  });

  it('updates canWrite and projectMeta.status live on session.perm_updated and resets drawer/depths on project switch', () => {
    const store = createFreshStore();
    const internal = store as unknown as {
      wsClient: {
        callbacks: {
          onPermUpdated: (canWrite: boolean, myRole?: string, projectStatus?: 'planning' | 'active' | 'on_hold' | 'completed' | 'archived') => void;
        };
      };
      patchState: (partial: Record<string, unknown>) => void;
    };

    internal.patchState({ runtimeMode: 'online', undoDepth: 5, redoDepth: 3, taskDrawerOpen: true });

    // Archiving via WS perm update immediately locks canWrite & sets isProjectReadOnly
    internal.wsClient.callbacks.onPermUpdated(false, 'manager', 'archived');
    expect(store.getState().projectMeta.status).toBe('archived');
    expect(store.getState().isProjectReadOnly).toBe(true);
    expect(store.getState().canWrite).toBe(false);

    // Restoring to active immediately restores canWrite
    internal.wsClient.callbacks.onPermUpdated(true, 'manager', 'active');
    expect(store.getState().projectMeta.status).toBe('active');
    expect(store.getState().isProjectReadOnly).toBe(false);
    expect(store.getState().canWrite).toBe(true);

    // Switching projects resets taskDrawerOpen and online depths
    internal.patchState({ runtimeMode: 'sandbox', taskDrawerOpen: true });
    const otherProject = store
      .getState()
      .projectsList.find((p) => p.id !== store.getState().projectMeta.id);
    expect(otherProject).toBeDefined();
    if (otherProject) {
      void store.selectProject(otherProject.id);
      expect(store.getState().projectMeta.id).toBe(otherProject.id);
      expect(store.getState().taskDrawerOpen).toBe(false);
    }
  });
});
