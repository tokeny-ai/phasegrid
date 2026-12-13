// assign-balanced.js — assign unassigned open leaf tasks among members, balancing their workload.
//
// args:
//   members  (required) member names or ids to assign to
//   parentId (optional) only tasks in this subtree
//   dryRun   (false)    return the plan without editing
// Critical tasks are assigned first; each task goes to the member with the least open work so far
// (existing assignments in the draft included).
// returns: { plan: [{ id, title, assignee, dur }], load: { member: workDays }, result? }

const a = args || {};
if (!Array.isArray(a.members) || a.members.length === 0) throw new Error("args.members is required");

const ov = pg.overview();
const byKey = {};
ov.members.forEach(function (m) { byKey[m.id] = m; byKey[m.name] = m; });
const members = a.members.map(function (k) {
  const m = byKey[k];
  if (!m) throw new Error("\"" + k + "\" is not a member of this workspace");
  return m;
});

const load = {};
members.forEach(function (m) { load[m.name] = 0; });
pg.workload().members.forEach(function (w) {
  if (load.hasOwnProperty(w.name)) load[w.name] = w.workDays;
});

const q = { leavesOnly: true, assignee: "none", limit: 200 };
if (a.parentId) q.parentId = a.parentId;
let todo = [];
for (let offset = 0; ; offset += 200) {
  q.offset = offset;
  const page = pg.tasks(q);
  todo = todo.concat(page.tasks.filter(function (t) { return t.st !== "done" && t.st !== "cancelled"; }));
  if (!page.hasMore) break;
}
todo.sort(function (x, y) {
  if (!!x.crit !== !!y.crit) return x.crit ? -1 : 1;
  return y.dur - x.dur;
});

const plan = todo.map(function (t) {
  let best = members[0].name;
  members.forEach(function (m) { if (load[m.name] < load[best]) best = m.name; });
  load[best] += t.dur / 2;
  return { id: t.id, title: t.title, assignee: best, dur: t.dur };
});
if (a.dryRun || plan.length === 0) return { plan: plan, load: load };
const result = pg.update({ updates: plan.map(function (p) { return { taskId: p.id, assignee: p.assignee }; }) });
return { plan: plan, load: load, result: result };
