package project

import "github.com/tokeny-ai/phasegrid/internal/domain/cpm"

// TemplateSummary is the catalog summary item returned by ListTemplates (D02 §4.5 & §5.1).
type TemplateSummary struct {
	ID              string `json:"id"`
	Slug            string `json:"slug"`
	Name            string `json:"name"`
	Category        string `json:"category"`
	Description     string `json:"description"`
	CalendarCode    string `json:"calendarCode"`
	IsDefault       bool   `json:"isDefault"`
	MilestoneCount  int    `json:"milestoneCount"`
	TaskCount       int    `json:"taskCount"`
	DependencyCount int    `json:"dependencyCount"`
}

// TemplateMilestoneBlueprint defines a stage milestone inside an industry template.
type TemplateMilestoneBlueprint struct {
	Key                  string            `json:"key"`
	Name                 string            `json:"name"`
	Description          string            `json:"description,omitempty"`
	TargetOffsetHalfDays int               `json:"targetOffsetHalfDays"`
	DeliverableURLs      []DeliverableLink `json:"deliverableUrls,omitempty"`
}

// TemplateTaskBlueprint defines a multi-level WBS node inside an industry template.
type TemplateTaskBlueprint struct {
	Key              string            `json:"key"`
	ParentKey        string            `json:"parentKey,omitempty"`
	MilestoneKey     string            `json:"milestoneKey,omitempty"`
	Title            string            `json:"title"`
	Priority         string            `json:"priority"`
	DurationHalfDays int               `json:"durationHalfDays"`
	DeliverableURLs  []DeliverableLink `json:"deliverableUrls,omitempty"`
}

// TemplateDepBlueprint defines a directed FS/SS/FF dependency inside an industry template.
type TemplateDepBlueprint struct {
	PredKey     string      `json:"predKey"`
	SuccKey     string      `json:"succKey"`
	DepType     cpm.DepType `json:"depType"`
	LagHalfDays int         `json:"lagHalfDays"`
}

// TemplateBlueprint is a complete built-in industry project blueprint.
type TemplateBlueprint struct {
	ID           string                       `json:"id"`
	Slug         string                       `json:"slug"`
	Name         string                       `json:"name"`
	Category     string                       `json:"category"`
	Description  string                       `json:"description"`
	CalendarCode string                       `json:"calendarCode"`
	IsDefault    bool                         `json:"isDefault"`
	Milestones   []TemplateMilestoneBlueprint `json:"milestones"`
	Tasks        []TemplateTaskBlueprint      `json:"tasks"`
	Deps         []TemplateDepBlueprint       `json:"deps"`
}

func (tb TemplateBlueprint) Summary() TemplateSummary {
	return TemplateSummary{
		ID:              tb.ID,
		Slug:            tb.Slug,
		Name:            tb.Name,
		Category:        tb.Category,
		Description:     tb.Description,
		CalendarCode:    tb.CalendarCode,
		IsDefault:       tb.IsDefault,
		MilestoneCount:  len(tb.Milestones),
		TaskCount:       len(tb.Tasks),
		DependencyCount: len(tb.Deps),
	}
}

type phaseSpec struct {
	mlsKey    string
	mlsName   string
	mlsTarget int
	phaseName string
	groups    [2]struct {
		name  string
		tasks [3]struct {
			title string
			dur   int
			prio  string
			url   string
		}
	}
}

// buildStructuredBlueprint expands 4 realistic multi-level phases into a rich 3-layer WBS blueprint:
// 4 L1 Phases + 8 L2 Sub-modules + 24 L3 Leaf Tasks = 36 WBS Tasks (> 25 per D02 T-01),
// 4 Stage Milestones, and 28 mixed FS/SS/FF dependencies.
func buildStructuredBlueprint(
	id, slug, name, category, desc, calCode string,
	isDefault bool,
	phases [4]phaseSpec,
) TemplateBlueprint {
	tb := TemplateBlueprint{
		ID:           id,
		Slug:         slug,
		Name:         name,
		Category:     category,
		Description:  desc,
		CalendarCode: calCode,
		IsDefault:    isDefault,
		Milestones:   make([]TemplateMilestoneBlueprint, 0, 4),
		Tasks:        make([]TemplateTaskBlueprint, 0, 36),
		Deps:         make([]TemplateDepBlueprint, 0, 28),
	}

	var prevLastLeafKey string
	for pIdx, ph := range phases {
		pNum := pIdx + 1
		mKey := ph.mlsKey
		pKey := "P" + string(rune('1'+pIdx))

		tb.Milestones = append(tb.Milestones, TemplateMilestoneBlueprint{
			Key:                  mKey,
			Name:                 ph.mlsName,
			TargetOffsetHalfDays: ph.mlsTarget,
		})
		tb.Tasks = append(tb.Tasks, TemplateTaskBlueprint{
			Key:          pKey,
			ParentKey:    "",
			MilestoneKey: mKey,
			Title:        ph.phaseName,
			Priority:     PriorityHigh,
		})

		var groupLastLeaf [2]string
		var groupFirstLeaf [2]string
		for gIdx, grp := range ph.groups {
			gKey := pKey + "_G" + string(rune('1'+gIdx))
			tb.Tasks = append(tb.Tasks, TemplateTaskBlueprint{
				Key:          gKey,
				ParentKey:    pKey,
				MilestoneKey: mKey,
				Title:        grp.name,
				Priority:     PriorityMedium,
			})

			var prevInGroup string
			for tIdx, lf := range grp.tasks {
				lKey := gKey + "_T" + string(rune('1'+tIdx))
				var urls []DeliverableLink
				if lf.url != "" {
					urls = []DeliverableLink{{Label: "交付物链接", URL: lf.url}}
				}
				tb.Tasks = append(tb.Tasks, TemplateTaskBlueprint{
					Key:              lKey,
					ParentKey:        gKey,
					MilestoneKey:     mKey,
					Title:            lf.title,
					Priority:         lf.prio,
					DurationHalfDays: lf.dur,
					DeliverableURLs:  urls,
				})
				if tIdx == 0 {
					groupFirstLeaf[gIdx] = lKey
					if gIdx == 0 && prevLastLeafKey != "" {
						tb.Deps = append(tb.Deps, TemplateDepBlueprint{
							PredKey:     prevLastLeafKey,
							SuccKey:     lKey,
							DepType:     cpm.DepFS,
							LagHalfDays: 0,
						})
					}
				} else {
					depType := cpm.DepFS
					lag := 0
					if tIdx == 1 && (pNum+gIdx)%2 == 1 {
						depType = cpm.DepSS
						lag = 2
					} else if tIdx == 2 && pIdx%2 == 1 && gIdx == 1 {
						depType = cpm.DepFF
						lag = 2
					}
					tb.Deps = append(tb.Deps, TemplateDepBlueprint{
						PredKey:     prevInGroup,
						SuccKey:     lKey,
						DepType:     depType,
						LagHalfDays: lag,
					})
				}
				prevInGroup = lKey
				groupLastLeaf[gIdx] = lKey
			}
		}

		// Connect Group 1 and Group 2 within the phase (SS+2 parallel start + FS convergence).
		tb.Deps = append(tb.Deps,
			TemplateDepBlueprint{
				PredKey:     groupFirstLeaf[0],
				SuccKey:     groupFirstLeaf[1],
				DepType:     cpm.DepSS,
				LagHalfDays: 2,
			},
			TemplateDepBlueprint{
				PredKey:     groupLastLeaf[0],
				SuccKey:     groupLastLeaf[1],
				DepType:     cpm.DepFF,
				LagHalfDays: 1,
			},
		)
		prevLastLeafKey = groupLastLeaf[1]
	}

	// Also add phase-level FS summary-to-summary handoffs P1->P2->P3->P4 to exercise summary critical paths!
	tb.Deps = append(tb.Deps,
		TemplateDepBlueprint{PredKey: "P1", SuccKey: "P2", DepType: cpm.DepFS, LagHalfDays: 0},
		TemplateDepBlueprint{PredKey: "P2", SuccKey: "P3", DepType: cpm.DepFS, LagHalfDays: 0},
		TemplateDepBlueprint{PredKey: "P3", SuccKey: "P4", DepType: cpm.DepFS, LagHalfDays: 0},
	)
	return tb
}

var builtinTemplates = []TemplateBlueprint{
	// 01. 旗舰默认：AI SaaS 平台 v2.0 敏捷研发与商业首发
	buildStructuredBlueprint(
		"tpl_01j9x8m4a1b2c3d4e5f6",
		"rd-agile-release",
		"AI SaaS 平台 v2.0 敏捷研发与商业首发",
		"软件研发",
		"旗舰默认样板：覆盖产品 PRD 与架构契约冻结、多智能体引擎与前后端并行冲刺、红队安全压测及商业化灰度首发全链路。",
		cpm.CalendarCodeCNStatutory,
		true,
		[4]phaseSpec{
			{
				mlsKey: "M1", mlsName: "M1 PRD 与接口架构契约冻结", mlsTarget: 18,
				phaseName: "第一阶段：产品定义与系统架构冻结",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"1.1 需求调研与商业定价定义", [3]struct{ title string; dur int; prio string; url string }{
						{"核心种子客户深度访谈与痛点矩阵收敛", 4, PriorityHigh, "https://docs.phasegrid.cn/prd/user-research-v2"},
						{"AI 副驾驶与四视图交互 PRD 评审签字", 4, PriorityUrgent, "https://docs.phasegrid.cn/prd/saas-v2-spec"},
						{"SaaS 订阅阶梯与配额计费规则定稿", 3, PriorityMedium, ""},
					}},
					{"1.2 技术方案与契约设计", [3]struct{ title string; dur int; prio string; url string }{
						{"OpenAPI 与 WebSocket 二进制帧契约冻结", 4, PriorityUrgent, "https://docs.phasegrid.cn/arch/api-contract"},
						{"高保真 Figma 设计系统与暗色令牌交付", 5, PriorityHigh, "https://design.phasegrid.cn/figma/v2"},
						{"多租户数据隔离与安全威胁建模评审", 3, PriorityHigh, ""},
					}},
				},
			},
			{
				mlsKey: "M2", mlsName: "M2 核心研发完成与提测准入", mlsTarget: 46,
				phaseName: "第二阶段：核心引擎与四视图工作台研发",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"2.1 后端排期引擎与协同底座", [3]struct{ title string; dur int; prio string; url string }{
						{"纯整数半天槽 CPM 排期与调休日历核开发", 6, PriorityUrgent, ""},
						{"单协程 ProjectRoom 协同仲裁与合批落盘实现", 6, PriorityUrgent, ""},
						{"Tokeny OIDC 单点登录与 /mcp 端点研发", 5, PriorityHigh, ""},
					}},
					{"2.2 前端 Canvas 甘特与多视图实现", [3]struct{ title string; dur int; prio string; url string }{
						{"60FPS 双层 Canvas 甘特时间轴与连线渲染", 8, PriorityUrgent, ""},
						{"WBS 虚拟化树表与敏捷看板拖拽状态流转", 6, PriorityHigh, ""},
						{"AI Dry-Run 影响面预览抽屉与确认门禁联调", 4, PriorityHigh, ""},
					}},
				},
			},
			{
				mlsKey: "M3", mlsName: "M3 性能压测达标与 RC 候选版封板", mlsTarget: 66,
				phaseName: "第三阶段：全链路联调、压测与安全加固",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"3.1 混沌并发与性能基准验收", [3]struct{ title string; dur int; prio string; url string }{
						{"2000 任务快照 Gzip 体积与毫秒重算压测", 4, PriorityUrgent, ""},
						{"50 并发协作者拖拽碰撞与断线重连回归", 5, PriorityHigh, ""},
						{"零 Chrome 矢量中文甘特 PDF 导出子集验证", 4, PriorityMedium, ""},
					}},
					{"3.2 安全红队渗透与缺陷清零", [3]struct{ title string; dur int; prio string; url string }{
						{"跨租户 IDOR、SSRF 与 CSV 公式注入专项测试", 4, PriorityUrgent, ""},
						{"P0/P1 级阻塞缺陷修复与自动化回归闭环", 5, PriorityUrgent, ""},
						{"生产发布检查单与数据库回滚演练签收", 3, PriorityHigh, ""},
					}},
				},
			},
			{
				mlsKey: "M4", mlsName: "M4 商业化全量上线与首周复盘", mlsTarget: 84,
				phaseName: "第四阶段：灰度切流与商业首发战役",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"4.1 生产环境部署与灰度放量", [3]struct{ title string; dur int; prio string; url string }{
						{"生产环境 CDN 静态缓存与监控告警大盘就绪", 3, PriorityHigh, ""},
						{"首批 10% 邀测企业租户灰度切流观察", 4, PriorityUrgent, ""},
						{"全量公网正式开放注册与计费网关切流", 2, PriorityUrgent, ""},
					}},
					{"4.2 市场宣发与客户成功运营", [3]struct{ title string; dur int; prio string; url string }{
						{"官网产品演示中心、技术博客与快速上手文档上线", 4, PriorityMedium, "https://phasegrid.cn/docs/quickstart"},
						{"技术社区直播首发与标杆客户案例联合宣发", 3, PriorityMedium, ""},
						{"首发首周核心转化漏斗与稳定性复盘报告", 3, PriorityLow, ""},
					}},
				},
			},
		},
	),

	// 02. 政企政务云平台数字化交付
	buildStructuredBlueprint(
		"tpl_01j9x8m4g7h8j9k0m1n2",
		"gov-digital-delivery",
		"政企政务云平台数字化交付",
		"政企集成",
		"覆盖项目立项蓝图签字、政务外网信创云底座部署、业务中台定制集成、三级等保初验及试运行终验回款全流程。",
		cpm.CalendarCodeCNStatutory,
		false,
		[4]phaseSpec{
			{
				mlsKey: "M1", mlsName: "M1 总体建设蓝图与实施方案签字确认", mlsTarget: 22,
				phaseName: "第一阶段：立项启动与政务业务蓝图设计",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"1.1 委办局业务调研与现状盘点", [3]struct{ title string; dur int; prio string; url string }{
						{"项目启动会召开与甲乙双方专班机制确立", 2, PriorityHigh, ""},
						{"跨部门存量业务系统与政务数据目录盘点", 6, PriorityHigh, ""},
						{"业务流程再造与跨委办协同事项清单梳理", 6, PriorityUrgent, ""},
					}},
					{"1.2 总体技术架构与实施方案评审", [3]struct{ title string; dur int; prio string; url string }{
						{"信创国产化软硬件适配架构设计方案编制", 5, PriorityHigh, ""},
						{"数据共享交换标准与接口规范专家评审", 4, PriorityHigh, ""},
						{"项目总体实施方案甲方书面签章确认", 3, PriorityUrgent, "https://docs.example.gov.cn/blueprint-signed"},
					}},
				},
			},
			{
				mlsKey: "M2", mlsName: "M2 政务云底座开通与定制系统联调完毕", mlsTarget: 56,
				phaseName: "第二阶段：信创云环境开通与定制开发集成",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"2.1 政务外网基础设施与国产数据库上架", [3]struct{ title string; dur int; prio string; url string }{
						{"政务云虚拟机、负载均衡与防火墙白名单开通", 6, PriorityUrgent, ""},
						{"国产操作系统与高可用主备数据库集群部署", 6, PriorityHigh, ""},
						{"统一身份认证网关与电子签章中间件对接", 6, PriorityHigh, ""},
					}},
					{"2.2 核心审批服务与领导驾驶舱开发", [3]struct{ title string; dur int; prio string; url string }{
						{"一网通办核心审批事项受理与流转模块开发", 10, PriorityUrgent, ""},
						{"历史存量档案数据清洗、脱敏与全量迁移核对", 8, PriorityHigh, ""},
						{"高管政务效能监管大屏指标口径开发联调", 6, PriorityMedium, ""},
					}},
				},
			},
			{
				mlsKey: "M3", mlsName: "M3 第三方软件测评、等保过检与上线初验", mlsTarget: 80,
				phaseName: "第三阶段：第三方测评、安全加固与初验上线",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"3.1 性能功能测评与网络安全合规", [3]struct{ title string; dur int; prio string; url string }{
						{"具备 CMA/CNAS 资质第三方功能与并发压测", 6, PriorityHigh, ""},
						{"等保三级差距整改、漏洞清零与商用密码改造", 8, PriorityUrgent, ""},
						{"网络安全应急演练与异地灾备恢复实操验证", 4, PriorityHigh, ""},
					}},
					{"3.2 基层培训与初步验收评审", [3]struct{ title string; dur int; prio string; url string }{
						{"各区县业务大厅窗口经办人员分批实操培训", 5, PriorityMedium, ""},
						{"初验文档全套汇编（用户手册/运维手册/测试报告）", 4, PriorityHigh, ""},
						{"专家组初步验收评审会通过并签署初验报告", 2, PriorityUrgent, ""},
					}},
				},
			},
			{
				mlsKey: "M4", mlsName: "M4 试运行期满终验归档与尾款结算", mlsTarget: 106,
				phaseName: "第四阶段：政务大厅试运行保障与竣工终验",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"4.1 试运行驻场保障与体验优化", [3]struct{ title string; dur int; prio string; url string }{
						{"政务服务大厅上线首月驻场保障与工单日清", 10, PriorityHigh, ""},
						{"办件时效统计与高频反馈交互细节迭代优化", 6, PriorityMedium, ""},
						{"试运行稳定性运行报告与用户满意度抽样调查", 4, PriorityMedium, ""},
					}},
					{"4.2 竣工财务决算与终验移交", [3]struct{ title string; dur int; prio string; url string }{
						{"项目信息资产移交清册与运维团队能力转移", 4, PriorityHigh, ""},
						{"竣工决算审计资料提交与终验专家评审签字", 4, PriorityUrgent, ""},
						{"合同阶段里程碑验收单归档与款项申请闭环", 2, PriorityHigh, ""},
					}},
				},
			},
		},
	),

	// 03. 企业 ERP/SaaS 客户私有化实施上线
	buildStructuredBlueprint(
		"tpl_01j9x8m4p3q4r5s6t7v8",
		"saas-customer-onboarding",
		"企业 ERP/SaaS 客户私有化实施上线",
		"企业服务",
		"面向中大型集团客户私有化或混合云实施交付：涵盖组织主数据集成、业务流程配置、历史账套迁移、UAT 与正式切流。",
		cpm.CalendarCodeCNStatutory,
		false,
		[4]phaseSpec{
			{
				mlsKey: "M1", mlsName: "M1 项目启动会与蓝图配置方案冻结", mlsTarget: 18,
				phaseName: "第一阶段：Kick-off 启动与企业流程差异匹配",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"1.1 实施启动与业务现状访谈", [3]struct{ title string; dur int; prio string; url string }{
						{"甲乙双方高层 Kick-off 启动会与里程碑对齐", 2, PriorityUrgent, ""},
						{"采购/供应链/业财一体化核心部门流程调研", 6, PriorityHigh, ""},
						{"标准产品能力 Fit-Gap 差异分析清单评审", 4, PriorityHigh, ""},
					}},
					{"1.2 实施蓝图与系统权限矩阵设计", [3]struct{ title string; dur int; prio string; url string }{
						{"多法人多组织架构编码规范与核算口径确定", 4, PriorityHigh, ""},
						{"角色权限矩阵（RBAC）与数据行级隔离设计", 4, PriorityMedium, ""},
						{"企业实施蓝图配置说明书客户项目经理签字", 2, PriorityUrgent, ""},
					}},
				},
			},
			{
				mlsKey: "M2", mlsName: "M2 私有化环境部署与主数据单点打通", mlsTarget: 42,
				phaseName: "第二阶段：私有化部署、SSO 与企业总线对接",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"2.1 客户内网集群交付与安全基线", [3]struct{ title string; dur int; prio string; url string }{
						{"客户内网服务器资源核验与高可用容器集群上架", 5, PriorityUrgent, ""},
						{"HTTPS 企业证书、内网域名解析与备份策略配置", 4, PriorityHigh, ""},
						{"核心业务表单、字段规则与消息通知策略配置", 5, PriorityHigh, ""},
					}},
					{"2.2 SSO 单点登录与异构系统打通", [3]struct{ title string; dur int; prio string; url string }{
						{"企业飞书/企微/AD 域 OIDC 单点登录联调", 5, PriorityHigh, ""},
						{"MDM 主数据（员工/客商/物料）增量同步接口联调", 6, PriorityUrgent, ""},
						{"财务凭证回写接口与电子发票平台沙箱联调", 6, PriorityHigh, ""},
					}},
				},
			},
			{
				mlsKey: "M3", mlsName: "M3 期初数据迁移平衡与关键用户 UAT 签收", mlsTarget: 64,
				phaseName: "第三阶段：历史数据清洗彩排与关键用户 UAT",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"3.1 历史业务数据清洗与导入彩排", [3]struct{ title string; dur int; prio string; url string }{
						{"历史在途订单与期初余额数据清洗模板下发", 4, PriorityHigh, ""},
						{"首轮全量测试数据导入彩排与账实试算平衡校验", 6, PriorityUrgent, ""},
						{"异常脏数据修正闭环与割接脚本自动化固化", 4, PriorityHigh, ""},
					}},
					{"3.2 关键用户（Key User）培训与 UAT", [3]struct{ title string; dur int; prio string; url string }{
						{"种子讲师（Train-the-Trainer）集中实操赋能", 4, PriorityMedium, ""},
						{"端到端核心业务场景 UAT 验收用例走查", 6, PriorityUrgent, ""},
						{"UAT 问题清零与上线准入签收单确认", 3, PriorityUrgent, ""},
					}},
				},
			},
			{
				mlsKey: "M4", mlsName: "M4 生产正式割接上线与转入常态化运维", mlsTarget: 84,
				phaseName: "第四阶段：周末窗口停机割接与月结护航交接",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"4.1 正式切流割接战役", [3]struct{ title string; dur int; prio string; url string }{
						{"旧系统封账冻结与最终期初快照静态导出", 2, PriorityUrgent, ""},
						{"生产环境期初数据正式灌装与三方对账核验", 4, PriorityUrgent, ""},
						{"全员账号激活开放与周一早高峰业务切流保障", 4, PriorityUrgent, ""},
					}},
					{"4.2 首月月结护航与客户成功移交", [3]struct{ title string; dur int; prio string; url string }{
						{"上线首两周专属答疑群响应与现场巡检支持", 6, PriorityHigh, ""},
						{"首次月度财务关账对账辅导与报表核验", 4, PriorityHigh, ""},
						{"实施结项汇报并正式移交 CSM 客户成功团队", 2, PriorityMedium, ""},
					}},
				},
			},
		},
	),

	// 04. 消费电子新品全渠道整合营销发布会
	buildStructuredBlueprint(
		"tpl_01j9x8m4w9x0y1z2a3b4",
		"marketing-product-launch",
		"消费电子新品全渠道整合营销发布会",
		"市场营销",
		"覆盖旗舰新品核心卖点提炼、千人场馆舞美搭建、头部科技数码 KOL 种草评测、全平台同步直播发布与首销战报闭环。",
		cpm.CalendarCodeSprint6DayCN,
		false,
		[4]phaseSpec{
			{
				mlsKey: "M1", mlsName: "M1 传播核心策略与 Key Message 冻结", mlsTarget: 18,
				phaseName: "第一阶段：新品核心定位与全渠道整合策略",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"1.1 卖点提炼与传播节奏规划", [3]struct{ title string; dur int; prio string; url string }{
						{"目标人群画像洞察与竞品卖点防御矩阵梳理", 4, PriorityHigh, ""},
						{"旗舰新品核心 Key Message 与主视觉 KV 定稿", 5, PriorityUrgent, ""},
						{"预热期/引爆期/长尾期全渠道整合传播排期表", 3, PriorityHigh, ""},
					}},
					{"1.2 场地锁定与媒体资源采买", [3]struct{ title string; dur int; prio string; url string }{
						{"发布会体育馆档期签约与公安消防大型活动报批", 6, PriorityUrgent, ""},
						{"头部科技媒体与 B 站/抖音垂类达人档期锁定", 5, PriorityHigh, ""},
						{"天猫/京东/抖音商城首发预约专题页资源位确认", 4, PriorityHigh, ""},
					}},
				},
			},
			{
				mlsKey: "M2", mlsName: "M2 评测样机寄出与预热 TVC 物料全量就绪", mlsTarget: 44,
				phaseName: "第二阶段：TVC 视频制作、媒体评测与悬念预热",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"2.1 核心视觉与演讲内容打磨", [3]struct{ title string; dur int; prio string; url string }{
						{"产品功能点三维渲染 TVC 短片拍摄与后期调色", 8, PriorityUrgent, ""},
						{"主讲人 Keynote 演讲逐字稿与现场真机 Demo 设计", 6, PriorityUrgent, ""},
						{"倒计时 7 天悬念海报、一图读懂与战报模板预制", 5, PriorityMedium, ""},
					}},
					{"2.2 保密协议评测与全网预约蓄水", [3]struct{ title string; dur int; prio string; url string }{
						{"签署 NDA 保密协议并寄出首批 80 台媒体评测样机", 4, PriorityHigh, ""},
						{"KOL 深度评测视频审片校对（解禁时刻统一锁死）", 6, PriorityHigh, ""},
						{"全渠道 1 元盲约开启与私域社群裂变蓄水启动", 6, PriorityHigh, ""},
					}},
				},
			},
			{
				mlsKey: "M3", mlsName: "M3 舞美进场联调彩排与零事故全流程带妆走台", mlsTarget: 62,
				phaseName: "第三阶段：场馆舞美搭建、导播推流与带妆彩排",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"3.1 舞台灯光大屏与真机体验区搭建", [3]struct{ title string; dur int; prio string; url string }{
						{"超宽弧形 LED 主屏、追光音响与提词器进场搭建", 5, PriorityUrgent, ""},
						{"媒体真机上手体验区防盗支架与独立高频 Wi-Fi 部署", 4, PriorityHigh, ""},
						{"多平台 4K 专线双路主备推流与同传字幕压力测试", 3, PriorityUrgent, ""},
					}},
					{"3.2 嘉宾接待与全要素联排", [3]struct{ title string; dur int; prio string; url string }{
						{"媒体与经销商签到动线、伴手礼及座位席卡核验", 3, PriorityMedium, ""},
						{"主讲人首轮对光联排与现场演示异常兜底预案演练", 4, PriorityUrgent, ""},
						{"发布前夜全要素 1:1 带妆计时彩排签字放行", 2, PriorityUrgent, ""},
					}},
				},
			},
			{
				mlsKey: "M4", mlsName: "M4 全球直播引爆、评测解禁与首销战报收官", mlsTarget: 78,
				phaseName: "第四阶段：发布会直播引爆、首销转化与传播复盘",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"4.1 发布会当晚引爆与全网霸榜", [3]struct{ title string; dur int; prio string; url string }{
						{"发布会全球多机位直播执行与实时金句短视频切片分发", 2, PriorityUrgent, ""},
						{"价格揭晓瞬间电商尾款通道开启与百篇深度评测同步解禁", 2, PriorityUrgent, ""},
						{"社交媒体热搜话题运维与评论区高频问答实时互动", 3, PriorityHigh, ""},
					}},
					{"4.2 首销战报与 ROI 全链路复盘", [3]struct{ title string; dur int; prio string; url string }{
						{"首销破亿战报发布与全国线下旗舰店同步陈列开售", 4, PriorityHigh, ""},
						{"早期购机用户口碑监测与高频使用技巧视频跟进", 5, PriorityMedium, ""},
						{"全渠道曝光量、预约转化率与投放 ROI 结案复盘", 4, PriorityMedium, ""},
					}},
				},
			},
		},
	),

	// 05. 等保三级与数据合规安全整改
	buildStructuredBlueprint(
		"tpl_01j9x8m5c5d6e7f8g9h0",
		"mlps-level3-compliance",
		"等保三级与数据合规安全整改",
		"网络安全",
		"严格对标网络安全等级保护 2.0 三级技术与管理要求：覆盖定级备案、差距评估、主机网络应用加固、日志留存及测评机构复测拿证。",
		cpm.CalendarCodeCNStatutory,
		false,
		[4]phaseSpec{
			{
				mlsKey: "M1", mlsName: "M1 定级备案材料获批与安全差距评估冻结", mlsTarget: 20,
				phaseName: "第一阶段：核心资产盘点、定级备案与差距评估",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"1.1 系统边界界定与定级备案", [3]struct{ title string; dur int; prio string; url string }{
						{"核心业务资产清单、网络拓扑与系统定级边界绘制", 4, PriorityHigh, "https://docs.example.com/sec/topology"},
						{"等保三级定级报告编制与专家评审意见签字", 4, PriorityHigh, ""},
						{"属地网安部门定级备案材料提交并获取备案证明", 4, PriorityUrgent, ""},
					}},
					{"1.2 全量漏洞扫描与合规差距评估", [3]struct{ title string; dur int; prio string; url string }{
						{"主机基线核查、全端口漏洞扫描与容器镜像审计", 5, PriorityUrgent, ""},
						{"核心业务 API 人工渗透测试与越权/注入专项排查", 5, PriorityUrgent, ""},
						{"等保 2.0 三级逐项差距矩阵与整改责任排期表冻结", 3, PriorityHigh, ""},
					}},
				},
			},
			{
				mlsKey: "M2", mlsName: "M2 网络主机应用技术整改与双因子堡垒机上线", mlsTarget: 48,
				phaseName: "第二阶段：计算环境、区域边界与通信传输技术加固",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"2.1 网络纵深边界与运维堡垒机建设", [3]struct{ title string; dur int; prio string; url string }{
						{"生产/测试/办公安全域逻辑隔离与最小化安全组收敛", 5, PriorityUrgent, ""},
						{"WAF Web 应用防火墙、入侵防御与防篡改策略启用", 5, PriorityHigh, ""},
						{"运维跳板堡垒机上线与全员 SSH/DB 双因子认证强制开启", 6, PriorityUrgent, ""},
					}},
					{"2.2 应用身份鉴别、加密与日志集中留存", [3]struct{ title string; dur int; prio string; url string }{
						{"登录防爆破锁定、口令复杂度与会话超时策略改造", 5, PriorityHigh, ""},
						{"敏感个人隐私数据存储加密与全站 TLS 1.2+ 强加密", 6, PriorityUrgent, ""},
						{"独立日志审计中心部署并满足 >= 180 天不可篡改留存", 5, PriorityHigh, ""},
					}},
				},
			},
			{
				mlsKey: "M3", mlsName: "M3 安全管理制度体系发布与灾备应急演练完成", mlsTarget: 68,
				phaseName: "第三阶段：安全管理制度落地与异地备份恢复演练",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"3.1 安全管理机构与全套制度发布", [3]struct{ title string; dur int; prio string; url string }{
						{"网络安全领导小组任命与安全员/审计员三权分立授权", 3, PriorityMedium, ""},
						{"信息安全总纲、变更审批、介质与外包管理四级制度签发", 5, PriorityHigh, ""},
						{"关键岗位人员保密协议签署、背景审查与全员安全培训记录", 4, PriorityMedium, ""},
					}},
					{"3.2 异地数据备份与网络安全应急演练", [3]struct{ title string; dur int; prio string; url string }{
						{"数据库每日自动加密异地备份与校验告警流水线落地", 4, PriorityHigh, ""},
						{"真实灾备环境全量数据恢复演练并留存完整录屏报告", 4, PriorityUrgent, ""},
						{"勒索病毒与数据泄露应急响应桌面推演及预案修订", 3, PriorityHigh, ""},
					}},
				},
			},
			{
				mlsKey: "M4", mlsName: "M4 测评机构正式复测高分通过并取得测评报告", mlsTarget: 86,
				phaseName: "第四阶段：等级测评机构现场测评、复测闭环与拿证",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"4.1 测评机构进场初测与问题突击清零", [3]struct{ title string; dur int; prio string; url string }{
						{"现场测评证据包（配置截图/审批单/演练记录）预审自查", 4, PriorityHigh, ""},
						{"授权等保测评机构进场开展技术核查与人员访谈", 5, PriorityUrgent, ""},
						{"现场初测中低风险不符合项 72 小时突击清零整改", 4, PriorityUrgent, ""},
					}},
					{"4.2 回归复测与合规档案归档", [3]struct{ title string; dur int; prio string; url string }{
						{"测评师二次复测验证通过并核定综合得分 >= 85 分", 3, PriorityUrgent, ""},
						{"正式《网络安全等级测评报告》签发与属地网安报送", 4, PriorityUrgent, ""},
						{"年度常态化基线巡检与季度漏洞复扫长效机制移交", 2, PriorityMedium, ""},
					}},
				},
			},
		},
	),

	// 06. 智能硬件 NPI 试产打样与量产导入
	buildStructuredBlueprint(
		"tpl_01j9x8m5j1k2m3n4p5q6",
		"hardware-npi-evt-dvt-pvt",
		"智能硬件 NPI 试产打样与量产导入",
		"硬件制造",
		"硬件产品从工程验证（EVT）、设计验证（DVT）、生产验证（PVT）到工厂 MP 大规模量产爬坡的标准新产品导入（NPI）排期。",
		cpm.CalendarCodeSprint6DayCN,
		false,
		[4]phaseSpec{
			{
				mlsKey: "M1", mlsName: "M1 原理图/结构 3D 冻结与 EVT 工程样机点亮", mlsTarget: 26,
				phaseName: "第一阶段：EVT 工程验证（硬件原理图与 CNC 手板）",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"1.1 电子硬件设计与 PCB 快板贴片", [3]struct{ title string; dur int; prio string; url string }{
						{"主控 SoC 选型、电源树与高速信号原理图评审冻结", 5, PriorityUrgent, ""},
						{"6 层 HDI PCB Layout 布线、阻抗仿真与投板打样", 7, PriorityUrgent, ""},
						{"SMT 首版 30 片工程样板贴片回板与上电 Bring-up 点亮", 5, PriorityUrgent, ""},
					}},
					{"1.2 ID/MD 结构堆叠与 CNC 手板验证", [3]struct{ title string; dur int; prio string; url string }{
						{"工业设计 ID 外观定稿与内部散热/天线净空堆叠评审", 5, PriorityHigh, ""},
						{"结构 3D 图纸 DFM 可制造性审查与 CNC 手板加工", 6, PriorityHigh, ""},
						{"EVT 整机首次装机合壳、功耗摸底与天线射频初调", 5, PriorityHigh, ""},
					}},
				},
			},
			{
				mlsKey: "M2", mlsName: "M2 模具 T1 修模合格与 DVT 设计验证全项通过", mlsTarget: 58,
				phaseName: "第二阶段：DVT 设计验证（硬模开模、可靠性与安规认证）",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"2.1 塑胶五金开模与 BOM 长交期备料", [3]struct{ title string; dur int; prio string; url string }{
						{"外壳注塑硬模正式开模发包与 T0 试模首件检讨", 10, PriorityUrgent, ""},
						{"模具 T1 修模咬花晒纹确认与表面喷涂耐磨测试", 6, PriorityHigh, ""},
						{"长交期核心主控芯片、屏幕与锂电芯锁单备料", 6, PriorityUrgent, ""},
					}},
					{"2.2 DVT 200 台试产与极限可靠性认证", [3]struct{ title string; dur int; prio string; url string }{
						{"DVT 阶段 200 台产线试装与嵌入式固件稳定性联调", 6, PriorityUrgent, ""},
						{"高低温交变湿热、1.2米跌落、ESD 静电与盐雾寿命测试", 8, PriorityUrgent, ""},
						{"3C / SRRC 无线电核准 / RoHS 环保认证送检取证", 8, PriorityHigh, ""},
					}},
				},
			},
			{
				mlsKey: "M3", mlsName: "M3 产线治具齐套与 PVT 小批直通率 >= 98%", mlsTarget: 82,
				phaseName: "第三阶段：PVT 生产验证（SOP 作业指导书与小批爬坡）",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"3.1 自动化测试治具与产线 SOP 导入", [3]struct{ title string; dur int; prio string; url string }{
						{"PCBA 飞针/FCT 功能测试治具与整机气密工装验收", 6, PriorityHigh, ""},
						{"SN 号段烧录防呆系统与 MES 生产追溯工位联调", 5, PriorityHigh, ""},
						{"产线工位平衡排布、SOP 作业指导书及 IQC 来料检验标准签发", 4, PriorityMedium, ""},
					}},
					{"3.2 包材定稿与 PVT 500 台黄金样验证", [3]struct{ title string; dur int; prio string; url string }{
						{"彩盒包装、内托跌落缓冲测试与说明书印刷签样", 5, PriorityMedium, ""},
						{"PVT 500 台全工位节拍试产与直通良率（FPY）统计", 6, PriorityUrgent, ""},
						{"试产不良品 FA 根因分析闭环与 Golden Sample 封样签字", 4, PriorityUrgent, ""},
					}},
				},
			},
			{
				mlsKey: "M4", mlsName: "M4 MP 正式量产放行与首批万台成品出货入仓", mlsTarget: 102,
				phaseName: "第四阶段：MP 量产放行、OQC 出货检验与售后备件建库",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"4.1 量产评审放行与产能爬坡", [3]struct{ title string; dur int; prio string; url string }{
						{"NPI 转 MP 量产准入跨部门联合签核会（MRB）", 2, PriorityUrgent, ""},
						{"首周每日产能爬坡盯线与关键工序 CPK 过程能力监控", 8, PriorityUrgent, ""},
						{"首批 10,000 台量产成品 OQC 抽检放行与总仓入库", 5, PriorityHigh, ""},
					}},
					{"4.2 OTA 升级通道与售后体系就绪", [3]struct{ title string; dur int; prio string; url string }{
						{"出厂首日 Day-1 OTA 固件灰度包预置与回滚验证", 4, PriorityHigh, ""},
						{"售后维修备件包（2% 比例）入库与换修 SOP 培训", 4, PriorityMedium, ""},
						{"NPI 全周期成本 BOM 核算与工程经验复盘归档", 3, PriorityLow, ""},
					}},
				},
			},
		},
	),

	// 07. 金融核心移动 App 鸿蒙/iOS/Android 三端首发
	buildStructuredBlueprint(
		"tpl_01j9x8m5r7s8t9v0w1x2",
		"mobile-app-dual-launch",
		"金融核心移动 App 鸿蒙/iOS/Android 三端首发",
		"移动互联网",
		"面向银行/券商/金融科技移动端 HarmonyOS NEXT、iOS 与 Android 三端同源首发：涵盖安全SDK、隐私合规检测、提审缓冲与全渠道上架。",
		cpm.CalendarCodeCNStatutory,
		false,
		[4]phaseSpec{
			{
				mlsKey: "M1", mlsName: "M1 三端交互视觉规范与安全网关协议定稿", mlsTarget: 18,
				phaseName: "第一阶段：体验架构设计与金融安全底座准备",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"1.1 交互定稿与三端设计系统", [3]struct{ title string; dur int; prio string; url string }{
						{"开户/交易/资产总览核心动线高保真交互评审", 5, PriorityUrgent, ""},
						{"鸿蒙 ArkUI / iOS / Android 多分辨率视觉组件对齐", 5, PriorityHigh, ""},
						{"无障碍适老化大字版交互合规设计确认", 3, PriorityMedium, ""},
					}},
					{"1.2 金融安全底座与国密通道架构", [3]struct{ title string; dur int; prio string; url string }{
						{"移动端国密 SM2/SM4 双向证书绑定网关协议冻结", 4, PriorityUrgent, ""},
						{"安全键盘、防截屏录屏、人脸活体核身 SDK 选型接入", 5, PriorityHigh, ""},
						{"离线包热更新签名校验与崩溃监控埋点规范制定", 3, PriorityHigh, ""},
					}},
				},
			},
			{
				mlsKey: "M2", mlsName: "M2 鸿蒙/iOS/Android 三端核心功能全量提测", mlsTarget: 48,
				phaseName: "第二阶段：三端原生并行开发与聚合网关联调",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"2.1 三端客户端并行工程研发", [3]struct{ title string; dur int; prio string; url string }{
						{"HarmonyOS NEXT 纯血鸿蒙原生端核心模块开发", 10, PriorityUrgent, ""},
						{"iOS Swift 与 Android Kotlin 客户端交易链路开发", 10, PriorityUrgent, ""},
						{"生物识别快捷登录、消息推送与扫一扫组件统一封装", 6, PriorityHigh, ""},
					}},
					{"2.2 BFF 移动网关与风控联调", [3]struct{ title string; dur int; prio string; url string }{
						{"移动端 BFF 聚合接口开发与弱网首屏秒开缓存优化", 8, PriorityHigh, ""},
						{"设备指纹反欺诈与异地登录交易实时风控策略联调", 6, PriorityUrgent, ""},
						{"三端接口联调冒烟测试 100% 通过并打提测 Tag", 3, PriorityHigh, ""},
					}},
				},
			},
			{
				mlsKey: "M3", mlsName: "M3 真机云兼容性、个人信息隐私合规检测双通过", mlsTarget: 68,
				phaseName: "第三阶段：百款真机兼容压测、安全加固与隐私合规自查",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"3.1 兼容性、弱网耗电与启动性能调优", [3]struct{ title string; dur int; prio string; url string }{
						{"Top 200 机型（含折叠屏与鸿蒙新机）云真机自动化遍历", 6, PriorityHigh, ""},
						{"冷启动耗时 < 800ms、内存泄漏与滑动帧率专项调优", 5, PriorityHigh, ""},
						{"弱网丢包断线重连与重复提交幂等防重扣全场景测试", 5, PriorityUrgent, ""},
					}},
					{"3.2 加壳反编译保护与监管隐私合规审计", [3]struct{ title string; dur int; prio string; url string }{
						{"三端安装包代码混淆、SO 库加壳与防调试注入加固", 4, PriorityUrgent, ""},
						{"工信部/金科测评个人信息超范围采集与权限弹窗合规扫描", 5, PriorityUrgent, ""},
						{"金融移动应用客户端备案与第三方安全检测报告出具", 4, PriorityHigh, ""},
					}},
				},
			},
			{
				mlsKey: "M4", mlsName: "M4 App Store / 华为应用市场及安卓全渠道同步上架", mlsTarget: 86,
				phaseName: "第四阶段：应用商店提审缓冲、TestFlight 内测与正式上架",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"4.1 内部众测与应用商店提审过审", [3]struct{ title string; dur int; prio string; url string }{
						{"行内员工 500 人 TestFlight / 鸿蒙先锋内测体验收集", 4, PriorityMedium, ""},
						{"Apple App Store 与华为 HarmonyOS 应用市场提审及缓冲跟进", 6, PriorityUrgent, ""},
						{"小米/OPPO/vivo/荣耀/应用宝主流安卓商店同步过审待发", 4, PriorityHigh, ""},
					}},
					{"4.2 分批灰度放量与线上监控", [3]struct{ title string; dur int; prio string; url string }{
						{"全渠道定时同步上架与老版本平滑升级弹窗灰度放量", 3, PriorityUrgent, ""},
						{"线上 Crash 率（< 0.05%）与核心开户交易成功率秒级盯盘", 5, PriorityUrgent, ""},
						{"应用商店评分舆情回复与下一迭代需求池建档", 3, PriorityLow, ""},
					}},
				},
			},
		},
	),

	// 08. 核心数仓向云原生湖仓迁移切换
	buildStructuredBlueprint(
		"tpl_01j9x8m5y3z4a5b6c7d8",
		"data-warehouse-migration",
		"核心数仓向云原生湖仓迁移切换",
		"数据工程",
		"企业核心离线/实时数据仓库平滑割接至云原生湖仓一体架构：覆盖全链路血缘盘点、ETL 作业改写、双跑逐行对账、BI 切流与旧集群下线。",
		cpm.CalendarCodeCNStatutory,
		false,
		[4]phaseSpec{
			{
				mlsKey: "M1", mlsName: "M1 全量表血缘盘点完成与新湖仓分层模型冻结", mlsTarget: 18,
				phaseName: "第一阶段：存量资产血缘盘点与目标湖仓架构设计",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"1.1 存量表与调度血缘扫描", [3]struct{ title string; dur int; prio string; url string }{
						{"存量 ODS/DWD/DWS/ADS 表冷热访问频次与僵尸任务识别", 5, PriorityHigh, ""},
						{"核心经营报表向上逆推端到端字段级血缘依赖图谱生成", 5, PriorityUrgent, ""},
						{"首批核心 P0 SLA 保障链路（T+1 早 07:30 产出）清单锁定", 3, PriorityHigh, ""},
					}},
					{"1.2 云原生湖仓底座与规范制定", [3]struct{ title string; dur int; prio string; url string }{
						{"新湖仓集群计算资源队列隔离、Iceberg/Paimon 表格式选型", 4, PriorityHigh, ""},
						{"DDL 数据类型精度映射规则（Decimal/时区/空值语义）冻结", 4, PriorityUrgent, ""},
						{"行列级敏感数据脱敏策略与元数据权限同步方案评审", 3, PriorityHigh, ""},
					}},
				},
			},
			{
				mlsKey: "M2", mlsName: "M2 历史存量全量搬迁完毕且全部 ETL/Flink 作业改写上线", mlsTarget: 48,
				phaseName: "第二阶段：历史冷热数据全量同步与批流作业改写",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"2.1 CDC 实时入湖与历史存量搬迁", [3]struct{ title string; dur int; prio string; url string }{
						{"业务库 CDC 实时变更流接入新湖仓 ODS 层并校验延迟", 6, PriorityUrgent, ""},
						{"近 5 年历史分区存量数据分批校验搬迁与行数/Checksum 初核", 8, PriorityHigh, ""},
						{"分布式调度系统 DAG 依赖关系与失败告警策略迁移配置", 5, PriorityHigh, ""},
					}},
					{"2.2 SQL / Spark / Flink 作业自动转换与调优", [3]struct{ title string; dur int; prio string; url string }{
						{"自动化 SQL 方言转译与 UDF 自定义函数等价重写", 8, PriorityUrgent, ""},
						{"复杂长尾倾斜大表 Join 性能优化与小文件合并策略调优", 6, PriorityHigh, ""},
						{"实时流式大屏指标双路写入测试主题联调通过", 5, PriorityHigh, ""},
					}},
				},
			},
			{
				mlsKey: "M3", mlsName: "M3 连续 14 天新旧集群双跑核心指标 100% 零偏差签收", mlsTarget: 72,
				phaseName: "第三阶段：新旧集群并行双跑、自动化数据对账与差异清零",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"3.1 自动化表级与指标级比对流水线", [3]struct{ title string; dur int; prio string; url string }{
						{"主键级 Hash 对账工具对全量 ADS/DWS 表执行每日自动核对", 5, PriorityUrgent, ""},
						{"浮点数舍入、空串与 NULL 边界及跨天时区差异逐表排障归零", 8, PriorityUrgent, ""},
						{"早高峰批处理窗口耗时对比（确保新集群产出提前 >= 30 分钟）", 4, PriorityHigh, ""},
					}},
					{"3.2 连续 14 天双跑验收与财务签字", [3]struct{ title string; dur int; prio string; url string }{
						{"连续 14 个自然日核心经营/财务监管报表双跑零差异达成", 8, PriorityUrgent, ""},
						{"BI 报表、自助取数平台与下游数据服务接口灰度影子验证", 5, PriorityHigh, ""},
						{"财务部与业务分析团队签署数据一致性切换准入确认单", 2, PriorityUrgent, ""},
					}},
				},
			},
			{
				mlsKey: "M4", mlsName: "M4 下游全量平滑切流完成且旧集群安全封存退租", mlsTarget: 90,
				phaseName: "第四阶段：下游分批切流、静默观察与旧集群下线退租",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"4.1 下游应用分批平滑切流", [3]struct{ title string; dur int; prio string; url string }{
						{"内部探索查询与非核心分析看板首批切换数据源至新湖仓", 4, PriorityMedium, ""},
						{"高管日报、监管报送与线上推荐特征流正式切流（保留秒级回切开关）", 4, PriorityUrgent, ""},
						{"切流后首周 SLA 达成率监控与查询并发弹性伸缩调优", 5, PriorityHigh, ""},
					}},
					{"4.2 旧数仓只读静默与资源回收", [3]struct{ title string; dur int; prio string; url string }{
						{"旧数仓写入作业停调并进入 7 天只读静默观察期（零连接确认）", 6, PriorityHigh, ""},
						{"合规冷归档快照封存对象存储并销毁旧集群敏感计算节点", 4, PriorityHigh, ""},
						{"算力成本节省核算（FinOps）与湖仓治理架构复盘总结", 3, PriorityLow, ""},
					}},
				},
			},
		},
	),

	// 09. 秋季校园招聘全国巡回宣讲与发 Offer 战役
	buildStructuredBlueprint(
		"tpl_01j9x8m6e9f0g1h2j3k4",
		"campus-recruitment-campaign",
		"秋季校园招聘全国巡回宣讲与发 Offer 战役",
		"人力资源",
		"企业年度秋季校招全周期战役：涵盖各部门 HC 与薪酬包审批、雇主品牌空中/入校宣讲、全国统一在线笔试、城市集中面试日与三方签约闭环。",
		cpm.CalendarCodeCNStatutory,
		false,
		[4]phaseSpec{
			{
				mlsKey: "M1", mlsName: "M1 校招 HC 薪酬包获批与网申官网正式开启", mlsTarget: 18,
				phaseName: "第一阶段：HC 编制预算冻结、考官赋能与网申启动",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"1.1 编制预算与岗位画像定义", [3]struct{ title string; dur int; prio string; url string }{
						{"产研/算法/管培生各序列校招 HC 编制与SSP薪酬包审批", 4, PriorityUrgent, ""},
						{"应届生岗位 JD、胜任力评分卡与机试题库命题审定", 5, PriorityHigh, ""},
						{"业务线面试官选拔认证与防就业歧视合规面试培训", 3, PriorityMedium, ""},
					}},
					{"1.2 雇主品牌视觉与网申系统上线", [3]struct{ title string; dur int; prio string; url string }{
						{"年度校招主视觉、学长学姐纪录短片与校招微官网上线", 5, PriorityHigh, ""},
						{"ATS 招聘系统内推码裂变规则、简历解析与防作弊笔试联调", 4, PriorityHigh, ""},
						{"全员内部伯乐内推通道提前批正式启动", 2, PriorityUrgent, ""},
					}},
				},
			},
			{
				mlsKey: "M2", mlsName: "M2 八大重点高校巡回宣讲收官且有效简历破万份", mlsTarget: 44,
				phaseName: "第二阶段：空中宣讲会、重点高校线下巡讲与简历初筛",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"2.1 线上空中宣讲与高校社群渗透", [3]struct{ title string; dur int; prio string; url string }{
						{"CTO 与往届校招生王牌直播间空中宣讲及实时答疑", 3, PriorityHigh, ""},
						{"重点高校就业网、BBS 论坛与实验室课题组精准定向触达", 8, PriorityHigh, ""},
						{"校园大使团队周度推广激励与投递漏斗日报跟踪", 8, PriorityMedium, ""},
					}},
					{"2.2 八城入校宣讲与简历分批筛选", [3]struct{ title string; dur int; prio string; url string }{
						{"京沪杭深武成西宁八城重点高校报告厅场地与物料落地", 6, PriorityHigh, ""},
						{"线下技术大咖进校园巡回宣讲会与现场直通卡发放", 8, PriorityUrgent, ""},
						{"简历分批初筛与算法/研发双批次在线统一机试评卷", 6, PriorityUrgent, ""},
					}},
				},
			},
			{
				mlsKey: "M3", mlsName: "M3 全国集中面试日评审完成并锁定拟录用池名单", mlsTarget: 64,
				phaseName: "第三阶段：专业复试、高管终面校准与录用委员会审批",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"3.1 集中面试周组织与候选人体验", [3]struct{ title string; dur int; prio string; url string }{
						{"一面/二面技术深度连麦与线下酒店集中面试专场调度", 8, PriorityUrgent, ""},
						{"HRBP 综合潜力面与高管 SP/SSP 顶尖人才加面评议", 6, PriorityUrgent, ""},
						{"候选人面试进度实时短信同步与高潜人才一对一保温沟通", 6, PriorityHigh, ""},
					}},
					{"3.2 跨部门拉通校准（Calibration）", [3]struct{ title string; dur int; prio string; url string }{
						{"各业务线拟录用排序、职级定薪与备选递补名单（Waitlist）校准", 4, PriorityUrgent, ""},
						{"校招录用委员会终审签批与 Offer 意向书批量生成核对", 3, PriorityUrgent, ""},
						{"高优 SSP 候选人业务导师提前结对沟通部署", 3, PriorityHigh, ""},
					}},
				},
			},
			{
				mlsKey: "M4", mlsName: "M4 Offer 接受率达标、三方协议签署收口与入职保温启动", mlsTarget: 84,
				phaseName: "第四阶段：Offer 集中发放、逼单保温、三方签约与春招衔接",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"4.1 Offer 发放与三方协议签约", [3]struct{ title string; dur int; prio string; url string }{
						{"分批次正式发放录用 Offer 并开展一对一薪酬福利解读", 5, PriorityUrgent, ""},
						{"重点摇摆候选人企业开放日（Open Day）总部参访邀约", 5, PriorityHigh, ""},
						{"全国高校电子/纸质三方就业协议签署回收与违约动态补录", 8, PriorityUrgent, ""},
					}},
					{"4.2 签约后保温与项目复盘", [3]struct{ title string; dur int; prio string; url string }{
						{"已签约新同学提前实习通道开放与毕业论文课题对接", 5, PriorityMedium, ""},
						{"高校渠道投产比、各部门录用达成率与考官评价复盘报告", 4, PriorityMedium, ""},
						{"秋季未满编紧缺岗位转入春季补录计划衔接", 2, PriorityLow, ""},
					}},
				},
			},
		},
	),

	// 10. 国际行业峰会与千人展台搭建筹备
	buildStructuredBlueprint(
		"tpl_01j9x8m6m5n6p7q8r9s0",
		"expo-booth-production",
		"国际行业峰会与千人展台搭建筹备",
		"会展活动",
		"千人规模国际行业峰会暨大型双层特装展台筹备：涵盖展位选址、3D 结构审图与消防报馆、工厂木作预搭、进馆搭建彩排及现场商机转化。",
		cpm.CalendarCodeSprint6DayCN,
		false,
		[4]phaseSpec{
			{
				mlsKey: "M1", mlsName: "M1 展位主论坛议程定稿与特装展台结构审图获批", mlsTarget: 20,
				phaseName: "第一阶段：峰会策划、展台 3D 设计与主场消防报馆审批",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"1.1 峰会议程与重磅嘉宾邀约", [3]struct{ title string; dur int; prio string; url string }{
						{"峰会年度主题策划、核心岛型展位签约与预算立项", 4, PriorityUrgent, ""},
						{"国内外院士/行业领袖主论坛演讲嘉宾确认与涉外签证协办", 6, PriorityHigh, ""},
						{"展区四大产品互动岛演示剧本与客户参观动线设计", 4, PriorityHigh, ""},
					}},
					{"1.2 特装展台设计与主场强制报馆", [3]struct{ title string; dur int; prio string; url string }{
						{"特装展台 3D 效果图、结构承重计算书与施工蓝图终审", 5, PriorityUrgent, ""},
						{"主场搭建商资质备案、二级配电箱大功率用电及光纤申请", 4, PriorityUrgent, ""},
						{"展馆消防阻燃材料报批与特装施工安全押金缴纳通过", 3, PriorityHigh, ""},
					}},
				},
			},
			{
				mlsKey: "M2", mlsName: "M2 工厂木作预搭建验收合格且观众邀约注册破千人", mlsTarget: 46,
				phaseName: "第二阶段：工厂制作预搭建、展品联调与定向VIP观众邀约",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"2.1 工厂主体结构预制与展具物料生产", [3]struct{ title string; dur int; prio string; url string }{
						{"搭建工厂木作烤漆、钢结构桁架制作与美工灯箱画面打样", 8, PriorityUrgent, ""},
						{"工厂 1:1 核心结构预搭建现场监理验收与瑕疵返修", 4, PriorityUrgent, ""},
						{"中英双语产品白皮书、定制伴手礼、胸卡及参展商手册印制", 6, PriorityMedium, ""},
					}},
					{"2.2 VIP 客户定向邀约与互动展项测试", [3]struct{ title string; dur int; prio string; url string }{
						{"重点 KA 客户与海外买家一对一专属邀请函寄送及行程确认", 8, PriorityHigh, ""},
						{"大会报名微站电子签到二维码闸机与潜客扫码留资系统联调", 5, PriorityHigh, ""},
						{"展台大屏交互沙盘与离线应急演示环境封包压测", 4, PriorityHigh, ""},
					}},
				},
			},
			{
				mlsKey: "M3", mlsName: "M3 展馆现场特装完工通电验收与全员驻展排班彩排", mlsTarget: 62,
				phaseName: "第三阶段：展馆进场施工搭建、设备调试与展前动员彩排",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"3.1 进场施工搭建与声光电联调", [3]struct{ title string; dur int; prio string; url string }{
						{"物流货车错峰进馆卸货、地台铺设与主体钢木结构吊装", 4, PriorityUrgent, ""},
						{"LED 屏幕拼接点亮、同声传译耳机信道与展品上电联调", 4, PriorityUrgent, ""},
						{"主场监理安全巡检签字通电与展台保洁绿植精装收尾", 2, PriorityHigh, ""},
					}},
					{"3.2 驻展团队话术培训与主论坛彩排", [3]struct{ title string; dur int; prio string; url string }{
						{"销售与售前驻展人员分时段轮岗排班与标准讲解话术通关", 3, PriorityHigh, ""},
						{"主论坛演讲嘉宾 PPT 终版核对、控台翻页与圆桌对话走台", 3, PriorityUrgent, ""},
						{"突发断网/人流拥堵/VIP 贵宾接待绿色通道演练", 2, PriorityMedium, ""},
					}},
				},
			},
			{
				mlsKey: "M4", mlsName: "M4 三天峰会圆满收官、安全撤展与高意向线索 48h 分配", mlsTarget: 76,
				phaseName: "第四阶段：开展现场运营、安全撤展与商机线索跟进转化",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"4.1 开展期间现场执行与媒体专访", [3]struct{ title string; dur int; prio string; url string }{
						{"主论坛千人峰会签到控场、媒体群访与闭门高管晚宴执行", 4, PriorityUrgent, ""},
						{"展台整点路演互动抽奖与销售顾问扫码分级录入商机线索", 4, PriorityHigh, ""},
						{"闭馆后精密展机打包回运、无损安全撤展与施工押金退还", 3, PriorityHigh, ""},
					}},
					{"4.2 商机线索清洗分发与结案复盘", [3]struct{ title string; dur int; prio string; url string }{
						{"全部参会名片与扫码线索 A/B/C 分级清洗并在 48h 内导入 CRM", 3, PriorityUrgent, ""},
						{"高意向客户首轮SDR电话回访与定制方案拜访预约", 5, PriorityHigh, ""},
						{"展会获客成本（CPL）、媒体声量与搭建供应商考评复盘", 3, PriorityMedium, ""},
					}},
				},
			},
		},
	),

	// 11. 旗舰开源项目 v1.0 社区红队验收与双平台发布
	buildStructuredBlueprint(
		"tpl_01j9x8m6t1v2w3x4y5z6",
		"oss-major-release",
		"旗舰开源项目 v1.0 社区红队验收与双平台发布",
		"开源生态",
		"旗舰 Open-Core 开源产品 v1.0 正式版发布：覆盖架构冻结、多轮安全与性能红队验收、许可证合规扫描、高清实拍文档及 GitHub/Gitee 双平台同步首发。",
		cpm.CalendarCodeStandard5Day,
		false,
		[4]phaseSpec{
			{
				mlsKey: "M1", mlsName: "M1 v1.0 架构红线与 Apache-2.0 (No-SaaS) 许可证合规冻结", mlsTarget: 16,
				phaseName: "第一阶段：架构边界冻结与第三方依赖许可证清查",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"1.1 开源核心边界与 RFC 定稿", [3]struct{ title string; dur int; prio string; url string }{
						{"Open-Core 开源版与商业版扩展接缝（Seam）代码边界冻结", 4, PriorityUrgent, ""},
						{"可验证工程架构红线（单二进制体积/冷启动/P99延迟）门禁脚本就绪", 4, PriorityUrgent, ""},
						{"公开 API 契约、CLI 参数与配置环境变量向后兼容承诺审定", 3, PriorityHigh, ""},
					}},
					{"1.2 许可证合规与供应链安全扫描", [3]struct{ title string; dur int; prio string; url string }{
						{"Apache-2.0 with No-SaaS 许可证全文、NOTICE 与文件头统一注入", 3, PriorityHigh, ""},
						{"全量前后端依赖树许可证白名单扫描（严格清零 GPL/AGPL 传染源）", 3, PriorityUrgent, ""},
						{"源码历史敏感凭证、内网 IP 与测试私钥零残留深度扫描", 3, PriorityUrgent, ""},
					}},
				},
			},
			{
				mlsKey: "M2", mlsName: "M2 核心特性闭环与可复现 POC 基准压测全面达标", mlsTarget: 42,
				phaseName: "第二阶段：核心代码收口、跨平台编译与可复现基准压测",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"2.1 核心模块收口与零 CGO 构建", [3]struct{ title string; dur int; prio string; url string }{
						{"核心引擎高覆盖率单元测试与 go test -race 并发竞态清零", 6, PriorityUrgent, ""},
						{"Linux/macOS/Windows amd64 & arm64 纯静态零 CGO 交叉编译流水线", 5, PriorityHigh, ""},
						{"极简 Docker 镜像（<= 25MB）一键开箱演示数据（--demo）打磨", 4, PriorityHigh, ""},
					}},
					{"2.2 真实硬件基准压测与报告固化", [3]struct{ title string; dur int; prio string; url string }{
						{"大规模合成数据集压测脚本编写并实测输出 P50/P95/P99 延迟", 5, PriorityUrgent, ""},
						{"单二进制体积、冷启动毫秒数与常驻内存 RSS 自动化断言核验", 4, PriorityHigh, ""},
						{"可一键复现的公开 Benchmark 性能对比报告整理入仓", 3, PriorityMedium, ""},
					}},
				},
			},
			{
				mlsKey: "M3", mlsName: "M3 多视角红队对抗审计清零与浏览器 E2E 实拍截图归档", mlsTarget: 60,
				phaseName: "第三阶段：安全/体验红队对抗验收与中英双语文档官网制作",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"3.1 五路红队对抗评审与端到端走查", [3]struct{ title string; dur int; prio string; url string }{
						{"安全红队针对 SSRF、越权、注入与越界输入的渗透对抗测试", 5, PriorityUrgent, ""},
						{"真实浏览器全流程 E2E 交互走查与控制台零报错核验", 5, PriorityUrgent, ""},
						{"红队发现问题 100% 闭环修复并通过二次独立复测", 4, PriorityUrgent, ""},
					}},
					{"3.2 高清实拍截图、双语 README 与 Pages 官网", [3]struct{ title string; dur int; prio string; url string }{
						{"2x 高分屏真实业务数据多视图高清截图采集与动图录制", 4, PriorityHigh, ""},
						{"中英双语 README、架构图、贡献者指南（CONTRIBUTING）与安全策略编写", 4, PriorityHigh, ""},
						{"独立响应式静态产品落地页（Pages）开发与交互体验打磨", 4, PriorityMedium, ""},
					}},
				},
			},
			{
				mlsKey: "M4", mlsName: "M4 GitHub & Gitee 双平台 v1.0.0 正式发版与社区冷启动", mlsTarget: 74,
				phaseName: "第四阶段：双平台洁净建仓、Release 发布与技术社区互动",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"4.1 双平台同步推送与 Release 制品签发", [3]struct{ title string; dur int; prio string; url string }{
						{"GitHub 与 Gitee 双远端仓库初始化、Topics 标签与仓库简介配置", 2, PriorityHigh, ""},
						{"v1.0.0 Git Tag 签名推送与全平台预编译压缩包 + SHA256 校验和上传", 3, PriorityUrgent, ""},
						{"GitHub Actions CI 状态徽章与 Pages 在线产品主页正式点亮", 2, PriorityHigh, ""},
					}},
					{"4.2 技术社区首发文章与早期用户运营", [3]struct{ title string; dur int; prio string; url string }{
						{"深度架构揭秘长文与 Show HN / 开源中国 / 掘金技术社区发布", 3, PriorityHigh, ""},
						{"Good First Issue 新手友好任务池创建与社区讨论区初始化", 3, PriorityMedium, ""},
						{"发版首周社区 Issue 24 小时快速响应与 v1.0.1 补丁迭代收集", 4, PriorityHigh, ""},
					}},
				},
			},
		},
	),

	// 12. 并购交易财务法务尽职调查报告交付
	buildStructuredBlueprint(
		"tpl_01j9x8m6a7b8c9d0e1f2",
		"consulting-due-diligence",
		"并购交易财务法务尽职调查报告交付",
		"专业咨询",
		"投资并购（M&A）买方财务、法务、商业与技术联合尽职调查（FDD/LDD/CDD/TDD）：覆盖虚拟数据室建库、高管与客户访谈、底稿交叉核验及红旗报告签发。",
		cpm.CalendarCodeCNStatutory,
		false,
		[4]phaseSpec{
			{
				mlsKey: "M1", mlsName: "M1 NDA 签署、VDR 虚拟数据室上线与首批核心资料入库", mlsTarget: 14,
				phaseName: "第一阶段：交易保密授权、尽调范围界定与 VDR 数据室建库",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"1.1 尽调立项与保密利益冲突审查", [3]struct{ title string; dur int; prio string; url string }{
						{"多方利益冲突独立性核查与交易严格保密协议（NDA）签署", 2, PriorityUrgent, ""},
						{"买方投资委员会关注焦点对齐与财务/法务/技术联合尽调大纲确定", 3, PriorityUrgent, ""},
						{"尽调请求资料清单（IRL）定制下发标的公司接口人", 2, PriorityHigh, ""},
					}},
					{"1.2 VDR 虚拟数据室权限配置与首轮审阅", [3]struct{ title string; dur int; prio string; url string }{
						{"VDR 虚拟数据室水印防泄漏权限开通与四维目录结构搭建", 2, PriorityHigh, ""},
						{"标的公司历史工商沿革、近三年审计报告及核心合同首批上传完整性清点", 4, PriorityHigh, ""},
						{"首轮桌面案头审阅疑点汇总与现场高管访谈提纲定稿", 3, PriorityHigh, ""},
					}},
				},
			},
			{
				mlsKey: "M2", mlsName: "M2 管理层现场访谈、银行流水函证与上下游抽样核验完成", mlsTarget: 38,
				phaseName: "第二阶段：驻场深度访谈、穿透式财务核查与商业客户访谈",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"2.1 财务质量（QoE）与净营运资金穿透核查", [3]struct{ title string; dur int; prio string; url string }{
						{"收入确认口径真实性穿行测试、大额银行流水双向核对与函证寄发", 8, PriorityUrgent, ""},
						{"经调整 EBITDA 盈利质量（QoE）非经常性损益剔除测算", 6, PriorityUrgent, ""},
						{"净负债（Net Debt）、账龄坏账计提与关联方资金往来核查", 6, PriorityHigh, ""},
					}},
					{"2.2 法务合规、技术知识产权与商业客户抽访", [3]struct{ title string; dur int; prio string; url string }{
						{"历史股权代持、对赌回购条款、未决诉讼仲裁及行政处罚检索", 6, PriorityUrgent, ""},
						{"核心软件著作权/专利权属清晰度、开源许可证传染与架构可维护性评估", 6, PriorityHigh, ""},
						{"前十大客户与核心供应商独立抽样访谈（续约意愿与账期核实）", 6, PriorityHigh, ""},
					}},
				},
			},
			{
				mlsKey: "M3", mlsName: "M3 财务法务技术三方交叉对账完成并向投委会汇报红旗报告", mlsTarget: 54,
				phaseName: "第三阶段：跨团队发现交叉印证与重大风险红旗报告（Red Flag）",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"3.1 跨专业底稿交叉对账与量化测算", [3]struct{ title string; dur int; prio string; url string }{
						{"财务订单收入、业务系统日志与法务销售合同三流合一交叉验证", 5, PriorityUrgent, ""},
						{"税务历史欠缴补税敞口、社保公积金合规缺口及或有负债量化测算", 5, PriorityUrgent, ""},
						{"管理层盈利预测模型（Financial Model）关键假设敏感性压力测试", 4, PriorityHigh, ""},
					}},
					{"3.2 Red Flag 红旗摘要编制与投委会中期汇报", [3]struct{ title string; dur int; prio string; url string }{
						{"致命交易障碍（Deal Breaker）与估值调整项分级红旗摘要起草", 4, PriorityUrgent, ""},
						{"合伙人三级质量复核（QRM）与标的公司管理层事实口径核对确认", 3, PriorityHigh, ""},
						{"买方投资决策委员会（IC）尽调中期红旗专题汇报及追补问题锁定", 2, PriorityUrgent, ""},
					}},
				},
			},
			{
				mlsKey: "M4", mlsName: "M4 终版全套尽调报告正式签发并落地 SPA 交割先决保护条款", mlsTarget: 70,
				phaseName: "第四阶段：终版尽调报告签发、SPA 协议条款联动与底稿封存",
				groups: [2]struct {
					name  string
					tasks [3]struct{ title string; dur int; prio string; url string }
				}{
					{"4.1 SPA 股权收购协议保护机制转化", [3]struct{ title string; dur int; prio string; url string }{
						{"估值价格扣减项与营运资金交割基准值（Peg）谈判底线测算支持", 4, PriorityUrgent, ""},
						{"将尽调风险转化为 SPA 交割先决条件（CP）、陈述保证及专项赔偿条款", 5, PriorityUrgent, ""},
						{"过渡期核心团队竞业限制留任方案与并购后百日整合（PMI）建议书", 4, PriorityHigh, ""},
					}},
					{"4.2 终版报告签章交付与加密归档", [3]struct{ title string; dur int; prio string; url string }{
						{"财务/法务/商业/技术四册终版尽职调查报告交叉索引定稿", 4, PriorityUrgent, ""},
						{"事务所风控内核签章并向买方正式交付加密终版报告", 2, PriorityUrgent, ""},
						{"全套尽调工作底稿、访谈纪要与 VDR 快照离线加密封存归档", 2, PriorityMedium, ""},
					}},
				},
			},
		},
	),
}

// ListBuiltinTemplates returns summary metadata for the 12 built-in industry templates, optionally filtered by category.
func ListBuiltinTemplates(category string) []TemplateSummary {
	out := make([]TemplateSummary, 0, len(builtinTemplates))
	for _, tb := range builtinTemplates {
		if category != "" && tb.Category != category {
			continue
		}
		out = append(out, tb.Summary())
	}
	return out
}

// GetBuiltinTemplate looks up a built-in template by either its `tpl_...` ID or its `slug`.
func GetBuiltinTemplate(idOrSlug string) (*TemplateBlueprint, bool) {
	for i := range builtinTemplates {
		if builtinTemplates[i].ID == idOrSlug || builtinTemplates[i].Slug == idOrSlug {
			cp := builtinTemplates[i]
			return &cp, true
		}
	}
	return nil, false
}
