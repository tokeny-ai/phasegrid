import React, { useMemo } from 'react';
import { SpaceSwitcher as UiSpaceSwitcher, type WorkspaceSpaceItem } from '@tokeny/ui';
import type { WorkspaceSummaryItem } from '../types/domain';

export interface SpaceSwitcherProps {
  workspaces: WorkspaceSummaryItem[];
  linkedWorkspaces?: WorkspaceSummaryItem[];
  currentWorkspaceId: string;
  switching?: boolean;
  onSelect: (workspaceId: string) => void;
  onCreateTeam: () => void;
  onManageTeam?: (workspaceId: string) => void;
}

export const SpaceSwitcher: React.FC<SpaceSwitcherProps> = ({
  workspaces,
  linkedWorkspaces = [],
  currentWorkspaceId,
  switching = false,
  onSelect,
  onCreateTeam,
}) => {
  const spaces = useMemo<WorkspaceSpaceItem[]>(() => {
    const seen = new Set<string>();
    const merged: WorkspaceSpaceItem[] = [];
    for (const w of workspaces) {
      if (seen.has(w.id)) continue;
      seen.add(w.id);
      merged.push({
        id: w.id,
        name: w.name,
        kind: w.isPersonal ? 'personal' : 'team',
        memberCount: w.memberCount,
        roleLabel: w.isPersonal ? '私有' : `${w.projectCount} 项目`,
      });
    }
    for (const lw of linkedWorkspaces) {
      if (seen.has(lw.id)) continue;
      seen.add(lw.id);
      merged.push({
        id: lw.id,
        name: lw.name,
        kind: lw.isPersonal ? 'personal' : 'team',
        memberCount: lw.memberCount,
        roleLabel: lw.isPersonal ? '私有' : `${lw.projectCount} 项目`,
        linked: true,
      });
    }
    return merged;
  }, [workspaces, linkedWorkspaces]);

  if (spaces.length === 0) return null;

  return (
    <div
      data-testid="space-switcher-trigger"
      aria-busy={switching}
      className="border-t border-line bg-surface px-2.5 py-2"
    >
      <UiSpaceSwitcher
        spaces={spaces}
        activeId={currentWorkspaceId}
        onSelect={onSelect}
        onCreateTeam={onCreateTeam}
      />
    </div>
  );
};
