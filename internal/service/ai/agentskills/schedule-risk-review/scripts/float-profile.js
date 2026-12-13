// float-profile.js — distribution of total float over the open leaf tasks of the draft (read-only).
//
// args:
//   top (10) how many near-critical / highest-float tasks to list
// returns: {
//   openLeaves, critical,
//   buckets: { "0": n, "0.5-2d": n, "2.5-5d": n, "5.5-10d": n, ">10d": n },
//   nearCritical: [{id, wbs, title, tfDays, who}],   0 < float <= 2 days, smallest first
//   mostFloat:    [{id, wbs, title, tfDays}],        candidates to absorb delays or lend people
//   finish, health
// }

const a = args || {};
const top = a.top || 10;
const rows = [];
for (let offset = 0; ; offset += 200) {
  const page = pg.tasks({ leavesOnly: true, offset: offset, limit: 200 });
  page.tasks.forEach(function (t) {
    if (t.st !== "done" && t.st !== "cancelled") rows.push(t);
  });
  if (!page.hasMore) break;
}
const buckets = { "0": 0, "0.5-2d": 0, "2.5-5d": 0, "5.5-10d": 0, ">10d": 0 };
rows.forEach(function (t) {
  const d = t.tf / 2;
  if (t.tf <= 0) buckets["0"]++;
  else if (d <= 2) buckets["0.5-2d"]++;
  else if (d <= 5) buckets["2.5-5d"]++;
  else if (d <= 10) buckets["5.5-10d"]++;
  else buckets[">10d"]++;
});
const near = rows.filter(function (t) { return t.tf > 0 && t.tf <= 4; })
  .sort(function (x, y) { return x.tf - y.tf; })
  .slice(0, top)
  .map(function (t) { return { id: t.id, wbs: t.wbs, title: t.title, tfDays: t.tf / 2, who: t.who || "" }; });
const most = rows.slice().sort(function (x, y) { return y.tf - x.tf; })
  .slice(0, top)
  .map(function (t) { return { id: t.id, wbs: t.wbs, title: t.title, tfDays: t.tf / 2 }; });
const check = pg.check();
return {
  openLeaves: rows.length,
  critical: rows.filter(function (t) { return t.crit; }).length,
  buckets: buckets,
  nearCritical: near,
  mostFloat: most,
  finish: check.finish,
  health: check.health,
};
