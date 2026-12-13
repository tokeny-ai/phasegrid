import { describe, expect, it } from 'vitest';
import { unpackProjectSnapshot } from './snapshotCodec';

const baseRow = (id: string) => [
  id, -1, -1, 1, 'V', 'V', 0, '任务', 1, 1, 0, 100, 4,
  null, 0, 4, 0, 4, 0, 0, 0, 0, 0, [],
];

describe('snapshot v10 task columns', () => {
  it('decodes trailing item type, actual slots, planned hours and collaborators', () => {
    const snap = unpackProjectSnapshot({
      project: { id: 'prj_1', anchorStartSlot: 1000 },
      dicts: {
        users: [
          { id: 'usr_a', name: '甲', avatarColor: '#000' },
          { id: 'usr_b', name: '乙', avatarColor: '#111' },
        ],
        itemTypeEnum: ['task', 'requirement', 'bug', 'subtask'],
      },
      tasks: {
        cols: [],
        rows: [
          baseRow('tsk_default'),
          [...baseRow('tsk_full'), 2, 3, 9, 125, [[1, 40]]],
          [...baseRow('tsk_partial'), 1, null, 6],
        ],
      },
    });
    const [plain, full, partial] = snap.tasks;
    expect(plain).toMatchObject({ itemType: 'task', collaborators: [] });
    expect(plain.actualStartSlot).toBeUndefined();
    expect(plain.plannedHoursOverrideTenths).toBeUndefined();

    expect(full).toMatchObject({
      itemType: 'bug',
      actualStartSlot: 1003,
      actualEndSlot: 1009,
      plannedHoursOverrideTenths: 125,
      collaborators: [{ userId: 'usr_b', allocationPct: 40 }],
    });

    expect(partial.itemType).toBe('requirement');
    expect(partial.actualStartSlot).toBeUndefined();
    expect(partial.actualEndSlot).toBe(1006);
    expect(partial.collaborators).toEqual([]);
    expect(snap.myRole).toBeUndefined();
  });

  it('extracts valid project-effective myRole from online snapshots', () => {
    const asCommenter = unpackProjectSnapshot({
      project: { id: 'prj_2', anchorStartSlot: 1000 },
      myRole: 'commenter',
      tasks: [],
    });
    expect(asCommenter.myRole).toBe('commenter');

    const asManager = unpackProjectSnapshot({
      project: { id: 'prj_3', anchorStartSlot: 1000 },
      myRole: 'MANAGER',
      tasks: [],
    });
    expect(asManager.myRole).toBe('manager');

    const invalid = unpackProjectSnapshot({
      project: { id: 'prj_4', anchorStartSlot: 1000 },
      myRole: 'unknown_role',
      tasks: [],
    });
    expect(invalid.myRole).toBeUndefined();
  });
});
