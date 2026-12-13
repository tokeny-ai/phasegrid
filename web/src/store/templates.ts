import {
  BitsetCalendar,
  CN_STATUTORY_OVERRIDES_2026_2027,
  formatEndSlotInclusive,
  formatSlotShort,
  getTodaySlot,
  parseIsoDateToSlot,
  slotToIsoDate,
} from '../calendar/bitsetCalendar';
import { escapeMarkdownTaskName, generatePhaseGridId } from '../shared/security';
import type {
  AIProposalDTO,
  BaselineEntity,
  CalendarConfig,
  DepType,
  DependencyEntity,
  DryRunPreviewDep,
  DryRunPreviewTask,
  MilestoneEntity,
  ProjectMeta,
  PublicPortalSnapshotDTO,
  RiskAuditReport,
  TaskEntity,
  TaskPriority,
  TaskStatus,
  UserMember,
} from '../types/domain';
import { auditProjectRisks, validateAndSolveCPM } from './cpmSolver';
import { generateBulkUniformKeys, type HydratedSnapshot } from './snapshotCodec';

export interface IndustryTemplateMeta {
  id: string;
  slug: string;
  codePrefix: string;
  name: string;
  category: string;
  calendarMode: 'cn_statutory' | 'intl_5day' | 'sprint_6day';
  calendarLabel: string;
  summary: string;
  milestoneNames: string[];
  phases: Array<{
    title: string;
    milestoneIdx?: number;
    leaves: Array<{
      title: string;
      dur: number; // half-days
      prio: TaskPriority;
      userIdx: number;
      pct?: number;
      status?: TaskStatus;
      depFromPrev?: { type: DepType; lag: number } | null;
      urlLabel?: string;
      url?: string;
      note?: string;
      baselineDeltaHalfDays?: number; // positive means current is delayed vs baseline
    }>;
  }>;
}

export const DEFAULT_TEAM_USERS: UserMember[] = [
  { id: 'usr_01j9x8k4g6h8j0k2m4n6', name: '陈默', avatarColor: '#4F46E5', role: 'owner' },
  { id: 'usr_01j9x8k5p7q9r1s3t5v7', name: '苏婉', avatarColor: '#0D9488', role: 'admin' },
  { id: 'usr_01j9x8k2m4n6p8q0r2v6', name: '林知序', avatarColor: '#7C3AED', role: 'member' },
  { id: 'usr_01j9x8k2m4n6p8q0r2w7', name: '周景行', avatarColor: '#D97706', role: 'member' },
  { id: 'usr_01j9x8k9a1b3c5d7e9f1', name: '顾清禾', avatarColor: '#059669', role: 'member' },
];

export const INDUSTRY_TEMPLATES: IndustryTemplateMeta[] = [
  {
    id: 'tpl_01j9x8m4a1b2c3d4e5f6',
    slug: 'rd-agile-release',
    codePrefix: 'AGL-26',
    name: '产研敏捷发版双周冲刺',
    category: '软件研发',
    calendarMode: 'cn_statutory',
    calendarLabel: '标准五天制 + 法定调休',
    summary: 'PRD 评审 → 接口契约冻结 → 前后端并行开发(SS+2) → 联调压测 → 灰度放量',
    milestoneNames: [
      'M1 需求与接口契约冻结',
      'M2 核心模块提测准入',
      'M3 性能压测与灰度放量',
      'M4 全量正式发版复盘',
    ],
    phases: [
      {
        title: '一阶段：需求对齐与技术契约冻结',
        milestoneIdx: 0,
        leaves: [
          {
            title: '核心业务流程 PRD 终审与边界收敛',
            dur: 4,
            prio: 'urgent',
            userIdx: 0,
            pct: 100,
            status: 'done',
            urlLabel: '飞书 PRD 定稿 v2.1',
            url: 'https://docs.phasegrid.example.com/prd/sprint-24',
            note: '已完成安全团队与法务合规字段会签',
          },
          {
            title: 'OpenAPI 3.1 接口契约与错误码矩阵冻结',
            dur: 3,
            prio: 'urgent',
            userIdx: 2,
            pct: 100,
            status: 'done',
            depFromPrev: { type: 'FS', lag: 0 },
            urlLabel: 'OpenAPI 契约文档',
            url: 'https://docs.phasegrid.example.com/api/spec-v24',
          },
          {
            title: '四视图交互高保真走查与标注交付',
            dur: 4,
            prio: 'high',
            userIdx: 4,
            pct: 100,
            status: 'done',
            depFromPrev: { type: 'SS', lag: 1 },
          },
        ],
      },
      {
        title: '二阶段：核心引擎与前端工作台并行研发',
        milestoneIdx: 1,
        leaves: [
          {
            title: '纯整数 CPM 排期内核与中国调休位图实现',
            dur: 6,
            prio: 'urgent',
            userIdx: 2,
            pct: 85,
            status: 'in_progress',
            depFromPrev: { type: 'FS', lag: 0 },
            baselineDeltaHalfDays: 2,
            note: '增加 2N 裂点图隐式父子环路最短路径提取，耗时增加 1 天',
          },
          {
            title: '双层 Canvas 60FPS 甘特渲染与正交折线缓存',
            dur: 6,
            prio: 'urgent',
            userIdx: 1,
            pct: 70,
            status: 'in_progress',
            depFromPrev: { type: 'SS', lag: 2 },
            baselineDeltaHalfDays: 2,
            urlLabel: 'Canvas 帧率基准报告',
            url: 'https://docs.phasegrid.example.com/perf/canvas-60fps',
          },
          {
            title: 'WebSocket 实时多人协同房间联调',
            dur: 5,
            prio: 'high',
            userIdx: 1, // Parallel overlap with Su Wan to showcase workload collision!
            pct: 40,
            status: 'in_progress',
            depFromPrev: { type: 'SS', lag: 2 },
          },
          {
            title: '客户只读进度门户与访问口令守卫',
            dur: 4,
            prio: 'medium',
            userIdx: 3,
            pct: 30,
            status: 'todo',
            depFromPrev: { type: 'SS', lag: 0 },
          },
        ],
      },
      {
        title: '三阶段：集成测试、安全红队与灰度验证',
        milestoneIdx: 2,
        leaves: [
          {
            title: '全链路 E2E 自动化回归与跨租户 IDOR 对抗扫描',
            dur: 5,
            prio: 'urgent',
            userIdx: 3,
            pct: 0,
            status: 'todo',
            depFromPrev: { type: 'FS', lag: 0 },
            baselineDeltaHalfDays: 3,
          },
          {
            title: '零 Chrome 矢量甘特 PDF 导出内存与耗时压测',
            dur: 3,
            prio: 'high',
            userIdx: 2,
            pct: 0,
            status: 'todo',
            depFromPrev: { type: 'SS', lag: 1 },
          },
          {
            title: '首批种子企业 10% 流量金丝雀灰度验证',
            dur: 4,
            prio: 'urgent',
            userIdx: 0,
            pct: 0,
            status: 'todo',
            depFromPrev: { type: 'FS', lag: 0 },
          },
        ],
      },
      {
        title: '四阶段：正式全量切流与里程碑复盘',
        milestoneIdx: 3,
        leaves: [
          {
            title: '生产集群全量发布与监控告警基线巡检',
            dur: 2,
            prio: 'urgent',
            userIdx: 0,
            pct: 0,
            status: 'backlog',
            depFromPrev: { type: 'FS', lag: 0 },
          },
          {
            title: '迭代效能度量与客户成功交付手册归档',
            dur: 2,
            prio: 'low',
            userIdx: 4,
            pct: 0,
            status: 'backlog',
            depFromPrev: { type: 'FS', lag: 0 },
          },
        ],
      },
    ],
  },
  {
    id: 'tpl_01j9x8m4g7h8j9k0m1n2',
    slug: 'gov-digital-delivery',
    codePrefix: 'GOV-26',
    name: '政企数字化项目全周期交付',
    category: '政企集成',
    calendarMode: 'cn_statutory',
    calendarLabel: '中国国务院法定调休日历',
    summary: '蓝图设计签字 → 政务云信创资源开通 → 定制开发 → 初验试运行 → 终验回款',
    milestoneNames: [
      'M1 业务蓝图会签确认',
      'M2 信创政务云底座就绪',
      'M3 核心系统联调初验',
      'M4 试运行与终验签章',
    ],
    phases: [
      {
        title: '一阶段：驻场调研与总体蓝图设计',
        milestoneIdx: 0,
        leaves: [
          { title: '委办局跨部门业务流梳理与现状调研', dur: 6, prio: 'high', userIdx: 0, pct: 100, status: 'done' },
          { title: '总体技术架构蓝图与数据交换规范签字', dur: 4, prio: 'urgent', userIdx: 2, pct: 100, status: 'done', depFromPrev: { type: 'FS', lag: 0 } },
        ],
      },
      {
        title: '二阶段：信创云环境开通与定制开发',
        milestoneIdx: 1,
        leaves: [
          { title: '国产化服务器、操作系统的政务外网开通', dur: 6, prio: 'urgent', userIdx: 3, pct: 65, status: 'in_progress', depFromPrev: { type: 'FS', lag: 0 }, baselineDeltaHalfDays: 2 },
          { title: '统一身份认证与多级审批接口对接改造', dur: 8, prio: 'urgent', userIdx: 1, pct: 45, status: 'in_progress', depFromPrev: { type: 'SS', lag: 2 } },
          { title: '领导驾驶舱大屏与公文流转报表联调', dur: 6, prio: 'high', userIdx: 4, pct: 20, status: 'in_progress', depFromPrev: { type: 'SS', lag: 2 } },
        ],
      },
      {
        title: '三阶段：等保测评、用户培训与初验',
        milestoneIdx: 2,
        leaves: [
          { title: '第三方软件测评与三级等保漏洞闭环', dur: 6, prio: 'urgent', userIdx: 3, pct: 0, status: 'todo', depFromPrev: { type: 'FS', lag: 0 }, baselineDeltaHalfDays: 2 },
          { title: '全区基层业务骨干集中实操培训', dur: 3, prio: 'medium', userIdx: 0, pct: 0, status: 'todo', depFromPrev: { type: 'SS', lag: 2 } },
          { title: '专家组初验评审会与上线试运行批复', dur: 2, prio: 'urgent', userIdx: 0, pct: 0, status: 'todo', depFromPrev: { type: 'FS', lag: 0 } },
        ],
      },
      {
        title: '四阶段：试运行保障与终验审计归档',
        milestoneIdx: 3,
        leaves: [
          { title: '连续 30 天无重大故障试运行保障巡检', dur: 8, prio: 'high', userIdx: 2, pct: 0, status: 'backlog', depFromPrev: { type: 'FS', lag: 2 } },
          { title: '竣工文档移交、终验专家签字与尾款结算', dur: 4, prio: 'urgent', userIdx: 0, pct: 0, status: 'backlog', depFromPrev: { type: 'FS', lag: 0 } },
        ],
      },
    ],
  },
  {
    id: 'tpl_01j9x8m4p3q4r5s6t7v8',
    slug: 'saas-customer-onboarding',
    codePrefix: 'CSM-26',
    name: 'SaaS 大客户实施上线交付',
    category: '企业服务',
    calendarMode: 'cn_statutory',
    calendarLabel: '中国国务院法定调休日历',
    summary: 'Kick-off 启动会 → SSO/主数据对接 → 历史数据清洗迁移 → 关键用户培训 → 正式切流',
    milestoneNames: ['M1 项目启动章程冻结', 'M2 SSO 与主数据打通', 'M3 历史数据割接核对', 'M4 全员切流上线'],
    phases: [
      {
        title: '一阶段：Kick-off 启动与租户蓝图配置',
        milestoneIdx: 0,
        leaves: [
          { title: '甲乙双方高层启动会与里程碑签字', dur: 2, prio: 'urgent', userIdx: 0, pct: 100, status: 'done' },
          { title: '多组织权限角色矩阵与工作空间初始化', dur: 4, prio: 'high', userIdx: 1, pct: 100, status: 'done', depFromPrev: { type: 'FS', lag: 0 } },
        ],
      },
      {
        title: '二阶段：企业 OIDC 单点登录与 Webhook 集成',
        milestoneIdx: 1,
        leaves: [
          { title: '客户 IdP OIDC 单点登录联调与安全验收', dur: 5, prio: 'urgent', userIdx: 2, pct: 60, status: 'in_progress', depFromPrev: { type: 'FS', lag: 0 } },
          { title: '飞书/企微群机器人里程碑预警卡片对接', dur: 3, prio: 'medium', userIdx: 3, pct: 30, status: 'in_progress', depFromPrev: { type: 'SS', lag: 1 } },
        ],
      },
      {
        title: '三阶段：存量项目数据迁移与双轨试跑',
        milestoneIdx: 2,
        leaves: [
          { title: '存量 Excel/Project 历史排期清洗与沙箱预导入', dur: 5, prio: 'high', userIdx: 4, pct: 0, status: 'todo', depFromPrev: { type: 'FS', lag: 0 }, baselineDeltaHalfDays: 2 },
          { title: 'PMO 关键用户(K-User)认证实训营', dur: 3, prio: 'high', userIdx: 0, pct: 0, status: 'todo', depFromPrev: { type: 'FS', lag: 0 } },
        ],
      },
      {
        title: '四阶段：正式切流上线与季度健康复盘',
        milestoneIdx: 3,
        leaves: [
          { title: '生产环境正式切流与首周驻场护航', dur: 4, prio: 'urgent', userIdx: 0, pct: 0, status: 'backlog', depFromPrev: { type: 'FS', lag: 0 } },
        ],
      },
    ],
  },
  {
    id: 'tpl_01j9x8m4w9x0y1z2a3b4',
    slug: 'marketing-product-launch',
    codePrefix: 'MKT-26',
    name: '市场年度新品发布会战役',
    category: '市场营销',
    calendarMode: 'sprint_6day',
    calendarLabel: '活动冲刺六天制 + 节假日',
    summary: '核心卖点 Key Message → 场地舞美搭建 → KOL 预热物料(FF) → 彩排联调 → 直播发布与战报',
    milestoneNames: ['M1 传播主视觉定稿', 'M2 媒体与 KOL 矩阵锁定', 'M3 全要素带妆彩排', 'M4 全球直播与首日战报'],
    phases: [
      {
        title: '一阶段：产品核心叙事与主视觉 KV 定稿',
        milestoneIdx: 0,
        leaves: [
          { title: 'CEO 主题演讲 Keynote 核心卖点提炼', dur: 5, prio: 'urgent', userIdx: 0, pct: 100, status: 'done' },
          { title: '主视觉 KV 延展物料与官网预约落地页上线', dur: 4, prio: 'high', userIdx: 4, pct: 80, status: 'in_progress', depFromPrev: { type: 'FS', lag: 0 } },
        ],
      },
      {
        title: '二阶段：媒体邀约、KOL 评测与会场舞美制作',
        milestoneIdx: 1,
        leaves: [
          { title: '头部科技媒体与垂类 KOL 抢先体验包寄送', dur: 6, prio: 'high', userIdx: 1, pct: 50, status: 'in_progress', depFromPrev: { type: 'FS', lag: 0 } },
          { title: '会场 LED 巨幕动效渲染与灯光控台编程', dur: 6, prio: 'urgent', userIdx: 3, pct: 30, status: 'todo', depFromPrev: { type: 'FF', lag: 0 }, baselineDeltaHalfDays: 2 },
        ],
      },
      {
        title: '三阶段：进场搭建、多机位推流联调与全要素彩排',
        milestoneIdx: 2,
        leaves: [
          { title: '全平台超清推流主备专线压测与带妆联排', dur: 4, prio: 'urgent', userIdx: 2, pct: 0, status: 'todo', depFromPrev: { type: 'FS', lag: 0 } },
        ],
      },
      {
        title: '四阶段：发布会直播引爆与线索转化跟进',
        milestoneIdx: 3,
        leaves: [
          { title: '发布会正式直播、一图读懂长图分发与战报', dur: 2, prio: 'urgent', userIdx: 0, pct: 0, status: 'backlog', depFromPrev: { type: 'FS', lag: 0 } },
        ],
      },
    ],
  },
  {
    id: 'tpl_01j9x8m5c5d6e7f8g9h0',
    slug: 'mlps-level3-compliance',
    codePrefix: 'SEC-L3',
    name: '等保三级安全合规差距整改',
    category: '网络安全',
    calendarMode: 'cn_statutory',
    calendarLabel: '中国国务院法定调休日历',
    summary: '定级备案 → 差距评估与渗透扫描 → 主机/数据库加固与日志留存改造 → 测评机构进场复测',
    milestoneNames: ['M1 公安网安定级备案回执', 'M2 差距评估与加固方案冻结', 'M3 高危漏洞 100% 清零', 'M4 等保三级测评报告签发'],
    phases: [
      {
        title: '一阶段：系统资产盘点与定级备案',
        milestoneIdx: 0,
        leaves: [
          { title: '核心资产边界梳理与定级专家评审意见书', dur: 5, prio: 'urgent', userIdx: 0, pct: 100, status: 'done' },
          { title: '属地网安部门定级备案材料提交与回执获取', dur: 4, prio: 'high', userIdx: 3, pct: 100, status: 'done', depFromPrev: { type: 'FS', lag: 2 } },
        ],
      },
      {
        title: '二阶段：全量漏洞扫描与安全差距评估',
        milestoneIdx: 1,
        leaves: [
          { title: '应用层黑盒渗透测试与源码依赖审计', dur: 6, prio: 'urgent', userIdx: 2, pct: 60, status: 'in_progress', depFromPrev: { type: 'FS', lag: 0 }, baselineDeltaHalfDays: 2 },
          { title: '主机基线、WAF、堡垒机与网络隔离策略核查', dur: 4, prio: 'high', userIdx: 3, pct: 50, status: 'in_progress', depFromPrev: { type: 'SS', lag: 1 } },
        ],
      },
      {
        title: '三阶段：双因子鉴权、加密存储与 180 天审计日志改造',
        milestoneIdx: 2,
        leaves: [
          { title: '管理后台 MFA 强制改造与敏感字段国密/GCM 加密', dur: 8, prio: 'urgent', userIdx: 1, pct: 0, status: 'todo', depFromPrev: { type: 'FS', lag: 0 }, baselineDeltaHalfDays: 2 },
          { title: '不可变哈希链安全审计日志留存满 180 天策略配置', dur: 4, prio: 'high', userIdx: 2, pct: 0, status: 'todo', depFromPrev: { type: 'SS', lag: 2 } },
        ],
      },
      {
        title: '四阶段：测评机构正式进场复测与拿证',
        milestoneIdx: 3,
        leaves: [
          { title: '等级保护测评中心现场复测取证与报告签发', dur: 6, prio: 'urgent', userIdx: 0, pct: 0, status: 'backlog', depFromPrev: { type: 'FS', lag: 0 } },
        ],
      },
    ],
  },
  {
    id: 'tpl_01j9x8m5j1k2m3n4p5q6',
    slug: 'hardware-npi-evt-dvt-pvt',
    codePrefix: 'NPI-26',
    name: '智能硬件 NPI 打样导入量产',
    category: '硬件制造',
    calendarMode: 'sprint_6day',
    calendarLabel: '研发六天制 + 节假日',
    summary: '原理图与 PCB Layout → 结构开模(FS+10 委外等待) → EVT 手板验证 → DVT 可靠性摸底 → PVT 小批试产',
    milestoneNames: ['M1 原理图与 ID 冻结', 'M2 EVT 工程样机点亮', 'M3 DVT 可靠性与认证通过', 'M4 PVT 小批良率达标量产'],
    phases: [
      {
        title: '一阶段：硬件架构选型、原理图与结构开模',
        milestoneIdx: 0,
        leaves: [
          { title: '主控 SoC 选型、原理图评审与高速 PCB Layout', dur: 8, prio: 'urgent', userIdx: 2, pct: 100, status: 'done' },
          { title: '精密注塑模具 DFM 评审与委外开模加工', dur: 6, prio: 'urgent', userIdx: 3, pct: 70, status: 'in_progress', depFromPrev: { type: 'FS', lag: 6 }, baselineDeltaHalfDays: 4 },
        ],
      },
      {
        title: '二阶段：EVT 工程验证与底层 BSP 驱动点亮',
        milestoneIdx: 1,
        leaves: [
          { title: '首版 PCBA 贴片回板与电源完整性信号测试', dur: 6, prio: 'urgent', userIdx: 2, pct: 30, status: 'in_progress', depFromPrev: { type: 'FS', lag: 0 } },
          { title: '嵌入式固件 BSP 启动与传感器校准联调', dur: 6, prio: 'high', userIdx: 1, pct: 0, status: 'todo', depFromPrev: { type: 'SS', lag: 2 } },
        ],
      },
      {
        title: '三阶段：DVT 设计验证、跌落高低温与 3C/SRRC 认证',
        milestoneIdx: 2,
        leaves: [
          { title: '整机高低温老化、跌落防水与 EMC 摸底整改', dur: 8, prio: 'urgent', userIdx: 3, pct: 0, status: 'todo', depFromPrev: { type: 'FS', lag: 0 } },
        ],
      },
      {
        title: '四阶段：PVT 产线治具导入与百台试产爬坡',
        milestoneIdx: 3,
        leaves: [
          { title: '自动化产线测试治具验收与 PVT 200 台直通率考核', dur: 6, prio: 'urgent', userIdx: 0, pct: 0, status: 'backlog', depFromPrev: { type: 'FS', lag: 0 } },
        ],
      },
    ],
  },
  {
    id: 'tpl_01j9x8m5r7s8t9v0w1x2',
    slug: 'mobile-app-dual-launch',
    codePrefix: 'APP-26',
    name: '移动 App iOS/Android 双端首发',
    category: '移动互联网',
    calendarMode: 'cn_statutory',
    calendarLabel: '中国国务院法定调休日历',
    summary: '交互视觉定稿 → 双端原生与后端 API 开发 → 隐私合规 SDK 自查 → App Store 提审缓冲(FS+6) → 全渠道上架',
    milestoneNames: ['M1 双端设计系统定稿', 'M2 核心功能内测包封版', 'M3 隐私合规与商店过审', 'M4 双端应用市场同步首发'],
    phases: [
      {
        title: '一阶段：体验架构与双端组件库规范',
        milestoneIdx: 0,
        leaves: [
          { title: '核心漏斗交互原型与深浅色 Design Token 定稿', dur: 5, prio: 'high', userIdx: 4, pct: 100, status: 'done' },
        ],
      },
      {
        title: '二阶段：iOS / Android 客户端与网关并行研发',
        milestoneIdx: 1,
        leaves: [
          { title: '移动端聚合 BFF 接口与离线弱网同步队列开发', dur: 7, prio: 'urgent', userIdx: 2, pct: 60, status: 'in_progress', depFromPrev: { type: 'FS', lag: 0 } },
          { title: 'iOS SwiftUI 与 Android Compose 核心业务流实现', dur: 8, prio: 'urgent', userIdx: 1, pct: 50, status: 'in_progress', depFromPrev: { type: 'SS', lag: 2 }, baselineDeltaHalfDays: 2 },
        ],
      },
      {
        title: '三阶段：个人信息保护合规自查与商店提审',
        milestoneIdx: 2,
        leaves: [
          { title: '第三方 SDK 隐私权限最小化清单审计与备案核验', dur: 4, prio: 'urgent', userIdx: 3, pct: 0, status: 'todo', depFromPrev: { type: 'FS', lag: 0 } },
          { title: 'App Store 及主流安卓商店提审与审核等待缓冲', dur: 4, prio: 'urgent', userIdx: 0, pct: 0, status: 'todo', depFromPrev: { type: 'FS', lag: 4 } },
        ],
      },
      {
        title: '四阶段：全渠道正式上架与首周崩溃率监控',
        milestoneIdx: 3,
        leaves: [
          { title: '全渠道放量开启与 Crash-Free 99.9% 值守', dur: 3, prio: 'urgent', userIdx: 0, pct: 0, status: 'backlog', depFromPrev: { type: 'FS', lag: 0 } },
        ],
      },
    ],
  },
  {
    id: 'tpl_01j9x8m5y3z4a5b6c7d8',
    slug: 'data-warehouse-migration',
    codePrefix: 'DWH-26',
    name: '企业级数据仓库平滑迁移割接',
    category: '数据工程',
    calendarMode: 'cn_statutory',
    calendarLabel: '中国国务院法定调休日历',
    summary: '血缘盘点与 DDL 映射 → ETL 批流作业改写 → 双跑数据一致性比对(FF) → 下游报表切流 → 旧集群下线',
    milestoneNames: ['M1 全量表血缘盘点冻结', 'M2 核心数仓模型双跑启动', 'M3 财务核心指标零差异签收', 'M4 BI 报表切流与旧仓下线'],
    phases: [
      {
        title: '一阶段：存量表资产血缘扫描与分层重构设计',
        milestoneIdx: 0,
        leaves: [
          { title: 'ODS/DWD/DWS/ADS 全链路 SQL 血缘解析与冷表清理', dur: 6, prio: 'high', userIdx: 2, pct: 100, status: 'done' },
        ],
      },
      {
        title: '二阶段：核心批流 ETL 作业改写与历史回刷',
        milestoneIdx: 1,
        leaves: [
          { title: '核心交易与账务主题域 ETL 任务迁移改写', dur: 8, prio: 'urgent', userIdx: 2, pct: 55, status: 'in_progress', depFromPrev: { type: 'FS', lag: 0 }, baselineDeltaHalfDays: 2 },
          { title: '近三年历史冷数据分批回刷与分区校验', dur: 6, prio: 'high', userIdx: 3, pct: 40, status: 'in_progress', depFromPrev: { type: 'SS', lag: 2 } },
        ],
      },
      {
        title: '三阶段：新旧集群 14 天影子双跑与逐字段对账',
        milestoneIdx: 2,
        leaves: [
          { title: '核心经营日报/月报自动化行级 Hash 比对清零', dur: 6, prio: 'urgent', userIdx: 1, pct: 0, status: 'todo', depFromPrev: { type: 'FF', lag: 2 } },
        ],
      },
      {
        title: '四阶段：下游 BI 全面切流与旧集群退网',
        milestoneIdx: 3,
        leaves: [
          { title: '下游报表数据源无缝切换与旧集群只读封存下线', dur: 4, prio: 'urgent', userIdx: 0, pct: 0, status: 'backlog', depFromPrev: { type: 'FS', lag: 0 } },
        ],
      },
    ],
  },
  {
    id: 'tpl_01j9x8m6e9f0g1h2j3k4',
    slug: 'campus-recruitment-campaign',
    codePrefix: 'HR-CAMP',
    name: '年度秋季校园招聘全流程战役',
    category: '人力资源',
    calendarMode: 'cn_statutory',
    calendarLabel: '中国国务院法定调休日历',
    summary: 'HC 预算审批 → 雇主品牌空中宣讲 → 统一机试笔试 → 集中面试日 → Offer 发放与三方签约',
    milestoneNames: ['M1 校招 HC 与薪酬包获批', 'M2 重点院校宣讲收官', 'M3 统一在线笔试与面试池锁定', 'M4 核心发版 Offer 签约率达标'],
    phases: [
      {
        title: '一阶段：部门 HC 盘点与校招薪酬包立项',
        milestoneIdx: 0,
        leaves: [
          { title: '产研/算法/管培生岗位画像与薪酬带宽审批', dur: 4, prio: 'urgent', userIdx: 0, pct: 100, status: 'done' },
        ],
      },
      {
        title: '二阶段：雇主品牌传播、内推启动与高校宣讲',
        milestoneIdx: 1,
        leaves: [
          { title: '校招官网投递通道上线与全员伯乐内推周', dur: 5, prio: 'high', userIdx: 4, pct: 75, status: 'in_progress', depFromPrev: { type: 'FS', lag: 0 } },
          { title: '12 所目标高校线下技术沙龙与空中宣讲会', dur: 8, prio: 'high', userIdx: 1, pct: 40, status: 'in_progress', depFromPrev: { type: 'SS', lag: 2 } },
        ],
      },
      {
        title: '三阶段：全国统一在线编程笔试与面试官校准会',
        milestoneIdx: 2,
        leaves: [
          { title: '两批次算法/工程机试监考判卷与简历初筛', dur: 4, prio: 'urgent', userIdx: 2, pct: 0, status: 'todo', depFromPrev: { type: 'FS', lag: 0 } },
          { title: '周末超级面试日（专业一二面 + HRBP 终面）', dur: 6, prio: 'urgent', userIdx: 0, pct: 0, status: 'todo', depFromPrev: { type: 'FS', lag: 0 } },
        ],
      },
      {
        title: '四阶段：录用校准、意向书发放与三方协议跟进',
        milestoneIdx: 3,
        leaves: [
          { title: 'SP/SSP 录用委员会校准与首批 Offer 逼单签约', dur: 6, prio: 'urgent', userIdx: 0, pct: 0, status: 'backlog', depFromPrev: { type: 'FS', lag: 0 } },
        ],
      },
    ],
  },
  {
    id: 'tpl_01j9x8m6m5n6p7q8r9s0',
    slug: 'expo-booth-production',
    codePrefix: 'EXP-26',
    name: '大型行业展会特装搭建筹备',
    category: '会展活动',
    calendarMode: 'sprint_6day',
    calendarLabel: '冲刺六天制 + 节假日',
    summary: '展位选址与 3D 效果图审图 → 报馆电箱消防审批 → 工厂木作预搭建 → 进馆通宵搭建彩排 → 开展接待与撤展',
    milestoneNames: ['M1 3D 特装结构图定稿', 'M2 主办方消防审图通过', 'M3 进馆搭建与设备联调完工', 'M4 展会圆满闭幕与线索入库'],
    phases: [
      {
        title: '一阶段：展台动线策划与 3D 特装效果图定稿',
        milestoneIdx: 0,
        leaves: [
          { title: '180㎡ 岛型展位互动体验区动线与 3D 效果图定稿', dur: 5, prio: 'urgent', userIdx: 4, pct: 100, status: 'done' },
        ],
      },
      {
        title: '二阶段：主办方结构消防报馆与工厂木作预制',
        milestoneIdx: 1,
        leaves: [
          { title: '一级结构工程师签章报馆、主电箱与网络专线申报', dur: 4, prio: 'urgent', userIdx: 0, pct: 70, status: 'in_progress', depFromPrev: { type: 'FS', lag: 0 } },
          { title: '制作工厂主体钢木结构预拼装与烤漆美工字检验', dur: 6, prio: 'high', userIdx: 3, pct: 30, status: 'in_progress', depFromPrev: { type: 'SS', lag: 2 }, baselineDeltaHalfDays: 2 },
        ],
      },
      {
        title: '三阶段：展馆现场搭建、演示环境部署与礼仪培训',
        milestoneIdx: 2,
        leaves: [
          { title: '进馆主体吊点搭建、LED 大屏点亮与离线沙盒部署', dur: 4, prio: 'urgent', userIdx: 2, pct: 0, status: 'todo', depFromPrev: { type: 'FS', lag: 0 } },
        ],
      },
      {
        title: '四阶段：三天展期高管接待、沙龙演讲与安全撤展',
        milestoneIdx: 3,
        leaves: [
          { title: '展期客户扫码留资跟进、撤展清场与押金退回', dur: 6, prio: 'high', userIdx: 1, pct: 0, status: 'backlog', depFromPrev: { type: 'FS', lag: 0 } },
        ],
      },
    ],
  },
  {
    id: 'tpl_01j9x8m6t1v2w3x4y5z6',
    slug: 'oss-major-release',
    codePrefix: 'OSS-V1',
    name: '开源社区旗舰大版本发布',
    category: '开源生态',
    calendarMode: 'intl_5day',
    calendarLabel: '标准五天制（国际无调休）',
    summary: 'RFC 架构冻结 → 核心特性合入与 Benchmark → RC 候选版安全红队审计 → 双语文档与官网上线 → GA 发布宣发',
    milestoneNames: ['M1 架构 RFC 与契约冻结', 'M2 POC 性能红线全绿', 'M3 RC1 安全红队审计收口', 'M4 v1.0 GA 双平台正式开源'],
    phases: [
      {
        title: '一阶段：社区痛点调研与架构 RFC 契约冻结',
        milestoneIdx: 0,
        leaves: [
          { title: '竞品痛点矩阵梳理与 R1-R8 工程红线契约冻结', dur: 4, prio: 'urgent', userIdx: 0, pct: 100, status: 'done' },
        ],
      },
      {
        title: '二阶段：核心引擎实现与可复现 Benchmark 压测',
        milestoneIdx: 1,
        leaves: [
          { title: '跨平台高性能服务端与双数据库兼容层研发', dur: 8, prio: 'urgent', userIdx: 2, pct: 80, status: 'in_progress', depFromPrev: { type: 'FS', lag: 0 } },
          { title: '自托管 Streamable HTTP /mcp 与四视图工作台联调', dur: 7, prio: 'urgent', userIdx: 1, pct: 60, status: 'in_progress', depFromPrev: { type: 'SS', lag: 2 } },
        ],
      },
      {
        title: '三阶段：许可证合规扫描与五路安全红队审计',
        milestoneIdx: 2,
        leaves: [
          { title: 'Apache-2.0 No-SaaS 依赖协议白名单与红队渗透闭环', dur: 5, prio: 'urgent', userIdx: 3, pct: 0, status: 'todo', depFromPrev: { type: 'FS', lag: 0 }, baselineDeltaHalfDays: 2 },
        ],
      },
      {
        title: '四阶段：高清实拍截图、Pages 官网与双仓 GA 发布',
        milestoneIdx: 3,
        leaves: [
          { title: 'Gitee / GitHub 双仓同步、Release 二进制与社区首发', dur: 3, prio: 'urgent', userIdx: 0, pct: 0, status: 'backlog', depFromPrev: { type: 'FS', lag: 0 } },
        ],
      },
    ],
  },
  {
    id: 'tpl_01j9x8m6a7b8c9d0e1f2',
    slug: 'consulting-due-diligence',
    codePrefix: 'CDD-26',
    name: '投资并购商业与技术尽调交付',
    category: '专业咨询',
    calendarMode: 'cn_statutory',
    calendarLabel: '中国国务院法定调休日历',
    summary: '资料清单 VDR 建库 → 管理层访谈与客户抽样暗访 → 财务/技术底座交叉核验 → 风险红旗摘要汇报 → 终版尽调报告签发',
    milestoneNames: ['M1 虚拟数据室 VDR 开放', 'M2 专家与客户访谈收官', 'M3 红旗风险摘要(Red-Flag)路演', 'M4 投决会终版尽调报告交付'],
    phases: [
      {
        title: '一阶段：尽调范围界定与虚拟数据室(VDR)核查',
        milestoneIdx: 0,
        leaves: [
          { title: '核心商业假设拆解与标的公司 VDR 资料完整性清点', dur: 4, prio: 'urgent', userIdx: 0, pct: 100, status: 'done' },
        ],
      },
      {
        title: '二阶段：高管深度访谈、客户抽样与技术架构现场审计',
        milestoneIdx: 1,
        leaves: [
          { title: '前十大 KA 客户续费率交叉访谈与竞品份额测算', dur: 6, prio: 'urgent', userIdx: 1, pct: 55, status: 'in_progress', depFromPrev: { type: 'FS', lag: 0 } },
          { title: '核心源码知识产权独立性、技术债与安全架构核验', dur: 6, prio: 'high', userIdx: 2, pct: 45, status: 'in_progress', depFromPrev: { type: 'SS', lag: 1 }, baselineDeltaHalfDays: 2 },
        ],
      },
      {
        title: '三阶段：Red-Flag 关键风险发现对齐与估值模型压力测试',
        milestoneIdx: 2,
        leaves: [
          { title: '关键红旗风险项(Red-Flag)中期投委会汇报与答疑', dur: 4, prio: 'urgent', userIdx: 0, pct: 0, status: 'todo', depFromPrev: { type: 'FS', lag: 0 } },
        ],
      },
      {
        title: '四阶段：终版商业与技术尽调报告签发归档',
        milestoneIdx: 3,
        leaves: [
          { title: '终版尽调报告定稿、SPA 交割先决条件建议书签发', dur: 3, prio: 'urgent', userIdx: 0, pct: 0, status: 'backlog', depFromPrev: { type: 'FS', lag: 0 } },
        ],
      },
    ],
  },
];

export function instantiateTemplateSnapshot(
  tpl: IndustryTemplateMeta,
  customProjectName?: string,
  anchorIsoDate?: string
): HydratedSnapshot {
  const calendarConfig: CalendarConfig = {
    id: `cal_${tpl.slug.replace(/[^a-z0-9]/g, '').padEnd(20, '0').slice(0, 20)}`,
    name: tpl.calendarLabel,
    workweekMask: tpl.calendarMode === 'sprint_6day' ? 126 : 62,
    timezone: 'Asia/Shanghai',
    overrides: tpl.calendarMode === 'intl_5day' ? [] : CN_STATUTORY_OVERRIDES_2026_2027,
  };
  const cal = new BitsetCalendar(calendarConfig);

  // Anchor slightly before today so "Today" line sits right in the active phase!
  const todaySlot = getTodaySlot();
  const defaultAnchor = cal.addWorkingHalfDays(todaySlot, -8);
  const anchorStartSlot = anchorIsoDate
    ? cal.nextWorkingSlot(parseIsoDateToSlot(anchorIsoDate, 'AM'))
    : defaultAnchor;

  const projectId = generatePhaseGridId('prj');
  const milestoneKeys = generateBulkUniformKeys(tpl.milestoneNames.length);
  const milestones: MilestoneEntity[] = tpl.milestoneNames.map((name, idx) => ({
    id: generatePhaseGridId('mls'),
    name,
    targetSlot: anchorStartSlot + (idx + 1) * 14, // Refined after baseline solve below
    predictedSlot: anchorStartSlot + (idx + 1) * 14,
    status: 'upcoming',
    sortKey: milestoneKeys[idx] ?? 'V',
    ownerId: DEFAULT_TEAM_USERS[idx % DEFAULT_TEAM_USERS.length].id,
  }));

  const rawTasks: TaskEntity[] = [];
  const rawDeps: DependencyEntity[] = [];
  const baselineDurationMap = new Map<string, number>();

  const phaseSortKeys = generateBulkUniformKeys(tpl.phases.length);
  let prevLeafId = '';

  tpl.phases.forEach((phase, pIdx) => {
    const phaseId = generatePhaseGridId('tsk');
    const mlsId =
      phase.milestoneIdx !== undefined && milestones[phase.milestoneIdx]
        ? milestones[phase.milestoneIdx].id
        : '';

    rawTasks.push({
      id: phaseId,
      parentTaskId: '',
      milestoneId: mlsId,
      depth: 1,
      sortKey: phaseSortKeys[pIdx] ?? 'V',
      kanbanSortKey: phaseSortKeys[pIdx] ?? 'V',
      isSummary: true,
      title: phase.title,
      status: 'todo',
      priority: 'high',
      assigneeId: '',
      allocationPct: 100,
      durationHalfDays: 0,
      constraintStartSlot: -1,
      startSlot: anchorStartSlot,
      endSlot: anchorStartSlot,
      lsSlot: anchorStartSlot,
      lfSlot: anchorStartSlot,
      totalFloatHalfDays: 0,
      freeFloatHalfDays: 0,
      itemType: 'task',
      collaborators: [],
      isCritical: false,
      progressPct: 0,
      hasNote: false,
      deliverableUrls: [],
    });

    const leafKeys = generateBulkUniformKeys(phase.leaves.length);
    phase.leaves.forEach((lf, lIdx) => {
      const leafId = generatePhaseGridId('tsk');
      const user = DEFAULT_TEAM_USERS[lf.userIdx % DEFAULT_TEAM_USERS.length];
      const baseDur = Math.max(1, lf.dur - (lf.baselineDeltaHalfDays ?? 0));
      baselineDurationMap.set(leafId, baseDur);

      rawTasks.push({
        id: leafId,
        parentTaskId: phaseId,
        milestoneId: mlsId,
        depth: 2,
        sortKey: leafKeys[lIdx] ?? 'V',
        kanbanSortKey: generateBulkUniformKeys(40)[rawTasks.length % 40] ?? 'V',
        isSummary: false,
        title: lf.title,
        status: lf.status ?? 'todo',
        priority: lf.prio,
        assigneeId: user.id,
        allocationPct: 100,
        durationHalfDays: lf.dur,
        constraintStartSlot: -1,
        startSlot: anchorStartSlot,
        endSlot: anchorStartSlot + lf.dur,
        lsSlot: anchorStartSlot,
        lfSlot: anchorStartSlot + lf.dur,
        totalFloatHalfDays: 0,
        freeFloatHalfDays: 0,
        itemType: 'task',
        collaborators: [],
        isCritical: false,
        progressPct: lf.pct ?? (lf.status === 'done' ? 100 : 0),
        hasNote: Boolean(lf.note),
        deliverableUrls: lf.url ? [{ label: lf.urlLabel ?? '交付物链接', url: lf.url }] : [],
        internalNote: lf.note,
      });

      if (prevLeafId && lf.depFromPrev !== null) {
        const depSpec = lf.depFromPrev ?? { type: 'FS' as DepType, lag: 0 };
        rawDeps.push({
          id: generatePhaseGridId('dep'),
          predTaskId: prevLeafId,
          succTaskId: leafId,
          depType: depSpec.type,
          lagHalfDays: depSpec.lag,
          isCriticalEdge: false,
        });
      }
      prevLeafId = leafId;
    });
  });

  // 1. Solve initial baseline schedule (using baseline durations before slippage)
  const baselineSeedTasks = rawTasks.map((t) => ({
    ...t,
    durationHalfDays: t.isSummary ? 0 : (baselineDurationMap.get(t.id) ?? t.durationHalfDays),
  }));
  const baseSolved = validateAndSolveCPM(
    baselineSeedTasks,
    rawDeps,
    milestones,
    anchorStartSlot,
    cal
  );

  const baselineTasksMap: Record<string, { startSlot: number; endSlot: number; title?: string }> = {};
  const baselineMlsMap: Record<string, number> = {};
  if (baseSolved.ok) {
    for (const bt of baseSolved.result.tasks) {
      baselineTasksMap[bt.id] = {
        startSlot: bt.startSlot,
        endSlot: bt.endSlot,
        title: bt.title,
      };
    }
    // Anchor milestone targets to the initial baseline plan so Ghost-Diff & variance show realistic shifts!
    for (const m of milestones) {
      const linked = baseSolved.result.tasks.filter(
        (t) => !t.isSummary && t.milestoneId === m.id
      );
      if (linked.length > 0) {
        m.targetSlot = Math.max(...linked.map((t) => t.endSlot));
        m.baselineTargetSlot = m.targetSlot;
        baselineMlsMap[m.id] = m.targetSlot;
      }
    }
  }

  // 2. Solve current schedule
  const currentSolved = validateAndSolveCPM(rawTasks, rawDeps, milestones, anchorStartSlot, cal);
  const solvedTasks = currentSolved.ok ? currentSolved.result.tasks : rawTasks;
  const solvedDeps = currentSolved.ok ? currentSolved.result.deps : rawDeps;
  const solvedMls = currentSolved.ok ? currentSolved.result.milestones : milestones;
  const calcStart = currentSolved.ok ? currentSolved.result.calcStartSlot : anchorStartSlot;
  const calcEnd = currentSolved.ok ? currentSolved.result.calcEndSlot : anchorStartSlot + 40;
  const progressPct = currentSolved.ok ? currentSolved.result.progressPct : 0;

  const risk = auditProjectRisks(
    solvedTasks,
    solvedDeps,
    solvedMls,
    cal,
    todaySlot,
    DEFAULT_TEAM_USERS
  );

  const baselineId = generatePhaseGridId('bsl');
  const baselineEntity: BaselineEntity = {
    id: baselineId,
    name: 'V1.0 立项冻结基线',
    capturedRev: 1,
    createdAtMs: Date.now() - 86400000 * 5,
    tasks: baselineTasksMap,
    milestones: baselineMlsMap,
  };

  const project: ProjectMeta = {
    id: projectId,
    workspaceId: 'wsp_01j9x8k3a5b7c9d1e3f5',
    code: tpl.codePrefix,
    name: customProjectName?.trim() || tpl.name,
    description: tpl.summary,
    status: 'active',
    healthStatus: risk.healthStatus,
    healthScore: risk.healthScore,
    anchorStartSlot,
    calcStartSlot: calcStart,
    calcEndSlot: calcEnd,
    progressPct,
    activeBaselineId: baselineId,
    rev: 6,
    updatedAtMs: Date.now(),
  };

  return {
    project,
    calendar: cal,
    calendarConfig,
    users: DEFAULT_TEAM_USERS.map((u) => ({ ...u })),
    tasks: solvedTasks,
    deps: solvedDeps,
    milestones: solvedMls,
    baselines: [baselineEntity],
  };
}

/**
 * Deterministic Zero-Key AI WBS Decomposition & Dry-Run Sandbox Simulator (D06 §4.2 & §5.2.1)
 */
export function generateLocalAIDryRunProposal(
  prompt: string,
  snapshot: {
    project: ProjectMeta;
    tasks: TaskEntity[];
    deps: DependencyEntity[];
    milestones: MilestoneEntity[];
    calendar: BitsetCalendar;
  },
  anchorSlotOverride?: number
): AIProposalDTO {
  const cleanPrompt = prompt.trim() || '拆解企业级 SSO 与权限重构排期';
  const isSSO = /sso|oidc|单点|权限|鉴权|安全/i.test(cleanPrompt);
  const isCompliance = /等保|测评|合规|审计/i.test(cleanPrompt);

  const phaseTitle = isSSO
    ? 'AI 拆解工作包：企业级 OIDC 单点登录与细粒度 RBAC 重构'
    : isCompliance
    ? 'AI 拆解工作包：三级等保差距加固与安全审计闭环'
    : `AI 智能拆解子计划：${cleanPrompt.slice(0, 22)}`;

  const blueprintLeaves: Array<{
    tempId: string;
    title: string;
    dur: number;
    prio: TaskPriority;
    hint: string;
    dep?: { pred: string; type: DepType; lag: number };
  }> = isSSO
    ? [
        {
          tempId: 'T1_1',
          title: 'Tokeny OIDC PKCE 协议对接与双重 State 防 CSRF 网关开发',
          dur: 5,
          prio: 'urgent',
          hint: '林知序',
        },
        {
          tempId: 'T1_2',
          title: '工作空间四级 RBAC 权限交集引擎与 API Key Scopes 收敛',
          dur: 6,
          prio: 'urgent',
          hint: '陈默',
          dep: { pred: 'T1_1', type: 'FS', lag: 0 },
        },
        {
          tempId: 'T1_3',
          title: 'WebSocket 活跃会话瞬时降权与吊销踢出 (4401/4403) 联调',
          dur: 4,
          prio: 'high',
          hint: '苏婉',
          dep: { pred: 'T1_2', type: 'SS', lag: 2 },
        },
        {
          tempId: 'T1_4',
          title: '跨租户 IDOR 渗透回归测试与灰度切流上线验收',
          dur: 3,
          prio: 'urgent',
          hint: '周景行',
          dep: { pred: 'T1_2', type: 'FS', lag: 0 },
        },
      ]
    : [
        {
          tempId: 'T1_1',
          title: '需求范围收敛、接口契约评审与验收基线定义',
          dur: 3,
          prio: 'high',
          hint: '陈默',
        },
        {
          tempId: 'T1_2',
          title: '核心业务模块编码实现与单元基准覆盖',
          dur: 6,
          prio: 'urgent',
          hint: '林知序',
          dep: { pred: 'T1_1', type: 'FS', lag: 0 },
        },
        {
          tempId: 'T1_3',
          title: '前端交互联调、异常边界防御与体验走查',
          dur: 5,
          prio: 'high',
          hint: '苏婉',
          dep: { pred: 'T1_2', type: 'SS', lag: 2 },
        },
        {
          tempId: 'T1_4',
          title: '全链路集成压测与灰度发布签收',
          dur: 3,
          prio: 'urgent',
          hint: '周景行',
          dep: { pred: 'T1_3', type: 'FS', lag: 0 },
        },
      ];

  const startAnchor =
    anchorSlotOverride ??
    snapshot.calendar.nextWorkingSlot(
      Math.max(snapshot.project.anchorStartSlot, snapshot.project.calcEndSlot - 4)
    );

  // Clone current graph and append candidate tasks to compute exact CPM DryRunDiff!
  const clonedTasks = snapshot.tasks.map((t) => ({ ...t }));
  const clonedDeps = snapshot.deps.map((d) => ({ ...d }));
  const summaryId = 'tsk_dryrun_summary_000001';
  const tempToSimId = new Map<string, string>([['T1', summaryId]]);

  clonedTasks.push({
    id: summaryId,
    parentTaskId: '',
    milestoneId: '',
    depth: 1,
    sortKey: 'zV',
    kanbanSortKey: 'zV',
    isSummary: true,
    title: phaseTitle,
    status: 'todo',
    priority: 'urgent',
    assigneeId: '',
    allocationPct: 100,
    durationHalfDays: 0,
    constraintStartSlot: -1,
    startSlot: startAnchor,
    endSlot: startAnchor,
    lsSlot: startAnchor,
    lfSlot: startAnchor,
    totalFloatHalfDays: 0,
    freeFloatHalfDays: 0,
    itemType: 'task',
    collaborators: [],
    isCritical: false,
    progressPct: 0,
    hasNote: false,
    deliverableUrls: [],
  });

  blueprintLeaves.forEach((b, idx) => {
    const simId = `tsk_dryrun_leaf_0000000${idx + 1}`;
    tempToSimId.set(b.tempId, simId);
    clonedTasks.push({
      id: simId,
      parentTaskId: summaryId,
      milestoneId: '',
      depth: 2,
      sortKey: `V${idx + 1}`,
      kanbanSortKey: `V${idx + 1}`,
      isSummary: false,
      title: b.title,
      status: 'todo',
      priority: b.prio,
      assigneeId: '',
      allocationPct: 100,
      durationHalfDays: b.dur,
      constraintStartSlot: idx === 0 ? startAnchor : -1,
      startSlot: startAnchor,
      endSlot: startAnchor + b.dur,
      lsSlot: startAnchor,
      lfSlot: startAnchor + b.dur,
      totalFloatHalfDays: 0,
      freeFloatHalfDays: 0,
      itemType: 'task',
      collaborators: [],
      isCritical: false,
      progressPct: 0,
      hasNote: false,
      deliverableUrls: [],
    });
  });

  const previewDeps: DryRunPreviewDep[] = [];
  for (const b of blueprintLeaves) {
    if (b.dep) {
      previewDeps.push({
        predTempId: b.dep.pred,
        succTempId: b.tempId,
        depType: b.dep.type,
        lagHalfDays: b.dep.lag,
      });
      clonedDeps.push({
        id: `dep_dryrun_${b.tempId}`,
        predTaskId: tempToSimId.get(b.dep.pred)!,
        succTaskId: tempToSimId.get(b.tempId)!,
        depType: b.dep.type,
        lagHalfDays: b.dep.lag,
        isCriticalEdge: false,
      });
    }
  }
  // Connect T1_3 -> T1_4 if SSO so both branches converge cleanly
  if (isSSO) {
    previewDeps.push({
      predTempId: 'T1_3',
      succTempId: 'T1_4',
      depType: 'FS',
      lagHalfDays: 0,
    });
    clonedDeps.push({
      id: 'dep_dryrun_converge',
      predTaskId: tempToSimId.get('T1_3')!,
      succTaskId: tempToSimId.get('T1_4')!,
      depType: 'FS',
      lagHalfDays: 0,
      isCriticalEdge: false,
    });
  }

  const solved = validateAndSolveCPM(
    clonedTasks,
    clonedDeps,
    snapshot.milestones,
    snapshot.project.anchorStartSlot,
    snapshot.calendar
  );

  const solvedMap = new Map(
    (solved.ok ? solved.result.tasks : clonedTasks).map((t) => [t.id, t])
  );
  const endAfter = solved.ok ? solved.result.calcEndSlot : snapshot.project.calcEndSlot + 18;
  const deltaWorkHalfDays =
    snapshot.calendar.workingSlotsBetween(snapshot.project.anchorStartSlot, endAfter) -
    snapshot.calendar.workingSlotsBetween(
      snapshot.project.anchorStartSlot,
      snapshot.project.calcEndSlot
    );
  const deltaDaysStr =
    deltaWorkHalfDays >= 0
      ? `+${(deltaWorkHalfDays / 2).toFixed(1)} 个工作日`
      : `${(deltaWorkHalfDays / 2).toFixed(1)} 个工作日`;

  const simSummary = solvedMap.get(summaryId)!;
  const previewTasks: DryRunPreviewTask[] = [
    {
      tempId: 'T1',
      parentTempId: '',
      title: phaseTitle,
      isSummary: true,
      projectedStartSlot: simSummary.startSlot,
      projectedEndSlot: simSummary.endSlot,
      durationHalfDays: simSummary.durationHalfDays,
      totalFloatHalfDays: simSummary.totalFloatHalfDays,
      isCritical: simSummary.isCritical,
      priority: 'urgent',
    },
    ...blueprintLeaves.map((b) => {
      const st = solvedMap.get(tempToSimId.get(b.tempId)!)!;
      return {
        tempId: b.tempId,
        parentTempId: 'T1',
        title: b.title,
        isSummary: false,
        projectedStartSlot: st.startSlot,
        projectedEndSlot: st.endSlot,
        durationHalfDays: b.dur,
        totalFloatHalfDays: st.totalFloatHalfDays,
        isCritical: st.isCritical,
        priority: b.prio,
        assigneeHint: b.hint,
      };
    }),
  ];

  return {
    proposalId: generatePhaseGridId('prp'),
    status: 'pending',
    engineMode: 'deterministic',
    degradedFallback: false,
    confirmToken: `phg_cfm_${generatePhaseGridId('key').slice(4)}9Km2Pq7Vx4Bn`,
    payloadHash: '8f4e2b91c0d3a571e68904b2c1d7f3e5a90812c4d6e7f8091a2b3c4d5e6f7081',
    expiresAtMs: Date.now() + 300_000,
    promptSummary: cleanPrompt,
    dryRunDiff: {
      baseProjectRev: snapshot.project.rev,
      impactedTaskCount: previewTasks.length,
      addedTaskCount: previewTasks.length,
      updatedTaskCount: 0,
      deletedTaskCount: 0,
      addedDepCount: previewDeps.length,
      criticalPathChanged: deltaWorkHalfDays > 0,
      projectStartSlotBefore: snapshot.project.calcStartSlot,
      projectEndSlotBefore: snapshot.project.calcEndSlot,
      projectStartSlotAfter: snapshot.project.calcStartSlot,
      projectEndSlotAfter: endAfter,
      projectEndDeltaHalfDays: Math.max(0, deltaWorkHalfDays),
      projectEndDeltaWorkDaysText: deltaDaysStr,
      milestoneImpacts: [],
      previewTasks,
      previewDeps,
    },
    plgHint: {
      showTokenyBanner: true,
      connectUrl: '/api/v1/auth/oidc/tokeny/start?intent=bind&redirect_uri=/',
      freeTrialCredits: 50,
      reasonCode: 'TOKENY_NOT_LINKED',
    },
  };
}

/**
 * Generates sanitized client-facing Markdown weekly progress report (D06 §5.2.4, zero internal_note / email leak)
 */
export function generateLocalSanitizedWeeklyReport(
  project: ProjectMeta,
  tasks: TaskEntity[],
  milestones: MilestoneEntity[],
  risk: RiskAuditReport
): string {
  const leaves = tasks.filter((t) => !t.isSummary && t.status !== 'cancelled');
  const doneTasks = leaves.filter((t) => t.status === 'done');
  const inProgTasks = leaves.filter((t) => t.status === 'in_progress' || t.status === 'in_review');
  const healthMap = {
    on_track: '🟢 正常受控 (On Track)',
    at_risk: '🟡 存在偏差预警 (At Risk)',
    off_track: '🔴 关键里程碑延期预警 (Off Track)',
  };

  const lines: string[] = [
    `# ${escapeMarkdownTaskName(project.name)} · 甲方脱敏进度周报`,
    `- **项目代号**：\`${project.code}\` · **排期版本**：\`Rev.${project.rev}\``,
    `- **总体健康度**：**${healthMap[project.healthStatus]}**（健康指数 \`${risk.healthScore}/100\`）`,
    `- **整体完工进度**：**${project.progressPct}%**（已完成 \`${doneTasks.length}/${leaves.length}\` 项核心交付叶任务，计划收尾日 \`${formatEndSlotInclusive(project.calcEndSlot)}\`）`,
    `- **隐私安全核验**：已自动过滤内部沟通备注、成员邮箱与内部私有链接`,
    '',
    '## 一、阶段里程碑达成与预测看板',
    '| 里程碑节点 | 目标日期 | CPM 预测达成 | 偏差(工作日) | 状态 |',
    '| --- | --- | --- | --- | --- |',
  ];

  for (const m of milestones) {
    const diffDays = ((m.predictedSlot - m.targetSlot) / 2).toFixed(1);
    const diffStr =
      m.predictedSlot > m.targetSlot
        ? `+${diffDays}d 顺延`
        : m.predictedSlot < m.targetSlot
        ? `${diffDays}d 提前`
        : '0.0d 准点';
    const stLabel =
      m.status === 'achieved'
        ? '已达成'
        : m.status === 'overdue'
        ? '重点关注'
        : m.status === 'at_risk'
        ? '轻度偏差'
        : '按计划推进';
    lines.push(
      `| ${escapeMarkdownTaskName(m.name)} | ${formatEndSlotInclusive(m.targetSlot)} | ${formatEndSlotInclusive(m.predictedSlot)} | ${diffStr} | ${stLabel} |`
    );
  }

  lines.push('', '## 二、本期已完成关键交付事项');
  if (doneTasks.length === 0) {
    lines.push('- 本周期正处于启动研发阶段，暂无已封版交付项。');
  } else {
    for (const t of doneTasks.slice(0, 5)) {
      lines.push(`- **已完成**：${escapeMarkdownTaskName(t.title)}（100%）`);
    }
  }

  lines.push('', '## 三、下周重点推进与关键路径跟进');
  for (const t of inProgTasks.slice(0, 6)) {
    const critTag = t.isCritical ? '【关键路径】' : '';
    lines.push(
      `- ${critTag}${escapeMarkdownTaskName(t.title)} — 当前进度 **${t.progressPct}%**，预计 \`${formatEndSlotInclusive(t.endSlot)}\` 完工`
    );
  }

  lines.push(
    '',
    `### 附：生成自 Powered by Tokeny · 序格 PhaseGrid (${formatSlotShort(getTodaySlot(), false)})`
  );
  return lines.join('\n');
}

/**
 * Builds a strictly sanitized PublicPortalSnapshotDTO from in-memory store (zero internalNote / email / deliverableUrls)
 */
export function buildSanitizedPortalSnapshot(
  snapshot: {
    project: ProjectMeta;
    calendarConfig: CalendarConfig;
    users: UserMember[];
    tasks: TaskEntity[];
    deps: DependencyEntity[];
    milestones: MilestoneEntity[];
    baselines: BaselineEntity[];
  },
  opts: {
    hideAssignees: boolean;
    showBaselineDiff: boolean;
    bannerText: string;
  }
): PublicPortalSnapshotDTO {
  const userMap = new Map(snapshot.users.map((u) => [u.id, u]));
  const aliasSuffixes = ['7KM2', '3PQ9', '8VX4', '5ZN1', '2BW8'];
  const aliasMap = new Map<string, string>();
  snapshot.users.forEach((u, i) => {
    aliasMap.set(u.id, `研发工程师-${aliasSuffixes[i % aliasSuffixes.length]}`);
  });

  const activeBsl = opts.showBaselineDiff
    ? snapshot.baselines.find((b) => b.id === snapshot.project.activeBaselineId) ??
      snapshot.baselines[0]
    : undefined;

  // Compute WBS codes
  const childCounters = new Map<string, number>();
  const wbsMap = new Map<string, string>();
  for (const t of snapshot.tasks) {
    const parentKey = t.parentTaskId || '__root__';
    const nextNum = (childCounters.get(parentKey) ?? 0) + 1;
    childCounters.set(parentKey, nextNum);
    const parentCode = t.parentTaskId ? wbsMap.get(t.parentTaskId) : '';
    wbsMap.set(t.id, parentCode ? `${parentCode}.${nextNum}` : `${nextNum}`);
  }

  return {
    project: {
      name: snapshot.project.name,
      anchorStartDate: slotToIsoDate(snapshot.project.anchorStartSlot),
      healthStatus: snapshot.project.healthStatus,
      rev: snapshot.project.rev,
      updatedAtMs: Date.now(),
      bannerText: opts.bannerText,
    },
    calendar: {
      workweekMask: snapshot.calendarConfig.workweekMask,
      overrides: snapshot.calendarConfig.overrides,
    },
    milestones: snapshot.milestones.map((m) => {
      const bTarget = activeBsl?.milestones?.[m.id] ?? m.baselineTargetSlot ?? m.targetSlot;
      return {
        id: m.id,
        name: m.name,
        targetSlot: m.targetSlot,
        predictedSlot: m.predictedSlot,
        baselineTargetSlot: bTarget,
        varianceHalfDays: m.predictedSlot - bTarget,
        completionPct: m.completionPct ?? 0,
        status: m.status,
      };
    }),
    tasks: snapshot.tasks
      .filter((t) => t.status !== 'cancelled')
      .map((t) => {
        const bRange = activeBsl?.tasks[t.id];
        const assigneeLabel = !t.assigneeId
          ? '阶段汇总'
          : opts.hideAssignees
          ? aliasMap.get(t.assigneeId) ?? '交付成员-9XA1'
          : userMap.get(t.assigneeId)?.name ?? '项目成员';
        return {
          id: t.id,
          parentTaskId: t.parentTaskId,
          milestoneId: t.milestoneId,
          wbsCode: wbsMap.get(t.id) ?? '1',
          title: t.title,
          status: t.status,
          startSlot: t.startSlot,
          endSlot: t.endSlot,
          durationHalfDays: t.durationHalfDays,
          baselineStartSlot: bRange?.startSlot,
          baselineEndSlot: bRange?.endSlot,
          progressPct: t.progressPct,
          isCritical: t.isCritical ? 1 : 0,
          assigneeLabel,
          sortKey: t.sortKey,
        };
      }),
    dependencies: snapshot.deps.map((d) => ({
      id: d.id,
      predTaskId: d.predTaskId,
      succTaskId: d.succTaskId,
      depType: d.depType,
      lagHalfDays: d.lagHalfDays,
    })),
    branding: {
      mode: 'tokeny_plg',
      badgeText: 'Powered by Tokeny · 序格 PhaseGrid',
      tagline: '免费体验新一代 AI 关键路径项目工作台',
      ctaUrl: '/?sandbox=1&utm_source=portal_footer',
      hideBadge: false,
      customBrandTitle: '',
    },
  };
}
