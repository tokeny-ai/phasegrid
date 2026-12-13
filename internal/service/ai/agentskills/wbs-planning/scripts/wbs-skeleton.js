// wbs-skeleton.js — build a phase → task tree in one add call and chain it with FS dependencies.
//
// args:
//   phases     (required) [{ title, priority?, parallel?, tasks: [{ title, days | halfDays, assignee?, priority?, notes? }] }]
//                         days may be fractional in steps of 0.5; default 1 day
//   parentId   (optional) existing task to put the phases under
//   linkPhases (true)     link each phase to the next one (FS)
//   chainTasks (true)     inside a phase that is not parallel, link its tasks in order (FS)
// A parallel phase starts all its tasks together; the next phase then waits for the whole phase.
// returns: the add result ({ applied, refs, created, schedule })

const a = args || {};
if (!Array.isArray(a.phases) || a.phases.length === 0) throw new Error("args.phases is required");
const linkPhases = a.linkPhases !== false;
const chainTasks = a.chainTasks !== false;

function halfDays(t) {
  if (typeof t.halfDays === "number") return Math.max(0, Math.round(t.halfDays));
  if (typeof t.days === "number") return Math.max(0, Math.round(t.days * 2));
  return 2;
}

const tree = [];
const deps = [];
let prevExits = [];
a.phases.forEach(function (ph, i) {
  if (!ph || !ph.title) throw new Error("phase " + (i + 1) + " needs a title");
  const pref = "p" + (i + 1);
  const tasks = (ph.tasks || []).map(function (t, j) {
    if (!t || !t.title) throw new Error("task " + (j + 1) + " of phase \"" + ph.title + "\" needs a title");
    const node = { ref: pref + "t" + (j + 1), title: t.title, durationHalfDays: halfDays(t) };
    if (t.assignee) node.assignee = t.assignee;
    if (t.priority) node.priority = t.priority;
    if (t.notes) node.notes = t.notes;
    return node;
  });
  if (tasks.length === 0) throw new Error("phase \"" + ph.title + "\" has no tasks");
  const phase = { ref: pref, title: ph.title, children: tasks };
  if (ph.priority) phase.priority = ph.priority;
  tree.push(phase);

  const refs = tasks.map(function (t) { return t.ref; });
  const parallel = !!ph.parallel || !chainTasks;
  if (!parallel) {
    for (let k = 1; k < refs.length; k++) deps.push({ pred: refs[k - 1], succ: refs[k], type: "FS" });
  }
  const entries = parallel ? refs : [refs[0]];
  if (linkPhases) {
    prevExits.forEach(function (p) {
      entries.forEach(function (e) { deps.push({ pred: p, succ: e, type: "FS" }); });
    });
  }
  // A summary predecessor with FS waits for the whole phase, avoiding n×m leaf links.
  prevExits = parallel ? [pref] : [refs[refs.length - 1]];
});

const req = { tasks: tree, dependencies: deps };
if (a.parentId) req.parentId = a.parentId;
return pg.add(req);
