// Package notify implements in-app notifications, SSE live push, periodic due/overdue/milestone
// reminders, SMTP email delivery, IM group bots (Feishu/DingTalk/WeCom), and signed outbound
// webhooks with exponential-backoff retries (D09 §4.1 & §4.13).
package notify

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// Notification categories matching phg_notifications.category CHECK constraint.
const (
	CategoryMention  = "mention"
	CategoryAssign   = "assign"
	CategoryWatch    = "watch"
	CategoryReminder = "reminder"
	CategoryApproval = "approval"
	CategorySystem   = "system"
)

// Integration kinds matching phg_integrations.kind CHECK constraint.
const (
	KindWebhook  = "webhook"
	KindFeishu   = "feishu"
	KindDingTalk = "dingtalk"
	KindWeCom    = "wecom"
)

// Delivery statuses matching phg_webhook_deliveries.status CHECK constraint.
const (
	DeliveryPending = "pending"
	DeliverySuccess = "success"
	DeliveryFailed  = "failed"
)

// Private event type constants for cross-module and synthetic notification events so this package
// compiles cleanly even when sibling modules are absent.
const (
	EventAll = "*"

	EventTaskAssigned = "task.assigned"

	EventAttachmentAdded   = "attachment.added"
	EventAttachmentDeleted = "attachment.deleted"
	EventTaskWatcherAdded  = "task.watcher_added"

	EventChecklistItemAssigned  = "checklist.item_assigned"
	EventTaskRecurrenceCreated  = "task.recurrence_generated"
	EventTimesheetSubmitted     = "timesheet.submitted"
	EventTimesheetApproved      = "timesheet.approved"
	EventTimesheetRejected      = "timesheet.rejected"
	EventSprintStarted          = "sprint.started"
	EventSprintClosed           = "sprint.closed"
	EventRaidCreated            = "raid.created"
	EventRaidUpdated            = "raid.updated"
	EventApprovalRequested      = "approval.requested"
	EventApprovalDecided        = "approval.decided"
	EventCrossdepDelayed        = "crossdep.delayed"
	EventProjectMemberAdded     = "project.member_added"
	EventProjectMemberRemoved   = "project.member_removed"
	EventProjectVisibilityChg   = "project.visibility_changed"
	EventReminderTaskDueSoon    = "reminder.task_due_soon"
	EventReminderTaskOverdue    = "reminder.task_overdue"
	EventReminderMilestoneAlert = "reminder.milestone_alert"
	EventSystemPing             = "system.ping"

	// dndPrefSentinelKey stores the user's global DND window even when no per-event overrides exist.
	dndPrefSentinelKey = "__dnd__"
)

// CoalesceWindowMs is the 5-minute deduplication window for unread in-app notifications (D09 §4.1).
const CoalesceWindowMs int64 = 5 * 60 * 1000

// MaxDeliveryAttempts caps outbound webhook delivery attempts (1 initial + 5 retries = 6 attempts max).
const MaxDeliveryAttempts = 6

// RetryBackoffSchedule defines the exponential backoff delays after failed attempts (1m, 5m, 15m, 60m, 4h, 12h).
var RetryBackoffSchedule = []time.Duration{
	1 * time.Minute,
	5 * time.Minute,
	15 * time.Minute,
	60 * time.Minute,
	4 * time.Hour,
	12 * time.Hour,
}

// ProjectAuthorizer optionally delegates project RBAC to auth.Service (respecting project-level permissions).
type ProjectAuthorizer interface {
	AuthorizeProjectAccess(ctx context.Context, rc reqctx.RequestContext, projectID, requiredScope string) (workspaceID string, role string, err error)
}

// Config configures the notify Service.
type Config struct {
	DB               *db.DBBundle
	Auth             ProjectAuthorizer
	Quota            ext.QuotaPolicyGuard
	Audit            ext.AuditLogger
	MasterKey        []byte
	PublicBaseURL    string
	SMTP             SMTPConfig
	HTTPClient       *http.Client // Defaults to safenet.NewSafeHTTPClient; injectable for tests.
	AllowHTTPForTest bool         // Strictly false in production; lets unit tests target httptest servers.
	SendMailFunc     func(to, subject, body string) error
	NowFunc          func() int64
	Location         *time.Location // Defaults to Asia/Shanghai for DND & reminder day boundaries.
}

// SMTPConfig controls optional outbound SMTP email notifications via stdlib net/smtp.
type SMTPConfig struct {
	Host string
	Port int
	User string
	Pass string
	From string
}

// Enabled reports whether SMTP delivery is configured.
func (c SMTPConfig) Enabled() bool {
	return strings.TrimSpace(c.Host) != ""
}

// Notification represents one row in phg_notifications.
type Notification struct {
	ID          string `json:"id"`
	TenantID    string `json:"tenantId"`
	WorkspaceID string `json:"workspaceId,omitempty"`
	ProjectID   string `json:"projectId,omitempty"`
	UserID      string `json:"userId"`
	Category    string `json:"category"`
	EventType   string `json:"eventType"`
	Title       string `json:"title"`
	Body        string `json:"body"`
	LinkURL     string `json:"linkUrl"`
	DedupKey    string `json:"dedupKey,omitempty"`
	IsRead      bool   `json:"isRead"`
	ReadAtMs    int64  `json:"readAtMs"`
	CreatedAtMs int64  `json:"createdAtMs"`
}

// NotificationListResult is returned by GET /api/v1/notifications.
type NotificationListResult struct {
	Notifications []Notification `json:"notifications"`
	UnreadCount   int            `json:"unreadCount"`
}

// NotificationPrefRule describes a user's channel preferences for a single event type.
type NotificationPrefRule struct {
	EventType string `json:"eventType"`
	Label     string `json:"label"`
	Category  string `json:"category"`
	InApp     bool   `json:"inApp"`
	Email     bool   `json:"email"`
}

// NotificationPrefsDTO is returned by GET/PUT /api/v1/notification-prefs.
type NotificationPrefsDTO struct {
	SMTPEnabled bool                   `json:"smtpEnabled"`
	DNDStartMin int                    `json:"dndStartMin"`
	DNDEndMin   int                    `json:"dndEndMin"`
	Rules       []NotificationPrefRule `json:"rules"`
}

// UpdateNotificationPrefsCmd updates per-user notification toggles and quiet-hours window.
type UpdateNotificationPrefsCmd struct {
	DNDStartMin *int `json:"dndStartMin"`
	DNDEndMin   *int `json:"dndEndMin"`
	Rules       []struct {
		EventType string `json:"eventType"`
		InApp     bool   `json:"inApp"`
		Email     bool   `json:"email"`
	} `json:"rules"`
}

// Integration is the sanitized DTO for phg_integrations (never returns secret plaintext or ciphertext).
type Integration struct {
	ID          string   `json:"id"`
	TenantID    string   `json:"tenantId"`
	WorkspaceID string   `json:"workspaceId"`
	ProjectID   string   `json:"projectId"`
	Kind        string   `json:"kind"`
	Name        string   `json:"name"`
	TargetURL   string   `json:"targetUrl"`
	HasSecret   bool     `json:"hasSecret"`
	Events      []string `json:"events"`
	Enabled     bool     `json:"enabled"`
	CreatedBy   string   `json:"createdBy"`
	CreatedAtMs int64    `json:"createdAtMs"`
	UpdatedAtMs int64    `json:"updatedAtMs"`
}

// CreateIntegrationCmd creates a workspace-wide or project-scoped webhook/bot integration.
type CreateIntegrationCmd struct {
	ProjectID string   `json:"projectId"`
	Kind      string   `json:"kind"`
	Name      string   `json:"name"`
	TargetURL string   `json:"targetUrl"`
	Secret    string   `json:"secret"`
	Events    []string `json:"events"`
	Enabled   *bool    `json:"enabled"`
}

// UpdateIntegrationCmd patches an existing integration. Nil pointers leave fields unchanged.
type UpdateIntegrationCmd struct {
	Name      *string   `json:"name"`
	TargetURL *string   `json:"targetUrl"`
	Secret    *string   `json:"secret"` // nil = keep existing; "" = clear; non-empty = replace
	Events    *[]string `json:"events"`
	Enabled   *bool     `json:"enabled"`
}

// WebhookDelivery represents one row in phg_webhook_deliveries.
type WebhookDelivery struct {
	ID              string `json:"id"`
	TenantID        string `json:"tenantId"`
	IntegrationID   string `json:"integrationId"`
	EventType       string `json:"eventType"`
	PayloadJSON     string `json:"payloadJson"`
	Status          string `json:"status"`
	AttemptCount    int    `json:"attemptCount"`
	NextRetryAtMs   int64  `json:"nextRetryAtMs"`
	HTTPStatus      int    `json:"httpStatus"`
	ResponseSnippet string `json:"responseSnippet"`
	LastError       string `json:"lastError"`
	CreatedAtMs     int64  `json:"createdAtMs"`
	UpdatedAtMs     int64  `json:"updatedAtMs"`
}

// EventCatalogItem describes one subscribable domain event for webhook & preference UIs.
type EventCatalogItem struct {
	Type     string `json:"type"`
	Label    string `json:"label"`
	Category string `json:"category"`
}

// CreateNotificationInput describes a single notification to persist and optionally push.
type CreateNotificationInput struct {
	TenantID         string
	WorkspaceID      string
	ProjectID        string
	UserID           string
	Category         string
	EventType        string
	Title            string
	Body             string
	LinkURL          string
	DedupKey         string
	DeduplicateDaily bool // When true, suppresses duplicate dedup_key regardless of read state or 5m window.
}

// ReminderScanStats summarizes one reminder scanner execution pass.
type ReminderScanStats struct {
	ProjectsScanned int
	DueSoonSent     int
	OverdueSent     int
	MilestoneSent   int
}

// MentionMatch represents one parsed @[显示名](user:id) mention token from comment text.
type MentionMatch struct {
	DisplayName string
	UserID      string
}

var commentMentionRegex = regexp.MustCompile(`@\[([^\]]+)\]\(user:([a-zA-Z0-9_-]+)\)`)

// ParseCommentMentions extracts de-duplicated user mentions from markdown comment text.
func ParseCommentMentions(text string) []MentionMatch {
	raw := commentMentionRegex.FindAllStringSubmatch(text, -1)
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]MentionMatch, 0, len(raw))
	for _, m := range raw {
		if len(m) < 3 {
			continue
		}
		uid := strings.TrimSpace(m[2])
		if uid == "" {
			continue
		}
		if _, dup := seen[uid]; dup {
			continue
		}
		seen[uid] = struct{}{}
		out = append(out, MentionMatch{
			DisplayName: strings.TrimSpace(m[1]),
			UserID:      uid,
		})
	}
	return out
}

// IsInDND reports whether minute-of-day nowMin (0..1439) falls inside [startMin, endMin),
// handling midnight wraparound (e.g., 22:00..08:00 -> startMin=1320, endMin=480).
func IsInDND(nowMin, startMin, endMin int) bool {
	if startMin < 0 || endMin < 0 || startMin > 1439 || endMin > 1439 {
		return false
	}
	if startMin == endMin {
		return false
	}
	if nowMin < 0 {
		nowMin = 0
	}
	nowMin = nowMin % 1440
	if startMin < endMin {
		return nowMin >= startMin && nowMin < endMin
	}
	// Midnight wraparound: active from startMin..1439 OR 0..endMin-1.
	return nowMin >= startMin || nowMin < endMin
}

// defaultPrefCatalog lists the user-configurable notification event types in stable display order.
var defaultPrefCatalog = []EventCatalogItem{
	{Type: EventTaskAssigned, Label: "被指派负责任务或成为协作者", Category: CategoryAssign},
	{Type: events.CommentCreated, Label: "评论中 @提及我或关注任务有新评论", Category: CategoryMention},
	{Type: events.TaskStatusChanged, Label: "关注的任务状态变更 / 前置任务完成可开工", Category: CategoryWatch},
	{Type: EventReminderTaskDueSoon, Label: "任务即将到期提醒（提前 1 个工作日）", Category: CategoryReminder},
	{Type: EventReminderTaskOverdue, Label: "任务逾期每日提醒", Category: CategoryReminder},
	{Type: EventReminderMilestoneAlert, Label: "里程碑临近或延期预警", Category: CategoryReminder},
	{Type: EventApprovalRequested, Label: "新的审批待办请求", Category: CategoryApproval},
	{Type: EventApprovalDecided, Label: "我发起的审批结果通知", Category: CategoryApproval},
	{Type: EventTimesheetRejected, Label: "工时审核被驳回", Category: CategoryApproval},
	{Type: EventTimesheetSubmitted, Label: "成员提交工时待审核", Category: CategoryApproval},
	{Type: EventTimesheetApproved, Label: "工时审核通过", Category: CategorySystem},
	{Type: EventSprintStarted, Label: "迭代开始通知", Category: CategorySystem},
	{Type: EventSprintClosed, Label: "迭代结束通知", Category: CategorySystem},
	{Type: EventCrossdepDelayed, Label: "跨项目前置依赖延误预警", Category: CategoryReminder},
	{Type: EventChecklistItemAssigned, Label: "检查清单项被指派给我", Category: CategoryAssign},
	{Type: EventRaidCreated, Label: "风险与问题（RAID）指派与更新", Category: CategorySystem},
	{Type: EventProjectMemberAdded, Label: "被加入新项目", Category: CategorySystem},
}

// fullEventCatalog lists every event type exposed by GET /api/v1/events/catalog.
var fullEventCatalog = []EventCatalogItem{
	{Type: EventAll, Label: "全部事件（通配符）", Category: "通用"},

	{Type: events.TaskCreated, Label: "任务创建", Category: "任务"},
	{Type: events.TaskUpdated, Label: "任务更新", Category: "任务"},
	{Type: events.TaskStatusChanged, Label: "任务状态变更", Category: "任务"},
	{Type: EventTaskAssigned, Label: "任务指派 / 协作者变更", Category: "任务"},
	{Type: events.TaskMoved, Label: "任务移动 / 层级调整", Category: "任务"},
	{Type: events.TaskRescheduled, Label: "任务排期调整", Category: "任务"},
	{Type: events.TaskDeleted, Label: "任务删除", Category: "任务"},

	{Type: events.CommentCreated, Label: "新增评论（含 @提及）", Category: "协作"},
	{Type: EventAttachmentAdded, Label: "上传附件", Category: "协作"},
	{Type: EventAttachmentDeleted, Label: "删除附件", Category: "协作"},
	{Type: EventTaskWatcherAdded, Label: "添加任务关注人", Category: "协作"},
	{Type: EventChecklistItemAssigned, Label: "检查清单项指派", Category: "协作"},
	{Type: EventTaskRecurrenceCreated, Label: "重复任务自动生成", Category: "协作"},

	{Type: events.DependencyLinked, Label: "建立任务依赖", Category: "依赖与里程碑"},
	{Type: events.DependencyUpdated, Label: "更新任务依赖", Category: "依赖与里程碑"},
	{Type: events.DependencyUnlinked, Label: "解除任务依赖", Category: "依赖与里程碑"},
	{Type: events.MilestoneCreated, Label: "创建里程碑", Category: "依赖与里程碑"},
	{Type: events.MilestoneUpdated, Label: "更新里程碑", Category: "依赖与里程碑"},
	{Type: events.MilestoneSignedOff, Label: "里程碑达成验收", Category: "依赖与里程碑"},
	{Type: events.MilestoneDeleted, Label: "删除里程碑", Category: "依赖与里程碑"},

	{Type: events.ProjectCreated, Label: "创建项目", Category: "项目与成员"},
	{Type: events.ProjectUpdated, Label: "更新项目信息", Category: "项目与成员"},
	{Type: events.ProjectStatusChanged, Label: "项目状态变更", Category: "项目与成员"},
	{Type: events.ProjectDeleted, Label: "删除项目", Category: "项目与成员"},
	{Type: events.ProjectMoved, Label: "项目迁移空间", Category: "项目与成员"},
	{Type: events.ProjectDuplicated, Label: "复制项目", Category: "项目与成员"},
	{Type: events.ProjectImported, Label: "批量导入项目", Category: "项目与成员"},
	{Type: EventProjectMemberAdded, Label: "项目成员加入", Category: "项目与成员"},
	{Type: EventProjectMemberRemoved, Label: "项目成员移除", Category: "项目与成员"},
	{Type: EventProjectVisibilityChg, Label: "项目可见性变更", Category: "项目与成员"},
	{Type: events.BaselineCaptured, Label: "捕获计划基线", Category: "项目与成员"},
	{Type: events.BaselineDeleted, Label: "删除计划基线", Category: "项目与成员"},

	{Type: EventSprintStarted, Label: "迭代开始", Category: "敏捷与工时"},
	{Type: EventSprintClosed, Label: "迭代结束", Category: "敏捷与工时"},
	{Type: EventTimesheetSubmitted, Label: "工时提交审核", Category: "敏捷与工时"},
	{Type: EventTimesheetApproved, Label: "工时审核通过", Category: "敏捷与工时"},
	{Type: EventTimesheetRejected, Label: "工时审核驳回", Category: "敏捷与工时"},

	{Type: EventRaidCreated, Label: "新增风险/问题（RAID）", Category: "治理与组合"},
	{Type: EventRaidUpdated, Label: "更新风险/问题（RAID）", Category: "治理与组合"},
	{Type: EventApprovalRequested, Label: "发起审批请求", Category: "治理与组合"},
	{Type: EventApprovalDecided, Label: "审批处理完成", Category: "治理与组合"},
	{Type: EventCrossdepDelayed, Label: "跨项目前置依赖延误", Category: "治理与组合"},
	{Type: events.AIProposalApplied, Label: "AI 排期提案应用", Category: "治理与组合"},

	{Type: EventReminderTaskDueSoon, Label: "任务即将到期提醒", Category: "定时提醒"},
	{Type: EventReminderTaskOverdue, Label: "任务逾期提醒", Category: "定时提醒"},
	{Type: EventReminderMilestoneAlert, Label: "里程碑预警提醒", Category: "定时提醒"},
}

// EventCatalog returns a copy of all subscribable event catalog items.
func EventCatalog() []EventCatalogItem {
	out := make([]EventCatalogItem, len(fullEventCatalog))
	copy(out, fullEventCatalog)
	return out
}

func eventLabel(eventType string) string {
	for _, it := range fullEventCatalog {
		if it.Type == eventType {
			return it.Label
		}
	}
	if eventType == EventSystemPing {
		return "连接测试推送"
	}
	return eventType
}

// Local sortable 100-bit Crockford-Base32 ID generator for notify entities (ntf, int, dlv).
// We avoid platform/id.New because its prefix set is frozen to the 14 core entities.
const crockfordLower = "0123456789abcdefghjkmnpqrstvwxyz"

type localIDGen struct {
	mu     sync.Mutex
	lastMs uint64
	rand52 uint64
}

func (g *localIDGen) newID(prefix string, nowMs int64) string {
	ts := uint64(nowMs)
	if nowMs <= 0 {
		ts = uint64(time.Now().UTC().UnixMilli())
	}
	g.mu.Lock()
	if ts > g.lastMs {
		var buf [8]byte
		_, _ = rand.Read(buf[:])
		g.rand52 = binary.BigEndian.Uint64(buf[:]) & ((1 << 51) - 1)
		g.lastMs = ts
	} else {
		g.rand52 = (g.rand52 + 1) & ((1 << 52) - 1)
		ts = g.lastMs
	}
	ts48 := ts & ((1 << 48) - 1)
	r52 := g.rand52
	g.mu.Unlock()

	var out [24]byte
	copy(out[0:3], prefix)
	out[3] = '_'
	for i := 0; i < 9; i++ {
		shift := uint(43 - i*5)
		out[4+i] = crockfordLower[(ts48>>shift)&0x1F]
	}
	crossIdx := ((ts48 & 0x07) << 2) | ((r52 >> 50) & 0x03)
	out[13] = crockfordLower[crossIdx&0x1F]
	for i := 0; i < 10; i++ {
		shift := uint(45 - i*5)
		out[14+i] = crockfordLower[(r52>>shift)&0x1F]
	}
	return string(out[:])
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}
