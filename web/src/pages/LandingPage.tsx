import React, { useCallback, useMemo, useRef, useState } from 'react';
import {
  Activity,
  AlertOctagon,
  ArrowRight,
  ArrowUpRight,
  Award,
  Briefcase,
  Building2,
  CalendarDays,
  Check,
  CheckCircle2,
  Coins,
  Cpu,
  ExternalLink,
  Eye,
  FileCheck2,
  FileText,
  Flame,
  FolderKanban,
  GanttChartSquare,
  Kanban,
  Layers,
  ListTree,
  Lock,
  Maximize2,
  Megaphone,
  Milestone,
  Plus,
  Search,
  Share2,
  ShieldCheck,
  Sparkles,
  X,
} from 'lucide-react';
import {
  TemplateMiniGanttPreview,
  TemplatePreviewModal,
} from '../components/TemplatePreviewModal';
import {
  PhaseGridThemeToggle,
  TOKENY_ECOSYSTEM_APPS,
  TokenyAppSwitcher,
  TokenyLogoMark,
} from '../components/TokenyEcosystem';
import type { WorkspaceSection } from '../shared/router';
import { INDUSTRY_TEMPLATES, type IndustryTemplateMeta } from '../store/templates';
import { useProjectStore } from '../store/projectStore';
import type { ViewMode } from '../types/domain';

export { TemplateMiniGanttPreview };

export interface LandingPageProps {
  onEnterWorkspace: (section?: WorkspaceSection) => void;
  onEnterSandboxDetail: (view?: ViewMode) => void;
  onEnterActiveProject: (view?: ViewMode) => void;
  onUseTemplate: (tpl: IndustryTemplateMeta) => void;
  onOpenAuth: (mode?: 'login' | 'register') => void;
  onQuickCreateBlank: () => void;
}

interface HeroViewTab {
  id: ViewMode;
  num: string;
  label: string;
  title: string;
  badge: string;
  desc: string;
  icon: React.FC<{ className?: string }>;
}

const HERO_VIEW_TABS: readonly HeroViewTab[] = [
  {
    id: 'gantt',
    num: '01',
    label: '关键路径甘特图',
    title: '关键路径智能高亮 & 计划基线偏差对比',
    badge: '法定调休日历联动',
    desc: '半天精细排期颗粒度，前置任务变动自动推演全局交付日期影响',
    icon: GanttChartSquare,
  },
  {
    id: 'roadmap',
    num: '02',
    label: '高管里程碑路线图',
    title: '一页纸高层汇报路线图 & 阶段达成签收',
    badge: '红黄绿健康预警',
    desc: '立项目标日期与实时预测日期同屏对照，支持一键对外汇报共享',
    icon: Milestone,
  },
  {
    id: 'wbs',
    num: '03',
    label: 'WBS 目标拆解表',
    title: '多级业务目标拆解 & 责任人到岗追踪',
    badge: '可缓冲工期透视',
    desc: '清晰梳理阶段交付物、负责人与可缓冲余量，快速对齐跨部门分工',
    icon: ListTree,
  },
  {
    id: 'kanban',
    num: '04',
    label: '资源负载看板',
    title: '团队执行看板 & 成员并行撞期热力预警',
    badge: '人力瓶颈透明化',
    desc: '实时识别成员多任务撞期过载与受阻事项，提前化解交付卡点',
    icon: Kanban,
  },
];

interface SolutionScenario {
  id: string;
  team: string;
  icon: React.FC<{ className?: string }>;
  headline: string;
  desc: string;
  outcomes: string[];
  deliverables: string[];
  preferredCategory: string;
  viewTarget: ViewMode;
}

const SOLUTIONS: readonly SolutionScenario[] = [
  {
    id: 'rnd',
    team: '产研迭代与版本发布',
    icon: Briefcase,
    headline: '打通需求评审、研发联调与灰度发版全链路，告别版本延期黑盒',
    desc: '将产品规划、前后端排期、测试封版与上线窗口收敛到同一张实时联动的时间轴上。',
    outcomes: [
      '前置接口一旦顺延，后续联调与提测节点自动重算并高亮关键风险链',
      '成员并行排期负载热力条直观暴露核心研发撞期，避免单点人力过载',
      '周会直接切换高管里程碑视图，零额外加班整理汇报 PPT',
    ],
    deliverables: ['季度产品路线图', '双周迭代甘特排期', '提测封版检查清单', '研发人力负载看板'],
    preferredCategory: '软件研发',
    viewTarget: 'gantt',
  },
  {
    id: 'delivery',
    team: '政企项目与客户交付',
    icon: Building2,
    headline: '既能精细管控内部实施排期，又能一键生成得体的甲方进度汇报门户',
    desc: '针对驻场交付、招投标履约与系统集成项目，让内部协同与外部客户沟通井然有序。',
    outcomes: [
      '一键生成带访问口令与有效期的对外只读汇报门户，自动屏蔽内部成本与私密备注',
      '内置中国法定节假日与周末补班调休日历，工期核算贴合国内真实合同约定',
      '一键输出高清横向项目全景甘特图与阶段验收周报 PDF，满足正式归档要求',
    ],
    deliverables: ['客户只读进度门户', '阶段里程碑签收单', '驻场实施甘特全景图', '风险与受阻台账'],
    preferredCategory: '政企交付',
    viewTarget: 'roadmap',
  },
  {
    id: 'marketing',
    team: '市场战役与新品上市',
    icon: Megaphone,
    headline: '统筹品牌公关、渠道铺货、直播投放与物料定稿，卡准每一个上市窗口',
    desc: '多团队多线程倒排时间表，确保发布日当天所有传播物料与渠道动作准点就位。',
    outcomes: [
      '一句话让 AI 排期顾问按发布日倒排完整活动筹备清单与跨组依赖',
      '设计、文案、媒介、法务跨组衔接节点清晰透明，受阻事项即时醒目预警',
      '支持随时保存计划基线，活动复盘直观对比原计划与实际执行节奏',
    ],
    deliverables: ['新品发布倒排总表', '全渠道大促作战室', '物料审批里程碑', '跨部门协同任务单'],
    preferredCategory: '市场运营',
    viewTarget: 'kanban',
  },
  {
    id: 'hardware',
    team: '硬件研发与供应链投产',
    icon: Cpu,
    headline: '严控 EVT / DVT / PVT 试产门禁与长周期物料交期，守住量产上市节点',
    desc: '针对多工序长链条硬件与制造项目，精准追踪每一道关键模具与认证关卡。',
    outcomes: [
      '关键长交期物料与安规认证节点自动纳入关键路径监控，零缓冲环节一目了然',
      '变更预演机制支持提前模拟供应商交期波动对最终量产日的连锁影响',
      '所有者、管理员、项目成员、外部协作方四级权限保障研发资料安全',
    ],
    deliverables: ['硬件试产阶段门禁表', '供应链长交期追踪表', '质量认证路线图', '量产爬坡计划表'],
    preferredCategory: '制造工程',
    viewTarget: 'wbs',
  },
];

const TOKENY_SITE_URL = 'https://tokeny-ai.com';
const TOKENY_MEMBERSHIP_URL = 'https://tokeny-ai.com/membership';
const TOKENY_SSO_URL = 'https://tokeny-ai.com/auth/sso';

/** Interactive 4-View Enterprise Project Visual Stage inside the Hero Window */
const HeroInteractiveViewPreview: React.FC<{ activeView: ViewMode }> = ({ activeView }) => {
  if (activeView === 'gantt') {
    const rows = [
      { wbs: '1.1', title: '商业立项与渠道定价终审', left: 4, w: 23, crit: true, pct: 100, ghostW: 22, badge: '已签收' },
      { wbs: '1.2', title: '核心模块联调与安全合规验收', left: 26, w: 28, crit: true, pct: 78, ghostW: 25, badge: '关键路径' },
      { wbs: '1.3', title: '品牌视觉与发布会物料定稿', left: 31, w: 25, crit: false, pct: 65, ghostW: 25, badge: '缓冲 +2d' },
      { wbs: '2.1', title: '华东标杆客户首批灰度试用', left: 53, w: 23, crit: true, pct: 40, ghostW: 22, badge: '推进中' },
      { wbs: '2.2', title: '正式商业上线与全国渠道交付', left: 75, w: 20, crit: true, pct: 0, ghostW: 20, badge: '里程碑' },
    ];
    return (
      <div className="flex h-full w-full overflow-hidden bg-white text-[10px]">
        {/* Left mini WBS pane */}
        <div className="hidden w-[36%] shrink-0 flex-col border-r border-slate-200 bg-slate-50/70 sm:flex">
          <div className="flex h-8 items-center justify-between border-b border-slate-200 px-2.5 font-semibold text-slate-600">
            <span>阶段与交付任务</span>
            <span className="rounded bg-emerald-50 border border-emerald-200/80 px-1.5 py-0.5 text-[9px] font-bold text-emerald-700">
              准点率 96%
            </span>
          </div>
          <div className="flex-1 divide-y divide-slate-100">
            {rows.map((r) => (
              <div key={r.wbs} className="flex h-10 items-center gap-1.5 px-2.5">
                <span className="w-6 shrink-0 font-mono text-[9px] text-slate-400">{r.wbs}</span>
                <span
                  className={`h-1.5 w-1.5 shrink-0 rounded-full ${
                    r.crit ? 'bg-rose-500' : 'bg-indigo-500'
                  }`}
                />
                <span className="truncate font-medium text-slate-800">{r.title}</span>
              </div>
            ))}
          </div>
        </div>

        {/* Right timeline */}
        <div className="relative flex flex-1 flex-col overflow-hidden bg-white">
          <div className="grid h-8 grid-cols-6 items-center border-b border-slate-200 bg-slate-50/60 px-2 text-center font-mono text-[9px] text-slate-500">
            <span>12/08 一</span>
            <span>12/10 三</span>
            <span className="rounded bg-indigo-600 px-1 py-0.5 font-bold text-white">今日</span>
            <span>12/16 二</span>
            <span className="rounded bg-amber-100 text-amber-800 font-sans font-semibold">调休班</span>
            <span>12/24 三</span>
          </div>

          <div className="relative flex-1 divide-y divide-slate-100 px-2">
            <div className="pointer-events-none absolute top-0 bottom-0 left-[42%] z-10 border-l-2 border-dashed border-indigo-500/75" />
            {rows.map((r) => (
              <div key={r.wbs} className="relative flex h-10 items-center">
                <div
                  style={{ left: `${r.left}%`, width: `${r.ghostW}%` }}
                  className="absolute bottom-1.5 h-1 rounded-full bg-slate-300"
                />
                <div
                  style={{ left: `${r.left}%`, width: `${r.w}%` }}
                  className={`relative flex h-5 items-center overflow-hidden rounded-md border px-1.5 shadow-2xs ${
                    r.crit
                      ? 'border-rose-400 bg-rose-50 text-rose-900'
                      : 'border-indigo-400 bg-indigo-50 text-indigo-900'
                  }`}
                >
                  <div
                    style={{ width: `${r.pct}%` }}
                    className={`absolute inset-y-0 left-0 opacity-20 ${
                      r.crit ? 'bg-rose-500' : 'bg-indigo-600'
                    }`}
                  />
                  <span className="relative truncate text-[9px] font-bold">{r.badge}</span>
                </div>
              </div>
            ))}
          </div>
        </div>
      </div>
    );
  }

  if (activeView === 'wbs') {
    const wbsRows = [
      { code: '1.0', name: '第一阶段：方案定稿与商务合规', owner: '林知序', dur: '6.0 天', float: '0 天', pct: 100, summary: true },
      { code: '1.1', name: '客户需求范围确认与合同里程碑签署', owner: '苏婉', dur: '3.0 天', float: '0 天', pct: 100, summary: false },
      { code: '1.2', name: '合规法务审查与数据安全评估', owner: '周明远', dur: '3.0 天', float: '0 天', pct: 100, summary: false },
      { code: '2.0', name: '第二阶段：核心实施与标杆上线', owner: '陈宇航', dur: '12.5 天', float: '0 天', pct: 68, summary: true },
      { code: '2.1', name: '系统环境部署与业务历史数据迁移', owner: '陈宇航', dur: '5.5 天', float: '0 天', pct: 85, summary: false },
      { code: '2.2', name: '业务部门培训手册与运营SOP编制', owner: '林知序', dur: '4.0 天', float: '+2.5 天', pct: 50, summary: false },
    ];
    return (
      <div className="flex h-full w-full flex-col bg-white text-[10px]">
        <div className="grid h-8 grid-cols-[44px_1fr_58px_52px_54px_72px] items-center border-b border-slate-200 bg-slate-50 px-3 font-semibold text-slate-500">
          <span>编码</span>
          <span>交付事项</span>
          <span>负责人</span>
          <span className="text-right pr-2">工期</span>
          <span className="text-right pr-2">缓冲</span>
          <span>完成进度</span>
        </div>
        <div className="flex-1 divide-y divide-slate-100">
          {wbsRows.map((r) => (
            <div
              key={r.code}
              className={`grid h-9 grid-cols-[44px_1fr_58px_52px_54px_72px] items-center px-3 ${
                r.summary ? 'bg-indigo-50/40 font-bold text-slate-900' : 'text-slate-700'
              }`}
            >
              <span className="font-mono text-[9px] text-slate-400">{r.code}</span>
              <span className={`truncate ${r.summary ? '' : 'pl-3'}`}>{r.name}</span>
              <span className="truncate text-slate-600">{r.owner}</span>
              <span className="text-right pr-2 font-mono text-slate-600">{r.dur}</span>
              <span className="text-right pr-2 font-mono text-slate-500">{r.float}</span>
              <div className="flex items-center gap-1.5">
                <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-slate-100">
                  <div
                    style={{ width: `${r.pct}%` }}
                    className="h-full rounded-full bg-indigo-600"
                  />
                </div>
                <span className="font-mono text-[9px] text-slate-500">{r.pct}%</span>
              </div>
            </div>
          ))}
        </div>
      </div>
    );
  }

  if (activeView === 'roadmap') {
    const gates = [
      { gate: 'M1 立项', name: '商业方案签收', target: '12-05', pred: '12-05', badge: '已达成', cls: 'bg-emerald-100 text-emerald-800', pct: 100 },
      { gate: 'M2 联调', name: '核心系统验收', target: '12-16', pred: '12-16', badge: '准点推进', cls: 'bg-emerald-50 text-emerald-700', pct: 80 },
      { gate: 'M3 试运行', name: '华东首批试运营', target: '12-23', pred: '12-24', badge: '关注 +1d', cls: 'bg-amber-100 text-amber-800', pct: 48 },
      { gate: 'M4 交付', name: '全国正式上线', target: '12-30', pred: '12-30', badge: '受控推进', cls: 'bg-indigo-50 text-indigo-700', pct: 20 },
    ];
    return (
      <div className="flex h-full w-full flex-col justify-between bg-slate-50/70 p-3 text-[10px]">
        <div className="flex items-center justify-between rounded-xl border border-slate-200 bg-white px-3 py-2">
          <div className="flex items-center gap-2">
            <span className="inline-flex items-center gap-1 rounded-full bg-emerald-50 px-2 py-0.5 text-[9px] font-bold text-emerald-700">
              <span className="h-1.5 w-1.5 rounded-full bg-emerald-500" />
              健康度 95 / 100
            </span>
            <span className="font-bold text-slate-900">年度旗舰解决方案交付高层路线图</span>
          </div>
          <span className="text-[9px] font-semibold text-indigo-600">客户汇报门户已开启</span>
        </div>

        <div className="my-2 grid grid-cols-2 gap-2 sm:grid-cols-4">
          {gates.map((g) => (
            <div key={g.gate} className="rounded-xl border border-slate-200 bg-white p-2.5 shadow-2xs">
              <div className="flex items-center justify-between gap-1">
                <span className="font-mono text-[8.5px] font-bold text-slate-500">{g.gate}</span>
                <span className={`rounded-full px-1.5 py-0.5 text-[8px] font-bold ${g.cls}`}>
                  {g.badge}
                </span>
              </div>
              <div className="mt-1.5 truncate text-[11px] font-bold text-slate-900">{g.name}</div>
              <div className="mt-2 flex items-center justify-between font-mono text-[9px] text-slate-500">
                <span>目标 {g.target}</span>
                <span className="font-bold text-slate-800">预测 {g.pred}</span>
              </div>
              <div className="mt-1.5 h-1 w-full overflow-hidden rounded-full bg-slate-100">
                <div style={{ width: `${g.pct}%` }} className="h-full rounded-full bg-indigo-600" />
              </div>
            </div>
          ))}
        </div>

        <div className="rounded-xl border border-slate-200 bg-white px-3 py-2">
          <div className="mb-1.5 flex items-center justify-between text-[9px] font-semibold text-slate-500">
            <span>阶段执行周期（与甘特排期实时同源联动）</span>
            <span className="text-emerald-600">自动重算已启用</span>
          </div>
          <div className="space-y-1.5">
            <div className="h-2.5 w-full rounded bg-slate-100">
              <div className="h-full w-[44%] rounded bg-emerald-500/85" />
            </div>
            <div className="h-2.5 w-full rounded bg-slate-100">
              <div className="ml-[38%] h-full w-[50%] rounded bg-indigo-600/85" />
            </div>
          </div>
        </div>
      </div>
    );
  }

  // Kanban + Resource Workload Heatmap preview
  return (
    <div className="flex h-full w-full flex-col bg-slate-50/70 p-3 text-[10px]">
      <div className="mb-2.5 rounded-xl border border-slate-200 bg-white p-2.5">
        <div className="mb-1.5 flex items-center justify-between">
          <span className="inline-flex items-center gap-1 font-bold text-slate-800">
            <Activity className="h-3 w-3 text-indigo-600" />
            核心成员并行排期负载热力条
          </span>
          <span className="rounded-full bg-amber-50 border border-amber-200 px-2 py-0.5 text-[9px] font-bold text-amber-800">
            发现 2 处时段任务撞期
          </span>
        </div>
        <div className="space-y-1">
          {[
            { name: '陈宇航', cells: [1, 1, 2, 2, 1, 1, 0, 1] },
            { name: '苏婉', cells: [1, 1, 1, 0, 1, 1, 1, 0] },
          ].map((u) => (
            <div key={u.name} className="grid grid-cols-[54px_repeat(8,1fr)] items-center gap-1">
              <span className="truncate font-medium text-slate-600">{u.name}</span>
              {u.cells.map((lv, i) => (
                <span
                  key={i}
                  className={`h-3.5 rounded-xs text-center text-[8px] font-bold leading-3.5 ${
                    lv >= 2
                      ? 'bg-rose-500 text-white'
                      : lv === 1
                        ? 'bg-emerald-500/85 text-white'
                        : 'bg-slate-100'
                  }`}
                >
                  {lv >= 2 ? '2' : ''}
                </span>
              ))}
            </div>
          ))}
        </div>
      </div>

      <div className="grid flex-1 grid-cols-3 gap-2">
        <div className="rounded-xl border border-slate-200 bg-slate-100/70 p-2">
          <div className="mb-1.5 font-bold text-slate-700">推进中 · 2</div>
          <div className="space-y-1.5">
            <div className="rounded-lg border border-rose-200 bg-white p-2 shadow-2xs">
              <div className="font-semibold text-slate-900">华东首批客户环境部署</div>
              <div className="mt-1 flex items-center justify-between text-[9px] text-slate-400">
                <span className="text-rose-600 font-bold">关键路径</span>
                <span>78%</span>
              </div>
            </div>
            <div className="rounded-lg border border-slate-200 bg-white p-2 shadow-2xs">
              <div className="font-semibold text-slate-900">渠道培训与交付验收手册</div>
              <div className="mt-1 text-[9px] text-slate-400">截止 12-19 · 55%</div>
            </div>
          </div>
        </div>

        <div className="rounded-xl border border-slate-200 bg-slate-100/70 p-2">
          <div className="mb-1.5 font-bold text-rose-700">需协调受阻 · 1</div>
          <div className="rounded-lg border border-rose-200 bg-white p-2 shadow-2xs">
            <div className="font-semibold text-slate-900">客户专线网络准入审批</div>
            <div className="mt-1.5 flex items-start gap-1 rounded bg-rose-50 px-1.5 py-1 text-[9px] text-rose-700">
              <AlertOctagon className="mt-0.5 h-2.5 w-2.5 shrink-0" />
              <span>等待甲方信息部周五窗口批复</span>
            </div>
          </div>
        </div>

        <div className="rounded-xl border border-slate-200 bg-slate-100/70 p-2">
          <div className="mb-1.5 font-bold text-emerald-700">已完成签收 · 6</div>
          <div className="rounded-lg border border-emerald-200/80 bg-white p-2 shadow-2xs">
            <div className="font-semibold text-slate-900">商务立项与里程碑基线锁定</div>
            <div className="mt-1 text-[9px] font-semibold text-emerald-600">✓ 准点达成</div>
          </div>
        </div>
      </div>
    </div>
  );
};

export const LandingPage: React.FC<LandingPageProps> = ({
  onEnterWorkspace,
  onEnterActiveProject,
  onUseTemplate,
  onQuickCreateBlank,
}) => {
  const scrollRootRef = useRef<HTMLDivElement | null>(null);
  const authenticatedOnline = useProjectStore((s) => s.authenticatedOnline);
  const projectsList = useProjectStore((s) => s.projectsList);
  const authConfig = useProjectStore((s) => s.authConfig);

  const [activeHeroView, setActiveHeroView] = useState<ViewMode>('gantt');
  const [activeSolutionId, setActiveSolutionId] = useState<string>(SOLUTIONS[0].id);
  const [activeCategory, setActiveCategory] = useState<string>('全部');
  const [searchQuery, setSearchQuery] = useState<string>('');
  const [previewTpl, setPreviewTpl] = useState<IndustryTemplateMeta | null>(null);

  const effectiveMembershipUrl = authConfig.rechargeUrl || TOKENY_MEMBERSHIP_URL;

  const scrollToSection = useCallback((sectionId: string) => {
    if (sectionId === 'top') {
      scrollRootRef.current?.scrollTo({ top: 0, behavior: 'smooth' });
      return;
    }
    const el = document.getElementById(sectionId);
    if (el) {
      el.scrollIntoView({ behavior: 'smooth', block: 'start' });
    }
  }, []);

  const categories = useMemo(() => {
    const counts: Record<string, number> = { 全部: INDUSTRY_TEMPLATES.length };
    const order: string[] = ['全部'];
    for (const t of INDUSTRY_TEMPLATES) {
      if (!counts[t.category]) {
        order.push(t.category);
        counts[t.category] = 0;
      }
      counts[t.category] += 1;
    }
    return order.map((name) => ({ name, count: counts[name] }));
  }, []);

  const filteredTemplates = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return INDUSTRY_TEMPLATES.filter((tpl) => {
      if (activeCategory !== '全部' && tpl.category !== activeCategory) return false;
      if (!q) return true;
      const hay =
        `${tpl.name} ${tpl.category} ${tpl.summary} ${tpl.codePrefix} ${tpl.calendarLabel}`.toLowerCase();
      return hay.includes(q);
    });
  }, [activeCategory, searchQuery]);

  const activeHeroMeta =
    HERO_VIEW_TABS.find((t) => t.id === activeHeroView) ?? HERO_VIEW_TABS[0];
  const activeSolution =
    SOLUTIONS.find((s) => s.id === activeSolutionId) ?? SOLUTIONS[0];

  const handleLaunchSolutionTemplate = useCallback(
    (sol: SolutionScenario) => {
      const matched =
        INDUSTRY_TEMPLATES.find((t) => t.category.includes(sol.preferredCategory.slice(0, 2))) ??
        INDUSTRY_TEMPLATES[0];
      if (matched) {
        onUseTemplate(matched);
      } else {
        onEnterActiveProject(sol.viewTarget);
      }
    },
    [onEnterActiveProject, onUseTemplate],
  );

  return (
    <div
      ref={scrollRootRef}
      data-testid="landing-page"
      className="h-screen w-screen overflow-x-hidden overflow-y-auto scroll-smooth bg-[#f8fafc] text-slate-900 select-text"
    >
      {/* ── 1. Unified 64px Locked Tokeny SaaS Top Header (.tk-lp-header) ── */}
      <header className="tk-lp-header" data-testid="landing-header">
        <div className="tk-lp-header-inner">
          <div className="tk-lp-brand-group">
            <TokenyAppSwitcher currentApp="phasegrid" />
            <span className="h-4 w-px bg-slate-200" />
            <a
              href="#top"
              onClick={(e) => {
                e.preventDefault();
                scrollToSection('top');
              }}
              className="tk-lp-brand-link"
            >
              <TokenyLogoMark size={28} />
              <span className="tk-lp-brand-cn">序格</span>
              <span className="tk-lp-brand-en">PhaseGrid</span>
            </a>
            <span className="tk-lp-badge">Tokeny 云服务</span>
          </div>

          <nav aria-label="主导航" className="tk-lp-nav">
            <a
              href="#features"
              onClick={(e) => {
                e.preventDefault();
                scrollToSection('features');
              }}
            >
              核心能力
            </a>
            <a
              href="#templates"
              onClick={(e) => {
                e.preventDefault();
                scrollToSection('templates');
              }}
            >
              行业模板
            </a>
            <a
              href="#ecosystem"
              onClick={(e) => {
                e.preventDefault();
                scrollToSection('ecosystem');
              }}
            >
              生态服务
            </a>
          </nav>

          <div className="tk-lp-actions">
            <PhaseGridThemeToggle />
            <a
              href={effectiveMembershipUrl}
              target="_blank"
              rel="noopener noreferrer"
              className="tk-lp-btn-ghost hidden sm:inline-flex"
            >
              了解积分权益
            </a>
            <button
              type="button"
              data-testid="landing-enter-workspace-btn"
              onClick={() => onEnterWorkspace('all')}
              className="tk-lp-btn-primary"
            >
              <span>进入工作台</span>
              <ArrowRight className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>
      </header>

      {/* ── 2. Commercial Split Hero & 4-View Enterprise Project Stage ─────── */}
      <section
        id="showcase"
        className="relative overflow-hidden border-b border-slate-200/80 bg-gradient-to-b from-white via-white to-[#f8fafc]"
      >
        <div
          aria-hidden="true"
          className="pointer-events-none absolute inset-0 bg-[radial-gradient(ellipse_65%_45%_at_50%_-8%,rgba(99,85,255,0.11),transparent)]"
        />

        <div className="relative mx-auto max-w-7xl px-6 pt-12 pb-16 lg:pt-16 lg:pb-20">
          <div className="grid grid-cols-1 items-center gap-10 lg:grid-cols-12 xl:gap-12">
            {/* Left Copy Column */}
            <div className="flex flex-col items-start lg:col-span-5">
              <div className="mb-5 inline-flex items-center gap-2 rounded-full border border-indigo-200/80 bg-indigo-50 px-3 py-1 text-xs font-semibold text-indigo-700">
                <Award className="h-3.5 w-3.5 shrink-0 text-indigo-600" />
                <span>Tokeny 企业级项目排期与交付协同平台</span>
              </div>

              <h1 className="text-3xl leading-[1.16] font-extrabold tracking-tight text-slate-950 sm:text-4xl xl:text-[44px]">
                掌控关键交付路径，
                <br />
                让每一次项目上线
                <span className="bg-gradient-to-r from-[#6355ff] via-[#4f46e5] to-indigo-500 bg-clip-text text-transparent">
                  准点可控
                </span>
              </h1>

              <p className="mt-5 text-[15px] leading-7 text-slate-600">
                专为 PMO、产研、政企交付与运营团队打造。将关键路径甘特图、高管里程碑路线图、目标拆解表与成员负载看板融于一体，提前预警延期风险，一键生成客户汇报门户。
              </p>

              <div className="mt-8 flex flex-wrap items-center gap-3">
                <button
                  type="button"
                  data-testid="hero-enter-workspace-btn"
                  onClick={() => onEnterWorkspace('all')}
                  style={{
                    background: 'var(--tk-brand-gradient)',
                    boxShadow: '0 12px 28px -6px rgba(79, 70, 229, 0.42)',
                  }}
                  className="inline-flex h-12 cursor-pointer items-center justify-center gap-2 rounded-xl px-6 text-sm font-semibold text-white transition-all hover:opacity-95"
                >
                  <FolderKanban className="h-4 w-4" />
                  <span>
                    {authenticatedOnline
                      ? `进入我的工作台 (${projectsList.length} 项目)`
                      : '免费开启项目排期'}
                  </span>
                  <ArrowRight className="h-4 w-4" />
                </button>

                <button
                  type="button"
                  onClick={() => scrollToSection('templates')}
                  className="inline-flex h-12 cursor-pointer items-center justify-center gap-2 rounded-xl border border-slate-200/90 bg-white px-5 text-sm font-semibold text-slate-800 shadow-2xs transition-all hover:border-indigo-300 hover:bg-slate-50"
                >
                  <Layers className="h-4 w-4 text-indigo-600" />
                  <span>选用 {INDUSTRY_TEMPLATES.length} 套行业样板</span>
                </button>
              </div>

              <div className="mt-7 grid grid-cols-2 gap-x-5 gap-y-2.5 text-xs text-slate-600">
                <span className="inline-flex items-center gap-1.5 font-medium">
                  <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-emerald-500" />
                  内置中国法定节假日调休
                </span>
                <span className="inline-flex items-center gap-1.5 font-medium">
                  <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-emerald-500" />
                  口令保护对外客户汇报门户
                </span>
                <span className="inline-flex items-center gap-1.5 font-medium">
                  <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-emerald-500" />
                  AI 智能拆解与变更影响预演
                </span>
                <span className="inline-flex items-center gap-1.5 font-medium">
                  <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-emerald-500" />
                  高清甘特长卷与周报 PDF 导出
                </span>
              </div>
            </div>

            {/* Right Column: Interactive 4-View Enterprise Stage */}
            <div className="lg:col-span-7">
              <div className="overflow-hidden rounded-2xl border border-slate-200/90 bg-white shadow-[0_24px_64px_-16px_rgba(15,23,42,0.13)]">
                <div className="flex items-center justify-between gap-3 border-b border-slate-200/80 bg-slate-50/90 px-4 py-2.5">
                  <div className="flex shrink-0 items-center gap-1.5">
                    <span className="h-2.5 w-2.5 rounded-full bg-slate-300" />
                    <span className="h-2.5 w-2.5 rounded-full bg-slate-300" />
                    <span className="h-2.5 w-2.5 rounded-full bg-slate-300" />
                    <span className="ml-2 hidden text-xs font-semibold text-slate-700 sm:inline">
                      序格项目统筹中心 · 年度旗舰解决方案交付
                    </span>
                  </div>
                  <button
                    type="button"
                    onClick={() => onEnterActiveProject(activeHeroView)}
                    title="进入操作台体验此视图"
                    className="shrink-0 cursor-pointer rounded-md p-1.5 text-slate-400 transition-colors hover:bg-slate-200/60 hover:text-slate-700"
                  >
                    <Maximize2 className="h-3.5 w-3.5" />
                  </button>
                </div>

                {/* 4-View Interactive Tab Switcher */}
                <div className="flex items-center gap-1.5 overflow-x-auto border-b border-slate-100 bg-white px-3.5 py-2.5">
                  {HERO_VIEW_TABS.map((tab) => {
                    const active = tab.id === activeHeroView;
                    const Icon = tab.icon;
                    return (
                      <button
                        key={tab.id}
                        type="button"
                        data-testid={`hero-tab-${tab.id}`}
                        onClick={() => setActiveHeroView(tab.id)}
                        className={`inline-flex shrink-0 cursor-pointer items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-semibold transition-all ${
                          active
                            ? 'bg-indigo-600 text-white shadow-xs'
                            : 'text-slate-600 hover:bg-slate-100 hover:text-slate-900'
                        }`}
                      >
                        <Icon className="h-3.5 w-3.5" />
                        <span>{tab.label}</span>
                      </button>
                    );
                  })}
                </div>

                {/* Live 16:10 Vector Preview Stage */}
                <div className="relative aspect-[16/10] w-full bg-[#f8fafc] bg-[radial-gradient(#e2e8f0_1px,transparent_1px)] [background-size:18px_18px] p-3 sm:p-4">
                  <div className="h-full w-full overflow-hidden rounded-xl border border-slate-200/85 bg-white shadow-2xs">
                    <HeroInteractiveViewPreview activeView={activeHeroView} />
                  </div>
                </div>

                {/* Stage Footer */}
                <div className="flex items-center justify-between gap-3 border-t border-slate-100 bg-white px-4 py-3">
                  <div className="min-w-0">
                    <div className="flex items-center gap-2">
                      <h2 className="truncate text-[13px] font-bold text-slate-900">
                        {activeHeroMeta.title}
                      </h2>
                      <span className="hidden shrink-0 rounded-md bg-indigo-50 px-2 py-0.5 text-[11px] font-semibold text-indigo-700 sm:inline">
                        {activeHeroMeta.badge}
                      </span>
                    </div>
                    <p className="mt-0.5 truncate text-[11px] text-slate-500">
                      {activeHeroMeta.desc}
                    </p>
                  </div>
                  <button
                    type="button"
                    data-testid="hero-try-view-btn"
                    onClick={() => onEnterActiveProject(activeHeroView)}
                    className="inline-flex h-8 shrink-0 cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-3.5 text-xs font-semibold text-white shadow-xs transition-colors hover:bg-indigo-700"
                  >
                    <span>体验此视图</span>
                    <ArrowRight className="h-3.5 w-3.5" />
                  </button>
                </div>
              </div>
            </div>
          </div>

          {/* Commercial Value Metrics Ribbon */}
          <div className="mt-14 grid grid-cols-2 gap-6 border-t border-slate-200/80 pt-8 lg:grid-cols-4">
            {[
              {
                val: '4 大同源视图',
                label: '甘特图、路线图、拆解表与看板一处修改全局同步',
              },
              {
                val: '0.5 天精细排期',
                label: '自动适配中国法定节假日与周末补班调休日历',
              },
              {
                val: '一键对外门户',
                label: '向客户与管理层安全共享实时进度，隐去内部敏感备注',
              },
              {
                val: '关键链提前预警',
                label: '自动识别零缓冲瓶颈任务与成员多项目并行撞期',
              },
            ].map((m) => (
              <div key={m.val} className="flex flex-col">
                <span className="text-xl font-extrabold tracking-tight text-slate-900 sm:text-2xl">
                  {m.val}
                </span>
                <span className="mt-1 text-xs leading-relaxed text-slate-500">{m.label}</span>
              </div>
            ))}
          </div>
        </div>
      </section>

      {/* ── 3. Commercial Bento Feature Grid (#features) ───────────────────── */}
      <section id="features" className="mx-auto max-w-7xl px-6 py-20">
        <div className="mb-12 max-w-2xl">
          <div className="inline-flex items-center gap-1.5 text-xs font-bold tracking-wider text-indigo-600 uppercase">
            <Sparkles className="h-3.5 w-3.5" />
            <span>企业级核心能力</span>
          </div>
          <h2 className="mt-2 text-2xl font-extrabold tracking-tight text-slate-950 sm:text-3xl">
            从立项拆解、过程纠偏到客户汇报，一套平台全闭环
          </h2>
          <p className="mt-2.5 text-sm leading-relaxed text-slate-600">
            摒弃僵化的传统重型表单与静态表格，让项目排期成为团队每天真正愿意打开并信赖的作战指挥台。
          </p>
        </div>

        <div className="grid grid-cols-1 gap-5 lg:grid-cols-12">
          {/* Flagship Bento 1 (7 cols) */}
          <div className="flex flex-col justify-between rounded-2xl border border-slate-200/90 bg-white p-6 shadow-2xs transition-colors hover:border-indigo-300 sm:p-7 lg:col-span-7">
            <div>
              <div className="mb-4 inline-flex items-center gap-2 rounded-lg bg-rose-50 px-2.5 py-1 text-xs font-semibold text-rose-700">
                <Flame className="h-3.5 w-3.5" />
                <span>关键路径推演与本土化日历</span>
              </div>
              <h3 className="text-lg font-bold text-slate-900 sm:text-xl">
                前置节点一旦波动，全局交付影响与瓶颈链路即刻浮现
              </h3>
              <p className="mt-2 text-xs leading-relaxed text-slate-600 sm:text-sm">
                自动推演多级前置后置依赖关系，高亮决定最终交付日的零缓冲关键路径；原生内置中国法定节假日及调休补班日历，支持锁定计划基线进行偏差复盘。
              </p>
            </div>

            <div className="mt-6 grid grid-cols-1 gap-2.5 rounded-xl border border-slate-200 bg-slate-50/80 p-3.5 text-xs sm:grid-cols-3">
              <div className="rounded-lg border border-slate-200/80 bg-white p-3">
                <div className="font-bold text-slate-900">关键路径聚光灯</div>
                <div className="mt-1 text-[11px] text-slate-500">一眼锁定影响上线日的瓶颈环节</div>
              </div>
              <div className="rounded-lg border border-slate-200/80 bg-white p-3">
                <div className="font-bold text-slate-900">法定调休日历</div>
                <div className="mt-1 text-[11px] text-slate-500">自动跳过假期并计入周末调休班</div>
              </div>
              <div className="rounded-lg border border-slate-200/80 bg-white p-3">
                <div className="font-bold text-slate-900">计划基线对照</div>
                <div className="mt-1 text-[11px] text-slate-500">原定目标与当前预测同屏比对</div>
              </div>
            </div>
          </div>

          {/* Flagship Bento 2 (5 cols): AI Planning Co-pilot */}
          <div className="flex flex-col justify-between rounded-2xl bg-gradient-to-br from-indigo-950 via-slate-900 to-indigo-900 p-6 text-white shadow-md sm:p-7 lg:col-span-5">
            <div>
              <div className="mb-4 inline-flex items-center gap-2 rounded-lg border border-white/15 bg-white/10 px-2.5 py-1 text-xs font-semibold text-indigo-200">
                <Sparkles className="h-3.5 w-3.5" />
                <span>Tokeny AI 智能排期顾问</span>
              </div>
              <h3 className="text-lg font-bold sm:text-xl">
                一句话拆解完整项目计划，变更影响先预演再落盘
              </h3>
              <p className="mt-2 text-xs leading-relaxed text-slate-300 sm:text-sm">
                输入项目目标与截止日期，自动生成多阶段任务、合理工期与依赖关系草案；调整排期前直观预览总工期变化，经项目经理确认后一键应用。
              </p>
            </div>

            <div className="mt-6 space-y-2 rounded-xl border border-white/15 bg-white/10 p-3.5 text-xs">
              <div className="flex items-center justify-between text-[11px] text-indigo-200">
                <span>排期变更预演：联调顺延 +1.5 天</span>
                <span className="rounded bg-amber-400/20 px-2 py-0.5 font-semibold text-amber-200">
                  待确认应用
                </span>
              </div>
              <div className="text-[11px] text-slate-300">
                系统已评估下游 4 项关联任务影响，支持随时一键撤回
              </div>
            </div>
          </div>

          {/* Bento 3: External Client Portal */}
          <div className="rounded-2xl border border-slate-200/90 bg-white p-6 shadow-2xs transition-colors hover:border-indigo-300 lg:col-span-4">
            <div className="mb-4 flex h-10 w-10 items-center justify-center rounded-xl border border-sky-200/70 bg-sky-50 text-sky-600">
              <Share2 className="h-5 w-5" />
            </div>
            <h3 className="text-base font-bold text-slate-900">对外客户只读汇报门户</h3>
            <p className="mt-2 text-xs leading-relaxed text-slate-600">
              一键生成带访问口令与到期时间的专属汇报链接，向甲方或高管展示里程碑与实时进度，自动脱敏内部讨论与成员私人信息。
            </p>
          </div>

          {/* Bento 4: Resource Heatmap & Governance */}
          <div className="rounded-2xl border border-slate-200/90 bg-white p-6 shadow-2xs transition-colors hover:border-indigo-300 lg:col-span-4">
            <div className="mb-4 flex h-10 w-10 items-center justify-center rounded-xl border border-amber-200/70 bg-amber-50 text-amber-600">
              <ShieldCheck className="h-5 w-5" />
            </div>
            <h3 className="text-base font-bold text-slate-900">团队分级权限与跨项目统筹</h3>
            <p className="mt-2 text-xs leading-relaxed text-slate-600">
              提供所有者、管理员、成员、访客四级协作角色，在工作台统一聚合多项目健康度与个人近期关键待办，权责清晰可追溯。
            </p>
          </div>

          {/* Bento 5: Executive PDF & Excel/Table Interop */}
          <div className="rounded-2xl border border-slate-200/90 bg-white p-6 shadow-2xs transition-colors hover:border-indigo-300 lg:col-span-4">
            <div className="mb-4 flex h-10 w-10 items-center justify-center rounded-xl border border-emerald-200/70 bg-emerald-50 text-emerald-600">
              <FileText className="h-5 w-5" />
            </div>
            <h3 className="text-base font-bold text-slate-900">高清甘特长卷与周报导出</h3>
            <p className="mt-2 text-xs leading-relaxed text-slate-600">
              一键导出适合打印上墙的 A3/A4 高清矢量甘特全景图、一页纸管理层项目周报 PDF，并支持与办公表格双向批量导入导出。
            </p>
          </div>
        </div>
      </section>

      {/* ── 4. Interactive Industry & Team Solutions Tabs ──────────────────── */}
      <section className="border-y border-slate-200/80 bg-white py-20 px-6">
        <div className="mx-auto max-w-7xl">
          <div className="mb-9 flex flex-col justify-between gap-4 md:flex-row md:items-end">
            <div>
              <div className="text-xs font-bold tracking-wider text-indigo-600 uppercase">
                行业与团队解决方案
              </div>
              <h2 className="mt-2 text-2xl font-extrabold tracking-tight text-slate-950 sm:text-3xl">
                适配不同行业节奏的标准化交付体系
              </h2>
            </div>
            <div className="flex flex-wrap gap-2">
              {SOLUTIONS.map((sol) => {
                const Icon = sol.icon;
                const active = sol.id === activeSolution.id;
                return (
                  <button
                    key={sol.id}
                    type="button"
                    onClick={() => setActiveSolutionId(sol.id)}
                    className={`inline-flex cursor-pointer items-center gap-1.5 rounded-xl border px-3.5 py-2 text-xs font-semibold transition-all ${
                      active
                        ? 'border-indigo-600 bg-indigo-600 text-white shadow-xs'
                        : 'border-slate-200 bg-slate-50 text-slate-700 hover:border-indigo-300 hover:bg-white'
                    }`}
                  >
                    <Icon className="h-3.5 w-3.5" />
                    <span>{sol.team}</span>
                  </button>
                );
              })}
            </div>
          </div>

          <div className="grid grid-cols-1 items-center gap-8 rounded-2xl border border-slate-200 bg-[#f8fafc] p-6 sm:p-8 lg:grid-cols-12 lg:p-10">
            <div className="space-y-5 lg:col-span-7">
              <span className="inline-flex items-center gap-1.5 rounded-full border border-indigo-200/80 bg-indigo-50 px-2.5 py-1 text-xs font-semibold text-indigo-700">
                {activeSolution.team}
              </span>
              <h3 className="text-xl leading-snug font-extrabold text-slate-950 sm:text-2xl">
                {activeSolution.headline}
              </h3>
              <p className="text-sm leading-relaxed text-slate-600">{activeSolution.desc}</p>

              <ul className="space-y-2.5 pt-1">
                {activeSolution.outcomes.map((item) => (
                  <li key={item} className="flex items-start gap-2.5 text-xs text-slate-700 sm:text-sm">
                    <span className="mt-0.5 flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-emerald-100 text-emerald-700">
                      <Check className="h-3 w-3" />
                    </span>
                    <span>{item}</span>
                  </li>
                ))}
              </ul>

              <div className="pt-2">
                <button
                  type="button"
                  onClick={() => handleLaunchSolutionTemplate(activeSolution)}
                  className="inline-flex h-10 cursor-pointer items-center gap-2 rounded-xl bg-indigo-600 px-5 text-xs font-semibold text-white transition-colors hover:bg-indigo-700"
                >
                  <span>使用该场景排期方案</span>
                  <ArrowRight className="h-3.5 w-3.5" />
                </button>
              </div>
            </div>

            <div className="rounded-2xl border border-slate-200/90 bg-white p-6 shadow-sm lg:col-span-5">
              <div className="mb-3.5 text-xs font-bold tracking-wider text-slate-500 uppercase">
                标准管理交付物
              </div>
              <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                {activeSolution.deliverables.map((doc) => (
                  <div
                    key={doc}
                    onClick={() => onEnterWorkspace('templates')}
                    className="flex cursor-pointer items-center gap-2.5 rounded-xl border border-slate-200/90 bg-slate-50/70 p-3.5 transition-colors hover:border-indigo-300 hover:bg-indigo-50/50"
                  >
                    <FileCheck2 className="h-4 w-4 shrink-0 text-indigo-600" />
                    <span className="text-xs font-semibold text-slate-800">{doc}</span>
                  </div>
                ))}
              </div>
              <div className="mt-4 flex items-center justify-between border-t border-slate-100 pt-4 text-xs text-slate-500">
                <span>支持按企业实际流程自由增删阶段与里程碑</span>
                <button
                  type="button"
                  onClick={() => scrollToSection('templates')}
                  className="inline-flex cursor-pointer items-center gap-0.5 font-semibold text-indigo-600 hover:text-indigo-700"
                >
                  <span>浏览样板</span>
                  <ArrowUpRight className="h-3.5 w-3.5" />
                </button>
              </div>
            </div>
          </div>
        </div>
      </section>

      {/* ── 5. Interactive Industry Templates Showcase Gallery (#templates) ── */}
      <section id="templates" className="mx-auto max-w-7xl px-6 py-20">
        <div className="mb-7 flex flex-col justify-between gap-4 md:flex-row md:items-end">
          <div>
            <div className="inline-flex items-center gap-2 text-xs font-bold tracking-wider text-indigo-600 uppercase">
              <Layers className="h-3.5 w-3.5" />
              <span>行业排期样板中心</span>
            </div>
            <div className="mt-2 flex flex-wrap items-center gap-3">
              <h2 className="text-2xl font-extrabold tracking-tight text-slate-950 sm:text-3xl">
                开箱即用的企业级项目排期模板库
              </h2>
              <span
                data-testid="landing-template-count"
                className="inline-flex items-center rounded-full border border-indigo-200/80 bg-indigo-50 px-2.5 py-0.5 text-xs font-semibold text-indigo-700"
              >
                共 {INDUSTRY_TEMPLATES.length} 套
              </span>
            </div>
            <p className="mt-2 max-w-2xl text-sm text-slate-600">
              预置完整阶段划分、前后置依赖关系、里程碑节点与工作日历，点击即可创建项目并进入四视图排期操作台。
            </p>
          </div>

          <div className="flex shrink-0 items-center gap-2">
            <button
              type="button"
              onClick={onQuickCreateBlank}
              className="inline-flex h-9 cursor-pointer items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3.5 text-xs font-semibold text-slate-700 transition-colors hover:bg-slate-50"
            >
              <Plus className="h-3.5 w-3.5 text-indigo-600" />
              <span>新建空白项目</span>
            </button>
            <button
              type="button"
              onClick={() => onEnterWorkspace('templates')}
              className="inline-flex h-9 cursor-pointer items-center gap-1.5 rounded-lg border border-indigo-200/70 bg-indigo-50 px-3.5 text-xs font-semibold text-indigo-700 transition-colors hover:bg-indigo-100"
            >
              <span>在工作台中管理</span>
              <ArrowUpRight className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>

        {/* Search + Category Filter Bar */}
        <div className="mb-7 space-y-3.5 rounded-2xl border border-slate-200/90 bg-white p-3.5 shadow-2xs sm:p-4">
          <div className="relative">
            <Search className="pointer-events-none absolute top-1/2 left-3.5 h-4 w-4 -translate-y-1/2 text-slate-400" />
            <input
              type="text"
              value={searchQuery}
              onChange={(e) => setSearchQuery(e.target.value)}
              placeholder="搜索软件发布、政企交付、安全合规、硬件试产、全渠道大促..."
              aria-label="搜索行业样板"
              className="h-10 w-full rounded-xl border border-slate-200 bg-[#f8fafc] pr-9 pl-10 text-sm text-slate-900 placeholder:text-slate-400 transition-all focus:border-indigo-500 focus:bg-white focus:ring-2 focus:ring-indigo-500/20 focus:outline-none"
            />
            {searchQuery && (
              <button
                type="button"
                onClick={() => setSearchQuery('')}
                aria-label="清空搜索"
                className="absolute top-1/2 right-2.5 -translate-y-1/2 cursor-pointer rounded-md p-1 text-slate-400 hover:text-slate-600"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            )}
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            {categories.map((cat) => {
              const active = activeCategory === cat.name;
              return (
                <button
                  key={cat.name}
                  type="button"
                  onClick={() => setActiveCategory(cat.name)}
                  className={`inline-flex shrink-0 cursor-pointer items-center gap-1.5 rounded-lg border px-3 py-1.5 text-xs font-medium transition-all ${
                    active
                      ? 'border-indigo-600 bg-indigo-600 text-white shadow-xs'
                      : 'border-slate-200 bg-white text-slate-600 hover:border-indigo-300 hover:text-slate-900'
                  }`}
                >
                  <span>{cat.name}</span>
                  <span
                    className={`rounded-full px-1.5 py-0.2 text-[10px] font-semibold ${
                      active ? 'bg-white/20 text-white' : 'bg-slate-100 text-slate-500'
                    }`}
                  >
                    {cat.count}
                  </span>
                </button>
              );
            })}
          </div>
        </div>

        {/* Template Grid */}
        {filteredTemplates.length === 0 ? (
          <div className="rounded-2xl border border-dashed border-slate-300 bg-white px-6 py-14 text-center">
            <Search className="mx-auto mb-3 h-8 w-8 text-slate-300" />
            <h3 className="text-base font-semibold text-slate-800">未找到匹配的行业样板</h3>
            <button
              type="button"
              onClick={() => {
                setActiveCategory('全部');
                setSearchQuery('');
              }}
              className="mt-4 inline-flex h-9 cursor-pointer items-center rounded-lg bg-indigo-600 px-4 text-xs font-semibold text-white hover:bg-indigo-500"
            >
              重置筛选条件
            </button>
          </div>
        ) : (
          <div className="grid grid-cols-1 gap-5 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
            {filteredTemplates.map((tpl) => {
              const leafCount = tpl.phases.reduce((sum, p) => sum + p.leaves.length, 0);
              return (
                <article
                  key={tpl.id}
                  className="group flex flex-col overflow-hidden rounded-2xl border border-slate-200/90 bg-white shadow-2xs transition-all duration-200 hover:-translate-y-0.5 hover:border-indigo-300 hover:shadow-xl hover:shadow-indigo-950/5"
                >
                  <div className="relative aspect-[16/10] w-full overflow-hidden border-b border-slate-100 bg-slate-100/60 p-2">
                    <div className="h-full w-full overflow-hidden rounded-lg border border-slate-200/70 bg-white">
                      <TemplateMiniGanttPreview tpl={tpl} />
                    </div>

                    <span className="absolute top-3 left-3 rounded-md border border-slate-200/80 bg-white/95 px-2 py-0.5 text-[10px] font-semibold text-slate-700 shadow-xs">
                      {tpl.category}
                    </span>
                    <span className="absolute top-3 right-3 rounded-md border border-indigo-200/80 bg-indigo-50/95 px-2 py-0.5 font-mono text-[10px] font-bold text-indigo-700 shadow-xs">
                      {tpl.codePrefix}
                    </span>

                    <div className="absolute inset-0 flex items-center justify-center gap-2 bg-slate-950/45 px-3 opacity-0 backdrop-blur-[2px] transition-opacity duration-200 group-focus-within:opacity-100 group-hover:opacity-100">
                      <button
                        type="button"
                        onClick={() => setPreviewTpl(tpl)}
                        className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg bg-white/95 px-3 text-xs font-semibold text-slate-800 shadow-md transition-colors hover:bg-white"
                      >
                        <Eye className="h-3.5 w-3.5" />
                        <span>阶段预览</span>
                      </button>
                      <button
                        type="button"
                        onClick={() => onUseTemplate(tpl)}
                        className="inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-lg bg-indigo-600 px-3 text-xs font-semibold text-white shadow-md transition-colors hover:bg-indigo-500"
                      >
                        <span>立即启用</span>
                        <ArrowRight className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </div>

                  <div className="flex flex-1 flex-col p-4">
                    <h3 className="line-clamp-1 text-[14px] font-bold text-slate-900 transition-colors group-hover:text-indigo-600">
                      {tpl.name}
                    </h3>
                    <p className="mt-1 line-clamp-2 flex-1 text-xs leading-relaxed text-slate-500">
                      {tpl.summary}
                    </p>

                    <div className="mt-3 flex items-center justify-between border-t border-slate-100 pt-2.5 text-[11px]">
                      <span className="inline-flex items-center gap-1 text-slate-500 tabular-nums">
                        <CalendarDays className="h-3 w-3 text-slate-400" />
                        <span>
                          {tpl.phases.length} 阶段 · {leafCount} 项任务
                        </span>
                      </span>
                      <button
                        type="button"
                        onClick={() => onUseTemplate(tpl)}
                        className="inline-flex cursor-pointer items-center gap-0.5 font-semibold text-indigo-600 hover:text-indigo-500"
                      >
                        <span>使用样板</span>
                        <ArrowUpRight className="h-3 w-3" />
                      </button>
                    </div>
                  </div>
                </article>
              );
            })}
          </div>
        )}
      </section>

      {/* ── 6. Transparent Commercial Service Plans & Enterprise Governance ── */}
      <section className="border-y border-slate-200/80 bg-white py-20 px-6">
        <div className="mx-auto max-w-6xl">
          <div className="mx-auto mb-12 max-w-2xl text-center">
            <span className="text-xs font-bold tracking-wider text-indigo-600 uppercase">
              商业服务与权益方案
            </span>
            <h2 className="mt-2 text-2xl font-extrabold tracking-tight text-slate-950 sm:text-3xl">
              核心项目排期与协作免费开放，AI 算力按需全生态共享
            </h2>
            <p className="mt-2.5 text-sm text-slate-600">
              不限视图切换、不加导出水印，用透明现代的云服务方案陪伴团队从十人走向百人规模。
            </p>
          </div>

          <div className="grid grid-cols-1 gap-6 md:grid-cols-2">
            <div className="flex flex-col justify-between rounded-2xl border border-slate-200 bg-[#f8fafc] p-7">
              <div>
                <div className="flex items-center justify-between gap-2">
                  <span className="text-sm font-bold text-slate-900">专业项目工作台</span>
                  <span className="rounded-full border border-emerald-200 bg-emerald-50 px-2.5 py-0.5 text-xs font-semibold text-emerald-700">
                    注册即享
                  </span>
                </div>
                <div className="mt-4 flex items-baseline gap-1.5">
                  <span className="text-3xl font-extrabold text-slate-950">¥0</span>
                  <span className="text-xs text-slate-500">/ 四视图排期、客户门户与无水印导出免费开放</span>
                </div>
                <ul className="mt-6 space-y-3 text-xs text-slate-700 sm:text-sm">
                  <li className="flex items-center gap-2.5">
                    <CheckCircle2 className="h-4 w-4 shrink-0 text-emerald-500" />
                    <span>甘特图、高管路线图、目标拆解表与负载看板全功能开放</span>
                  </li>
                  <li className="flex items-center gap-2.5">
                    <CheckCircle2 className="h-4 w-4 shrink-0 text-emerald-500" />
                    <span>内置中国法定节假日调休日历与关键路径自动推演</span>
                  </li>
                  <li className="flex items-center gap-2.5">
                    <CheckCircle2 className="h-4 w-4 shrink-0 text-emerald-500" />
                    <span>对外客户只读进度汇报门户与高清无水印 PDF / 表格导出</span>
                  </li>
                  <li className="flex items-center gap-2.5">
                    <CheckCircle2 className="h-4 w-4 shrink-0 text-emerald-500" />
                    <span>多项目工作空间、计划基线对比与团队分级权限管理</span>
                  </li>
                </ul>
              </div>
              <button
                type="button"
                onClick={() => onEnterWorkspace('all')}
                className="mt-7 h-11 w-full cursor-pointer rounded-xl bg-slate-900 text-sm font-semibold text-white transition-colors hover:bg-slate-800"
              >
                免费进入项目工作台
              </button>
            </div>

            <div className="flex flex-col justify-between rounded-2xl border-2 border-indigo-500 bg-white p-7 shadow-lg shadow-indigo-950/5">
              <div>
                <div className="flex items-center justify-between gap-2">
                  <span className="text-sm font-bold text-indigo-950">Tokeny AI 通用算力会员</span>
                  <span className="inline-flex items-center gap-1 rounded-full border border-amber-200 bg-amber-50 px-2.5 py-0.5 text-xs font-semibold text-amber-800">
                    <Coins className="h-3 w-3 text-amber-500" />
                    全生态通用积分
                  </span>
                </div>
                <div className="mt-4 flex items-baseline gap-1.5">
                  <span className="text-3xl font-extrabold text-slate-950">按需共享</span>
                  <span className="text-xs text-slate-500">/ 一套账户积分畅享 Tokeny 全矩阵</span>
                </div>
                <ul className="mt-6 space-y-3 text-xs text-slate-700 sm:text-sm">
                  <li className="flex items-center gap-2.5">
                    <CheckCircle2 className="h-4 w-4 shrink-0 text-indigo-600" />
                    <span>一句话生成多阶段任务拆解、工期估算与依赖关系草案</span>
                  </li>
                  <li className="flex items-center gap-2.5">
                    <CheckCircle2 className="h-4 w-4 shrink-0 text-indigo-600" />
                    <span>智能诊断关键路径延期风险、人力撞期过载与排期优化建议</span>
                  </li>
                  <li className="flex items-center gap-2.5">
                    <CheckCircle2 className="h-4 w-4 shrink-0 text-indigo-600" />
                    <span>零配置直连官方多款旗舰模型，免填任何第三方密钥</span>
                  </li>
                  <li className="flex items-center gap-2.5">
                    <CheckCircle2 className="h-4 w-4 shrink-0 text-indigo-600" />
                    <span>积分在序格、墨格、光格、绘界与桌面端全生态通用</span>
                  </li>
                </ul>
              </div>
              <a
                href={effectiveMembershipUrl}
                target="_blank"
                rel="noopener noreferrer"
                style={{ background: 'var(--tk-brand-gradient)' }}
                className="mt-7 inline-flex h-11 w-full items-center justify-center gap-2 rounded-xl text-sm font-semibold text-white no-underline transition-opacity hover:opacity-95"
              >
                <span>了解 Tokeny 会员与积分方案</span>
                <ExternalLink className="h-3.5 w-3.5" />
              </a>
            </div>
          </div>

          <div className="mt-8 grid grid-cols-1 gap-4 rounded-2xl border border-slate-200 bg-slate-50/80 px-6 py-4 text-xs text-slate-600 md:grid-cols-3">
            <div className="flex items-center gap-2.5">
              <ShieldCheck className="h-4 w-4 shrink-0 text-indigo-600" />
              <span>
                <strong className="text-slate-900">多租户空间严格隔离：</strong>
                企业项目排期、成员名单与里程碑记录按独立空间安全存储
              </span>
            </div>
            <div className="flex items-center gap-2.5">
              <Lock className="h-4 w-4 shrink-0 text-indigo-600" />
              <span>
                <strong className="text-slate-900">对外门户隐私脱敏：</strong>
                外部分享自动过滤内部备注、成员联系方式与私密讨论
              </span>
            </div>
            <div className="flex items-center gap-2.5">
              <Award className="h-4 w-4 shrink-0 text-indigo-600" />
              <span>
                <strong className="text-slate-900">商业级交付体验：</strong>
                零广告干扰、零导出水印，随时一键生成高层汇报长图与周报
              </span>
            </div>
          </div>
        </div>
      </section>

      {/* ── 7. Tokeny 4-Service Cloud Ecosystem Matrix (#ecosystem) ───────── */}
      <section id="ecosystem" className="mx-auto max-w-7xl px-6 py-20">
        <div className="mx-auto mb-12 max-w-2xl text-center">
          <span className="text-xs font-bold tracking-wider text-indigo-600 uppercase">
            Tokeny 生产力套件矩阵
          </span>
          <h2 className="mt-2 text-2xl font-extrabold tracking-tight text-slate-950 sm:text-3xl">
            一个 Tokeny 账号，畅享四款专业企业级云应用
          </h2>
          <p className="mt-2.5 text-sm text-slate-600">
            光格、墨格、序格、绘界共享统一单点登录与通用算力积分池，跨应用无缝切换协同。
          </p>
        </div>

        <div className="grid grid-cols-1 gap-5 sm:grid-cols-2 lg:grid-cols-4">
          {TOKENY_ECOSYSTEM_APPS.map((app) => {
            const isCurrent = app.id === 'phasegrid';
            return isCurrent ? (
              <div
                key={app.id}
                className="flex flex-col justify-between rounded-2xl border border-indigo-300 bg-indigo-50/60 p-5 ring-1 ring-indigo-500/15"
              >
                <div>
                  <div className="flex items-center justify-between gap-2">
                    <TokenyLogoMark size={28} />
                    <span className="rounded-full bg-indigo-600 px-2.5 py-0.5 text-[11px] font-semibold text-white">
                      当前应用
                    </span>
                  </div>
                  <h3 className="mt-4 text-base font-bold text-slate-900">{app.name}</h3>
                  <p className="mt-1.5 text-xs leading-relaxed text-slate-600">
                    关键路径甘特图、高层里程碑路线图、目标拆解与团队负载统筹云平台。
                  </p>
                </div>
                <div className="mt-5 border-t border-indigo-200/60 pt-3">
                  <button
                    type="button"
                    onClick={() => onEnterWorkspace('all')}
                    className="inline-flex h-8 w-full cursor-pointer items-center justify-center gap-1.5 rounded-lg bg-indigo-600 text-xs font-semibold text-white hover:bg-indigo-700"
                  >
                    <span>进入序格工作台</span>
                    <ArrowRight className="h-3.5 w-3.5" />
                  </button>
                </div>
              </div>
            ) : (
              <a
                key={app.id}
                href={app.href}
                target="_blank"
                rel="noopener noreferrer"
                className="group flex flex-col justify-between rounded-2xl border border-slate-200 bg-white p-5 no-underline shadow-2xs transition-all hover:border-indigo-300 hover:shadow-md"
              >
                <div>
                  <div className="flex items-center justify-between gap-2">
                    <TokenyLogoMark size={28} />
                    <span className="rounded-full bg-slate-100 px-2.5 py-0.5 text-[11px] font-medium text-slate-600 group-hover:bg-indigo-50 group-hover:text-indigo-700">
                      Tokeny 云服务
                    </span>
                  </div>
                  <h3 className="mt-4 text-base font-bold text-slate-900 group-hover:text-indigo-600">
                    {app.name}
                  </h3>
                  <p className="mt-1.5 text-xs leading-relaxed text-slate-600">
                    {app.id === 'lumagrid'
                      ? '商业级智能影像精修、发丝级抠图换底与多图层视觉设计平台。'
                      : app.id === 'inkgrid'
                        ? '企业级复杂中国式财务报表设计与高精度业务单据套打平台。'
                        : 'AI 驱动的系统架构制图、业务泳道流程与多人实时协作白板。'}
                  </p>
                </div>
                <div className="mt-5 border-t border-slate-100 pt-3">
                  <span className="inline-flex h-8 w-full items-center justify-center gap-1.5 rounded-lg border border-slate-200 bg-white text-xs font-semibold text-slate-700 transition-colors group-hover:bg-slate-50">
                    <span>前往 {app.shortName}</span>
                    <ExternalLink className="h-3 w-3" />
                  </span>
                </div>
              </a>
            );
          })}
        </div>

        {/* Closing Executive Conversion Banner */}
        <div className="mt-14 flex flex-col items-start justify-between gap-6 rounded-2xl bg-gradient-to-r from-slate-950 via-indigo-950 to-slate-900 p-8 text-white shadow-xl sm:p-10 md:flex-row md:items-center">
          <div>
            <h3 className="text-xl font-extrabold tracking-tight sm:text-2xl">
              立即开启清晰、准点的团队项目交付体验
            </h3>
            <p className="mt-1.5 text-xs text-slate-300 sm:text-sm">
              支持多项目工作台统筹、跨项目关键待办聚合与对外客户只读进度门户。
            </p>
          </div>
          <div className="flex shrink-0 flex-wrap items-center gap-3">
            <button
              type="button"
              onClick={() => onEnterWorkspace('all')}
              style={{ background: 'var(--tk-brand-gradient)' }}
              className="inline-flex h-11 cursor-pointer items-center gap-2 rounded-xl px-6 text-sm font-semibold text-white transition-opacity hover:opacity-95"
            >
              <span>免费进入工作台</span>
              <ArrowRight className="h-4 w-4" />
            </button>
            <button
              type="button"
              onClick={() => onEnterActiveProject('gantt')}
              className="inline-flex h-11 cursor-pointer items-center gap-1.5 rounded-xl border border-white/15 bg-white/10 px-5 text-sm font-semibold text-white transition-colors hover:bg-white/15"
            >
              <span>打开排期操作台</span>
            </button>
          </div>
        </div>
      </section>

      {/* ── 8. Unified Dark 4-Column Ecosystem Footer (.tk-lp-footer) ─────── */}
      <footer className="tk-lp-footer" data-testid="landing-footer">
        <div className="tk-lp-footer-grid">
          <div className="tk-lp-footer-col">
            <div className="mb-3 flex items-center gap-2.5">
              <TokenyLogoMark size={28} />
              <span className="text-[15px] font-bold text-white">
                Tokeny · 序格 PhaseGrid
              </span>
            </div>
            <p className="m-0 max-w-xs text-[13px] leading-relaxed text-slate-400">
              基于 Tokeny 统一账号与通用算力积分的企业级智能生产力云服务。
            </p>
          </div>

          <div className="tk-lp-footer-col">
            <h4>产品导航</h4>
            <ul>
              <li>
                <button type="button" onClick={() => onEnterWorkspace('all')}>
                  进入工作台
                </button>
              </li>
              <li>
                <button type="button" onClick={() => onEnterActiveProject('gantt')}>
                  在线操作台
                </button>
              </li>
              <li>
                <a
                  href="#features"
                  onClick={(e) => {
                    e.preventDefault();
                    scrollToSection('features');
                  }}
                >
                  核心能力
                </a>
              </li>
              <li>
                <a
                  href="#templates"
                  onClick={(e) => {
                    e.preventDefault();
                    scrollToSection('templates');
                  }}
                >
                  行业模板
                </a>
              </li>
            </ul>
          </div>

          <div className="tk-lp-footer-col">
            <h4>Tokeny 生态服务</h4>
            <ul>
              <li>
                <a
                  href="https://lumagrid.tokeny-ai.com"
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  光格 LumaGrid · 智能影像修图
                </a>
              </li>
              <li>
                <a
                  href="https://inkgrid.tokeny-ai.com"
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  墨格 InkGrid · 复杂报表套打
                </a>
              </li>
              <li>
                <a
                  href="https://phasegrid.tokeny-ai.com"
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  序格 PhaseGrid · 智能项目排期
                </a>
              </li>
              <li>
                <a
                  href="https://diagram.tokeny-ai.com"
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  绘界 DiagramForge · 架构协作白板
                </a>
              </li>
            </ul>
          </div>

          <div className="tk-lp-footer-col">
            <h4>账号与积分</h4>
            <ul>
              <li>
                <a href={TOKENY_SITE_URL} target="_blank" rel="noopener noreferrer">
                  Tokeny 官方网站
                </a>
              </li>
              <li>
                <a href={effectiveMembershipUrl} target="_blank" rel="noopener noreferrer">
                  会员与积分充值
                </a>
              </li>
              <li>
                <a href={TOKENY_SSO_URL} target="_blank" rel="noopener noreferrer">
                  统一单点登录
                </a>
              </li>
            </ul>
          </div>
        </div>

        <div className="tk-lp-footer-bottom">
          <span>© 2026 Tokeny AI. All rights reserved.</span>
          <span>Tokeny 统一 SaaS 服务体系 · 光格 · 墨格 · 序格 · 绘界</span>
        </div>
      </footer>

      {/* ── Shared Template Structure Preview Modal ───────────────────────── */}
      <TemplatePreviewModal
        tpl={previewTpl}
        onClose={() => setPreviewTpl(null)}
        onUseTemplate={onUseTemplate}
      />
    </div>
  );
};
