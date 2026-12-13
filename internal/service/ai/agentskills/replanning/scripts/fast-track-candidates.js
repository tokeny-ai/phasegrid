// fast-track-candidates.js — FS links between critical tasks that could overlap (read-only).
//
// args:
//   top (15) how many candidates to return, longest predecessor first
// returns: {
//   finish,
//   candidates: [{ depId, pred, succ, predDays, lag, maxOverlapHalfDays, suggestion }]
// }
// maxOverlapHalfDays is half the predecessor's duration: overlapping more than that is an aggressive
// lead (risk rule D7). Whether the successor really can start early is a judgement call: check the work.

const a = args || {};
const top = a.top || 15;
const crit = {};
for (let offset = 0; ; offset += 200) {
  const page = pg.tasks({ criticalOnly: true, offset: offset, limit: 200 });
  page.tasks.forEach(function (t) { crit[t.id] = t; });
  if (!page.hasMore) break;
}
const out = [];
pg.deps().forEach(function (d) {
  const p = crit[d.pred], s = crit[d.succ];
  if (!p || !s || d.type !== "FS" || p.sum || s.sum || p.st === "done") return;
  const maxOverlap = Math.floor(p.dur / 2);
  if (maxOverlap < 1 || d.lag < 0) return;
  out.push({
    depId: d.id,
    pred: p.title,
    succ: s.title,
    predDays: p.dur / 2,
    lag: d.lag,
    maxOverlapHalfDays: maxOverlap,
    suggestion: "FS " + (-maxOverlap) + " 或 SS +" + (p.dur - maxOverlap),
  });
});
out.sort(function (x, y) { return y.predDays - x.predDays; });
return { finish: pg.check().finish, candidates: out.slice(0, top) };
