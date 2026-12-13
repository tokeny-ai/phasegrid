import React, { useMemo, useState } from 'react';
import {
  AlertTriangle,
  ArrowUpRight,
  ExternalLink,
  Flame,
  ListChecks,
  Pencil,
  RotateCcw,
  Trash2,
} from 'lucide-react';
import { projectStore } from '../../store/projectStore';
import type { RAIDItemDTO, RAIDMatrixCell, RAIDMatrixSummaryDTO } from './types';
import {
  IMPACT_LABELS,
  PROBABILITY_LABELS,
  RAID_LEVEL_META,
  RAID_STATUS_META,
  RAID_TYPE_META,
  buildMatrixGrid,
} from './utils';

export interface RAIDMatrixViewProps {
  matrix: RAIDMatrixSummaryDTO;
  items: RAIDItemDTO[];
  canWrite: boolean;
  onEdit: (item: RAIDItemDTO) => void;
  onEscalate: (item: RAIDItemDTO) => void;
  onRevertEscalate?: (item: RAIDItemDTO, deleteIssue: boolean) => void;
  onCreateTask: (item: RAIDItemDTO) => void;
  onDelete?: (item: RAIDItemDTO) => void;
  onJumpToItem?: (itemId: string) => void;
}

export const RAIDMatrixView: React.FC<RAIDMatrixViewProps> = ({
  matrix,
  items,
  canWrite,
  onEdit,
  onEscalate,
  onRevertEscalate,
  onCreateTask,
  onDelete,
  onJumpToItem,
}) => {
  const [selectedCoord, setSelectedCoord] = useState<string | null>(null);
  const [confirmAction, setConfirmAction] = useState<{
    kind: 'escalate' | 'revertEscalate' | 'delete';
    itemId: string;
  } | null>(null);
  const [deleteLinkedIssue, setDeleteLinkedIssue] = useState(false);
  const grid = useMemo(() => buildMatrixGrid(matrix.cells), [matrix.cells]);

  const itemById = useMemo(() => {
    const map = new Map<string, RAIDItemDTO>();
    for (const it of items) map.set(it.id, it);
    return map;
  }, [items]);

  const selectedCell: RAIDMatrixCell | null = useMemo(() => {
    if (!selectedCoord) return null;
    for (const row of grid) {
      for (const cell of row) {
        if (`${cell.probability}:${cell.impact}` === selectedCoord) return cell;
      }
    }
    return null;
  }, [grid, selectedCoord]);

  const selectedItems = useMemo(() => {
    if (!selectedCell) return [];
    return selectedCell.itemIds
      .map((id) => itemById.get(id))
      .filter((it): it is RAIDItemDTO => Boolean(it));
  }, [selectedCell, itemById]);

  return (
    <div data-testid="raid-matrix-view" className="grid grid-cols-1 gap-4 xl:grid-cols-12">
      {/* Left: 5x5 Probability x Impact Heatmap */}
      <div className="rounded-2xl border border-slate-200 bg-white p-4 shadow-2xs xl:col-span-7">
        <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
          <div>
            <h3 className="text-sm font-bold text-slate-900">5×5 概率与影响热力矩阵</h3>
            <p className="text-[11px] text-slate-500">
              纵轴为发生概率（5→1），横轴为影响程度（1→5），点击任意格子查看对应未闭环条目
            </p>
          </div>
          <div className="flex items-center gap-2 text-[11px]">
            {(['critical', 'high', 'medium', 'low'] as const).map((lv) => (
              <span
                key={lv}
                style={{
                  backgroundColor: RAID_LEVEL_META[lv].bg,
                  color: RAID_LEVEL_META[lv].color,
                  borderColor: RAID_LEVEL_META[lv].border,
                }}
                className="inline-flex items-center rounded-md border px-2 py-0.5 font-semibold"
              >
                {RAID_LEVEL_META[lv].label}
              </span>
            ))}
          </div>
        </div>

        <div className="overflow-x-auto">
          <div className="min-w-[460px]">
            <div className="grid grid-cols-[110px_repeat(5,minmax(0,1fr))] gap-1.5">
              <div className="flex items-end justify-end pr-2 pb-1 text-[10px] font-semibold text-slate-400">
                概率 \ 影响
              </div>
              {[1, 2, 3, 4, 5].map((im) => (
                <div
                  key={im}
                  className="pb-1 text-center text-[11px] font-semibold text-slate-600"
                >
                  {IMPACT_LABELS[im]}
                </div>
              ))}

              {grid.map((row) => {
                const prob = row[0].probability;
                return (
                  <React.Fragment key={prob}>
                    <div className="flex items-center justify-end pr-2 text-[11px] font-medium text-slate-600">
                      {PROBABILITY_LABELS[prob]}
                    </div>
                    {row.map((cell) => {
                      const coordKey = `${cell.probability}:${cell.impact}`;
                      const isSelected = selectedCoord === coordKey;
                      const meta = RAID_LEVEL_META[cell.level];
                      return (
                        <button
                          key={coordKey}
                          type="button"
                          data-testid={`raid-matrix-cell-${cell.probability}-${cell.impact}`}
                          onClick={() => setSelectedCoord(isSelected ? null : coordKey)}
                          className={`group relative flex h-16 cursor-pointer flex-col items-center justify-center rounded-xl border p-1.5 transition-all ${
                            meta.cellBg
                          } ${meta.cellHover} ${
                            isSelected ? 'ring-2 ring-indigo-600 ring-offset-1' : ''
                          }`}
                        >
                          <span className="text-[10px] font-medium opacity-70">
                            {cell.probability}×{cell.impact}={cell.score}
                          </span>
                          <span
                            className={`mt-0.5 text-base font-extrabold ${
                              cell.count > 0 ? 'opacity-100' : 'opacity-30'
                            }`}
                          >
                            {cell.count}
                          </span>
                          {cell.count > 0 && (
                            <span className="text-[10px] font-semibold opacity-80">条</span>
                          )}
                        </button>
                      );
                    })}
                  </React.Fragment>
                );
              })}
            </div>
          </div>
        </div>
      </div>

      {/* Right: Selected Cell Drilldown + Top Risks */}
      <div className="flex flex-col gap-4 xl:col-span-5">
        <div className="rounded-2xl border border-slate-200 bg-white p-4 shadow-2xs">
          <div className="flex items-center justify-between">
            <h3 className="text-sm font-bold text-slate-900">
              {selectedCell
                ? `格位详情（概率 ${selectedCell.probability} × 影响 ${selectedCell.impact} · ${RAID_LEVEL_META[selectedCell.level].label}）`
                : '格位钻取'}
            </h3>
            {selectedCell && (
              <button
                type="button"
                onClick={() => setSelectedCoord(null)}
                className="cursor-pointer text-[11px] font-medium text-slate-500 hover:text-slate-800"
              >
                清除选择
              </button>
            )}
          </div>

          {!selectedCell ? (
            <p className="mt-3 text-xs text-slate-500">
              点击左侧 5×5 矩阵中的任意格子，查看该概率与影响组合下的全部活跃条目。
            </p>
          ) : selectedItems.length === 0 ? (
            <p className="mt-3 text-xs text-slate-400">该格位当前没有活跃条目。</p>
          ) : (
            <div className="mt-3 space-y-2">
              {selectedItems.map((it) => {
                const typeMeta = RAID_TYPE_META[it.itemType];
                const stMeta = RAID_STATUS_META[it.status];
                const isConfirming = confirmAction?.itemId === it.id;
                return (
                  <div
                    key={it.id}
                    className="rounded-xl border border-slate-200/90 bg-slate-50/70 p-2.5"
                  >
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span
                            style={{ backgroundColor: typeMeta.bg, color: typeMeta.color }}
                            className="rounded px-1.5 py-0.5 text-[10px] font-bold"
                          >
                            {typeMeta.shortLabel}
                          </span>
                          <span
                            style={{ backgroundColor: stMeta.bg, color: stMeta.color }}
                            className="rounded px-1.5 py-0.5 text-[10px] font-semibold"
                          >
                            {stMeta.label}
                          </span>
                          <span className="truncate text-xs font-semibold text-slate-900">
                            {it.title}
                          </span>
                        </div>
                        {it.mitigation && (
                          <p className="mt-1 line-clamp-2 text-[11px] text-slate-600">
                            应对：{it.mitigation}
                          </p>
                        )}
                        {(it.linkedTaskId || (it.status === 'escalated_to_issue' && it.escalatedIssueId)) && (
                          <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-[10px]">
                            {it.linkedTaskId && (
                              <button
                                type="button"
                                onClick={() => projectStore.openTaskDrawer(it.linkedTaskId)}
                                className="inline-flex cursor-pointer items-center gap-0.5 rounded bg-indigo-50 px-1.5 py-0.5 font-medium text-indigo-700 hover:bg-indigo-100"
                              >
                                <span>任务：{it.linkedTaskTitle || it.linkedTaskId}</span>
                                <ExternalLink className="h-2.5 w-2.5" />
                              </button>
                            )}
                            {it.status === 'escalated_to_issue' &&
                              it.escalatedIssueId &&
                              onJumpToItem && (
                                <button
                                  type="button"
                                  onClick={() => onJumpToItem(it.escalatedIssueId!)}
                                  className="inline-flex cursor-pointer items-center gap-0.5 rounded bg-pink-50 px-1.5 py-0.5 font-medium text-pink-700 hover:bg-pink-100"
                                >
                                  <span>查看关联问题</span>
                                  <ArrowUpRight className="h-2.5 w-2.5" />
                                </button>
                              )}
                          </div>
                        )}
                      </div>
                      {canWrite && !isConfirming && (
                        <div className="flex shrink-0 items-center gap-1">
                          <button
                            type="button"
                            onClick={() => onEdit(it)}
                            title="编辑"
                            className="cursor-pointer rounded-md p-1 text-slate-500 hover:bg-white hover:text-indigo-600"
                          >
                            <Pencil className="h-3.5 w-3.5" />
                          </button>
                          {it.itemType === 'risk' &&
                            it.status !== 'escalated_to_issue' &&
                            it.status !== 'closed' && (
                              <button
                                type="button"
                                onClick={() =>
                                  setConfirmAction({ kind: 'escalate', itemId: it.id })
                                }
                                title="升级为问题"
                                className="cursor-pointer rounded-md p-1 text-amber-600 hover:bg-white"
                              >
                                <ArrowUpRight className="h-3.5 w-3.5" />
                              </button>
                            )}
                          {it.status === 'escalated_to_issue' && onRevertEscalate && (
                            <button
                              type="button"
                              onClick={() => {
                                setDeleteLinkedIssue(false);
                                setConfirmAction({ kind: 'revertEscalate', itemId: it.id });
                              }}
                              title="撤销升级"
                              className="cursor-pointer rounded-md p-1 text-pink-600 hover:bg-white"
                            >
                              <RotateCcw className="h-3.5 w-3.5" />
                            </button>
                          )}
                          {(it.itemType === 'risk' || it.itemType === 'issue') &&
                            (it.linkedTaskId ? (
                              <button
                                type="button"
                                onClick={() => projectStore.openTaskDrawer(it.linkedTaskId)}
                                title="查看应对任务"
                                className="cursor-pointer rounded-md p-1 text-emerald-600 hover:bg-white"
                              >
                                <ExternalLink className="h-3.5 w-3.5" />
                              </button>
                            ) : (
                              <button
                                type="button"
                                onClick={() => onCreateTask(it)}
                                title="生成应对任务"
                                className="cursor-pointer rounded-md p-1 text-indigo-600 hover:bg-white"
                              >
                                <ListChecks className="h-3.5 w-3.5" />
                              </button>
                            ))}
                          {onDelete && (
                            <button
                              type="button"
                              onClick={() => setConfirmAction({ kind: 'delete', itemId: it.id })}
                              title="删除"
                              className="cursor-pointer rounded-md p-1 text-slate-400 hover:bg-white hover:text-rose-600"
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          )}
                        </div>
                      )}
                    </div>

                    {canWrite && isConfirming && (
                      <div className="mt-2 flex flex-wrap items-center justify-between gap-2 rounded-lg border border-slate-200 bg-white px-2.5 py-1.5 text-[11px]">
                        {confirmAction.kind === 'escalate' ? (
                          <>
                            <span className="font-medium text-amber-800">确认将该风险升级为问题？</span>
                            <div className="flex items-center gap-1">
                              <button
                                type="button"
                                onClick={() => {
                                  setConfirmAction(null);
                                  onEscalate(it);
                                }}
                                className="cursor-pointer rounded bg-amber-600 px-2 py-0.5 font-semibold text-white hover:bg-amber-700"
                              >
                                确认升级
                              </button>
                              <button
                                type="button"
                                onClick={() => setConfirmAction(null)}
                                className="cursor-pointer rounded border border-slate-200 px-1.5 py-0.5 text-slate-600 hover:bg-slate-50"
                              >
                                取消
                              </button>
                            </div>
                          </>
                        ) : confirmAction.kind === 'revertEscalate' && onRevertEscalate ? (
                          <>
                            <label className="inline-flex cursor-pointer items-center gap-1 text-pink-800">
                              <input
                                type="checkbox"
                                checked={deleteLinkedIssue}
                                onChange={(e) => setDeleteLinkedIssue(e.target.checked)}
                                className="h-3 w-3 rounded border-pink-300 text-pink-600"
                              />
                              <span>同时删除关联问题</span>
                            </label>
                            <div className="flex items-center gap-1">
                              <button
                                type="button"
                                onClick={() => {
                                  const del = deleteLinkedIssue;
                                  setConfirmAction(null);
                                  onRevertEscalate(it, del);
                                }}
                                className="cursor-pointer rounded bg-pink-600 px-2 py-0.5 font-semibold text-white hover:bg-pink-700"
                              >
                                确认撤销
                              </button>
                              <button
                                type="button"
                                onClick={() => setConfirmAction(null)}
                                className="cursor-pointer rounded border border-slate-200 px-1.5 py-0.5 text-slate-600 hover:bg-slate-50"
                              >
                                取消
                              </button>
                            </div>
                          </>
                        ) : confirmAction.kind === 'delete' && onDelete ? (
                          <>
                            <span className="font-medium text-rose-700">确认删除该条目？</span>
                            <div className="flex items-center gap-1">
                              <button
                                type="button"
                                onClick={() => {
                                  setConfirmAction(null);
                                  onDelete(it);
                                }}
                                className="cursor-pointer rounded bg-rose-600 px-2 py-0.5 font-semibold text-white hover:bg-rose-700"
                              >
                                确认删除
                              </button>
                              <button
                                type="button"
                                onClick={() => setConfirmAction(null)}
                                className="cursor-pointer rounded border border-slate-200 px-1.5 py-0.5 text-slate-600 hover:bg-slate-50"
                              >
                                取消
                              </button>
                            </div>
                          </>
                        ) : null}
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          )}
        </div>

        {/* Top Risks Summary */}
        <div className="rounded-2xl border border-slate-200 bg-white p-4 shadow-2xs">
          <div className="flex items-center gap-1.5">
            <Flame className="h-4 w-4 text-rose-500" />
            <h3 className="text-sm font-bold text-slate-900">Top 风险聚焦（供周报与治理复盘）</h3>
          </div>
          {matrix.topRisks.length === 0 ? (
            <div className="mt-3 flex items-center gap-2 rounded-xl bg-slate-50 p-3 text-xs text-slate-500">
              <AlertTriangle className="h-4 w-4 text-slate-400" />
              <span>当前暂无未闭环风险条目</span>
            </div>
          ) : (
            <div className="mt-3 space-y-2">
              {matrix.topRisks.map((rk, idx) => {
                const lvMeta = RAID_LEVEL_META[rk.level];
                return (
                  <div
                    key={rk.id}
                    className="flex items-center justify-between gap-2 rounded-xl border border-slate-100 bg-slate-50/70 px-3 py-2"
                  >
                    <div className="min-w-0 flex-1">
                      <div className="flex items-center gap-1.5">
                        <span className="inline-flex h-4 w-4 shrink-0 items-center justify-center rounded-full bg-slate-800 text-[10px] font-bold text-white">
                          {idx + 1}
                        </span>
                        <span className="truncate text-xs font-semibold text-slate-900">
                          {rk.title}
                        </span>
                      </div>
                      <div className="mt-0.5 flex flex-wrap items-center gap-2 pl-5 text-[11px] text-slate-500">
                        <span>责任人：{rk.ownerName || '未指派'}</span>
                        {rk.dueDate && <span>到期：{rk.dueDate}</span>}
                      </div>
                    </div>
                    <span
                      style={{
                        backgroundColor: lvMeta.bg,
                        color: lvMeta.color,
                        borderColor: lvMeta.border,
                      }}
                      className="shrink-0 rounded-md border px-2 py-0.5 text-[11px] font-bold"
                    >
                      {lvMeta.label} ({rk.score})
                    </span>
                  </div>
                );
              })}
            </div>
          )}
        </div>
      </div>
    </div>
  );
};
