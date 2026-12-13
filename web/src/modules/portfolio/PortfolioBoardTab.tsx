import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  AlertTriangle,
  ArrowUpRight,
  Clock,
  Flag,
  FolderPlus,
  LayoutGrid,
  LayoutList,
  Loader2,
  Plus,
  RefreshCw,
  ShieldAlert,
  Trash2,
  X,
} from 'lucide-react';
import { buildProjectUrl, navigateTo } from '../../shared/router';
import { SelectDropdown, type SelectOption } from '../../shared/SelectDropdown';
import { HEALTH_THEME, PROJECT_STATUS_META } from '../../shared/statusTheme';
import { projectStore, useProjectStore } from '../../store/projectStore';
import {
  addPortfolioProject,
  createPortfolio,
  deletePortfolio,
  fetchPortfolioOverview,
  fetchPortfolios,
  removePortfolioProject,
  updatePortfolio,
} from './api';
import {
  formatVarianceDays,
  type PortfolioDTO,
  type PortfolioOverviewDTO,
  type PortfolioProjectCard,
} from './types';

type GroupByMode = 'none' | 'folder' | 'owner' | 'status';
type ViewStyle = 'cards' | 'table';

interface PortfolioBoardTabProps {
  workspaceId: string;
  selectedPortfolioId: string;
  onSelectPortfolioId: (id: string) => void;
  portfolios: PortfolioDTO[];
  onPortfoliosChanged: (list: PortfolioDTO[]) => void;
}

export const PortfolioBoardTab: React.FC<PortfolioBoardTabProps> = ({
  workspaceId,
  selectedPortfolioId,
  onSelectPortfolioId,
  portfolios,
  onPortfoliosChanged,
}) => {
  const runtimeMode = useProjectStore((s) => s.runtimeMode);
  const workspacesList = useProjectStore((s) => s.workspacesList);
  const currentUserRole = useProjectStore((s) => s.currentUser.role);
  const matchedWs = workspacesList.find((w) => w.id === workspaceId);
  const wsRole = matchedWs?.myRole ?? matchedWs?.role ?? currentUserRole;
  const canWriteWorkspace = runtimeMode === 'sandbox' || wsRole !== 'viewer';

  const [folderFilter, setFolderFilter] = useState('');
  const [ownerFilter, setOwnerFilter] = useState('');
  const [statusFilter, setStatusFilter] = useState('');
  const [groupBy, setGroupBy] = useState<GroupByMode>('none');
  const [viewStyle, setViewStyle] = useState<ViewStyle>('cards');

  const [overview, setOverview] = useState<PortfolioOverviewDTO | null>(null);
  const [allProjectsForPicker, setAllProjectsForPicker] = useState<PortfolioProjectCard[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [reloadNonce, setReloadNonce] = useState(0);

  // Create / Manage Portfolio panel state
  const [createOpen, setCreateOpen] = useState(false);
  const [pfName, setPfName] = useState('');
  const [pfDesc, setPfDesc] = useState('');
  const [pfCostYuan, setPfCostYuan] = useState('');
  const [pfSelectedPids, setPfSelectedPids] = useState<string[]>([]);
  const [savingPf, setSavingPf] = useState(false);

  // Manage projects inside selected portfolio
  const [manageProjectsOpen, setManageProjectsOpen] = useState(false);
  const [editingRate, setEditingRate] = useState('');
  const [mutatingPf, setMutatingPf] = useState(false);

  const activePortfolio = useMemo(
    () => portfolios.find((p) => p.id === selectedPortfolioId) ?? null,
    [portfolios, selectedPortfolioId]
  );

  useEffect(() => {
    if (activePortfolio) {
      setEditingRate(
        activePortfolio.hourlyCostRateCents > 0
          ? String(activePortfolio.hourlyCostRateCents / 100)
          : ''
      );
    }
  }, [activePortfolio]);

  const reloadAll = useCallback(() => {
    setReloadNonce((n) => n + 1);
  }, []);

  useEffect(() => {
    if (!workspaceId) return;
    let cancelled = false;
    setLoading(true);
    setError(null);
    Promise.all([
      fetchPortfolioOverview(workspaceId, {
        portfolioId: selectedPortfolioId || undefined,
        folderId: folderFilter || undefined,
        ownerId: ownerFilter || undefined,
        status: statusFilter || undefined,
      }),
      selectedPortfolioId ? fetchPortfolioOverview(workspaceId) : Promise.resolve(null),
    ])
      .then(([ov, allOv]) => {
        if (cancelled) return;
        setOverview(ov);
        setAllProjectsForPicker(allOv ? allOv.projects : ov.projects);
      })
      .catch((err: unknown) => {
        if (!cancelled) {
          setError(err instanceof Error ? err.message : '加载组合看板失败');
        }
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [workspaceId, selectedPortfolioId, folderFilter, ownerFilter, statusFilter, reloadNonce]);

  const portfolioOptions: SelectOption<string>[] = useMemo(
    () => [
      { value: '', label: '全部工作空间项目', description: '汇总空间内所有可见项目' },
      ...portfolios.map((pf) => ({
        value: pf.id,
        label: pf.name,
        description: `${pf.projectCount} 个项目${
          pf.hourlyCostRateCents > 0 ? ` · ¥${(pf.hourlyCostRateCents / 100).toFixed(0)}/h` : ''
        }`,
      })),
    ],
    [portfolios]
  );

  const folderOptions: SelectOption<string>[] = useMemo(
    () => [
      { value: '', label: '全部分组' },
      ...(overview?.folders ?? []).map((f) => ({ value: f.id, label: f.label })),
    ],
    [overview?.folders]
  );

  const ownerOptions: SelectOption<string>[] = useMemo(
    () => [
      { value: '', label: '全部负责人' },
      ...(overview?.owners ?? []).map((o) => ({
        value: o.id,
        label: o.label,
        avatar: { text: o.label, color: o.avatarColor || '#4F46E5' },
      })),
    ],
    [overview?.owners]
  );

  const statusOptions: SelectOption<string>[] = useMemo(
    () => [
      { value: '', label: '全部状态' },
      { value: 'planning', label: '规划中' },
      { value: 'active', label: '推进中' },
      { value: 'on_hold', label: '已暂停' },
      { value: 'completed', label: '已结项' },
      { value: 'archived', label: '已归档' },
    ],
    []
  );

  const groupByOptions: SelectOption<GroupByMode>[] = useMemo(
    () => [
      { value: 'none', label: '不分组' },
      { value: 'folder', label: '按项目分组' },
      { value: 'owner', label: '按负责人分组' },
      { value: 'status', label: '按状态分组' },
    ],
    []
  );

  const groupedProjects = useMemo(() => {
    const items = overview?.projects ?? [];
    if (groupBy === 'none') {
      return [{ key: 'all', title: '', items }];
    }
    const map = new Map<string, { title: string; items: PortfolioProjectCard[] }>();
    for (const p of items) {
      let key = '';
      let title = '';
      if (groupBy === 'folder') {
        key = p.folderId || '__none__';
        title = p.folderName || '未分组项目';
      } else if (groupBy === 'owner') {
        key = p.ownerId || '__none__';
        title = p.ownerName || '未指定负责人';
      } else {
        key = p.status;
        title = PROJECT_STATUS_META[p.status]?.label ?? p.status;
      }
      const bucket = map.get(key) ?? { title, items: [] };
      bucket.items.push(p);
      map.set(key, bucket);
    }
    return Array.from(map.entries()).map(([key, v]) => ({ key, title: v.title, items: v.items }));
  }, [overview?.projects, groupBy]);

  const handleCreatePortfolio = async (e: React.FormEvent) => {
    e.preventDefault();
    const cleanName = pfName.trim();
    if (!cleanName || savingPf) return;
    const rateNum = pfCostYuan.trim() ? Number(pfCostYuan.trim()) : 0;
    if (!Number.isFinite(rateNum) || rateNum < 0) {
      projectStore.pushToast('error', '请输入合法的每小时成本单价（元）');
      return;
    }
    setSavingPf(true);
    try {
      const created = await createPortfolio(workspaceId, {
        name: cleanName,
        description: pfDesc.trim(),
        hourlyCostRateCents: Math.round(rateNum * 100),
        projectIds: pfSelectedPids,
      });
      const updatedList = await fetchPortfolios(workspaceId);
      onPortfoliosChanged(updatedList);
      onSelectPortfolioId(created.id);
      setCreateOpen(false);
      setPfName('');
      setPfDesc('');
      setPfCostYuan('');
      setPfSelectedPids([]);
      projectStore.pushToast('success', `已创建项目集「${created.name}」`);
    } catch (err: unknown) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '创建项目集失败');
    } finally {
      setSavingPf(false);
    }
  };

  const handleSaveCostRate = async () => {
    if (!activePortfolio || mutatingPf) return;
    const rateNum = editingRate.trim() ? Number(editingRate.trim()) : 0;
    if (!Number.isFinite(rateNum) || rateNum < 0) {
      projectStore.pushToast('error', '成本单价必须为非负数字');
      return;
    }
    setMutatingPf(true);
    try {
      await updatePortfolio(workspaceId, activePortfolio.id, {
        hourlyCostRateCents: Math.round(rateNum * 100),
      });
      const updated = await fetchPortfolios(workspaceId);
      onPortfoliosChanged(updated);
      reloadAll();
      projectStore.pushToast('success', '已更新项目集成本单价');
    } catch (err: unknown) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '更新成本单价失败');
    } finally {
      setMutatingPf(false);
    }
  };

  const handleToggleProjectInPortfolio = async (projectId: string, included: boolean) => {
    if (!activePortfolio || mutatingPf) return;
    setMutatingPf(true);
    try {
      if (included) {
        await removePortfolioProject(workspaceId, activePortfolio.id, projectId);
      } else {
        await addPortfolioProject(workspaceId, activePortfolio.id, projectId);
      }
      const updated = await fetchPortfolios(workspaceId);
      onPortfoliosChanged(updated);
      reloadAll();
    } catch (err: unknown) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '调整项目集成员失败');
    } finally {
      setMutatingPf(false);
    }
  };

  const handleDeleteActivePortfolio = async () => {
    if (!activePortfolio || mutatingPf) return;
    setMutatingPf(true);
    try {
      await deletePortfolio(workspaceId, activePortfolio.id);
      const updated = await fetchPortfolios(workspaceId);
      onPortfoliosChanged(updated);
      onSelectPortfolioId('');
      setManageProjectsOpen(false);
      projectStore.pushToast('success', `已删除项目集「${activePortfolio.name}」`);
    } catch (err: unknown) {
      projectStore.pushToast('error', err instanceof Error ? err.message : '删除项目集失败');
    } finally {
      setMutatingPf(false);
    }
  };

  const summary = overview?.summary;

  return (
    <div data-testid="portfolio-board-tab" className="space-y-4">
      {/* Portfolio Switcher & Filter Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-2.5 rounded-2xl border border-slate-200/90 bg-white p-3 shadow-2xs">
        <div className="flex flex-wrap items-center gap-2">
          <SelectDropdown
            value={selectedPortfolioId}
            options={portfolioOptions}
            onChange={onSelectPortfolioId}
            size="sm"
            minMenuWidth={220}
            aria-label="选择项目集"
            data-testid="portfolio-switcher"
          />

          <SelectDropdown
            value={statusFilter}
            options={statusOptions}
            onChange={setStatusFilter}
            size="sm"
            minMenuWidth={130}
            aria-label="按项目状态筛选"
          />

          <SelectDropdown
            value={folderFilter}
            options={folderOptions}
            onChange={setFolderFilter}
            size="sm"
            minMenuWidth={150}
            aria-label="按分组筛选"
          />

          <SelectDropdown
            value={ownerFilter}
            options={ownerOptions}
            onChange={setOwnerFilter}
            size="sm"
            minMenuWidth={150}
            aria-label="按负责人筛选"
          />

          <SelectDropdown
            value={groupBy}
            options={groupByOptions}
            onChange={setGroupBy}
            size="sm"
            minMenuWidth={145}
            aria-label="分组维度"
            data-testid="portfolio-groupby"
          />
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {canWriteWorkspace && (
            <button
              type="button"
              onClick={() => setCreateOpen((v) => !v)}
              data-testid="portfolio-create-btn"
              className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-3 text-xs font-semibold text-white shadow-2xs transition hover:bg-indigo-700"
            >
              <Plus className="h-3.5 w-3.5" />
              <span>新建项目集</span>
            </button>
          )}

          {canWriteWorkspace && activePortfolio && (
            <button
              type="button"
              onClick={() => setManageProjectsOpen((v) => !v)}
              className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-2.5 text-xs font-medium text-slate-700 hover:bg-slate-50"
            >
              <FolderPlus className="h-3.5 w-3.5 text-indigo-600" />
              <span>管理组合</span>
            </button>
          )}

          <div className="inline-flex items-center rounded-lg border border-slate-200 bg-slate-50 p-0.5">
            <button
              type="button"
              onClick={() => setViewStyle('cards')}
              aria-label="卡片视图"
              className={`inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-md ${
                viewStyle === 'cards' ? 'bg-white text-indigo-600 shadow-2xs' : 'text-slate-500'
              }`}
            >
              <LayoutGrid className="h-3.5 w-3.5" />
            </button>
            <button
              type="button"
              onClick={() => setViewStyle('table')}
              aria-label="表格视图"
              className={`inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-md ${
                viewStyle === 'table' ? 'bg-white text-indigo-600 shadow-2xs' : 'text-slate-500'
              }`}
            >
              <LayoutList className="h-3.5 w-3.5" />
            </button>
          </div>

          <button
            type="button"
            onClick={reloadAll}
            disabled={loading}
            aria-label="刷新组合数据"
            className="inline-flex h-8 w-8 cursor-pointer items-center justify-center rounded-lg border border-slate-200 bg-white text-slate-600 hover:bg-slate-50 disabled:opacity-50"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
          </button>
        </div>
      </div>

      {/* Inline Create Portfolio Panel */}
      {createOpen && (
        <form
          onSubmit={handleCreatePortfolio}
          className="rounded-2xl border border-indigo-200 bg-indigo-50/40 p-4 space-y-3"
        >
          <div className="flex items-center justify-between">
            <h3 className="text-xs font-bold text-slate-900">新建项目集（Portfolio）</h3>
            <button
              type="button"
              onClick={() => setCreateOpen(false)}
              className="rounded-md p-1 text-slate-400 hover:bg-white hover:text-slate-600"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
          <div className="grid grid-cols-1 gap-3 md:grid-cols-3">
            <div>
              <label className="mb-1 block text-[11px] font-medium text-slate-600">项目集名称 *</label>
              <input
                type="text"
                value={pfName}
                onChange={(e) => setPfName(e.target.value)}
                placeholder="例如：2026 Q2 重点交付项目集"
                required
                className="h-8 w-full rounded-lg border border-slate-300 bg-white px-2.5 text-xs outline-none focus:border-indigo-500"
              />
            </div>
            <div>
              <label className="mb-1 block text-[11px] font-medium text-slate-600">
                可选工时成本单价（元/小时，用于报表 CPI）
              </label>
              <input
                type="number"
                min="0"
                step="1"
                value={pfCostYuan}
                onChange={(e) => setPfCostYuan(e.target.value)}
                placeholder="留空或 0 表示仅计算 SPI"
                className="h-8 w-full rounded-lg border border-slate-300 bg-white px-2.5 text-xs outline-none focus:border-indigo-500"
              />
            </div>
            <div>
              <label className="mb-1 block text-[11px] font-medium text-slate-600">简介</label>
              <input
                type="text"
                value={pfDesc}
                onChange={(e) => setPfDesc(e.target.value)}
                placeholder="项目集目标或归属部门"
                className="h-8 w-full rounded-lg border border-slate-300 bg-white px-2.5 text-xs outline-none focus:border-indigo-500"
              />
            </div>
          </div>

          {allProjectsForPicker.length > 0 && (
            <div>
              <span className="mb-1.5 block text-[11px] font-medium text-slate-600">
                勾选纳入该组合的项目（已选 {pfSelectedPids.length} 项）
              </span>
              <div className="flex flex-wrap gap-1.5">
                {allProjectsForPicker.map((p) => {
                  const checked = pfSelectedPids.includes(p.projectId);
                  return (
                    <button
                      key={p.projectId}
                      type="button"
                      onClick={() =>
                        setPfSelectedPids((prev) =>
                          checked ? prev.filter((id) => id !== p.projectId) : [...prev, p.projectId]
                        )
                      }
                      className={`inline-flex cursor-pointer items-center gap-1.5 rounded-lg border px-2.5 py-1 text-[11px] font-medium transition ${
                        checked
                          ? 'border-indigo-500 bg-indigo-600 text-white'
                          : 'border-slate-200 bg-white text-slate-700 hover:border-slate-300'
                      }`}
                    >
                      <span className="font-mono text-[10px] opacity-80">{p.code}</span>
                      <span>{p.name}</span>
                    </button>
                  );
                })}
              </div>
            </div>
          )}

          <div className="flex items-center justify-end gap-2">
            <button
              type="button"
              onClick={() => setCreateOpen(false)}
              className="h-8 cursor-pointer rounded-lg border border-slate-200 bg-white px-3 text-xs text-slate-600 hover:bg-slate-50"
            >
              取消
            </button>
            <button
              type="submit"
              disabled={savingPf || !pfName.trim()}
              className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-3.5 text-xs font-semibold text-white hover:bg-indigo-700 disabled:opacity-50"
            >
              {savingPf && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              <span>确认创建</span>
            </button>
          </div>
        </form>
      )}

      {/* Active Portfolio Management Drawer */}
      {manageProjectsOpen && activePortfolio && (
        <div className="rounded-2xl border border-slate-200 bg-white p-4 shadow-2xs space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-100 pb-2.5">
            <div>
              <h3 className="text-xs font-bold text-slate-900">管理项目集：{activePortfolio.name}</h3>
              <p className="text-[11px] text-slate-500">调整组合内包含的项目及可选工时单价配置</p>
            </div>
            <div className="flex items-center gap-2">
              <div className="flex items-center gap-1.5">
                <span className="text-[11px] text-slate-500">成本单价(元/h):</span>
                <input
                  type="number"
                  min="0"
                  step="1"
                  value={editingRate}
                  onChange={(e) => setEditingRate(e.target.value)}
                  placeholder="0=不启用CPI"
                  className="h-7 w-28 rounded-lg border border-slate-300 px-2 text-xs outline-none focus:border-indigo-500"
                />
                <button
                  type="button"
                  onClick={handleSaveCostRate}
                  disabled={mutatingPf}
                  className="h-7 cursor-pointer rounded-lg bg-slate-900 px-2.5 text-[11px] font-semibold text-white hover:bg-slate-800 disabled:opacity-50"
                >
                  保存单价
                </button>
              </div>
              <button
                type="button"
                onClick={handleDeleteActivePortfolio}
                disabled={mutatingPf}
                className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-lg border border-red-200 bg-red-50 px-2.5 text-[11px] font-semibold text-red-700 hover:bg-red-100 disabled:opacity-50"
              >
                <Trash2 className="h-3 w-3" />
                <span>删除组合</span>
              </button>
            </div>
          </div>

          <div className="flex flex-wrap gap-1.5">
            {allProjectsForPicker.map((p) => {
              const included = activePortfolio.projectIds.includes(p.projectId);
              return (
                <button
                  key={p.projectId}
                  type="button"
                  disabled={mutatingPf}
                  onClick={() => handleToggleProjectInPortfolio(p.projectId, included)}
                  className={`inline-flex cursor-pointer items-center gap-1.5 rounded-lg border px-2.5 py-1 text-[11px] font-medium transition ${
                    included
                      ? 'border-emerald-300 bg-emerald-50 text-emerald-800'
                      : 'border-slate-200 bg-slate-50 text-slate-600 hover:bg-white'
                  }`}
                >
                  <span className="font-mono text-[10px]">{p.code}</span>
                  <span>{p.name}</span>
                  <span className="text-[10px] opacity-75">{included ? '✓ 已加入' : '+ 加入'}</span>
                </button>
              );
            })}
          </div>
        </div>
      )}

      {/* Portfolio KPI Summary Cards */}
      {summary && (
        <div className="grid grid-cols-2 gap-3 lg:grid-cols-6">
          <div className="rounded-2xl border border-slate-200/90 bg-white p-3.5 shadow-2xs">
            <div className="text-[11px] font-medium text-slate-500">组合项目数</div>
            <div className="mt-1 flex items-baseline gap-1.5">
              <span className="text-xl font-extrabold text-slate-900">{summary.totalProjects}</span>
              <span className="text-[11px] text-indigo-600">推进中 {summary.activeProjects}</span>
            </div>
          </div>
          <div className="rounded-2xl border border-slate-200/90 bg-white p-3.5 shadow-2xs">
            <div className="text-[11px] font-medium text-slate-500">平均健康评分</div>
            <div className="mt-1 flex items-baseline gap-1.5">
              <span className="text-xl font-extrabold text-slate-900">{summary.avgHealthScore}</span>
              <span className="text-[11px] text-emerald-600">正常 {summary.onTrackCount}</span>
              {summary.offTrackCount > 0 && (
                <span className="text-[11px] text-red-600">预警 {summary.offTrackCount}</span>
              )}
            </div>
          </div>
          <div className="rounded-2xl border border-slate-200/90 bg-white p-3.5 shadow-2xs">
            <div className="text-[11px] font-medium text-slate-500">平均完成进度</div>
            <div className="mt-1 flex items-baseline gap-1.5">
              <span className="text-xl font-extrabold text-indigo-700">{summary.avgProgressPct}%</span>
              <span className="text-[11px] text-slate-400">全组合加权</span>
            </div>
          </div>
          <div className="rounded-2xl border border-slate-200/90 bg-white p-3.5 shadow-2xs">
            <div className="text-[11px] font-medium text-slate-500">阶段里程碑</div>
            <div className="mt-1 flex items-baseline gap-1.5">
              <span className="text-xl font-extrabold text-slate-900">
                {summary.achievedMilestones}/{summary.totalMilestones}
              </span>
              {summary.overdueMilestones > 0 ? (
                <span className="text-[11px] font-semibold text-red-600">
                  逾期 {summary.overdueMilestones}
                </span>
              ) : (
                <span className="text-[11px] text-emerald-600">无逾期</span>
              )}
            </div>
          </div>
          <div className="rounded-2xl border border-slate-200/90 bg-white p-3.5 shadow-2xs">
            <div className="text-[11px] font-medium text-slate-500">实记 / 计划工时</div>
            <div className="mt-1 flex items-baseline gap-1">
              <span className="text-xl font-extrabold text-slate-900">{summary.totalLoggedHours}</span>
              <span className="text-[11px] text-slate-400">/ {summary.totalPlannedHours}h</span>
            </div>
          </div>
          <div className="rounded-2xl border border-slate-200/90 bg-white p-3.5 shadow-2xs">
            <div className="text-[11px] font-medium text-slate-500">未关闭风险 / 跨项目依赖</div>
            <div className="mt-1 flex items-baseline gap-2">
              <span className="text-xl font-extrabold text-slate-900">{summary.totalOpenRaids}</span>
              <span className="text-[11px] text-slate-500">依赖 {summary.totalCrossDeps} 条</span>
            </div>
          </div>
        </div>
      )}

      {error && (
        <div className="rounded-xl border border-red-200 bg-red-50 px-4 py-3 text-xs text-red-700">
          {error}
        </div>
      )}

      {loading && !overview && (
        <div className="flex items-center justify-center rounded-2xl border border-slate-200 bg-white py-16 text-xs text-slate-500">
          <Loader2 className="mr-2 h-4 w-4 animate-spin text-indigo-600" />
          正在加载项目组合总览...
        </div>
      )}

      {!loading && overview && overview.projects.length === 0 && (
        <div className="rounded-2xl border border-dashed border-slate-300 bg-white py-14 text-center text-xs text-slate-500">
          当前筛选条件下暂无项目，可切换项目集或清除筛选条件查看全部项目。
        </div>
      )}

      {/* Project Groups */}
      {groupedProjects.map((grp) => (
        <div key={grp.key} className="space-y-2.5">
          {grp.title && (
            <div className="flex items-center gap-2 px-1">
              <span className="text-xs font-bold text-slate-800">{grp.title}</span>
              <span className="rounded-full bg-slate-100 px-2 py-0.5 text-[10px] font-semibold text-slate-600">
                {grp.items.length}
              </span>
            </div>
          )}

          {viewStyle === 'cards' ? (
            <div className="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-3">
              {grp.items.map((p) => {
                const health = HEALTH_THEME[p.healthStatus] ?? HEALTH_THEME.on_track;
                const statusMeta = PROJECT_STATUS_META[p.status] ?? PROJECT_STATUS_META.active;
                const bslVar = p.hasActiveBaseline
                  ? formatVarianceDays(p.baselineSlipDays)
                  : { text: '未建基线', tone: 'neutral' as const };
                return (
                  <div
                    key={p.projectId}
                    className="group flex flex-col justify-between rounded-2xl border border-slate-200/90 bg-white p-4 shadow-2xs transition hover:border-indigo-300 hover:shadow-sm"
                  >
                    <div>
                      <div className="flex items-start justify-between gap-2">
                        <div className="min-w-0">
                          <div className="flex items-center gap-1.5">
                            <span className="rounded bg-slate-100 px-1.5 py-0.5 font-mono text-[10px] font-semibold text-slate-600">
                              {p.code}
                            </span>
                            <span className={`rounded-md px-1.5 py-0.5 text-[10px] font-semibold ${statusMeta.cls}`}>
                              {statusMeta.label}
                            </span>
                            {p.folderName && (
                              <span className="truncate rounded-md bg-slate-50 px-1.5 py-0.5 text-[10px] text-slate-500">
                                {p.folderName}
                              </span>
                            )}
                          </div>
                          <button
                            type="button"
                            onClick={() => navigateTo(buildProjectUrl(p.projectId))}
                            className="mt-1.5 inline-flex max-w-full cursor-pointer items-center gap-1 text-left text-sm font-bold text-slate-900 group-hover:text-indigo-700"
                          >
                            <span className="truncate">{p.name}</span>
                            <ArrowUpRight className="h-3.5 w-3.5 shrink-0 opacity-0 transition group-hover:opacity-100" />
                          </button>
                        </div>

                        <span
                          className={`inline-flex shrink-0 items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] font-semibold ${health.pillCls}`}
                        >
                          <span className={`h-1.5 w-1.5 rounded-full ${health.dot}`} />
                          {p.healthScore}
                        </span>
                      </div>

                      {/* Progress Bar */}
                      <div className="mt-3 space-y-1">
                        <div className="flex items-center justify-between text-[11px]">
                          <span className="text-slate-500">
                            {p.startDate} ~ {p.endDate}
                          </span>
                          <span className="font-bold text-slate-800">{p.progressPct}%</span>
                        </div>
                        <div className="h-1.5 w-full overflow-hidden rounded-full bg-slate-100">
                          <div
                            className="h-full rounded-full bg-indigo-600 transition-all"
                            style={{ width: `${p.progressPct}%` }}
                          />
                        </div>
                      </div>

                      {/* Metrics Row: Baseline, Milestones, RAID, Hours */}
                      <div className="mt-3 grid grid-cols-2 gap-2 text-[11px]">
                        <div className="rounded-lg bg-slate-50 px-2.5 py-1.5">
                          <div className="text-[10px] text-slate-400">基线对照</div>
                          <div
                            className={`mt-0.5 font-semibold ${
                              bslVar.tone === 'bad'
                                ? 'text-red-600'
                                : bslVar.tone === 'warn'
                                ? 'text-amber-700'
                                : bslVar.tone === 'good'
                                ? 'text-emerald-700'
                                : 'text-slate-500'
                            }`}
                          >
                            {bslVar.text}
                          </div>
                        </div>
                        <div className="rounded-lg bg-slate-50 px-2.5 py-1.5">
                          <div className="text-[10px] text-slate-400">工时消耗</div>
                          <div className="mt-0.5 flex items-center gap-1 font-semibold text-slate-800">
                            <Clock className="h-3 w-3 text-slate-400" />
                            <span>
                              {p.loggedHours} / {p.plannedHours}h
                            </span>
                          </div>
                        </div>
                      </div>

                      {/* Upcoming Milestones */}
                      {p.upcomingMilestones.length > 0 && (
                        <div className="mt-2.5 space-y-1">
                          {p.upcomingMilestones.slice(0, 2).map((m) => (
                            <div
                              key={m.id}
                              className="flex items-center justify-between rounded-md bg-slate-50/70 px-2 py-1 text-[11px]"
                            >
                              <span className="flex min-w-0 items-center gap-1.5 text-slate-700">
                                <Flag
                                  className={`h-3 w-3 shrink-0 ${
                                    m.status === 'overdue'
                                      ? 'text-red-500'
                                      : m.status === 'at_risk'
                                      ? 'text-amber-500'
                                      : 'text-indigo-500'
                                  }`}
                                />
                                <span className="truncate">{m.name}</span>
                              </span>
                              <span className="shrink-0 text-[10px] text-slate-500">{m.targetDate}</span>
                            </div>
                          ))}
                        </div>
                      )}
                    </div>

                    {/* Footer: Owner + RAID + Quick Report Jump */}
                    <div className="mt-3 flex items-center justify-between border-t border-slate-100 pt-2.5 text-[11px]">
                      <div className="flex items-center gap-1.5">
                        <span
                          style={{ backgroundColor: p.ownerAvatarColor || '#4F46E5' }}
                          className="flex h-5 w-5 items-center justify-center rounded-full text-[10px] font-bold text-white"
                        >
                          {p.ownerName.slice(0, 1)}
                        </span>
                        <span className="text-slate-600">{p.ownerName}</span>
                        {p.openRaidCount > 0 && (
                          <span className="ml-1 inline-flex items-center gap-0.5 rounded-full bg-amber-50 px-1.5 py-0.5 text-[10px] font-semibold text-amber-800">
                            <ShieldAlert className="h-3 w-3" />
                            RAID {p.openRaidCount}
                          </span>
                        )}
                      </div>

                      <button
                        type="button"
                        onClick={() =>
                          navigateTo(buildProjectUrl(p.projectId, { view: 'module:reports' }))
                        }
                        className="cursor-pointer font-semibold text-indigo-600 hover:text-indigo-800"
                      >
                        报表 →
                      </button>
                    </div>
                  </div>
                );
              })}
            </div>
          ) : (
            <div className="overflow-x-auto rounded-2xl border border-slate-200/90 bg-white shadow-2xs">
              <table className="w-full min-w-[820px] border-collapse text-left text-xs">
                <thead>
                  <tr className="border-b border-slate-100 bg-slate-50/80 text-[11px] font-semibold text-slate-500">
                    <th className="px-4 py-2.5">项目</th>
                    <th className="px-3 py-2.5">状态</th>
                    <th className="px-3 py-2.5">健康分</th>
                    <th className="px-3 py-2.5">进度</th>
                    <th className="px-3 py-2.5">计划周期</th>
                    <th className="px-3 py-2.5">基线偏差</th>
                    <th className="px-3 py-2.5">里程碑</th>
                    <th className="px-3 py-2.5">工时(实/计)</th>
                    <th className="px-3 py-2.5">风险(RAID)</th>
                    <th className="px-3 py-2.5">负责人</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-100">
                  {grp.items.map((p) => {
                    const health = HEALTH_THEME[p.healthStatus] ?? HEALTH_THEME.on_track;
                    const statusMeta = PROJECT_STATUS_META[p.status] ?? PROJECT_STATUS_META.active;
                    const bslVar = p.hasActiveBaseline
                      ? formatVarianceDays(p.baselineSlipDays)
                      : { text: '未建基线', tone: 'neutral' as const };
                    return (
                      <tr key={p.projectId} className="hover:bg-slate-50/70">
                        <td className="px-4 py-2.5">
                          <button
                            type="button"
                            onClick={() => navigateTo(buildProjectUrl(p.projectId))}
                            className="cursor-pointer text-left font-semibold text-slate-900 hover:text-indigo-700"
                          >
                            <span className="mr-1.5 rounded bg-slate-100 px-1.5 py-0.5 font-mono text-[10px] text-slate-600">
                              {p.code}
                            </span>
                            {p.name}
                          </button>
                        </td>
                        <td className="px-3 py-2.5">
                          <span className={`rounded-md px-1.5 py-0.5 text-[10px] font-semibold ${statusMeta.cls}`}>
                            {statusMeta.label}
                          </span>
                        </td>
                        <td className="px-3 py-2.5">
                          <span className={`inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] font-semibold ${health.pillCls}`}>
                            <span className={`h-1.5 w-1.5 rounded-full ${health.dot}`} />
                            {p.healthScore}
                          </span>
                        </td>
                        <td className="px-3 py-2.5 font-semibold text-slate-800">{p.progressPct}%</td>
                        <td className="px-3 py-2.5 text-[11px] text-slate-500">
                          {p.startDate} ~ {p.endDate}
                        </td>
                        <td className="px-3 py-2.5 text-[11px]">
                          <span
                            className={
                              bslVar.tone === 'bad'
                                ? 'font-semibold text-red-600'
                                : bslVar.tone === 'warn'
                                ? 'font-semibold text-amber-700'
                                : 'text-slate-600'
                            }
                          >
                            {bslVar.text}
                          </span>
                        </td>
                        <td className="px-3 py-2.5 text-[11px]">
                          <span>
                            {p.milestonesAchieved}/{p.milestonesTotal}
                          </span>
                          {p.milestonesOverdue > 0 && (
                            <span className="ml-1 inline-flex items-center text-red-600">
                              <AlertTriangle className="mr-0.5 h-3 w-3" />
                              {p.milestonesOverdue}
                            </span>
                          )}
                        </td>
                        <td className="px-3 py-2.5 text-[11px] text-slate-700">
                          {p.loggedHours} / {p.plannedHours}h
                        </td>
                        <td className="px-3 py-2.5 text-[11px]">
                          {p.openRaidCount > 0 ? (
                            <span className="font-semibold text-amber-700">{p.openRaidCount} 项</span>
                          ) : (
                            <span className="text-slate-400">0</span>
                          )}
                        </td>
                        <td className="px-3 py-2.5 text-[11px] text-slate-700">{p.ownerName}</td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
        </div>
      ))}
    </div>
  );
};
