// Responsive layout coordinator (D07 §6.4.3 & T-09):
// Guarantees Gantt net canvas width >= 640px across 1024px .. 2560px viewports,
// automatically collapsing left project sidebar and shrinking Gantt left WBS tree <= 180px
// when the 380px right drawer (AI Copilot or Task Detail) opens on 1280x720 ~ 1599px screens.

export interface ResponsiveLayoutMetrics {
  projectSidebarWidth: number;
  projectSidebarCollapsed: boolean;
  ganttTreeWidth: number;
  ganttTreeCompact: boolean;
  rightDrawerWidth: number;
  ganttCanvasWidth: number;
}

export const RIGHT_DRAWER_WIDTH = 380;
export const MIN_GANTT_CANVAS_WIDTH = 640;

export function computeResponsiveLayout(
  viewportWidth: number,
  rightDrawerOpen: boolean,
  userSidebarCollapsed: boolean,
  userPreferredTreeWidth = 340,
  forceExpandTreeOnSmall = false
): ResponsiveLayoutMetrics {
  // 0. Narrow tablet & mobile (< 768px): keep left sidebar as slide-over drawer & drawers overlaid
  if (viewportWidth < 768) {
    return {
      projectSidebarWidth: 0,
      projectSidebarCollapsed: true,
      ganttTreeWidth: 0,
      ganttTreeCompact: true,
      rightDrawerWidth: 0,
      ganttCanvasWidth: Math.max(320, viewportWidth),
    };
  }

  // 0.5. Portrait tablet (768px .. 1023px): icon rail only when closed, 0 when drawer opens
  if (viewportWidth < 1024) {
    const sidebarW = rightDrawerOpen ? 0 : 48;
    const treeW = rightDrawerOpen ? 0 : 180;
    return {
      projectSidebarWidth: sidebarW,
      projectSidebarCollapsed: true,
      ganttTreeWidth: treeW,
      ganttTreeCompact: true,
      rightDrawerWidth: rightDrawerOpen ? Math.min(RIGHT_DRAWER_WIDTH, viewportWidth) : 0,
      ganttCanvasWidth: Math.max(360, viewportWidth - sidebarW - treeW),
    };
  }

  const safeVw = Math.max(1024, viewportWidth);
  const drawerW = rightDrawerOpen ? RIGHT_DRAWER_WIDTH : 0;

  // 1. Wide desktop (>= 1600px)
  if (safeVw >= 1600) {
    const sidebarCollapsed = userSidebarCollapsed;
    const sidebarW = sidebarCollapsed ? 48 : 220;
    const maxTreeAllowed = Math.max(180, safeVw - sidebarW - drawerW - MIN_GANTT_CANVAS_WIDTH);
    const treeW = Math.min(Math.max(220, userPreferredTreeWidth), Math.min(440, maxTreeAllowed));
    return {
      projectSidebarWidth: sidebarW,
      projectSidebarCollapsed: sidebarCollapsed,
      ganttTreeWidth: treeW,
      ganttTreeCompact: treeW <= 200,
      rightDrawerWidth: drawerW,
      ganttCanvasWidth: safeVw - sidebarW - treeW - drawerW,
    };
  }

  // 2. Mainstream laptop (1280px ~ 1599px, including 1280x720 & 1440x900)
  if (safeVw >= 1280) {
    if (rightDrawerOpen) {
      // Hard rule: auto-collapse left project sidebar and shrink Gantt left tree to <= 180px!
      const sidebarW = 0; // Collapsed to 0px (expandable via top toolbar icon) -> 1280 - 0 - 180 - 380 = 720px >= 640px!
      const maxTree = Math.min(180, safeVw - sidebarW - drawerW - MIN_GANTT_CANVAS_WIDTH);
      const treeW = Math.max(156, maxTree);
      return {
        projectSidebarWidth: sidebarW,
        projectSidebarCollapsed: true,
        ganttTreeWidth: treeW,
        ganttTreeCompact: true,
        rightDrawerWidth: drawerW,
        ganttCanvasWidth: safeVw - sidebarW - treeW - drawerW,
      };
    }
    const sidebarCollapsed = userSidebarCollapsed;
    const sidebarW = sidebarCollapsed ? 48 : 208;
    const maxTreeAllowed = Math.max(200, safeVw - sidebarW - MIN_GANTT_CANVAS_WIDTH);
    const treeW = Math.min(Math.max(240, userPreferredTreeWidth), Math.min(340, maxTreeAllowed));
    return {
      projectSidebarWidth: sidebarW,
      projectSidebarCollapsed: sidebarCollapsed,
      ganttTreeWidth: treeW,
      ganttTreeCompact: treeW <= 200,
      rightDrawerWidth: 0,
      ganttCanvasWidth: safeVw - sidebarW - treeW,
    };
  }

  // 3. Compact split-screen / 1024x768 (1024px ~ 1279px)
  if (rightDrawerOpen) {
    // 1024 - 0 - 0 - 380 = 644px >= 640px!
    const treeW = forceExpandTreeOnSmall
      ? Math.max(0, safeVw - drawerW - MIN_GANTT_CANVAS_WIDTH)
      : 0;
    return {
      projectSidebarWidth: 0,
      projectSidebarCollapsed: true,
      ganttTreeWidth: treeW,
      ganttTreeCompact: true,
      rightDrawerWidth: drawerW,
      ganttCanvasWidth: safeVw - treeW - drawerW,
    };
  }

  const sidebarCollapsed = userSidebarCollapsed;
  const sidebarW = sidebarCollapsed ? 48 : 200;
  const maxTreeAllowed = Math.max(180, safeVw - sidebarW - MIN_GANTT_CANVAS_WIDTH);
  const treeW = Math.min(240, maxTreeAllowed);
  return {
    projectSidebarWidth: sidebarW,
    projectSidebarCollapsed: sidebarCollapsed,
    ganttTreeWidth: treeW,
    ganttTreeCompact: treeW <= 200,
    rightDrawerWidth: 0,
    ganttCanvasWidth: safeVw - sidebarW - treeW,
  };
}
