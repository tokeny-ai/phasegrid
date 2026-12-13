// logic-gaps.js — find gaps in the dependency network of the draft (read-only).
//
// args:
//   longLagHalfDays (20) lags at or above this (working half-days, absolute) are reported
// returns: {
//   leaves,                           number of open leaf tasks checked
//   noPredecessor: [{id, wbs, title}],  open leaf tasks nothing leads into (besides the project start)
//   noSuccessor:   [{id, wbs, title}],  open leaf tasks that lead nowhere (besides the project finish)
//   longLags:      [{pred, succ, type, lag}],
//   summaryLinks:  number of links that touch a summary task
// }
// A link to or from a summary task counts for all of its leaves.

const a = args || {};
const longLag = typeof a.longLagHalfDays === "number" ? a.longLagHalfDays : 20;

// Collect every task (paged) with its parent chain via wbs codes.
const rows = [];
for (let offset = 0; ; offset += 200) {
  const page = pg.tasks({ offset: offset, limit: 200 });
  page.tasks.forEach(function (t) { rows.push(t); });
  if (!page.hasMore) break;
}
const byId = {};
const byWbs = {};
rows.forEach(function (t) { byId[t.id] = t; byWbs[t.wbs] = t; });
function ancestors(t) {
  const out = [];
  const parts = t.wbs.split(".");
  for (let i = parts.length - 1; i > 0; i--) {
    const p = byWbs[parts.slice(0, i).join(".")];
    if (p) out.push(p.id);
  }
  return out;
}

const hasIn = {};
const hasOut = {};
const longLags = [];
let summaryLinks = 0;
pg.deps().forEach(function (d) {
  hasOut[d.pred] = true;
  hasIn[d.succ] = true;
  if ((byId[d.pred] && byId[d.pred].sum) || (byId[d.succ] && byId[d.succ].sum)) summaryLinks++;
  if (Math.abs(d.lag) >= longLag) {
    longLags.push({ pred: byId[d.pred] ? byId[d.pred].title : d.pred, succ: byId[d.succ] ? byId[d.succ].title : d.succ, type: d.type, lag: d.lag });
  }
});

const open = rows.filter(function (t) { return !t.sum && t.st !== "done" && t.st !== "cancelled"; });
const noPred = [];
const noSucc = [];
open.forEach(function (t) {
  const chain = [t.id].concat(ancestors(t));
  const inbound = chain.some(function (id) { return hasIn[id]; });
  const outbound = chain.some(function (id) { return hasOut[id]; });
  if (!inbound) noPred.push({ id: t.id, wbs: t.wbs, title: t.title });
  if (!outbound) noSucc.push({ id: t.id, wbs: t.wbs, title: t.title });
});

return { leaves: open.length, noPredecessor: noPred, noSuccessor: noSucc, longLags: longLags, summaryLinks: summaryLinks };
