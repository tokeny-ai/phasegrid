import { apiRequest, PhaseGridApiError } from '../useModuleApi';
import { getAccessToken } from '../../store/apiClient';
import type {
  CrossDependencyDTO,
  CrossDepTargetCatalogDTO,
  CrossProjectGanttDTO,
  CrossProjectWorkloadDTO,
  PortfolioDTO,
  PortfolioOverviewDTO,
  ProjectReportDTO,
  WorkspaceReportDTO,
} from './types';

// ============================================================================
// Portfolios CRUD
// ============================================================================

export async function fetchPortfolios(workspaceId: string): Promise<PortfolioDTO[]> {
  const res = await apiRequest<{ portfolios: PortfolioDTO[] }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/portfolios`
  );
  return res.portfolios ?? [];
}

export async function createPortfolio(
  workspaceId: string,
  payload: {
    name: string;
    description?: string;
    hourlyCostRateCents?: number;
    projectIds?: string[];
  }
): Promise<PortfolioDTO> {
  const res = await apiRequest<{ portfolio: PortfolioDTO }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/portfolios`,
    { method: 'POST', body: payload }
  );
  return res.portfolio;
}

export async function updatePortfolio(
  workspaceId: string,
  portfolioId: string,
  patch: Partial<{
    name: string;
    description: string;
    hourlyCostRateCents: number;
    projectIds: string[];
  }>
): Promise<PortfolioDTO> {
  const res = await apiRequest<{ portfolio: PortfolioDTO }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/portfolios/${encodeURIComponent(portfolioId)}`,
    { method: 'PATCH', body: patch }
  );
  return res.portfolio;
}

export async function deletePortfolio(workspaceId: string, portfolioId: string): Promise<void> {
  await apiRequest<{ deleted: boolean }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/portfolios/${encodeURIComponent(portfolioId)}`,
    { method: 'DELETE' }
  );
}

export async function addPortfolioProject(
  workspaceId: string,
  portfolioId: string,
  projectId: string
): Promise<PortfolioDTO> {
  const res = await apiRequest<{ portfolio: PortfolioDTO }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/portfolios/${encodeURIComponent(
      portfolioId
    )}/projects/${encodeURIComponent(projectId)}`,
    { method: 'PUT' }
  );
  return res.portfolio;
}

export async function removePortfolioProject(
  workspaceId: string,
  portfolioId: string,
  projectId: string
): Promise<PortfolioDTO> {
  const res = await apiRequest<{ portfolio: PortfolioDTO }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/portfolios/${encodeURIComponent(
      portfolioId
    )}/projects/${encodeURIComponent(projectId)}`,
    { method: 'DELETE' }
  );
  return res.portfolio;
}

// ============================================================================
// Overview, Cross-Project Gantt & Cross-Project Workload Heatmap
// ============================================================================

export async function fetchPortfolioOverview(
  workspaceId: string,
  opts: { portfolioId?: string; folderId?: string; ownerId?: string; status?: string } = {}
): Promise<PortfolioOverviewDTO> {
  const qs = new URLSearchParams();
  if (opts.portfolioId) qs.set('portfolioId', opts.portfolioId);
  if (opts.folderId) qs.set('folderId', opts.folderId);
  if (opts.ownerId) qs.set('ownerId', opts.ownerId);
  if (opts.status) qs.set('status', opts.status);
  const suffix = qs.toString() ? `?${qs.toString()}` : '';
  return apiRequest<PortfolioOverviewDTO>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/portfolio/overview${suffix}`
  );
}

export async function fetchCrossProjectGantt(
  workspaceId: string,
  portfolioId?: string
): Promise<CrossProjectGanttDTO> {
  const qs = new URLSearchParams();
  if (portfolioId) qs.set('portfolioId', portfolioId);
  const suffix = qs.toString() ? `?${qs.toString()}` : '';
  return apiRequest<CrossProjectGanttDTO>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/portfolio/gantt${suffix}`
  );
}

export async function fetchCrossProjectWorkload(
  workspaceId: string,
  opts: { weeks?: number; startDate?: string; portfolioId?: string } = {}
): Promise<CrossProjectWorkloadDTO> {
  const qs = new URLSearchParams();
  if (opts.weeks) qs.set('weeks', String(opts.weeks));
  if (opts.startDate) qs.set('startDate', opts.startDate);
  if (opts.portfolioId) qs.set('portfolioId', opts.portfolioId);
  const suffix = qs.toString() ? `?${qs.toString()}` : '';
  return apiRequest<CrossProjectWorkloadDTO>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/portfolio/workload${suffix}`
  );
}

// ============================================================================
// Cross-Project Dependencies
// ============================================================================

export async function fetchWorkspaceCrossDeps(
  workspaceId: string,
  opts: { projectId?: string; includeTargets?: boolean } = {}
): Promise<{ dependencies: CrossDependencyDTO[]; targets: CrossDepTargetCatalogDTO[] }> {
  const qs = new URLSearchParams();
  if (opts.projectId) qs.set('projectId', opts.projectId);
  if (opts.includeTargets) qs.set('includeTargets', '1');
  const suffix = qs.toString() ? `?${qs.toString()}` : '';
  const res = await apiRequest<{
    dependencies: CrossDependencyDTO[];
    targets?: CrossDepTargetCatalogDTO[];
  }>(`/api/v1/workspaces/${encodeURIComponent(workspaceId)}/cross-dependencies${suffix}`);
  return {
    dependencies: res.dependencies ?? [],
    targets: res.targets ?? [],
  };
}

export async function fetchProjectCrossDeps(projectId: string): Promise<CrossDependencyDTO[]> {
  const res = await apiRequest<{ dependencies: CrossDependencyDTO[] }>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/cross-dependencies`
  );
  return res.dependencies ?? [];
}

export async function createCrossDependency(
  workspaceId: string,
  payload: {
    predProjectId: string;
    predTargetType: 'task' | 'milestone';
    predTargetId: string;
    succProjectId: string;
    succTaskId: string;
    depType: 'FS' | 'SS';
    lagHalfDays: number;
  }
): Promise<CrossDependencyDTO> {
  const res = await apiRequest<{ dependency: CrossDependencyDTO }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/cross-dependencies`,
    { method: 'POST', body: payload }
  );
  return res.dependency;
}

export async function deleteCrossDependency(
  workspaceId: string,
  depId: string,
  releaseConstraint = true
): Promise<{ ok?: boolean; deleted?: boolean; releasedConstraint?: boolean }> {
  const qs = `?releaseConstraint=${releaseConstraint ? 'true' : 'false'}`;
  return apiRequest<{ ok?: boolean; deleted?: boolean; releasedConstraint?: boolean }>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/cross-dependencies/${encodeURIComponent(depId)}${qs}`,
    { method: 'DELETE' }
  );
}

// ============================================================================
// Reports & Exports (Excel / PDF)
// ============================================================================

export async function fetchProjectReport(
  projectId: string,
  portfolioId?: string
): Promise<ProjectReportDTO> {
  const qs = portfolioId ? `?portfolioId=${encodeURIComponent(portfolioId)}` : '';
  return apiRequest<ProjectReportDTO>(
    `/api/v1/projects/${encodeURIComponent(projectId)}/reports${qs}`
  );
}

export async function fetchWorkspaceReport(
  workspaceId: string,
  portfolioId?: string
): Promise<WorkspaceReportDTO> {
  const qs = portfolioId ? `?portfolioId=${encodeURIComponent(portfolioId)}` : '';
  return apiRequest<WorkspaceReportDTO>(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/reports${qs}`
  );
}

/** Downloads an authenticated .xlsx or .pdf project report via Blob object URL. */
export async function downloadProjectReportExport(
  projectId: string,
  projectCode: string,
  format: 'xlsx' | 'pdf',
  portfolioId?: string
): Promise<void> {
  const qs = new URLSearchParams({ format });
  if (portfolioId) qs.set('portfolioId', portfolioId);
  const url = `/api/v1/projects/${encodeURIComponent(projectId)}/reports/export?${qs.toString()}`;

  const headers: Record<string, string> = {};
  const token = getAccessToken();
  if (token) {
    headers['Authorization'] = `Bearer ${token}`;
  }
  const res = await fetch(url, { headers, credentials: 'same-origin' });
  if (!res.ok) {
    let msg = `导出报表失败 (${res.status})`;
    try {
      const parsed = (await res.json()) as { error?: { message?: string } };
      if (parsed.error?.message) msg = parsed.error.message;
    } catch {
      // ignore non-json error body
    }
    throw new PhaseGridApiError(res.status, `PHG_HTTP_${res.status}`, msg);
  }
  const blob = await res.blob();
  const objUrl = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = objUrl;
  const safeCode = projectCode.replace(/[^A-Za-z0-9_-]/g, '') || 'project';
  a.download = `report-${safeCode}.${format}`;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(objUrl), 5000);
}
