// scale-durations.js — scale the durations of open leaf tasks by a factor (crash or pad a set of tasks).
//
// args:
//   factor       (required) e.g. 0.8 shortens by 20%, 1.2 pads by 20%
//   taskIds      (optional) the leaf tasks to scale
//   parentId     (optional) instead of taskIds: every open leaf in this subtree
//   criticalOnly (false)    with parentId (or neither): only critical leaves
//   minHalfDays  (1)        never go below this duration
//   dryRun       (false)    return the planned changes without editing
// Done and cancelled tasks and summary tasks are never changed.
// returns: { changes: [{id, title, from, to}], result? (the update result with the new schedule) }

const a = args || {};
const factor = Number(a.factor);
if (!(factor > 0) || factor > 5) throw new Error("args.factor must be a number between 0 and 5");
const minHalf = typeof a.minHalfDays === "number" ? a.minHalfDays : 1;

let rows = [];
if (Array.isArray(a.taskIds) && a.taskIds.length) {
  for (let i = 0; i < a.taskIds.length; i += 20) {
    pg.task({ taskIds: a.taskIds.slice(i, i + 20) }).tasks.forEach(function (t) { rows.push(t.row); });
  }
} else {
  const q = { leavesOnly: true, limit: 200 };
  if (a.parentId) q.parentId = a.parentId;
  if (a.criticalOnly) q.criticalOnly = true;
  for (let offset = 0; ; offset += 200) {
    q.offset = offset;
    const page = pg.tasks(q);
    rows = rows.concat(page.tasks);
    if (!page.hasMore) break;
  }
}

const changes = [];
rows.forEach(function (t) {
  if (t.sum || t.st === "done" || t.st === "cancelled") return;
  const to = Math.max(minHalf, Math.round(t.dur * factor));
  if (to !== t.dur) changes.push({ id: t.id, title: t.title, from: t.dur, to: to });
});
if (a.dryRun || changes.length === 0) return { changes: changes };
const result = pg.update({ updates: changes.map(function (c) { return { taskId: c.id, durationHalfDays: c.to }; }) });
return { changes: changes, result: result };
