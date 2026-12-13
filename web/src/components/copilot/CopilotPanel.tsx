import React, { useEffect, useMemo, useRef, useState } from 'react';
import {
  ArrowUp,
  Coins,
  ExternalLink,
  FileText,
  GitCompare,
  ImagePlus,
  ListTree,
  MousePointerClick,
  Route,
  Square,
  Users,
  X,
} from 'lucide-react';
import {
  claimProposalToken,
  confirmProposal,
  loadProviderSettings,
  rejectProposal,
  saveProviderSettings,
  streamProjectAgent,
  type AgentRequest,
  type ProviderSettings,
} from '../../lib/copilotApi';
import {
  ACCEPTED_IMAGE_TYPES,
  MAX_MESSAGE_IMAGES,
  encodeImageAttachment,
  imagesForRetry,
  type ComposerImage,
} from '../../lib/copilotImages';
import { loadManagedModel, saveManagedModel } from '../../lib/copilotPrefs';
import { readSSEStream } from '../../lib/copilotSSE';
import {
  activeSession,
  appendTurn,
  branchSession,
  clearSession,
  copilotScopeKey,
  createSession,
  deleteSession,
  makeId,
  patchTurn,
  renameSession,
  switchSession,
  type ChatTurn,
} from '../../lib/copilotSessions';
import {
  blocksText,
  finalizeBlocks,
  initialRunState,
  parseProposal,
  reduceRunEvent,
  setProposalStatus,
  type DonePayload,
  type ProposalStatus,
  type RunEffect,
  type RunState,
} from '../../lib/copilotTimeline';
import { useEscapeLayer } from '../../shared/escapeStack';
import { toSafeExternalHref } from '../../shared/security';
import { DEFAULT_TOKENY_RECHARGE_URL } from '../../shared/statusTheme';
import { ApprovalSubmittedError, PhaseGridApiError } from '../../store/apiClient';
import { projectStore, useProjectStore } from '../../store/projectStore';
import type { AIModelInfoDTO } from '../../types/domain';
import { CopilotHeader } from './CopilotHeader';
import { CopilotModelSelect } from './CopilotModelSelect';
import { CopilotProposalCard } from './CopilotProposalCard';
import { CopilotSettings, type ByokDraft } from './CopilotSettings';
import { CopilotTurnList, INSUFFICIENT_CREDITS, type ProposalBlock } from './CopilotTimeline';
import { useCopilotSessions } from './useCopilotSessions';

export interface CopilotPanelProps {
  open: boolean;
  docked: boolean;
  /** Narrow screens show the panel full-screen without a dock toggle. */
  canToggleDock: boolean;
  onToggleDock: () => void;
  onClose: () => void;
  onStreamingChange: (streaming: boolean) => void;
}

/** The single in-flight agent run. */
interface ActiveRun {
  id: string;
  controller: AbortController;
  sessionId: string;
  turnId: string;
  scopeKey: string;
  state: RunState;
  frame: number | null;
  done?: DonePayload;
  error?: { code?: string; message: string };
}

interface QueuedMessage {
  id: string;
  prompt: string;
  images: ComposerImage[];
}

const IMAGE_ONLY_PROMPT = '请识别图片中的计划内容（阶段、任务、工期、依赖），整理成当前项目的排期变更提案。';
const NO_VISION_HINT = '当前模型不支持识图，请切换到支持图片的模型';
const NO_CREDITS_MESSAGE = '当前 Tokeny 账户可用积分不足，充值后即可继续使用 AI 助手。';
const REGENERATE_PROMPT = '项目排期已更新，请基于最新排期重新生成上一份变更提案。';

const STARTER_PROMPTS: ReadonlyArray<{
  label: string;
  prompt: string;
  icon: React.ComponentType<{ className?: string }>;
  needsImage?: boolean;
}> = [
  {
    label: '拆解项目排期',
    icon: ListTree,
    prompt:
      '拆解企业级单点登录与多角色权限体系重构排期：含统一认证接入、四级空间角色权限管控、实时会话权限同步与上线验收测试，给出阶段、任务、工期和依赖。',
  },
  {
    label: '关键路径与工期优化',
    icon: Route,
    prompt: '分析当前项目关键路径与里程碑排期风险，并给出可执行的工期优化建议；需要调整时生成变更提案。',
  },
  {
    label: '生成对外进度周报',
    icon: FileText,
    prompt: '基于当前最新里程碑与任务完成度，生成隐藏内部备注、可直接发给客户的进度周报。',
  },
  {
    label: '检查成员负载',
    icon: Users,
    prompt: '检查成员的任务负载，找出过度分配或闲置的人员，并建议如何重新分配。',
  },
  {
    label: '对比基线偏差',
    icon: GitCompare,
    prompt: '对比当前计划与基线，列出延期最多的任务和受影响的里程碑，说明原因。',
  },
  {
    label: '按图片生成计划',
    icon: ImagePlus,
    needsImage: true,
    prompt: '按图片中的计划表或白板内容生成项目排期：保留阶段、任务、工期和依赖关系。',
  },
];

const TASK_ACTIONS: ReadonlyArray<{ label: string; prompt: string }> = [
  { label: '拆解子任务', prompt: '把这个任务拆解为子任务，估算工期并理顺依赖。' },
  { label: '分析延期风险', prompt: '分析这个任务的依赖与延期风险，说明对关键路径和里程碑的影响。' },
  { label: '压缩工期', prompt: '调整这个任务及其上下游的排期，尽量缩短关键路径。' },
];

const CREDIT_ERROR_CODES: Record<string, true> = {
  INSUFFICIENT_CREDITS: true,
  INSUFFICIENT_BALANCE: true,
  PHG_QUOTA_AI_INSUFFICIENT_POINTS: true,
};

function isInsufficientCredits(code?: string, status?: number, text?: string): boolean {
  if (status === 402 || (code && Object.hasOwn(CREDIT_ERROR_CODES, code))) return true;
  return Boolean(text && /INSUFFICIENT_CREDITS|INSUFFICIENT_BALANCE|积分不足|余额不足/.test(text));
}

function formatRunError(err: unknown, run: ActiveRun): { message: string; code?: string } {
  const apiErr = err instanceof PhaseGridApiError ? err : undefined;
  const code = run.error?.code ?? apiErr?.code;
  const message = run.error?.message ?? (err instanceof Error ? err.message : String(err));
  if (isInsufficientCredits(code, apiErr?.status, message)) return { code: INSUFFICIENT_CREDITS, message: NO_CREDITS_MESSAGE };
  if (apiErr?.status === 429 && apiErr.retryAfterSeconds) {
    return { code, message: `请求过于频繁，请在 ${apiErr.retryAfterSeconds} 秒后重试。` };
  }
  if (err instanceof TypeError && !run.error) return { code, message: '无法连接序格服务，请检查网络后重试。' };
  return { code, message: message || '智能体执行失败，请重试。' };
}

export const CopilotPanel: React.FC<CopilotPanelProps> = (props) => {
  const { open, docked, canToggleDock, onToggleDock, onClose } = props;
  const runtimeMode = useProjectStore((s) => s.runtimeMode);
  const authenticatedOnline = useProjectStore((s) => s.authenticatedOnline);
  const authConfig = useProjectStore((s) => s.authConfig);
  const aiQuota = useProjectStore((s) => s.aiQuota);
  const storeModel = useProjectStore((s) => s.selectedAiModel);
  const workspaceId = useProjectStore((s) => s.workspaceId);
  const userId = useProjectStore((s) => s.currentUser.id);
  const tokenyBound = useProjectStore((s) => s.currentUser.tokenyBound);
  const projectId = useProjectStore((s) => s.projectMeta.id);
  const projectName = useProjectStore((s) => s.projectMeta.name);
  const canWrite = useProjectStore((s) => s.canWrite);
  const selectedTaskId = useProjectStore((s) => s.selectedTaskId);
  const selectedTaskTitle = useProjectStore((s) => (s.selectedTaskId ? s.tasksById[s.selectedTaskId]?.title ?? '' : ''));
  const storeProposal = useProjectStore((s) => s.activeAIProposal);

  const online = runtimeMode === 'online';
  const managed = Boolean(authConfig.saasMode || authConfig.managedAiOnly || authConfig.ssoEnabled);
  const rechargeUrl =
    toSafeExternalHref(aiQuota?.rechargeUrl || authConfig.rechargeUrl || '') || DEFAULT_TOKENY_RECHARGE_URL;

  const scopeKey = copilotScopeKey(workspaceId && userId ? `${workspaceId}/${userId}` : workspaceId, projectId);
  const { bucket, bucketKey, update } = useCopilotSessions(scopeKey);
  const session = activeSession(bucket);

  const [prompt, setPrompt] = useState('');
  const [attachments, setAttachments] = useState<ComposerImage[]>([]);
  const [dragActive, setDragActive] = useState(false);
  const [busy, setBusy] = useState(false);
  const [headline, setHeadline] = useState('');
  const [notice, setNotice] = useState<string | null>(null);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [provider, setProvider] = useState<ProviderSettings | null>(null);
  const [providerSaving, setProviderSaving] = useState(false);
  const [pendingAfterSetup, setPendingAfterSetup] = useState<{ prompt: string; images: ComposerImage[] } | null>(null);
  const [managedModel, setManagedModel] = useState(() => loadManagedModel() || storeModel);
  const [followUps, setFollowUps] = useState<QueuedMessage[]>([]);
  const [excludedSelection, setExcludedSelection] = useState('');
  const [proposalBusy, setProposalBusy] = useState<Record<string, 'apply' | 'reject'>>({});

  const runRef = useRef<ActiveRun | null>(null);
  const followUpsRef = useRef<QueuedMessage[]>([]);
  /** Confirm tokens of this tab's proposals; never persisted (re-claimed after a reload). */
  const tokensRef = useRef(new Map<string, string>());
  const imageInputRef = useRef<HTMLInputElement>(null);
  const scrollRef = useRef<HTMLDivElement>(null);
  const rootRef = useRef<HTMLDivElement>(null);
  const stickToBottomRef = useRef(true);
  const noticeTimerRef = useRef<number | null>(null);

  // Async run code reads the latest props and scope through these.
  const propsRef = useRef(props);
  propsRef.current = props;
  const bucketRef = useRef(bucket);
  bucketRef.current = bucket;
  const scopeRef = useRef(bucketKey);
  scopeRef.current = bucketKey;

  // An unknown provider state (still loading, or the endpoint failed) lets the server decide.
  const byokReady = managed || !online || provider === null || Boolean(provider.configured);

  const managedModels = useMemo<AIModelInfoDTO[]>(() => {
    // Older servers list bare ids; newer ones send catalog objects.
    const raw = (aiQuota?.models ?? []) as ReadonlyArray<string | AIModelInfoDTO>;
    const list = raw
      .map((m) => (typeof m === 'string' ? { id: m } : m))
      .filter((m) => Boolean(m && m.id));
    return list.length > 0 ? list : [{ id: aiQuota?.defaultModel || authConfig.defaultAiModel || 'deepseek-chat' }];
  }, [aiQuota, authConfig.defaultAiModel]);
  const defaultModel = aiQuota?.defaultModel || authConfig.defaultAiModel || '';
  const model = managedModels.some((m) => m.id === managedModel)
    ? managedModel
    : managedModels.some((m) => m.id === defaultModel)
      ? defaultModel
      : managedModels[0].id;
  const modelInfo = managedModels.find((m) => m.id === model);
  const modelVision = modelInfo?.vision ?? modelInfo?.capabilities?.input_image;
  const modelRejectsImages = managed && modelVision === false;
  const depleted = managed && authenticatedOnline && Boolean(aiQuota?.configured) && (aiQuota?.totalAvailablePoints ?? 1) <= 0;

  const selectionKey = selectedTaskId ?? '';
  const activeSelection =
    selectedTaskId && selectedTaskTitle && selectionKey !== excludedSelection ? selectedTaskId : null;

  // Quota (managed) or the workspace's own model settings (BYOK) are read when the panel opens.
  useEffect(() => {
    if (!open || !online || !authenticatedOnline) return;
    if (managed || tokenyBound) void projectStore.fetchAIQuota();
    if (managed || !workspaceId) return;
    let cancelled = false;
    loadProviderSettings(workspaceId)
      .then((cfg) => {
        if (!cancelled) setProvider(cfg);
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [open, online, authenticatedOnline, managed, tokenyBound, workspaceId]);

  const showNotice = (text: string) => {
    setNotice(text);
    if (noticeTimerRef.current !== null) window.clearTimeout(noticeTimerRef.current);
    noticeTimerRef.current = window.setTimeout(() => setNotice(null), 3600);
  };

  const setFollowUpQueue = (next: QueuedMessage[]) => {
    followUpsRef.current = next;
    setFollowUps(next);
  };

  /** Moves queued messages back into the composer (ahead of any draft). */
  const restoreFollowUps = () => {
    const queued = followUpsRef.current;
    if (queued.length === 0) return;
    setFollowUpQueue([]);
    const restored = queued.map((q) => q.prompt).join('\n\n');
    setPrompt((cur) => (cur.trim() ? `${restored}\n\n${cur}` : restored));
    const images = queued.flatMap((q) => q.images);
    if (images.length > 0) setAttachments((cur) => [...images, ...cur].slice(0, MAX_MESSAGE_IMAGES));
  };

  // ------------------------------------------------------------------------------------------
  // Run lifecycle
  // ------------------------------------------------------------------------------------------

  const flushRun = (run: ActiveRun) => {
    if (run.frame !== null) {
      cancelAnimationFrame(run.frame);
      run.frame = null;
    }
    const { blocks } = run.state;
    update((b) => patchTurn(b, run.sessionId, run.turnId, (t) => ({ ...t, blocks })));
    setHeadline(run.state.headline);
  };

  // At most one transcript write per animation frame, so token deltas do not re-render per token.
  const scheduleFlush = (run: ActiveRun) => {
    if (run.frame !== null) return;
    run.frame = requestAnimationFrame(() => {
      run.frame = null;
      if (runRef.current === run) flushRun(run);
    });
  };

  const releaseRun = (run: ActiveRun) => {
    if (run.frame !== null) cancelAnimationFrame(run.frame);
    run.frame = null;
    runRef.current = null;
    setBusy(false);
    setHeadline('');
    propsRef.current.onStreamingChange(false);
    if (managed) void projectStore.fetchAIQuota();
  };

  const handleEffect = (run: ActiveRun, effect: RunEffect) => {
    switch (effect.type) {
      case 'proposal':
        if (effect.confirmToken) tokensRef.current.set(effect.proposalId, effect.confirmToken);
        return;
      case 'done':
        run.done = effect.payload;
        return;
      case 'error':
        run.error = { code: effect.code, message: effect.message };
    }
  };

  /**
   * Stops the active run right away and leaves the transcript consistent: partial text and steps
   * stay, running steps close, the turn is marked aborted. Nothing was written to the plan: the
   * agent only stages proposals.
   */
  const abortRun = (reason: 'user' | 'scope' | 'unmount') => {
    const run = runRef.current;
    if (!run) return;
    run.controller.abort();
    if (reason !== 'unmount') {
      const blocks = finalizeBlocks(run.state.blocks, 'done', Date.now()) ?? [];
      const withNote = [...blocks, { id: makeId('txt'), kind: 'text' as const, text: '已停止。' }];
      update((b) =>
        patchTurn(b, run.sessionId, run.turnId, (t) => ({
          ...t,
          blocks: withNote,
          text: blocksText(withNote),
          status: 'aborted',
        })),
      );
    }
    releaseRun(run);
    if (reason === 'user') restoreFollowUps();
  };
  const abortRef = useRef(abortRun);
  abortRef.current = abortRun;

  useEffect(() => () => abortRef.current('unmount'), []);

  // A run belongs to the project it started on: opening another project stops it.
  useEffect(() => {
    const run = runRef.current;
    if (run && run.scopeKey !== bucketKey) abortRef.current('scope');
  }, [bucketKey]);

  /** Offline sandbox: the local rule engine drafts a plan the store shows as its pending proposal. */
  const sendSandbox = async (text: string) => {
    const sessionId = activeSession(bucketRef.current).id;
    const now = Date.now();
    update((b) =>
      appendTurn(
        appendTurn(b, sessionId, { id: makeId('turn'), role: 'user', text, timestamp: now, status: 'done' }),
        sessionId,
        {
          id: makeId('turn'),
          role: 'assistant',
          text: '离线体验模式下 AI 智能体不可用，已按本地规则生成排期草案，请在下方确认或放弃。登录后可使用完整的 AI 助手。',
          timestamp: now,
          status: 'done',
        },
      ),
    );
    try {
      await projectStore.requestAIPlan(text);
    } catch {
      // requestAIPlan surfaces its own errors.
    }
  };

  const send = async (rawPrompt: string, images: ComposerImage[]) => {
    const effective = rawPrompt.trim() || (images.length > 0 ? IMAGE_ONLY_PROMPT : '');
    if (!effective || !projectId) return;
    if (images.length > 0 && modelRejectsImages) {
      showNotice(NO_VISION_HINT);
      return;
    }
    if (runRef.current) {
      setFollowUpQueue([...followUpsRef.current, { id: makeId('fu'), prompt: effective, images }]);
      return;
    }
    if (!online) {
      await sendSandbox(effective);
      return;
    }
    if (!byokReady) {
      setPendingAfterSetup({ prompt: effective, images });
      setSettingsOpen(true);
      return;
    }

    const current = activeSession(bucketRef.current);
    const sessionId = current.id;
    const history = current.turns
      .filter((t) => (t.status === 'done' || t.status === 'aborted') && t.text.trim())
      .slice(-8)
      .map((t) => ({ role: t.role, content: t.text }));
    const now = Date.now();
    const userTurn: ChatTurn = {
      id: makeId('turn'),
      role: 'user',
      text: effective,
      ...(images.length > 0 ? { images: images.map(({ thumbUrl, dataUrl }) => ({ thumbUrl, dataUrl })) } : {}),
      timestamp: now,
      status: 'done',
    };
    const assistantTurn: ChatTurn = { id: makeId('turn'), role: 'assistant', text: '', blocks: [], timestamp: now, status: 'streaming' };
    update((b) => appendTurn(appendTurn(b, sessionId, userTurn), sessionId, assistantTurn));
    stickToBottomRef.current = true;

    const run: ActiveRun = {
      id: makeId('run'),
      controller: new AbortController(),
      sessionId,
      turnId: assistantTurn.id,
      scopeKey: scopeRef.current,
      state: initialRunState('正在读取项目排期...'),
      frame: null,
    };
    runRef.current = run;
    setBusy(true);
    setHeadline(run.state.headline);
    propsRef.current.onStreamingChange(true);

    const body: AgentRequest = {
      prompt: effective,
      ...(history.length > 0 ? { history } : {}),
      ...(activeSelection ? { selection: { taskIds: [activeSelection] } } : {}),
      ...(images.length > 0 ? { images: images.map((img) => img.dataUrl) } : {}),
      ...(managed
        ? {
            model,
            ...(typeof modelVision === 'boolean' ? { modelVision } : {}),
            ...(modelInfo?.maxContext ? { contextWindow: modelInfo.maxContext } : {}),
          }
        : provider?.model
          ? { model: provider.model }
          : {}),
    };

    try {
      const stream = await streamProjectAgent(projectId, body, run.controller.signal);
      await readSSEStream(stream, (msg) => {
        if (runRef.current !== run) return;
        const { state, effects } = reduceRunEvent(run.state, msg, Date.now());
        run.state = state;
        for (const effect of effects) handleEffect(run, effect);
        scheduleFlush(run);
      });
      if (runRef.current !== run) return;
      if (run.error) throw new Error(run.error.message);
      const done = run.done;
      if (!done) throw new Error('连接中断，没有收到完成信号，请重试。');

      flushRun(run);
      let blocks = finalizeBlocks(run.state.blocks, 'done', Date.now()) ?? [];
      if (!blocksText(blocks).trim() && done.summary) {
        blocks = [...blocks, { id: makeId('txt'), kind: 'text', text: done.summary }];
      }
      update((b) =>
        patchTurn(b, sessionId, run.turnId, (t) => ({
          ...t,
          blocks,
          text: blocksText(blocks),
          ...(done.usage ? { usage: done.usage } : {}),
          ...(done.warnings && done.warnings.length > 0 ? { warnings: done.warnings } : {}),
          status: 'done',
        })),
      );
      releaseRun(run);
      // Deferred so the next queued message reads the props of the finished run's render.
      window.setTimeout(() => {
        if (runRef.current) return;
        const [next, ...rest] = followUpsRef.current;
        if (!next) return;
        setFollowUpQueue(rest);
        void sendRef.current(next.prompt, next.images);
      }, 0);
    } catch (err) {
      if (runRef.current !== run) return;
      flushRun(run);
      const { message, code } = formatRunError(err, run);
      // Plan limits (not credits) keep the workspace-wide upgrade dialog.
      if (code && code !== INSUFFICIENT_CREDITS && code.startsWith('PHG_QUOTA_')) projectStore.handleQuotaError(err);
      const blocks = finalizeBlocks(run.state.blocks, 'error', Date.now());
      update((b) =>
        patchTurn(b, sessionId, run.turnId, (t) => ({
          ...t,
          ...(blocks ? { blocks } : {}),
          text: message,
          ...(code ? { errorCode: code } : {}),
          status: 'error',
        })),
      );
      releaseRun(run);
      restoreFollowUps();
    }
  };
  const sendRef = useRef(send);
  sendRef.current = send;

  /** Sends `text` (the composer draft by default) with the attached images and clears the composer. */
  const sendFromComposer = (text = prompt) => {
    if (!text.trim() && attachments.length === 0) return;
    const images = attachments;
    setPrompt('');
    setAttachments([]);
    void send(text, images);
  };

  // ------------------------------------------------------------------------------------------
  // Proposals
  // ------------------------------------------------------------------------------------------

  const markProposal = (sessionId: string, turnId: string, proposalId: string, status: ProposalStatus) => {
    const run = runRef.current;
    // A proposal can be confirmed before its run ends; the run's next flush must keep the status.
    if (run && run.turnId === turnId) {
      run.state = { ...run.state, blocks: setProposalStatus(run.state.blocks, proposalId, status)! };
    }
    update((b) =>
      patchTurn(b, sessionId, turnId, (t) => ({ ...t, blocks: setProposalStatus(t.blocks, proposalId, status) })),
    );
  };

  const setCardBusy = (proposalId: string, state: 'apply' | 'reject' | null) =>
    setProposalBusy((cur) => {
      const next = { ...cur };
      if (state) next[proposalId] = state;
      else delete next[proposalId];
      return next;
    });

  const applyProposal = async (sessionId: string, turnId: string, block: ProposalBlock) => {
    const { proposal } = block;
    const id = proposal.proposalId;
    const targetProjectId = projectId;
    setCardBusy(id, 'apply');
    try {
      const token = tokensRef.current.get(id) ?? (await claimProposalToken(targetProjectId, id));
      await confirmProposal(targetProjectId, id, token, proposal.payloadHash, proposal.diff.baseProjectRev);
      tokensRef.current.delete(id);
      markProposal(sessionId, turnId, id, 'applied');
      projectStore.pushToast('success', 'AI 提案已应用到项目排期（支持 Ctrl+Z 整包撤回）');
      await projectStore.loadOnlineProjectSnapshot(targetProjectId);
    } catch (err) {
      tokensRef.current.delete(id);
      if (err instanceof ApprovalSubmittedError) {
        // Held by the plan.change policy: the proposal stays pending and is applied once approved.
        projectStore.pushToast('info', err.message);
      } else if (err instanceof PhaseGridApiError && err.status === 409) {
        markProposal(sessionId, turnId, id, 'stale');
      } else if (err instanceof PhaseGridApiError && (err.status === 410 || err.status === 428)) {
        markProposal(sessionId, turnId, id, 'expired');
      } else if (!projectStore.handleQuotaError(err)) {
        projectStore.pushToast(
          'error',
          err instanceof PhaseGridApiError ? `${err.message} (${err.code})` : '应用 AI 提案失败，请稍后重试',
        );
      }
    } finally {
      setCardBusy(id, null);
    }
  };

  const discardProposal = async (sessionId: string, turnId: string, block: ProposalBlock) => {
    const id = block.proposal.proposalId;
    setCardBusy(id, 'reject');
    try {
      await rejectProposal(projectId, id);
    } catch {
      // An unconfirmed proposal expires on its own; the plan is untouched either way.
    } finally {
      tokensRef.current.delete(id);
      markProposal(sessionId, turnId, id, 'rejected');
      setCardBusy(id, null);
    }
  };

  // A proposal held by the store (MCP review link, Gantt context menu, offline drafts).
  const storeCard = useMemo(() => {
    if (!storeProposal || storeProposal.status !== 'pending') return null;
    const parsed = parseProposal(storeProposal);
    if (!parsed) return null;
    const changes = storeProposal.dryRunDiff.previewTasks.map((t) => ({ op: 'add_task', summary: t.title }));
    return { ...parsed.proposal, changes };
  }, [storeProposal]);
  const [storeBusy, setStoreBusy] = useState<'apply' | 'reject' | null>(null);

  // ------------------------------------------------------------------------------------------
  // Images
  // ------------------------------------------------------------------------------------------

  const addImageFiles = async (files: File[]) => {
    if (files.length === 0) return;
    if (modelRejectsImages) {
      showNotice(NO_VISION_HINT);
      return;
    }
    const accepted = files.filter((f) => ACCEPTED_IMAGE_TYPES.includes(f.type));
    if (accepted.length < files.length) showNotice('仅支持 PNG、JPEG、WebP、GIF 图片');
    const room = MAX_MESSAGE_IMAGES - attachments.length;
    if (accepted.length > room) showNotice(`每条消息最多附带 ${MAX_MESSAGE_IMAGES} 张图片`);
    for (const file of accepted.slice(0, Math.max(0, room))) {
      try {
        const image = await encodeImageAttachment(file);
        setAttachments((cur) => (cur.length < MAX_MESSAGE_IMAGES ? [...cur, image] : cur));
      } catch (err) {
        showNotice(`图片处理失败：${err instanceof Error ? err.message : file.name}`);
      }
    }
  };

  // ------------------------------------------------------------------------------------------
  // Turn actions
  // ------------------------------------------------------------------------------------------

  const retry = (userTurn: ChatTurn) => {
    const images = imagesForRetry(userTurn.images);
    if (images === null) {
      setPrompt(userTurn.text);
      showNotice('原图未保留（页面刷新过），请重新添加图片后发送');
      imageInputRef.current?.click();
      return;
    }
    void send(userTurn.text, images);
  };

  const runStarter = (q: (typeof STARTER_PROMPTS)[number]) => {
    if (q.needsImage && attachments.length === 0) {
      setPrompt(q.prompt);
      showNotice('请添加计划表截图或白板照片，然后发送');
      imageInputRef.current?.click();
      return;
    }
    if (q.needsImage) sendFromComposer(q.prompt);
    else void send(q.prompt, []);
  };

  const saveByok = async (cfg: ByokDraft) => {
    setProviderSaving(true);
    try {
      const res = await saveProviderSettings(workspaceId, cfg);
      setProvider({
        baseUrl: cfg.baseUrl,
        model: cfg.model,
        configured: true,
        maskedKeyHint: res.maskedKeyHint || `sk-****${cfg.apiKey.slice(-4)}`,
      });
      setSettingsOpen(false);
      projectStore.pushToast('success', '已保存自定义模型配置');
      const pending = pendingAfterSetup;
      setPendingAfterSetup(null);
      // Sent once the saved provider is in the send closure.
      if (pending) window.setTimeout(() => void sendRef.current(pending.prompt, pending.images), 0);
    } catch (err) {
      projectStore.pushToast(
        'error',
        err instanceof PhaseGridApiError ? `${err.message} (${err.code})` : '保存自定义模型配置失败',
      );
    } finally {
      setProviderSaving(false);
    }
  };

  // Escape stops a run while the panel has focus; otherwise it closes the panel.
  useEscapeLayer(
    open,
    () => {
      if (runRef.current && rootRef.current?.contains(document.activeElement)) abortRun('user');
      else onClose();
    },
    10,
  );

  // ------------------------------------------------------------------------------------------
  // Scrolling
  // ------------------------------------------------------------------------------------------

  const lastTurn = session.turns[session.turns.length - 1];
  useEffect(() => {
    const el = scrollRef.current;
    if (el && stickToBottomRef.current) el.scrollTop = el.scrollHeight;
  }, [session.id, session.turns.length, lastTurn?.blocks, headline, storeCard]);

  const settingsVisible = online && !managed && (settingsOpen || (provider !== null && !provider.configured));
  const composerDisabled = !projectId;

  return (
    <div ref={rootRef} className="flex min-h-0 flex-1 flex-col overflow-hidden bg-white text-xs">
      <CopilotHeader
        panelOpen={open}
        sessions={bucket.sessions}
        activeId={session.id}
        streaming={busy}
        showSettings={online && !managed}
        settingsOpen={settingsOpen}
        needsSetup={!byokReady}
        docked={docked}
        canToggleDock={canToggleDock}
        onSwitch={(id) => update((b) => switchSession(b, id))}
        onCreate={() => update(createSession)}
        onDelete={(id) => {
          if (runRef.current?.sessionId === id) abortRun('user');
          update((b) => deleteSession(b, id));
        }}
        onRename={(id, title) => update((b) => renameSession(b, id, title))}
        onClear={() => {
          if (runRef.current?.sessionId === session.id) abortRun('user');
          update((b) => clearSession(b, session.id));
        }}
        onToggleSettings={() => setSettingsOpen((v) => !v)}
        onToggleDock={onToggleDock}
        onClose={onClose}
      />

      {depleted && (
        <div
          data-testid="ai-drawer-low-points-card"
          className="mx-3 mt-2.5 flex shrink-0 items-center justify-between gap-2 rounded-xl border border-amber-200 bg-amber-50 p-2.5 text-[11px] text-amber-900"
        >
          <span className="inline-flex items-center gap-1.5 font-medium leading-snug">
            <Coins className="h-3.5 w-3.5 shrink-0 text-amber-500" />
            Tokeny 积分不足，充值后继续使用 AI 助手
          </span>
          <a
            href={rechargeUrl}
            target="_blank"
            rel="noopener noreferrer"
            className="inline-flex shrink-0 items-center gap-1 rounded-lg bg-[var(--tk-brand)] px-2.5 py-1 text-[11px] font-semibold text-white no-underline hover:bg-[var(--tk-brand-hover)]"
          >
            去充值
            <ExternalLink className="h-3 w-3" />
          </a>
        </div>
      )}

      <div
        ref={scrollRef}
        onScroll={(e) => {
          const el = e.currentTarget;
          stickToBottomRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80;
        }}
        className="min-h-0 flex-1 space-y-4 overflow-y-auto px-3.5 py-3.5"
      >
        {settingsVisible && (
          <CopilotSettings
            key={`${provider?.baseUrl ?? ''}|${provider?.model ?? ''}`}
            baseUrl={provider?.baseUrl || 'https://api.deepseek.com/v1'}
            model={provider?.model || 'deepseek-chat'}
            maskedKeyHint={provider?.maskedKeyHint ?? ''}
            pendingPrompt={pendingAfterSetup?.prompt}
            saving={providerSaving}
            onClose={provider?.configured ? () => setSettingsOpen(false) : undefined}
            onSave={(cfg) => void saveByok(cfg)}
          />
        )}

        {session.turns.length === 0 && (
          <div className="space-y-3">
            <div className="space-y-1">
              <div className="text-[13px] font-semibold text-slate-900">序格 AI 排期助手</div>
              <p className="text-[11.5px] leading-relaxed text-slate-500">
                {projectId
                  ? `直接描述需求，我会读取「${projectName}」的任务、依赖与关键路径，自己规划步骤；涉及改动时生成变更提案，确认后才写入排期。`
                  : '打开一个项目后即可让我拆解排期、分析关键路径或生成周报。'}
              </p>
            </div>
            <div className="grid grid-cols-2 gap-1.5">
              {STARTER_PROMPTS.map((q) => (
                <button
                  key={q.label}
                  type="button"
                  disabled={busy || composerDisabled}
                  title={q.prompt}
                  onClick={() => runStarter(q)}
                  className="tk-ai-chip flex items-center gap-1.5 !px-2.5 !py-2 text-[11.5px] disabled:opacity-50"
                >
                  <q.icon className="h-3.5 w-3.5 shrink-0" />
                  <span className="truncate">{q.label}</span>
                </button>
              ))}
            </div>
          </div>
        )}

        <CopilotTurnList
          panelOpen={open}
          turns={session.turns}
          liveHeadline={headline}
          managed={managed}
          rechargeUrl={rechargeUrl}
          onRetry={retry}
          onBranch={(turnId) => update((b) => branchSession(b, session.id, turnId))}
          onOpenSettings={() => setSettingsOpen(true)}
          onRefreshQuota={managed ? () => void projectStore.fetchAIQuota() : undefined}
          renderProposal={(block, turnId) => (
            <CopilotProposalCard
              proposal={block.proposal}
              status={block.status}
              busy={proposalBusy[block.proposal.proposalId] ?? null}
              canApply={canWrite}
              onApply={() => void applyProposal(session.id, turnId, block)}
              onReject={() => void discardProposal(session.id, turnId, block)}
              onRegenerate={busy ? undefined : () => void send(REGENERATE_PROMPT, [])}
            />
          )}
        />

        {storeCard && (
          <CopilotProposalCard
            proposal={storeCard}
            status="pending"
            busy={storeBusy}
            canApply={canWrite}
            onApply={() => {
              setStoreBusy('apply');
              void projectStore.confirmAIProposal().finally(() => setStoreBusy(null));
            }}
            onReject={() => {
              setStoreBusy('reject');
              void projectStore.rejectAIProposal().finally(() => setStoreBusy(null));
            }}
          />
        )}
      </div>

      <form
        onSubmit={(e) => {
          e.preventDefault();
          sendFromComposer();
        }}
        className="tk-ai-input-wrap !p-2.5"
      >
        {notice && (
          <div className="mb-2 flex items-center justify-between gap-2 rounded-lg bg-slate-900/85 px-2.5 py-1.5 text-[11px] text-white">
            <span>{notice}</span>
            <button type="button" onClick={() => setNotice(null)} className="shrink-0 cursor-pointer text-white/70 hover:text-white">
              <X className="h-3 w-3" />
            </button>
          </div>
        )}
        <div
          onDragOver={(e) => {
            if (!e.dataTransfer.types.includes('Files')) return;
            e.preventDefault();
            setDragActive(true);
          }}
          onDragLeave={(e) => {
            if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setDragActive(false);
          }}
          onDrop={(e) => {
            if (!e.dataTransfer.types.includes('Files')) return;
            e.preventDefault();
            setDragActive(false);
            void addImageFiles(Array.from(e.dataTransfer.files));
          }}
          className={`tk-ai-inputbox ${dragActive ? '!border-[var(--tk-brand)] !bg-indigo-50/60' : ''}`}
        >
          {activeSelection && (
            <div className="mb-2 space-y-1.5 border-b border-slate-200/70 pb-2">
              <div className="flex items-center justify-between gap-2 text-[11px]">
                <span className="inline-flex min-w-0 items-center gap-1 font-semibold text-indigo-600">
                  <MousePointerClick className="h-3 w-3 shrink-0" />
                  <span className="truncate">已选任务「{selectedTaskTitle}」</span>
                </span>
                <button
                  type="button"
                  title="本次不附带选中的任务"
                  onClick={() => setExcludedSelection(selectionKey)}
                  className="shrink-0 cursor-pointer text-[10.5px] text-slate-400 hover:text-slate-700"
                >
                  不附带
                </button>
              </div>
              <div className="flex items-center gap-1 overflow-x-auto">
                {TASK_ACTIONS.map((action) => (
                  <button
                    key={action.label}
                    type="button"
                    disabled={busy}
                    title={action.prompt}
                    onClick={() => void send(action.prompt, [])}
                    className="shrink-0 cursor-pointer rounded-lg border border-slate-200 bg-white px-2 py-0.5 text-[10.5px] font-medium text-slate-600 hover:border-indigo-300 hover:text-indigo-600 disabled:opacity-45"
                  >
                    {action.label}
                  </button>
                ))}
              </div>
            </div>
          )}

          {followUps.length > 0 && (
            <div className="mb-2 space-y-1 border-b border-slate-200/70 pb-2">
              {followUps.map((item) => (
                <div
                  key={item.id}
                  className="flex items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-2 py-1 text-[11px] text-slate-600"
                >
                  <span className="shrink-0 font-semibold text-indigo-600">排队中</span>
                  <span className="min-w-0 flex-1 truncate" title={item.prompt}>
                    {item.prompt}
                  </span>
                  {item.images.length > 0 && (
                    <span className="inline-flex shrink-0 items-center gap-0.5 text-slate-400">
                      <ImagePlus className="h-3 w-3" />
                      {item.images.length}
                    </span>
                  )}
                  <button
                    type="button"
                    title="移除"
                    onClick={() => setFollowUpQueue(followUpsRef.current.filter((f) => f.id !== item.id))}
                    className="flex h-4 w-4 shrink-0 cursor-pointer items-center justify-center rounded text-slate-400 hover:bg-slate-200/70 hover:text-slate-700"
                  >
                    <X className="h-3 w-3" />
                  </button>
                </div>
              ))}
            </div>
          )}

          {attachments.length > 0 && (
            <div className="mb-2 flex flex-wrap gap-1.5">
              {attachments.map((img) => (
                <div key={img.id} className="relative h-12 w-12 overflow-hidden rounded-lg border border-slate-200 bg-white">
                  <img src={img.thumbUrl} alt="待发送图片" className="h-full w-full object-cover" />
                  <button
                    type="button"
                    title="移除图片"
                    onClick={() => setAttachments((cur) => cur.filter((a) => a.id !== img.id))}
                    className="absolute right-0.5 top-0.5 flex h-4 w-4 cursor-pointer items-center justify-center rounded bg-white/90 text-slate-500 hover:text-slate-800"
                  >
                    <X className="h-3 w-3" />
                  </button>
                </div>
              ))}
            </div>
          )}

          <textarea
            rows={3}
            value={prompt}
            disabled={composerDisabled}
            onChange={(e) => setPrompt(e.target.value)}
            onPaste={(e) => {
              const files = Array.from(e.clipboardData.files).filter((f) => f.type.startsWith('image/'));
              if (files.length === 0) return;
              e.preventDefault();
              void addImageFiles(files);
            }}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
                e.preventDefault();
                // While a run is active this queues the message.
                sendFromComposer();
              }
            }}
            placeholder={
              composerDisabled
                ? '请先打开一个项目'
                : busy
                  ? '执行中…继续输入的消息会在本次完成后自动发送（Esc 停止）'
                  : '描述排期目标、要调整的地方，或粘贴计划截图…'
            }
            className="tk-ai-textarea max-h-40 placeholder:text-slate-400"
          />

          <div className="mt-1.5 flex items-center justify-between gap-1.5">
            <div className="flex min-w-0 items-center gap-1">
              {online && (
                <CopilotModelSelect
                  panelOpen={open}
                  managed={managed}
                  models={managedModels}
                  model={model}
                  onModelChange={(id) => {
                    setManagedModel(id);
                    saveManagedModel(id);
                    projectStore.setSelectedAiModel(id);
                  }}
                  byokModel={provider?.configured ? provider.model || '' : ''}
                  onOpenSettings={() => setSettingsOpen(true)}
                />
              )}
              <span title={modelRejectsImages ? NO_VISION_HINT : '添加图片：计划表截图、白板照片（最多 4 张）'}>
                <button
                  type="button"
                  disabled={!online || modelRejectsImages || attachments.length >= MAX_MESSAGE_IMAGES}
                  onClick={() => imageInputRef.current?.click()}
                  className="inline-flex h-7 cursor-pointer items-center gap-1 rounded-lg px-1.5 text-[11px] font-medium text-slate-500 transition-colors hover:bg-slate-200/60 hover:text-slate-800 disabled:cursor-not-allowed disabled:opacity-45 disabled:hover:bg-transparent"
                >
                  <ImagePlus className="h-3.5 w-3.5" />
                  <span>识图</span>
                </button>
              </span>
              <input
                ref={imageInputRef}
                type="file"
                accept={ACCEPTED_IMAGE_TYPES.join(',')}
                multiple
                className="hidden"
                onChange={(e) => {
                  const files = Array.from(e.target.files ?? []);
                  e.target.value = '';
                  void addImageFiles(files);
                }}
              />
            </div>
            {busy ? (
              <button
                type="button"
                onClick={() => abortRun('user')}
                title="停止 (Esc)"
                className="inline-flex h-7 w-7 shrink-0 cursor-pointer items-center justify-center rounded-full bg-rose-600 text-white transition-colors hover:bg-rose-500"
              >
                <Square className="h-2.5 w-2.5 fill-current" />
              </button>
            ) : (
              <button
                type="submit"
                disabled={composerDisabled || (!prompt.trim() && attachments.length === 0)}
                title="发送 (Enter)"
                className="inline-flex h-7 w-7 shrink-0 cursor-pointer items-center justify-center rounded-full bg-[var(--tk-brand)] text-white transition-all hover:bg-[var(--tk-brand-hover)] disabled:cursor-not-allowed disabled:bg-slate-200 disabled:text-slate-400"
              >
                <ArrowUp className="h-3.5 w-3.5 stroke-[2.5]" />
              </button>
            )}
          </div>
        </div>
      </form>
    </div>
  );
};
