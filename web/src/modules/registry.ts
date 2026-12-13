// Frontend extension points for feature modules (D09 §2.1-4).
//
// Every module lives in `src/modules/<name>/` and exposes a `register.ts(x)` that main.tsx imports eagerly
// (import.meta.glob) before the app renders. A register file only calls the register* functions below;
// core screens render whatever is registered, sorted by `order`, and render nothing when it is empty.

import type { ComponentType } from 'react';
import type { LucideIcon } from 'lucide-react';
import type { ProjectMeta, TaskEntity } from '../types/domain';

export interface TaskDetailSectionProps {
  task: TaskEntity;
  project: ProjectMeta;
}

/** A section appended to the task detail drawer (after the built-in fields, before activity). */
export interface TaskDetailSection {
  id: string;
  title: string;
  order: number;
  component: ComponentType<TaskDetailSectionProps>;
}

export interface WorkbenchViewProps {
  project: ProjectMeta;
}

/** A project view tab appended after 甘特图/树表/路线图/看板; its store/URL id is `module:<id>`. */
export interface WorkbenchView {
  id: string;
  label: string;
  icon: LucideIcon;
  order: number;
  component: ComponentType<WorkbenchViewProps>;
}

export interface WorkspaceSidebarPageProps {
  workspaceId: string;
}

/** A workspace navigation entry rendering a page in the workspace main area; its route is `/workspace/module:<id>`. */
export interface WorkspaceSidebarEntry {
  id: string;
  label: string;
  icon: LucideIcon;
  order: number;
  component: ComponentType<WorkspaceSidebarPageProps>;
}

export interface TopbarSlotProps {
  surface: 'workspace' | 'workbench';
}

/** A compact widget rendered in both top bars, left of the credits pill (e.g. notification bell). */
export interface TopbarSlot {
  id: string;
  order: number;
  component: ComponentType<TopbarSlotProps>;
}

export interface ProjectSettingsSectionProps {
  project: ProjectMeta;
}

/** A section of the 「项目扩展设置」 dialog opened from the workbench 工具 menu. */
export interface ProjectSettingsSection {
  id: string;
  title: string;
  order: number;
  component: ComponentType<ProjectSettingsSectionProps>;
}

const MODULE_ID_RE = /^[a-z][a-z0-9-]{1,39}$/;

class Registry<T extends { id: string; order: number }> {
  private items: T[] = [];
  private sorted: readonly T[] = [];

  constructor(private readonly kind: string) {}

  register(item: T): () => void {
    if (!MODULE_ID_RE.test(item.id)) {
      throw new Error(`[modules] ${this.kind} id "${item.id}" must match ${MODULE_ID_RE}`);
    }
    if (this.items.some((x) => x.id === item.id)) {
      throw new Error(`[modules] duplicate ${this.kind} id "${item.id}"`);
    }
    this.items = [...this.items, item];
    this.resort();
    return () => {
      this.items = this.items.filter((x) => x !== item);
      this.resort();
    };
  }

  /** Stable, order-sorted snapshot (same array identity until the registry changes). */
  list(): readonly T[] {
    return this.sorted;
  }

  private resort(): void {
    this.sorted = [...this.items].sort((a, b) => a.order - b.order || a.id.localeCompare(b.id));
  }
}

const taskDetailSections = new Registry<TaskDetailSection>('task detail section');
const workbenchViews = new Registry<WorkbenchView>('workbench view');
const workspaceSidebarEntries = new Registry<WorkspaceSidebarEntry>('workspace sidebar entry');
const topbarSlots = new Registry<TopbarSlot>('topbar slot');
const projectSettingsSections = new Registry<ProjectSettingsSection>('project settings section');

export const registerTaskDetailSection = (s: TaskDetailSection) => taskDetailSections.register(s);
export const registerWorkbenchView = (v: WorkbenchView) => workbenchViews.register(v);
export const registerWorkspaceSidebarEntry = (e: WorkspaceSidebarEntry) => workspaceSidebarEntries.register(e);
export const registerTopbarSlot = (s: TopbarSlot) => topbarSlots.register(s);
export const registerProjectSettingsSection = (s: ProjectSettingsSection) => projectSettingsSections.register(s);

export const getTaskDetailSections = () => taskDetailSections.list();
export const getWorkbenchViews = () => workbenchViews.list();
export const getWorkspaceSidebarEntries = () => workspaceSidebarEntries.list();
export const getTopbarSlots = () => topbarSlots.list();
export const getProjectSettingsSections = () => projectSettingsSections.list();

export const MODULE_KEY_PREFIX = 'module:';

/** `module:<id>` key used for a module workbench view (store activeView / ?view=) or workspace section. */
export function moduleKey(id: string): `module:${string}` {
  return `${MODULE_KEY_PREFIX}${id}`;
}

/** Returns the module id of a `module:<id>` key, or null for built-in keys. */
export function moduleIdFromKey(key: string): string | null {
  return key.startsWith(MODULE_KEY_PREFIX) ? key.slice(MODULE_KEY_PREFIX.length) : null;
}

export function findWorkbenchView(key: string): WorkbenchView | undefined {
  const id = moduleIdFromKey(key);
  return id ? workbenchViews.list().find((v) => v.id === id) : undefined;
}

export function findWorkspaceSidebarEntry(key: string): WorkspaceSidebarEntry | undefined {
  const id = moduleIdFromKey(key);
  return id ? workspaceSidebarEntries.list().find((e) => e.id === id) : undefined;
}
