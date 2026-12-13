import { describe, expect, it } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import { findWorkbenchView, findWorkspaceSidebarEntry } from '../registry';
import { unpackProjectSnapshot } from '../../store/snapshotCodec';
import './register';
import { ApprovalCenterPage } from './ApprovalCenterPage';
import { ApprovalPolicyEditor } from './ApprovalPolicyEditor';
import { DecideApprovalModal, DelegateApprovalModal } from './ApprovalActionModals';
import { RAIDItemModal } from './RAIDItemModal';
import { RAIDMatrixView } from './RAIDMatrixView';
import { RAIDWorkbenchView } from './RAIDWorkbenchView';
import { SubmitApprovalModal } from './SubmitApprovalModal';
import type { ApprovalPolicyDTO, ApprovalRequestDTO, RAIDItemDTO, RAIDMatrixSummaryDTO } from './types';
import {
  buildDefaultPolicySteps,
  buildMatrixGrid,
  computeRaidLevel,
  formatTimestampCN,
  parsePlanChangeDiff,
} from './utils';

describe('governance utils', () => {
  it('computes RAID score and level boundaries accurately', () => {
    expect(computeRaidLevel(1, 1)).toEqual({ score: 1, level: 'low' });
    expect(computeRaidLevel(2, 2)).toEqual({ score: 4, level: 'low' });
    expect(computeRaidLevel(1, 5)).toEqual({ score: 5, level: 'medium' });
    expect(computeRaidLevel(3, 3)).toEqual({ score: 9, level: 'medium' });
    expect(computeRaidLevel(2, 5)).toEqual({ score: 10, level: 'high' });
    expect(computeRaidLevel(3, 5)).toEqual({ score: 15, level: 'high' });
    expect(computeRaidLevel(4, 4)).toEqual({ score: 16, level: 'critical' });
    expect(computeRaidLevel(5, 5)).toEqual({ score: 25, level: 'critical' });
  });

  it('builds a 5x5 matrix grid ordered probability 5..1 and impact 1..5', () => {
    const grid = buildMatrixGrid([
      { probability: 4, impact: 5, score: 20, level: 'critical', count: 2, itemIds: ['rad_1', 'rad_2'] },
    ]);
    expect(grid).toHaveLength(5);
    expect(grid[0]).toHaveLength(5);
    // Row 0 is probability 5, Row 1 is probability 4, Col 4 is impact 5
    expect(grid[0][0].probability).toBe(5);
    expect(grid[0][0].impact).toBe(1);
    expect(grid[4][4].probability).toBe(1);
    expect(grid[4][4].impact).toBe(5);
    expect(grid[1][4]).toMatchObject({ count: 2, level: 'critical', itemIds: ['rad_1', 'rad_2'] });
  });

  it('shows only the server-recorded proposal snapshot for plan changes', () => {
    expect(parsePlanChangeDiff({})).toBeNull();
    expect(parsePlanChangeDiff({ name: 'Baseline V2' })).toBeNull();
    // A diff typed by the requester (no server payloadHash) is never presented as the plan to approve.
    expect(
      parsePlanChangeDiff({
        proposalId: 'prp_001',
        dryRunDiff: { addedTaskCount: 1, changes: [{ op: 'update', targetTitle: '只改一个日期' }] },
      })
    ).toBeNull();

    const parsed = parsePlanChangeDiff({
      proposalId: 'prp_001',
      payloadHash: 'hash_001',
      dryRunDiff: {
        addedTaskCount: 2,
        updatedTaskCount: 3,
        deletedTaskCount: 50,
        impactedTaskCount: 55,
        criticalPathChanged: true,
        projectEndDeltaHalfDays: 6,
      },
      changes: [
        { op: 'delete_task', summary: '删除任务「网关压测」' },
        { op: 'link_dep', summary: '新增依赖「设计」→「开发」' },
        { op: 'add_task', summary: '' },
      ],
    });
    expect(parsed).toMatchObject({
      proposalId: 'prp_001',
      addedTaskCount: 2,
      deletedTaskCount: 50,
      criticalPathChanged: true,
      projectEndDeltaWorkDaysText: '延后 +3 工作日',
    });
    expect(parsed?.changes).toEqual([
      { op: 'delete', summary: '删除任务「网关压测」' },
      { op: 'dependency', summary: '新增依赖「设计」→「开发」' },
    ]);
  });

  it('formats timestamps and default policy steps cleanly', () => {
    expect(formatTimestampCN(0)).toBe('-');
    expect(formatTimestampCN(Date.UTC(2026, 4, 10, 8, 30))).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/);
    const steps = buildDefaultPolicySteps('project_owner');
    expect(steps).toEqual([
      { stepOrder: 1, name: '一级审批', approverRule: 'project_owner', approverUserIds: [] },
    ]);
  });
});

describe('governance module registration and SSR rendering', () => {
  it('registers RAID workbench view (order 20) and Approval Center sidebar entry (order 25)', () => {
    const raidView = findWorkbenchView('module:raid');
    expect(raidView).toBeDefined();
    expect(raidView?.label).toBe('风险与问题');
    expect(raidView?.order).toBe(20);

    const approvalEntry = findWorkspaceSidebarEntry('module:approvals');
    expect(approvalEntry).toBeDefined();
    expect(approvalEntry?.label).toBe('审批中心');
    expect(approvalEntry?.order).toBe(25);
  });

  it('renders RAID and Approval UI cleanly with zero native <select> tags', () => {
    const snap = unpackProjectSnapshot({
      project: { id: 'prj_gov', workspaceId: 'wsp_gov', name: '治理示范项目', anchorStartSlot: 100 },
      tasks: [{ id: 'tsk_1', title: '联调核心网关', durationHalfDays: 6, allocationPct: 100 }],
    });

    const sampleItem: RAIDItemDTO = {
      id: 'rad_1',
      tenantId: 'tnt_1',
      workspaceId: 'wsp_gov',
      projectId: 'prj_gov',
      itemType: 'risk',
      title: '支付网关证书审批延期风险',
      description: '外部审批周期偏长',
      probability: 4,
      impact: 5,
      score: 20,
      level: 'critical',
      ownerId: 'usr_1',
      ownerName: '张总',
      ownerAvatarColor: '#4F46E5',
      mitigation: '准备降级联调方案',
      triggerCondition: '周五未下发',
      status: 'mitigating',
      dueDate: '2026-06-01',
      linkedTaskId: 'tsk_1',
      linkedTaskTitle: '联调核心网关',
      linkedMilestoneId: '',
      sourceRuleCode: 'RISK_MILESTONE_INVERSION',
      createdBy: 'usr_1',
      createdAtMs: 1,
      updatedAtMs: 1,
    };

    const sampleMatrix: RAIDMatrixSummaryDTO = {
      projectId: 'prj_gov',
      totalCount: 1,
      openCount: 1,
      byType: { risk: 1, issue: 0, assumption: 0, decision: 0 },
      byLevel: { low: 0, medium: 0, high: 0, critical: 1 },
      byStatus: { identified: 0, mitigating: 1, closed: 0, escalated_to_issue: 0 },
      cells: [{ probability: 4, impact: 5, score: 20, level: 'critical', count: 1, itemIds: ['rad_1'] }],
      topRisks: [sampleItem],
    };

    const samplePolicies: ApprovalPolicyDTO[] = [
      {
        id: 'app_1',
        tenantId: 'tnt_1',
        workspaceId: 'wsp_gov',
        action: 'project.complete',
        enabled: true,
        approverRule: 'project_owner',
        steps: [
          { stepOrder: 1, name: '项目负责人初审', approverRule: 'project_owner', approverUserIds: [] },
          { stepOrder: 2, name: '管理员终审', approverRule: 'workspace_admins', approverUserIds: [] },
        ],
      },
    ];

    const sampleRequest: ApprovalRequestDTO = {
      id: 'apr_1',
      tenantId: 'tnt_1',
      workspaceId: 'wsp_gov',
      projectId: 'prj_gov',
      projectCode: 'GOV',
      projectName: '治理示范项目',
      action: 'plan.change',
      targetType: 'plan_proposal',
      targetId: 'prp_1',
      title: '顺延支付联调计划 2 天',
      summary: '外部联调窗口延后',
      payload: { addedTaskCount: 1, updatedTaskCount: 2, projectEndDeltaHalfDays: 4 },
      requesterId: 'usr_2',
      requesterName: '李工',
      status: 'pending',
      currentStep: 1,
      totalSteps: 1,
      executed: false,
      executionNote: '',
      createdAtMs: 1700000000000,
      updatedAtMs: 1700000000000,
      decidedAtMs: 0,
      steps: [],
      canDecide: true,
      canCancel: false,
    };

    const htmlChunks = [
      renderToStaticMarkup(<RAIDWorkbenchView project={snap.project} />),
      renderToStaticMarkup(
        <RAIDMatrixView
          matrix={sampleMatrix}
          items={[sampleItem]}
          canWrite
          onEdit={() => {}}
          onEscalate={() => {}}
          onCreateTask={() => {}}
        />
      ),
      renderToStaticMarkup(
        <RAIDItemModal
          open
          initialItem={sampleItem}
          users={[{ id: 'usr_1', name: '张总', avatarColor: '#4F46E5' }]}
          tasks={snap.tasks}
          milestones={snap.milestones}
          saving={false}
          onClose={() => {}}
          onSubmit={async () => {}}
        />
      ),
      renderToStaticMarkup(<ApprovalCenterPage workspaceId="wsp_gov" />),
      renderToStaticMarkup(
        <ApprovalPolicyEditor
          workspaceId="wsp_gov"
          policies={samplePolicies}
          members={[{ id: 'usr_1', userId: 'usr_1', displayName: '张总', avatarColor: '#4F46E5', role: 'owner' }]}
          canEdit
          onSaved={() => {}}
        />
      ),
      renderToStaticMarkup(
        <SubmitApprovalModal
          open
          projects={[{ id: 'prj_gov', code: 'GOV', name: '治理示范项目' }]}
          submitting={false}
          onClose={() => {}}
          onSubmit={async () => {}}
        />
      ),
      renderToStaticMarkup(
        <DecideApprovalModal
          open
          request={sampleRequest}
          decision="rejected"
          submitting={false}
          onClose={() => {}}
          onConfirm={async () => {}}
        />
      ),
      renderToStaticMarkup(
        <DelegateApprovalModal
          open
          request={sampleRequest}
          members={[
            { id: 'usr_1', userId: 'usr_1', displayName: '张总', avatarColor: '#4F46E5', role: 'owner' },
            { id: 'usr_2', userId: 'usr_2', displayName: '李工', avatarColor: '#10B981', role: 'member' },
          ]}
          currentUserId="usr_1"
          submitting={false}
          onClose={() => {}}
          onConfirm={async () => {}}
        />
      ),
    ];

    for (const html of htmlChunks) {
      expect(html.length).toBeGreaterThan(20);
      expect(html).not.toContain('<select');
    }

    expect(htmlChunks[1]).toContain('5×5 概率与影响热力矩阵');
    expect(htmlChunks[1]).toContain('支付网关证书审批延期风险');
    expect(htmlChunks[4]).toContain('项目结项');
    expect(htmlChunks[5]).toContain('关联排期提案');
    expect(htmlChunks[6]).toContain('驳回审批申请');
  });
});
