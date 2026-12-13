// chain-tasks.js — link tasks in the given order: taskIds[0] → taskIds[1] → … (one dependency per pair).
//
// args:
//   taskIds      (required) at least two task ids, in execution order
//   type         ("FS")     FS | SS | FF | SF for every link
//   lagHalfDays  (0)        lag of every link, working half-days (negative = lead)
//   skipExisting (true)     leave pairs that are already linked (either direction) alone
// returns: the link result ({ applied, depIds, schedule }) and the skipped pairs

const a = args || {};
const ids = a.taskIds || [];
if (!Array.isArray(ids) || ids.length < 2) throw new Error("args.taskIds needs at least two task ids");
const type = a.type || "FS";
const lag = typeof a.lagHalfDays === "number" ? a.lagHalfDays : 0;

const linked = {};
if (a.skipExisting !== false) {
  pg.deps().forEach(function (d) {
    linked[d.pred + ">" + d.succ] = true;
    linked[d.succ + ">" + d.pred] = true;
  });
}
const links = [];
const skipped = [];
for (let i = 1; i < ids.length; i++) {
  const pred = ids[i - 1], succ = ids[i];
  if (linked[pred + ">" + succ]) {
    skipped.push({ pred: pred, succ: succ });
    continue;
  }
  links.push({ pred: pred, succ: succ, type: type, lagHalfDays: lag });
}
if (links.length === 0) return { applied: [], skipped: skipped };
const res = pg.link({ links: links });
res.skipped = skipped;
return res;
