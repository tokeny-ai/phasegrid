import { afterEach, describe, expect, it, vi } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import { getProjectSettingsSections } from '../registry';
import { ProjectSettingsModuleSections } from '../slots';
import { unpackProjectSnapshot } from '../../store/snapshotCodec';
import { projectStore } from '../../store/projectStore';
import { setAccessToken } from '../../store/apiClient';
import {
  buildImportFormData,
  CANONICAL_FIELD_DEFS,
  formatWorkweekMask,
  detectInteropFileKind,
  importMSPDIFile,
  importXLSXFile,
  inspectXLSXFile,
  isMppFilename,
  mintInteropConfirmToken,
  MPP_GUIDANCE_MESSAGE,
  parseContentDispositionFilename,
} from './api';
import { InteropSettingsPanel } from './InteropSettingsPanel';
import { MSPDIImportExtras } from './MSPDIImportExtras';
import './register';

const sampleSnapshot = unpackProjectSnapshot({
  project: { id: 'prj_interop_1', code: 'INT-1', name: '互通演示项目', anchorStartSlot: 100 },
  tasks: [{ id: 'tsk_1', title: '任务A' }],
});

describe('interop module', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    setAccessToken('');
  });

  it('registers the interop ProjectSettingsSection at order 20', () => {
    const sections = getProjectSettingsSections();
    const interopSec = sections.find((s) => s.id === 'interop');
    expect(interopSec).toBeDefined();
    expect(interopSec?.order).toBe(20);
    expect(interopSec?.title).toBe('Excel / MS Project 导入导出');

    const html = renderToStaticMarkup(
      <ProjectSettingsModuleSections project={sampleSnapshot.project} />
    );
    expect(html).toContain('Excel / MS Project 导入导出');
  });

  it('detects file formats and exposes exact Chinese .mpp save-as-XML guidance', () => {
    expect(detectInteropFileKind('plan.xlsx')).toBe('xlsx');
    expect(detectInteropFileKind('PLAN.XLSX')).toBe('xlsx');
    expect(detectInteropFileKind('schedule.xml')).toBe('xml');
    expect(detectInteropFileKind('legacy.mpp')).toBe('mpp');
    expect(detectInteropFileKind('notes.csv')).toBe('unsupported');
    expect(isMppFilename('Project1.MPP')).toBe(true);
    expect(isMppFilename('Project1.xml')).toBe(false);
    expect(MPP_GUIDANCE_MESSAGE).toBe(
      'MS Project 专有二进制 .mpp 格式暂不支持直接解析，请在 MS Project 中点击「文件 → 另存为 → XML 格式 (*.xml)」后再上传导入'
    );
    expect(CANONICAL_FIELD_DEFS.some((f) => f.key === 'title' && f.required)).toBe(true);
  });

  it('parses Content-Disposition filenames and builds clean import FormData', () => {
    expect(
      parseContentDispositionFilename('attachment; filename="INT-1_schedule.xlsx"', 'fallback.xlsx')
    ).toBe('INT-1_schedule.xlsx');
    expect(
      parseContentDispositionFilename("attachment; filename*=UTF-8''%E8%AE%A1%E5%88%92.xml", 'f.xml')
    ).toBe('计划.xml');
    expect(parseContentDispositionFilename(null, 'fallback.xlsx')).toBe('fallback.xlsx');

    const file = new File([new Uint8Array([80, 75, 3, 4])], 'plan.xlsx');
    const fd = buildImportFormData(file, {
      sheetName: '任务计划',
      mapping: { title: '任务标题', wbsCode: 'WBS编号', status: '' },
    });
    expect(fd.get('sheetName')).toBe('任务计划');
    expect(JSON.parse(String(fd.get('mapping')))).toEqual({
      title: '任务标题',
      wbsCode: 'WBS编号',
    });
  });

  it('calls inspect, dry-run/commit import, and L2 confirm-token endpoints with proper headers', async () => {
    setAccessToken('jwt_test_token');
    const fetchMock = vi.fn().mockImplementation(async (url: string, init?: RequestInit) => {
      if (url.endsWith('/import/xlsx/inspect')) {
        return new Response(
          JSON.stringify({
            ok: true,
            data: {
              sheets: ['任务计划', '里程碑', '资源与分配'],
              selectedSheet: '任务计划',
              headers: ['WBS编号', '任务标题'],
              sampleRows: [['1', '初始化']],
              totalRows: 1,
              suggestedMapping: { wbsCode: 'WBS编号', title: '任务标题' },
            },
          }),
          { status: 200, headers: { 'content-type': 'application/json' } }
        );
      }
      if (url.endsWith('/api/v1/auth/confirm-token')) {
        return new Response(
          JSON.stringify({ ok: true, data: { confirmToken: 'phg_cfm_v1.1.n.sig' } }),
          { status: 200, headers: { 'content-type': 'application/json' } }
        );
      }
      if (url.includes('/import/xlsx') || url.includes('/import/mspdi')) {
        const hdrs = init?.headers as Record<string, string> | undefined;
        return new Response(
          JSON.stringify({
            ok: true,
            data: {
              dryRun: url.includes('dryRun=true'),
              format: url.includes('/mspdi') ? 'mspdi' : 'xlsx',
              addedCount: 4,
              updatedCount: 0,
              unchangedCount: 0,
              conflictCount: 0,
              depCount: 2,
              milestoneCount: 1,
              newRev: hdrs?.['X-PhaseGrid-Confirm-Token'] ? 9 : undefined,
              confirmRequired: true,
              paramsHash: 'hash_abc',
              previewItems: [],
            },
          }),
          { status: 200, headers: { 'content-type': 'application/json' } }
        );
      }
      return new Response('{}', { status: 404 });
    });
    vi.stubGlobal('fetch', fetchMock);

    const xlsxFile = new File([new Uint8Array([80, 75, 3, 4])], 'plan.xlsx');
    const insp = await inspectXLSXFile('prj_1', xlsxFile);
    expect(insp.selectedSheet).toBe('任务计划');
    expect(insp.suggestedMapping.title).toBe('任务标题');

    const tok = await mintInteropConfirmToken('project.import_xlsx', 'prj_1', 'hash_abc');
    expect(tok).toBe('phg_cfm_v1.1.n.sig');

    const commitRes = await importXLSXFile('prj_1', xlsxFile, {
      dryRun: false,
      sheetName: '任务计划',
      mapping: { title: '任务标题' },
      confirmToken: tok,
    });
    expect(commitRes.newRev).toBe(9);

    const xmlFile = new File(['<Project/>'], 'plan.xml');
    const mspDry = await importMSPDIFile('prj_1', xmlFile, { dryRun: true });
    expect(mspDry.format).toBe('mspdi');
    expect(mspDry.addedCount).toBe(4);
  });

  it('renders offline notice in sandbox mode and full export/import UI with zero native select in online mode', () => {
    const baseState = projectStore.getState();

    // Sandbox mode
    const spy = vi
      .spyOn(projectStore, 'getState')
      .mockReturnValue({ ...baseState, runtimeMode: 'sandbox' });
    const offlineHtml = renderToStaticMarkup(
      <InteropSettingsPanel project={sampleSnapshot.project} />
    );
    expect(offlineHtml).toContain('interop-offline-notice');
    expect(offlineHtml).toContain('本地沙盒模式');

    // Online mode (writable)
    spy.mockReturnValue({
      ...baseState,
      runtimeMode: 'online',
      canWrite: true,
      isProjectReadOnly: false,
    });
    const onlineHtml = renderToStaticMarkup(
      <InteropSettingsPanel project={sampleSnapshot.project} />
    );
    expect(onlineHtml).toContain('导出 Excel (.xlsx)');
    expect(onlineHtml).toContain('导出 MS Project (.xml)');
    expect(onlineHtml).toContain('Excel (.xlsx)');
    expect(onlineHtml).toContain('MS Project (.xml)');
    expect(onlineHtml).toContain('interop-dropzone');
    expect(onlineHtml).not.toMatch(/<select\b/i);

    // Online mode (read-only / viewer): export remains available, import wizard replaced by notice
    spy.mockReturnValue({
      ...baseState,
      runtimeMode: 'online',
      canWrite: false,
      isProjectReadOnly: false,
    });
    const readonlyHtml = renderToStaticMarkup(
      <InteropSettingsPanel project={sampleSnapshot.project} />
    );
    expect(readonlyHtml).toContain('导出 Excel (.xlsx)');
    expect(readonlyHtml).toContain('导出 MS Project (.xml)');
    expect(readonlyHtml).toContain('interop-import-readonly-notice');
    expect(readonlyHtml).not.toContain('interop-dropzone');
  });

  it('sends the MS Project calendar/baseline choices and shows them as toggles in the preview', () => {
    const fd = buildImportFormData(new File(['<Project/>'], 'plan.xml'), {
      mspdi: { importCalendar: false, importBaseline: true },
    });
    expect(fd.get('importCalendar')).toBe('false');
    expect(fd.get('importBaseline')).toBe('true');
    expect(buildImportFormData(new File(['<Project/>'], 'plan.xml')).get('importCalendar')).toBeNull();

    expect(formatWorkweekMask(126)).toBe('周一、二、三、四、五、六');
    expect(formatWorkweekMask(0)).toBe('无工作日');

    const html = renderToStaticMarkup(
      <MSPDIImportExtras
        calendar={{
          name: 'MS Project 日历（六天工作制）',
          workweekMask: 126,
          currentWorkweekMask: 62,
          exceptionDayCount: 2,
          changedDayCount: 40,
          apply: true,
        }}
        baseline={{ name: 'MS Project 基线', taskCount: 5, setAsActive: true, apply: false }}
        options={{ importCalendar: true, importBaseline: false }}
        disabled={false}
        onChange={() => {}}
      />
    );
    expect(html).toContain('interop-mspdi-calendar-toggle');
    expect(html).toContain('导入工作日历「MS Project 日历（六天工作制）」');
    expect(html).toContain('当前为 周一、二、三、四、五');
    expect(html).toMatch(/data-testid="interop-mspdi-calendar-toggle"[^>]*checked/);
    expect(html).toContain('导入基线「MS Project 基线」');
    expect(html).not.toMatch(/data-testid="interop-mspdi-baseline-toggle"[^>]*checked/);

    expect(
      renderToStaticMarkup(
        <MSPDIImportExtras
          options={{ importCalendar: true, importBaseline: true }}
          disabled={false}
          onChange={() => {}}
        />
      )
    ).toBe('');
  });
});
