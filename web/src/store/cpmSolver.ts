// Isomorphic Pure-Integer CPM Engine (2N Split-Node Graph + Chinese Calendar + WBS Rollup)
// and 8-Dimensional Deterministic Risk Radar (D03 §6.3-§6.6)

import { BitsetCalendar, getTodaySlot } from '../calendar/bitsetCalendar';
import type {
  DepType,
  DependencyEntity,
  HealthStatus,
  MilestoneEntity,
  RiskAuditReport,
  RiskFinding,
  TaskEntity,
  UserMember,
} from '../types/domain';

export interface CPMSolveError {
  code:
    | 'PHG_CPM_CYCLE_DETECTED'
    | 'PHG_CPM_SELF_DEPENDENCY'
    | 'PHG_CPM_SUMMARY_DEPENDENCY_UNSUPPORTED'
    | 'PHG_CPM_SUMMARY_FINISH_CONSTRAINT_FORBIDDEN'
    | 'PHG_CPM_NEGATIVE_EPOCH_UNDERFLOW'
    | 'PHG_CPM_HORIZON_OVERFLOW';
  reason: string;
  message: string;
  cyclePath?: string[];
}

export interface CPMSolveSuccess {
  tasks: TaskEntity[];
  deps: DependencyEntity[];
  milestones: MilestoneEntity[];
  calcStartSlot: number;
  calcEndSlot: number;
  progressPct: number;
  criticalTaskIds: string[];
}

function transferForwardRank(
  predStartRank: number,
  predFinishRank: number,
  succDur: number,
  depType: DepType,
  lag: number
): number {
  switch (depType) {
    case 'FS':
      return predFinishRank + lag;
    case 'SS':
      return predStartRank + lag;
    case 'FF':
      return predFinishRank + lag - succDur;
    case 'SF':
      return predStartRank + lag - succDur;
  }
}

function transferBackwardOutLF(
  succInLS: number,
  succOutLF: number,
  predDur: number,
  depType: DepType,
  lag: number
): number {
  switch (depType) {
    case 'FS':
      return succInLS - lag;
    case 'SS':
      return succInLS - lag + predDur;
    case 'FF':
      return succOutLF - lag;
    case 'SF':
      return succOutLF - lag + predDur;
  }
}

/**
 * Validates DAG (both explicit dependencies and implicit WBS parent-child containment via 2N split graph)
 * and solves ES/EF/LS/LF/TotalFloat/FreeFloat/CriticalPath + WBS Summary Rollup + Milestone predictions.
 */
export function validateAndSolveCPM(
  rawTasks: TaskEntity[],
  rawDeps: DependencyEntity[],
  rawMilestones: MilestoneEntity[],
  anchorStartSlot: number,
  cal: BitsetCalendar,
  evalSlot: number = getTodaySlot()
): { ok: true; result: CPMSolveSuccess } | { ok: false; error: CPMSolveError } {
  const n = rawTasks.length;
  const anchorNormSlot = cal.nextWorkingSlot(anchorStartSlot);
  const anchorRank = cal.prefixSum[anchorNormSlot];

  if (n === 0) {
    return {
      ok: true,
      result: {
        tasks: [],
        deps: [],
        milestones: rawMilestones.map((m) => ({ ...m })),
        calcStartSlot: anchorNormSlot,
        calcEndSlot: anchorNormSlot,
        progressPct: 0,
        criticalTaskIds: [],
      },
    };
  }

  const tasks = rawTasks.map((t) => ({ ...t }));
  const idToIdx = new Map<string, number>();
  for (let i = 0; i < n; i++) idToIdx.set(tasks[i].id, i);

  const childrenIdx: number[][] = Array.from({ length: n }, () => []);
  const parentIdx = new Int32Array(n).fill(-1);

  for (let i = 0; i < n; i++) {
    const pid = tasks[i].parentTaskId;
    if (pid && idToIdx.has(pid)) {
      const p = idToIdx.get(pid)!;
      if (p === i) {
        return {
          ok: false,
          error: {
            code: 'PHG_CPM_CYCLE_DETECTED',
            reason: 'IMPLICIT_WBS_ANCESTOR_CYCLE',
            message: '任务不能以自身作为父任务',
            cyclePath: [tasks[i].id, tasks[i].id],
          },
        };
      }
      parentIdx[i] = p;
      childrenIdx[p].push(i);
    }
  }

  // Detect WBS parent pointer cycle if any
  for (let i = 0; i < n; i++) {
    let cur = parentIdx[i];
    let hops = 0;
    while (cur !== -1) {
      if (cur === i || hops > n) {
        return {
          ok: false,
          error: {
            code: 'PHG_CPM_CYCLE_DETECTED',
            reason: 'IMPLICIT_WBS_ANCESTOR_CYCLE',
            message: 'WBS 父子层级存在嵌套环路',
            cyclePath: [tasks[i].id, tasks[cur === -1 ? i : cur].id, tasks[i].id],
          },
        };
      }
      cur = parentIdx[cur];
      hops++;
    }
  }

  // Recompute depth & summary flags
  const computeDepth = (idx: number): number => {
    let d = 1;
    let p = parentIdx[idx];
    while (p !== -1 && d < 10) {
      d++;
      p = parentIdx[p];
    }
    return d;
  };
  for (let i = 0; i < n; i++) {
    tasks[i].depth = computeDepth(i);
    tasks[i].isSummary = childrenIdx[i].length > 0;
  }

  // Determine cancelled propagation (summary with all children cancelled is effectively cancelled)
  const isCancelled = new Uint8Array(n);
  const byDepthDesc = Array.from({ length: n }, (_, i) => i).sort(
    (a, b) => tasks[b].depth - tasks[a].depth
  );
  for (const idx of byDepthDesc) {
    if (!tasks[idx].isSummary) {
      isCancelled[idx] = tasks[idx].status === 'cancelled' ? 1 : 0;
    } else {
      const kids = childrenIdx[idx];
      const allCanc = kids.length > 0 && kids.every((c) => isCancelled[c] === 1);
      isCancelled[idx] = allCanc || tasks[idx].status === 'cancelled' ? 1 : 0;
    }
  }

  // Validate dependency rules & build 2N split graph: In(i) = 2*i, Out(i) = 2*i + 1
  const vCount = 2 * n;
  const adj: number[][] = Array.from({ length: vCount }, () => []);
  const revAdj: number[][] = Array.from({ length: vCount }, () => []);
  const inDeg = new Int32Array(vCount);
  const outDeg = new Int32Array(vCount);

  const addGraphEdge = (u: number, v: number) => {
    adj[u].push(v);
    revAdj[v].push(u);
    inDeg[v]++;
    outDeg[u]++;
  };

  for (let i = 0; i < n; i++) {
    if (!tasks[i].isSummary) {
      addGraphEdge(2 * i, 2 * i + 1);
    } else {
      for (const c of childrenIdx[i]) {
        addGraphEdge(2 * i, 2 * c);
        addGraphEdge(2 * c + 1, 2 * i + 1);
      }
    }
  }

  interface InternalDep {
    depIdx: number;
    predIdx: number;
    succIdx: number;
    depType: DepType;
    lag: number;
  }
  const outDeps: InternalDep[][] = Array.from({ length: n }, () => []);
  const validDeps: DependencyEntity[] = [];

  for (let dIdx = 0; dIdx < rawDeps.length; dIdx++) {
    const dep = rawDeps[dIdx];
    const u = idToIdx.get(dep.predTaskId);
    const v = idToIdx.get(dep.succTaskId);
    if (u === undefined || v === undefined) continue;
    if (u === v) {
      return {
        ok: false,
        error: {
          code: 'PHG_CPM_SELF_DEPENDENCY',
          reason: 'SELF_DEPENDENCY',
          message: '任务不可依赖自身',
          cyclePath: [dep.predTaskId, dep.succTaskId],
        },
      };
    }
    if (tasks[u].isSummary && (dep.depType === 'SS' || dep.depType === 'SF')) {
      return {
        ok: false,
        error: {
          code: 'PHG_CPM_SUMMARY_DEPENDENCY_UNSUPPORTED',
          reason: 'SS_SF_FROM_SUMMARY_DISALLOWED',
          message: '汇总父任务作为前置时仅允许 FS 或 FF 依赖',
        },
      };
    }
    if (tasks[v].isSummary && (dep.depType === 'FF' || dep.depType === 'SF')) {
      return {
        ok: false,
        error: {
          code: 'PHG_CPM_SUMMARY_FINISH_CONSTRAINT_FORBIDDEN',
          reason: 'FF_SF_TO_SUMMARY_DISALLOWED',
          message: '汇总父任务作为后续时不支持 FF 或 SF 完工约束',
        },
      };
    }

    addGraphEdge(2 * u + 1, 2 * v);
    const cloned = { ...dep, isCriticalEdge: false };
    const cleanIdx = validDeps.length;
    validDeps.push(cloned);
    outDeps[u].push({
      depIdx: cleanIdx,
      predIdx: u,
      succIdx: v,
      depType: dep.depType,
      lag: dep.lagHalfDays | 0,
    });
  }

  // Kahn topological sort on 2N split graph
  const queue = new Int32Array(vCount);
  let qHead = 0;
  let qTail = 0;
  const remIn = new Int32Array(inDeg);
  for (let v = 0; v < vCount; v++) {
    if (remIn[v] === 0) queue[qTail++] = v;
  }

  const topo = new Int32Array(vCount);
  let topoLen = 0;
  while (qHead < qTail) {
    const u = queue[qHead++];
    topo[topoLen++] = u;
    for (const nxt of adj[u]) {
      remIn[nxt]--;
      if (remIn[nxt] === 0) queue[qTail++] = nxt;
    }
  }

  if (topoLen < vCount) {
    // Strip sink trees (outDeg == 0) in reverse to isolate pure cycle core (D03 SEC-CPM-04)
    const alive = new Uint8Array(vCount);
    for (let v = 0; v < vCount; v++) {
      if (remIn[v] > 0) alive[v] = 1;
    }
    const remOut = new Int32Array(vCount);
    for (let u = 0; u < vCount; u++) {
      if (!alive[u]) continue;
      for (const nxt of adj[u]) {
        if (alive[nxt]) remOut[u]++;
      }
    }
    let sinkHead = 0;
    let sinkTail = 0;
    const sinkQ = new Int32Array(vCount);
    for (let v = 0; v < vCount; v++) {
      if (alive[v] && remOut[v] === 0) sinkQ[sinkTail++] = v;
    }
    while (sinkHead < sinkTail) {
      const w = sinkQ[sinkHead++];
      alive[w] = 0;
      for (const prev of revAdj[w]) {
        if (alive[prev]) {
          remOut[prev]--;
          if (remOut[prev] === 0) sinkQ[sinkTail++] = prev;
        }
      }
    }

    // Extract shortest cycle via BFS from first core vertex
    let startV = -1;
    for (let v = 0; v < vCount; v++) {
      if (alive[v]) {
        startV = v;
        break;
      }
    }
    const cycleTaskIds: string[] = [];
    let involvesSummary = false;
    if (startV !== -1) {
      const parentV = new Int32Array(vCount).fill(-1);
      const bfs = [startV];
      let foundBackFrom = -1;
      for (let bi = 0; bi < bfs.length && foundBackFrom === -1; bi++) {
        const cur = bfs[bi];
        for (const nxt of adj[cur]) {
          if (!alive[nxt]) continue;
          if (nxt === startV) {
            foundBackFrom = cur;
            break;
          }
          if (parentV[nxt] === -1) {
            parentV[nxt] = cur;
            bfs.push(nxt);
          }
        }
      }
      if (foundBackFrom !== -1) {
        const vPath: number[] = [startV];
        let p = foundBackFrom;
        while (p !== -1 && p !== startV) {
          vPath.push(p);
          p = parentV[p];
        }
        vPath.push(startV);
        vPath.reverse();
        for (const vx of vPath) {
          const tId = tasks[vx >> 1].id;
          if (tasks[vx >> 1].isSummary) involvesSummary = true;
          if (cycleTaskIds.length === 0 || cycleTaskIds[cycleTaskIds.length - 1] !== tId) {
            cycleTaskIds.push(tId);
          }
        }
        if (cycleTaskIds.length > 0 && cycleTaskIds[0] !== cycleTaskIds[cycleTaskIds.length - 1]) {
          cycleTaskIds.push(cycleTaskIds[0]);
        }
      }
    }

    return {
      ok: false,
      error: {
        code: 'PHG_CPM_CYCLE_DETECTED',
        reason: involvesSummary ? 'IMPLICIT_WBS_ANCESTOR_CYCLE' : 'EXPLICIT_DEPENDENCY_CYCLE',
        message: involvesSummary
          ? '检测到包含 WBS 父子层级包络的隐式循环依赖'
          : '检测到任务循环依赖环路',
        cyclePath: cycleTaskIds.length > 0 ? cycleTaskIds : [tasks[0].id],
      },
    };
  }

  // Forward pass in Working-Rank space
  const esRank = new Int32Array(n).fill(anchorRank);
  const efRank = new Int32Array(n).fill(anchorRank);
  const effDur = new Int32Array(n);
  const esSlot = new Int32Array(n).fill(anchorNormSlot);
  const efSlot = new Int32Array(n).fill(anchorNormSlot);
  const finishAnchored = new Uint8Array(n);

  for (let i = 0; i < n; i++) {
    if (!tasks[i].isSummary && !isCancelled[i]) {
      effDur[i] = Math.max(0, tasks[i].durationHalfDays | 0);
      if (tasks[i].constraintStartSlot >= 0) {
        const cs = cal.nextWorkingSlot(tasks[i].constraintStartSlot);
        const r = cal.prefixSum[cs];
        if (r > esRank[i]) esRank[i] = r;
      }
    }
  }

  for (let k = 0; k < topoLen; k++) {
    const v = topo[k];
    const tIdx = v >> 1;
    if (isCancelled[tIdx]) continue;
    const isOut = (v & 1) === 1;

    if (!isOut) {
      for (const cIdx of childrenIdx[tIdx]) {
        if (isCancelled[cIdx]) continue;
        if (esRank[tIdx] > esRank[cIdx]) {
          esRank[cIdx] = esRank[tIdx];
          finishAnchored[cIdx] = finishAnchored[tIdx];
        } else if (esRank[tIdx] === esRank[cIdx] && !finishAnchored[tIdx]) {
          finishAnchored[cIdx] = 0;
        }
      }
    } else {
      if (!tasks[tIdx].isSummary) {
        if (esRank[tIdx] < 0) {
          return {
            ok: false,
            error: {
              code: 'PHG_CPM_NEGATIVE_EPOCH_UNDERFLOW',
              reason: 'SCHEDULE_PRECEDES_2020_01_01',
              message: '排期早于 2020-01-01 纪元下界',
            },
          };
        }
        efRank[tIdx] = esRank[tIdx] + effDur[tIdx];
        if (efRank[tIdx] > cal.totalWork) {
          return {
            ok: false,
            error: {
              code: 'PHG_CPM_HORIZON_OVERFLOW',
              reason: 'SCHEDULE_EXCEEDS_2049_12_31',
              message: '排期超出 2049-12-31 日历上界',
            },
          };
        }
        if (effDur[tIdx] > 0) {
          esSlot[tIdx] = cal.workToSlot[esRank[tIdx]];
          efSlot[tIdx] = cal.finishSlotFromStartRank(esRank[tIdx], effDur[tIdx]);
        } else {
          const zs = cal.zeroDurSlotFromRank(esRank[tIdx], finishAnchored[tIdx] === 1);
          esSlot[tIdx] = zs;
          efSlot[tIdx] = zs;
        }
      } else {
        let minS = Number.MAX_SAFE_INTEGER;
        let maxE = anchorNormSlot;
        for (const cIdx of childrenIdx[tIdx]) {
          if (isCancelled[cIdx]) continue;
          if (esSlot[cIdx] < minS) minS = esSlot[cIdx];
          if (efSlot[cIdx] > maxE) maxE = efSlot[cIdx];
        }
        if (minS === Number.MAX_SAFE_INTEGER) minS = anchorNormSlot;
        if (maxE < minS) maxE = minS;
        esSlot[tIdx] = minS;
        efSlot[tIdx] = maxE;
        esRank[tIdx] = cal.prefixSum[minS];
        efRank[tIdx] = cal.prefixSum[maxE];
        effDur[tIdx] = efRank[tIdx] - esRank[tIdx];
      }

      const predTightFinish =
        efRank[tIdx] > 0 && efSlot[tIdx] === cal.workToSlot[efRank[tIdx] - 1] + 1;

      for (const edge of outDeps[tIdx]) {
        const succ = edge.succIdx;
        if (isCancelled[succ]) continue;
        const reqStartRank = transferForwardRank(
          esRank[tIdx],
          efRank[tIdx],
          effDur[succ],
          edge.depType,
          edge.lag
        );
        if (reqStartRank < 0) {
          return {
            ok: false,
            error: {
              code: 'PHG_CPM_NEGATIVE_EPOCH_UNDERFLOW',
              reason: 'SCHEDULE_PRECEDES_2020_01_01',
              message: '负提前量导致排期下溢早于纪元起点',
            },
          };
        }
        const edgeTight =
          (edge.depType === 'FS' || edge.depType === 'FF') &&
          edge.lag === 0 &&
          predTightFinish;
        if (reqStartRank > esRank[succ]) {
          esRank[succ] = reqStartRank;
          finishAnchored[succ] = edgeTight ? 1 : 0;
        } else if (reqStartRank === esRank[succ] && !edgeTight) {
          finishAnchored[succ] = 0;
        }
      }
    }
  }

  let projFinishRank = anchorRank;
  for (let i = 0; i < n; i++) {
    if (!isCancelled[i] && efRank[i] > projFinishRank) {
      projFinishRank = efRank[i];
    }
  }

  // Backward pass with dual ports inLS / outLF
  const inLS = new Int32Array(n).fill(projFinishRank);
  const outLF = new Int32Array(n).fill(projFinishRank);

  for (let k = topoLen - 1; k >= 0; k--) {
    const v = topo[k];
    const tIdx = v >> 1;
    if (isCancelled[tIdx]) continue;
    const isOut = (v & 1) === 1;

    if (isOut) {
      for (const edge of outDeps[tIdx]) {
        const succ = edge.succIdx;
        if (isCancelled[succ]) continue;
        const boundLF = transferBackwardOutLF(
          inLS[succ],
          outLF[succ],
          effDur[tIdx],
          edge.depType,
          edge.lag
        );
        if (boundLF < outLF[tIdx]) outLF[tIdx] = boundLF;
      }
      if (tasks[tIdx].isSummary) {
        for (const cIdx of childrenIdx[tIdx]) {
          if (!isCancelled[cIdx] && outLF[tIdx] < outLF[cIdx]) {
            outLF[cIdx] = outLF[tIdx];
          }
        }
      }
    } else {
      if (!tasks[tIdx].isSummary) {
        inLS[tIdx] = outLF[tIdx] - effDur[tIdx];
      } else {
        for (const cIdx of childrenIdx[tIdx]) {
          if (!isCancelled[cIdx] && inLS[cIdx] < inLS[tIdx]) {
            inLS[tIdx] = inLS[cIdx];
          }
        }
      }
    }
  }

  // Ancestor early finish cap for FreeFloat
  const ancFinishCap = new Int32Array(n).fill(projFinishRank);
  const byDepthAsc = Array.from({ length: n }, (_, i) => i).sort(
    (a, b) => tasks[a].depth - tasks[b].depth
  );
  for (const idx of byDepthAsc) {
    if (isCancelled[idx]) continue;
    if (parentIdx[idx] !== -1 && ancFinishCap[parentIdx[idx]] < ancFinishCap[idx]) {
      ancFinishCap[idx] = ancFinishCap[parentIdx[idx]];
    }
    if (tasks[idx].isSummary) {
      for (const edge of outDeps[idx]) {
        const succ = edge.succIdx;
        if (isCancelled[succ]) continue;
        const cap =
          edge.depType === 'FF'
            ? efRank[succ] - edge.lag
            : esRank[succ] - edge.lag;
        if (cap < ancFinishCap[idx]) ancFinishCap[idx] = cap;
      }
    }
  }

  // Assemble leaf results
  for (let i = 0; i < n; i++) {
    const t = tasks[i];
    if (isCancelled[i]) {
      t.totalFloatHalfDays = 0;
      t.freeFloatHalfDays = 0;
      t.isCritical = false;
      continue;
    }
    if (!t.isSummary) {
      t.startSlot = esSlot[i];
      t.endSlot = efSlot[i];
      const lsR = Math.max(0, Math.min(cal.totalWork - 1, inLS[i]));
      t.lsSlot =
        effDur[i] > 0
          ? cal.workToSlot[lsR]
          : cal.zeroDurSlotFromRank(inLS[i], finishAnchored[i] === 1 || inLS[i] === cal.totalWork);
      t.lfSlot =
        effDur[i] > 0
          ? cal.finishSlotFromStartRank(lsR, effDur[i])
          : t.lsSlot;
      t.totalFloatHalfDays = Math.max(0, inLS[i] - esRank[i]);

      let ff = ancFinishCap[i] - efRank[i];
      for (const edge of outDeps[i]) {
        const succ = edge.succIdx;
        if (isCancelled[succ]) continue;
        let slack = 0;
        switch (edge.depType) {
          case 'FS':
            slack = esRank[succ] - efRank[i] - edge.lag;
            break;
          case 'SS':
            slack = esRank[succ] - esRank[i] - edge.lag;
            break;
          case 'FF':
            slack = efRank[succ] - efRank[i] - edge.lag;
            break;
          case 'SF':
            slack = efRank[succ] - esRank[i] - edge.lag;
            break;
        }
        if (slack < ff) ff = slack;
      }
      t.freeFloatHalfDays = Math.max(0, Math.min(t.totalFloatHalfDays, ff));
      t.isCritical = t.totalFloatHalfDays === 0;
    }
  }

  // Bottom-up summary rollup (D02 §6.2 & D03 §6.3.2)
  for (const idx of byDepthDesc) {
    const t = tasks[idx];
    if (!t.isSummary) continue;
    t.constraintStartSlot = -1;
    t.assigneeId = '';
    const activeKids = childrenIdx[idx].filter((c) => !isCancelled[c]);
    if (activeKids.length === 0) {
      t.startSlot = esSlot[idx];
      t.endSlot = efSlot[idx];
      t.lsSlot = esSlot[idx];
      t.lfSlot = efSlot[idx];
      t.durationHalfDays = 0;
      t.totalFloatHalfDays = 0;
      t.freeFloatHalfDays = 0;
      t.isCritical = false;
      t.status = 'cancelled';
      continue;
    }

    let minS = Number.MAX_SAFE_INTEGER;
    let maxE = 0;
    let minLS = Number.MAX_SAFE_INTEGER;
    let maxLF = 0;
    let minTF = Number.MAX_SAFE_INTEGER;
    let minFF = Number.MAX_SAFE_INTEGER;
    let weightedDone = 0;
    let totalWeight = 0;
    let anyBlocked = false;
    let anyInProg = false;
    let allDone = true;

    for (const cIdx of activeKids) {
      const kt = tasks[cIdx];
      if (kt.startSlot < minS) minS = kt.startSlot;
      if (kt.endSlot > maxE) maxE = kt.endSlot;
      if (kt.lsSlot < minLS) minLS = kt.lsSlot;
      if (kt.lfSlot > maxLF) maxLF = kt.lfSlot;
      if (kt.totalFloatHalfDays < minTF) minTF = kt.totalFloatHalfDays;
      if (kt.freeFloatHalfDays < minFF) minFF = kt.freeFloatHalfDays;

      const w = Math.max(1, kt.durationHalfDays);
      weightedDone += w * kt.progressPct;
      totalWeight += w;

      if (kt.status === 'blocked') anyBlocked = true;
      if (kt.status === 'in_progress' || kt.status === 'in_review' || kt.progressPct > 0) {
        anyInProg = true;
      }
      if (kt.status !== 'done') allDone = false;
    }

    t.startSlot = minS;
    t.endSlot = maxE;
    t.lsSlot = minLS;
    t.lfSlot = maxLF;
    t.durationHalfDays = cal.workingSlotsBetween(minS, maxE);
    t.totalFloatHalfDays = minTF === Number.MAX_SAFE_INTEGER ? 0 : minTF;
    t.freeFloatHalfDays = minFF === Number.MAX_SAFE_INTEGER ? 0 : minFF;
    t.isCritical = t.totalFloatHalfDays === 0;
    t.progressPct = totalWeight > 0 ? Math.round(weightedDone / totalWeight) : 0;
    t.status = allDone
      ? 'done'
      : anyBlocked
      ? 'blocked'
      : anyInProg
      ? 'in_progress'
      : 'todo';
  }

  // Mark critical edges
  for (let u = 0; u < n; u++) {
    for (const edge of outDeps[u]) {
      const v = edge.succIdx;
      if (!isCancelled[u] && !isCancelled[v] && tasks[u].isCritical && tasks[v].isCritical) {
        let tight = false;
        switch (edge.depType) {
          case 'FS':
            tight = esRank[v] === efRank[u] + edge.lag;
            break;
          case 'SS':
            tight = esRank[v] === esRank[u] + edge.lag;
            break;
          case 'FF':
            tight = efRank[v] === efRank[u] + edge.lag;
            break;
          case 'SF':
            tight = efRank[v] === esRank[u] + edge.lag;
            break;
        }
        validDeps[edge.depIdx].isCriticalEdge = tight;
      }
    }
  }

  // Project bounds & overall weighted progress across active leaf tasks
  let calcStart = Number.MAX_SAFE_INTEGER;
  let calcEnd = anchorNormSlot;
  let leafWeightedDone = 0;
  let leafTotalWeight = 0;
  const criticalTaskIds: string[] = [];

  for (let i = 0; i < n; i++) {
    const t = tasks[i];
    if (isCancelled[i]) continue;
    if (t.isCritical) criticalTaskIds.push(t.id);
    if (!t.isSummary) {
      if (t.startSlot < calcStart) calcStart = t.startSlot;
      if (t.endSlot > calcEnd) calcEnd = t.endSlot;
      const w = Math.max(1, t.durationHalfDays);
      leafWeightedDone += w * t.progressPct;
      leafTotalWeight += w;
    }
  }
  if (calcStart === Number.MAX_SAFE_INTEGER) calcStart = anchorNormSlot;

  // Update milestones predictedSlot & status (preserving explicit human sign-off 'achieved' like backend RecomputeMilestones)
  const milestones = rawMilestones.map((m) => {
    const linked = tasks.filter(
      (t) => !t.isSummary && t.status !== 'cancelled' && t.milestoneId === m.id
    );
    const maxEnd =
      linked.length > 0 ? Math.max(...linked.map((t) => t.endSlot)) : m.targetSlot;
    const avgPct =
      linked.length > 0
        ? Math.round(linked.reduce((acc, t) => acc + t.progressPct, 0) / linked.length)
        : m.completionPct ?? 0;
    if (m.status === 'achieved') {
      return {
        ...m,
        predictedSlot: maxEnd,
        completionPct: avgPct,
        status: 'achieved' as const,
      };
    }
    let status: MilestoneEntity['status'] = 'upcoming';
    if (evalSlot > 0 && evalSlot > m.targetSlot) status = 'overdue';
    else if (maxEnd > m.targetSlot) status = 'at_risk';
    return {
      ...m,
      predictedSlot: maxEnd,
      completionPct: avgPct,
      status,
    };
  });

  return {
    ok: true,
    result: {
      tasks,
      deps: validDeps,
      milestones,
      calcStartSlot: calcStart,
      calcEndSlot: calcEnd,
      progressPct: leafTotalWeight > 0 ? Math.round(leafWeightedDone / leafTotalWeight) : 0,
      criticalTaskIds,
    },
  };
}

/**
 * 8-Dimensional Deterministic Schedule Risk Radar (D03 §6.6)
 */
export function auditProjectRisks(
  tasks: TaskEntity[],
  deps: DependencyEntity[],
  milestones: MilestoneEntity[],
  cal: BitsetCalendar,
  evalSlot: number,
  users: UserMember[] = []
): RiskAuditReport {
  const activeLeaves = tasks.filter((t) => !t.isSummary && t.status !== 'cancelled');
  const openLeaves = activeLeaves.filter((t) => t.status !== 'done');
  const findings: RiskFinding[] = [];
  let totalDeduct = 0;
  let hardRedOverride = false;

  const minSlot = activeLeaves.length > 0 ? Math.min(...activeLeaves.map((t) => t.startSlot)) : evalSlot;
  const maxSlot = activeLeaves.length > 0 ? Math.max(...activeLeaves.map((t) => t.endSlot)) : evalSlot;
  const projectWorkHalfDays = Math.max(2, cal.workingSlotsBetween(minSlot, maxSlot));

  const outDegMap = new Map<string, number>();
  const inDegMap = new Map<string, number>();
  const taskMap = new Map(tasks.map((t) => [t.id, t]));
  for (const d of deps) {
    outDegMap.set(d.predTaskId, (outDegMap.get(d.predTaskId) ?? 0) + 1);
    inDegMap.set(d.succTaskId, (inDegMap.get(d.succTaskId) ?? 0) + 1);
  }

  // D1: RISK_CRITICAL_BOTTLENECK
  const d1Hits = openLeaves.filter((t) => {
    if (!t.isCritical) return false;
    const od = outDegMap.get(t.id) ?? 0;
    return od >= 3 || t.durationHalfDays > Math.max(10, 0.2 * projectWorkHalfDays);
  });
  if (d1Hits.length > 0) {
    const isCritSev = d1Hits.some(
      (t) =>
        (outDegMap.get(t.id) ?? 0) >= 5 || t.durationHalfDays > 0.35 * projectWorkHalfDays
    );
    const pts = Math.min(16, d1Hits.length * 8);
    totalDeduct += pts;
    findings.push({
      ruleCode: 'RISK_CRITICAL_BOTTLENECK',
      dimension: 'D1 · 关键路径咽喉瓶颈',
      title: `发现 ${d1Hits.length} 个关键路径高扇出或长工期咽喉任务`,
      severity: isCritSev ? 'critical' : 'high',
      deductedPoints: pts,
      summary: `任务「${d1Hits[0].title}」位于零浮动关键路径且直接制约多项下游工作包，一旦延期将 1:1 推迟项目终验。`,
      remediation: '建议将超过 5 天的关键路径任务拆分为可并行交付的阶段子包（SS+2 半天），降低单点阻塞半径。',
      affectedIds: d1Hits.map((t) => t.id),
    });
  }

  // D2: RISK_MILESTONE_INVERSION
  const d2Hits = milestones.filter(
    (m) => m.status !== 'achieved' && (m.predictedSlot > m.targetSlot || evalSlot > m.targetSlot)
  );
  if (d2Hits.length > 0) {
    const isCritSev = d2Hits.some(
      (m) => evalSlot > m.targetSlot || m.predictedSlot - m.targetSlot >= 6
    );
    if (isCritSev) hardRedOverride = true;
    const pts = Math.min(30, d2Hits.length * 15);
    totalDeduct += pts;
    findings.push({
      ruleCode: 'RISK_MILESTONE_INVERSION',
      dimension: 'D2 · 里程碑排期倒挂',
      title: `${d2Hits.length} 个关键里程碑预测完工晚于目标节点`,
      severity: isCritSev ? 'critical' : 'high',
      deductedPoints: pts,
      summary: `里程碑「${d2Hits[0].name}」当前 CPM 预测达成槽位晚于目标日期 ${((d2Hits[0].predictedSlot - d2Hits[0].targetSlot) / 2).toFixed(1)} 天。`,
      remediation: '请检查该里程碑前置关键任务链，压缩验证缓冲或与干系人重新对齐里程碑目标基线。',
      affectedIds: d2Hits.map((m) => m.id),
    });
  }

  // D3: RISK_DANGLING_LOGIC
  if (activeLeaves.length >= 5) {
    const dangling = activeLeaves.filter((t, idx) => {
      const noPred = idx > 0 && (inDegMap.get(t.id) ?? 0) === 0 && t.constraintStartSlot === -1;
      const noSucc =
        t.endSlot < maxSlot && (outDegMap.get(t.id) ?? 0) === 0 && !t.milestoneId;
      return noPred || noSucc;
    });
    if (dangling.length > 0) {
      const ratio = dangling.length / activeLeaves.length;
      const pts = Math.min(12, Math.max(4, Math.ceil(dangling.length / 2) * 4));
      totalDeduct += pts;
      findings.push({
        ruleCode: 'RISK_DANGLING_LOGIC',
        dimension: 'D3 · 拓扑断头悬空检查',
        title: `${dangling.length} 项叶任务缺失前置或收尾里程碑约束`,
        severity: ratio > 0.2 ? 'medium' : 'low',
        deductedPoints: pts,
        summary: `「${dangling[0].title}」等任务未闭合前后驱依赖或里程碑归属，可能导致总浮动时间 TotalFloat 虚高失真。`,
        remediation: '在甘特图拖拽任务右侧连接圆点补齐 FS 收尾依赖，或关联至对应阶段里程碑。',
        affectedIds: dangling.map((t) => t.id),
      });
    }
  }

  // D4: RISK_ASSIGNEE_COLLISION
  const userNameMap = new Map(users.map((u) => [u.id, u.name]));
  const overloadedUsers: string[] = [];
  const collisionTaskSet = new Set<string>();
  let highCollision = false;
  const byAssignee = new Map<string, TaskEntity[]>();
  for (const t of openLeaves) {
    if (!t.assigneeId) continue;
    const arr = byAssignee.get(t.assigneeId) ?? [];
    arr.push(t);
    byAssignee.set(t.assigneeId, arr);
  }
  for (const [uid, list] of byAssignee.entries()) {
    if (list.length < 2) continue;
    let consecutiveOver = 0;
    let maxConsec = 0;
    const uMin = Math.max(minSlot, Math.min(...list.map((t) => t.startSlot)));
    const uMax = Math.max(...list.map((t) => t.endSlot));
    for (let s = uMin; s < uMax; s++) {
      if (!cal.isWorkingSlot(s)) continue;
      const activeHere = list.filter((t) => t.startSlot <= s && s < t.endSlot);
      const load = activeHere.reduce((acc, t) => acc + (t.allocationPct || 100), 0);
      if (load > 100) {
        consecutiveOver++;
        if (consecutiveOver > maxConsec) maxConsec = consecutiveOver;
        if (load >= 200 || activeHere.some((t) => t.isCritical)) highCollision = true;
        activeHere.forEach((t) => collisionTaskSet.add(t.id));
      } else {
        consecutiveOver = 0;
      }
    }
    if (maxConsec >= 2) overloadedUsers.push(uid);
  }
  if (overloadedUsers.length > 0) {
    const pts = Math.min(20, overloadedUsers.length * 8);
    totalDeduct += pts;
    const names = overloadedUsers.map((id) => userNameMap.get(id) || id).join('、');
    findings.push({
      ruleCode: 'RISK_ASSIGNEE_COLLISION',
      dimension: 'D4 · 负责人并行撞期预警',
      title: `${overloadedUsers.length} 名成员（${names}）存在同时段多任务超载撞期`,
      severity: highCollision ? 'high' : 'medium',
      deductedPoints: pts,
      summary: `${names} 在同一工作半天区间内并行承担 ≥2 项研发/交付任务（峰值负载 ≥200%），存在交付质量与延期隐患。`,
      remediation: '切至「4. 敏捷看板」展开顶部负载热力条定位红色撞期格，将具备正浮动时间的非关键任务错峰平移。',
      affectedIds: Array.from(collisionTaskSet),
    });
  }

  // D5: RISK_OVERDUE_STALLED
  const d5Hits = openLeaves.filter((t) => {
    if (t.status === 'blocked') return true;
    if (t.endSlot <= evalSlot) return true;
    if (t.startSlot < evalSlot && t.endSlot > t.startSlot) {
      const elapsed = cal.workingSlotsBetween(t.startSlot, evalSlot);
      const ratio = elapsed / Math.max(1, t.durationHalfDays);
      if (ratio - t.progressPct / 100 >= 0.35) return true;
    }
    return false;
  });
  if (d5Hits.length > 0) {
    const hitCrit = d5Hits.some((t) => t.isCritical);
    if (hitCrit) hardRedOverride = true;
    const pts = Math.min(25, d5Hits.length * 10);
    totalDeduct += pts;
    findings.push({
      ruleCode: 'RISK_OVERDUE_STALLED',
      dimension: 'D5 · 逾期与受阻停滞审计',
      title: `${d5Hits.length} 项任务处于受阻挂起或进度实质滞后`,
      severity: hitCrit ? 'critical' : 'high',
      deductedPoints: pts,
      summary: `包含「${d5Hits[0].title}」在内的任务已触发受阻状态或实际完成率落后计划时间线超 35%。`,
      remediation: '优先解除关键路径受阻任务的外部依赖卡点，必要时升级干系人协调并更新最新预计完成工期。',
      affectedIds: d5Hits.map((t) => t.id),
    });
  }

  // D6: RISK_NEAR_CRITICAL_DENSITY
  if (openLeaves.length >= 4) {
    const nearCrit = openLeaves.filter(
      (t) => t.totalFloatHalfDays > 0 && t.totalFloatHalfDays <= 4
    );
    const density = nearCrit.length / openLeaves.length;
    if (density > 0.25) {
      totalDeduct += 8;
      findings.push({
        ruleCode: 'RISK_NEAR_CRITICAL_DENSITY',
        dimension: 'D6 · 次关键路径脆弱度',
        title: `次关键任务（缓冲 ≤2 天）占比达 ${Math.round(density * 100)}%`,
        severity: density > 0.4 ? 'high' : 'medium',
        deductedPoints: 8,
        summary: '高密度次关键网络意味着任意支线轻微波动都将引发关键路径易主与连锁延期。',
        remediation: '为高风险联调与外部审批节点预留 1~2 天显式安全缓冲。',
        affectedIds: nearCrit.map((t) => t.id),
      });
    }
  }

  // D7: RISK_HIGH_LEAD_OR_LONG_LAG
  const d7Deps = deps.filter((d) => {
    const pred = taskMap.get(d.predTaskId);
    if (!pred) return false;
    const aggressiveLead = d.lagHalfDays < 0 && -d.lagHalfDays >= Math.floor((pred.durationHalfDays + 1) / 2);
    const longWait = d.lagHalfDays > 20;
    return aggressiveLead || longWait;
  });
  if (d7Deps.length > 0) {
    const pts = Math.min(9, d7Deps.length * 3);
    totalDeduct += pts;
    findings.push({
      ruleCode: 'RISK_HIGH_LEAD_OR_LONG_LAG',
      dimension: 'D7 · 激进提前量与超长等待',
      title: `${d7Deps.length} 条依赖边存在超长静默等待或激进负延隔`,
      severity: d7Deps.some((d) => d.isCriticalEdge) ? 'medium' : 'low',
      deductedPoints: pts,
      summary: '依赖边包含 >10 工作日纯 Lag 等待或过半重叠的负提前量，易掩盖中间跟踪动作。',
      remediation: '建议将超过 10 天的外部等待拆解为显式的「跟进检查任务」以便跟踪。',
      affectedIds: d7Deps.map((d) => d.succTaskId),
    });
  }

  // D8: RISK_UNASSIGNED_OR_GIANT_LEAF
  const d8Hits = openLeaves.filter(
    (t) =>
      (!t.assigneeId && (t.isCritical || t.startSlot - evalSlot <= 10)) ||
      t.durationHalfDays > 30
  );
  if (d8Hits.length > 0) {
    const pts = Math.min(15, d8Hits.length * 5);
    totalDeduct += pts;
    findings.push({
      ruleCode: 'RISK_UNASSIGNED_OR_GIANT_LEAF',
      dimension: 'D8 · 责任悬空与黑盒巨石任务',
      title: `${d8Hits.length} 项近期/关键任务未指派负责人或单包超 15 工作日`,
      severity: d8Hits.some((t) => t.isCritical && !t.assigneeId) ? 'high' : 'medium',
      deductedPoints: pts,
      summary: `任务「${d8Hits[0].title}」缺乏明确责任人或颗粒度过粗（>15 工作日），难以高频度量真实进展。`,
      remediation: '在任务详情抽屉指派具体负责人，并对超长任务右键执行「拆分子任务」。',
      affectedIds: d8Hits.map((t) => t.id),
    });
  }

  let healthScore = Math.max(0, Math.min(100, 100 - totalDeduct));
  let healthStatus: HealthStatus =
    healthScore >= 80 ? 'on_track' : healthScore >= 50 ? 'at_risk' : 'off_track';

  if (hardRedOverride) {
    healthStatus = 'off_track';
    healthScore = Math.min(healthScore, 49);
  }

  return {
    healthScore,
    healthStatus,
    evaluatedSlot: evalSlot,
    criticalTaskCount: activeLeaves.filter((t) => t.isCritical).length,
    findings,
  };
}

export interface MemberWorkloadRow {
  user: UserMember;
  peakLoadPct: number;
  overloadedSlotCount: number;
  slotLoads: number[]; // length = slots.length
  slotTaskIds: string[][];
}

export function computeWorkloadHeatmap(
  tasks: TaskEntity[],
  users: UserMember[],
  cal: BitsetCalendar,
  fromSlot: number,
  slotCount = 30
): { workingSlots: number[]; rows: MemberWorkloadRow[] } {
  const workingSlots: number[] = [];
  let cur = cal.nextWorkingSlot(fromSlot);
  while (workingSlots.length < slotCount && cur < 21910) {
    if (cal.isWorkingSlot(cur)) {
      workingSlots.push(cur);
    }
    cur++;
  }

  const activeLeaves = tasks.filter(
    (t) => !t.isSummary && t.status !== 'done' && t.status !== 'cancelled' && t.assigneeId
  );

  const rows: MemberWorkloadRow[] = users.map((u) => {
    const myTasks = activeLeaves.filter((t) => t.assigneeId === u.id);
    let peak = 0;
    let overCount = 0;
    const slotLoads: number[] = [];
    const slotTaskIds: string[][] = [];

    for (const s of workingSlots) {
      const hitting = myTasks.filter((t) => t.startSlot <= s && s < t.endSlot);
      const load = hitting.reduce((acc, t) => acc + (t.allocationPct || 100), 0);
      if (load > peak) peak = load;
      if (load > 100) overCount++;
      slotLoads.push(load);
      slotTaskIds.push(hitting.map((t) => t.id));
    }

    return {
      user: u,
      peakLoadPct: peak,
      overloadedSlotCount: overCount,
      slotLoads,
      slotTaskIds,
    };
  });

  return { workingSlots, rows };
}
