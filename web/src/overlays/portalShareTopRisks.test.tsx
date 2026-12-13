import { afterEach, describe, expect, it, vi } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import { projectStore } from '../store/projectStore';
import { PortalShareModal } from './WorkstationModals';

const TOGGLE_TEXT = '展示 Top 5 未关闭风险与问题';

describe('PortalShareModal top risks toggle', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('offers the top-risks toggle online, unchecked by default', () => {
    const base = projectStore.getState();
    vi.spyOn(projectStore, 'getState').mockReturnValue({ ...base, runtimeMode: 'online' });
    const html = renderToStaticMarkup(<PortalShareModal open onClose={() => {}} />);
    const at = html.indexOf(TOGGLE_TEXT);
    expect(at).toBeGreaterThan(0);
    const input = html.slice(html.lastIndexOf('<input', at), at);
    expect(input).toContain('type="checkbox"');
    expect(input).not.toContain('checked');
  });

  it('hides the toggle in sandbox mode, which has no RAID register', () => {
    const base = projectStore.getState();
    vi.spyOn(projectStore, 'getState').mockReturnValue({ ...base, runtimeMode: 'sandbox' });
    const html = renderToStaticMarkup(<PortalShareModal open onClose={() => {}} />);
    expect(html).not.toContain(TOGGLE_TEXT);
  });
});
