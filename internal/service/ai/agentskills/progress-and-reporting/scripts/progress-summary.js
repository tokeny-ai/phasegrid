// progress-summary.js — progress per top-level phase of the draft, with overdue and late-start tasks (read-only).
//
// args:
//   top (15) how many overdue / late-start tasks to list
// returns: {
//   today, finish,
//   phases: [{ wbs, title, leaves, done, inProgress, blocked, pctByDuration }],
//   overdue:   [{ id, wbs, title, finish, st, pct, who, crit }],  planned finish before today, not done
//   lateStart: [{ id, wbs, title, start, who, crit }],            planned start before today, not started
// }
// pctByDuration weights each leaf's completion by its duration (cancelled leaves are left out).

const a = args || {};
const top = a.top || 15;
const ov = pg.overview();
const today = ov.today;
const rows = [];
for (let offset = 0; ; offset += 200) {
  const page = pg.tasks({ offset: offset, limit: 200 });
  page.tasks.forEach(function (t) { rows.push(t); });
  if (!page.hasMore) break;
}

const phases = {};
const order = [];
rows.forEach(function (t) {
  const root = t.wbs.split(".")[0];
  if (!phases[root]) {
    phases[root] = { wbs: root, title: t.title, leaves: 0, done: 0, inProgress: 0, blocked: 0, work: 0, earned: 0 };
    order.push(root);
  }
  if (t.sum || t.st === "cancelled") return;
  const p = phases[root];
  p.leaves++;
  if (t.st === "done") p.done++;
  if (t.st === "in_progress" || t.st === "in_review") p.inProgress++;
  if (t.st === "blocked") p.blocked++;
  const w = Math.max(t.dur, 1);
  p.work += w;
  p.earned += w * (t.st === "done" ? 100 : (t.pct || 0)) / 100;
});

const open = rows.filter(function (t) { return !t.sum && t.st !== "done" && t.st !== "cancelled"; });
const overdue = open.filter(function (t) { return t.finish < today; })
  .slice(0, top)
  .map(function (t) { return { id: t.id, wbs: t.wbs, title: t.title, finish: t.finish, st: t.st, pct: t.pct || 0, who: t.who || "", crit: !!t.crit }; });
const lateStart = open.filter(function (t) { return t.start < today && (t.st === "todo" || t.st === "backlog"); })
  .slice(0, top)
  .map(function (t) { return { id: t.id, wbs: t.wbs, title: t.title, start: t.start, who: t.who || "", crit: !!t.crit }; });

return {
  today: today,
  finish: ov.finish,
  phases: order.map(function (k) {
    const p = phases[k];
    return { wbs: p.wbs, title: p.title, leaves: p.leaves, done: p.done, inProgress: p.inProgress, blocked: p.blocked,
      pctByDuration: p.work ? Math.round(p.earned * 100 / p.work) : 0 };
  }),
  overdue: overdue,
  lateStart: lateStart,
};
