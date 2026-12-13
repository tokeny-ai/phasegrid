package collab

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

const (
	TransientMagicByte  = 0x50
	TransientFrameBytes = 48
	MaxCommandBytes     = 4096
)

type PeerMeta struct {
	U           uint16 `json:"u"`
	ActorID     string `json:"actorId"`
	DisplayName string `json:"displayName"`
	CanWrite    bool   `json:"canWrite"`
}

type roomWelcomeFrame struct {
	T            string     `json:"t"`
	ProjectID    string     `json:"projectId"`
	SelfPeerSlot uint16     `json:"selfPeerSlot"`
	CanWrite     bool       `json:"canWrite"`
	MyRole       string     `json:"myRole,omitempty"`
	CurrentRev   int64      `json:"currentRev"`
	PersistedRev int64      `json:"persistedRev"`
	SyncMode     string     `json:"syncMode"`
	UndoDepth    int        `json:"undoDepth"`
	RedoDepth    int        `json:"redoDepth"`
	Peers        []PeerMeta `json:"peers"`
}

type sessionPermUpdatedFrame struct {
	T               string `json:"t"`
	ProjectID       string `json:"projectId,omitempty"`
	CanWrite        bool   `json:"canWrite"`
	MyRole          string `json:"myRole,omitempty"`
	ProjectWritable *bool  `json:"projectWritable,omitempty"`
	ProjectStatus   string `json:"projectStatus,omitempty"`
}

// TaskUpdateUndoPatch holds scalar task fields to restore via UpdateTask on Undo/Redo.
// Nil outer pointers mean untouched; for double pointers (**string, **int), a non-nil outer
// pointer pointing to nil explicitly clears the DB column to NULL.
type TaskUpdateUndoPatch struct {
	Title               *string
	Description         *string
	InternalNote        *string
	BlockedReason       *string
	Priority            *string
	AssigneeID          **string
	MilestoneID         **string
	AllocationPct       *int
	DurationHalfDays    *int
	ConstraintStartSlot *int
	ProgressPct         *int
	ItemType            *string
	ActualStartSlot     **int
	ActualEndSlot       **int
	PlannedHoursTenths  **int
	PrevStatus          string
}

// TaskCreateSnapshot holds creation fields to recreate a deleted task on Undo/Redo.
type TaskCreateSnapshot struct {
	OrigTaskID          string
	ParentTaskID        *string
	MilestoneID         *string
	AfterTaskID         string
	BeforeTaskID        string
	Title               string
	Description         string
	InternalNote        string
	Status              string
	Priority            string
	AssigneeID          *string
	AllocationPct       int
	DurationHalfDays    int
	ConstraintStartSlot int
	ProgressPct         int
	ItemType            string
	ActualStartSlot     *int
	ActualEndSlot       *int
	PlannedHoursTenths  *int
}

// ExternalUndoStep describes an authoritative REST or AI mutation recorded onto a user's unified undo stack.
type ExternalUndoStep struct {
	Kind         string
	TaskID       string
	EntityIDs    []string
	AppliedAtRev int64
	CauseOp      string
	SkipNotify   bool

	// "reschedule"
	PrevConstraint int
	PrevDuration   int

	// "status" / kanban "move"
	PrevStatus        string
	PrevProgress      int
	PrevBlockedReason string
	PrevActualStart   *int
	PrevActualEnd     *int

	// "move"
	MoveMode     string // "wbs" | "kanban"
	PrevParentID string
	PrevAfterID  string
	PrevBeforeID string

	// "dep_link" / "dep_unlink" / "dep_update"
	DepID       string
	PredTaskID  string
	SuccTaskID  string
	DepType     cpm.DepType
	LagHalfDays int

	// "task.update"
	UpdatePatch *TaskUpdateUndoPatch

	// "task.delete" / "task.create"
	TaskSnapshot *TaskCreateSnapshot

	// "compound"
	SubSteps []ExternalUndoStep
}

type inverseStep struct {
	kind              string // "reschedule" | "status" | "move" | "dep_link" | "dep_unlink" | "dep_update" | "task.update" | "task.delete" | "task.create" | "compound"
	taskID            string
	entityIDs         []string
	appliedAtRev      int64
	prevConstraint    int
	prevDuration      int
	prevStatus        string
	prevProgress      int
	prevBlockedReason string
	prevActualStart   *int
	prevActualEnd     *int
	moveMode          string
	prevParentID      string
	prevAfterID       string
	prevBeforeID      string
	depID             string
	predTaskID        string
	succTaskID        string
	depType           cpm.DepType
	lagHalfDays       int
	updatePatch       *TaskUpdateUndoPatch
	taskSnapshot      *TaskCreateSnapshot
	subSteps          []inverseStep
}

func (s inverseStep) allEntityIDs() []string {
	if len(s.entityIDs) > 0 {
		return s.entityIDs
	}
	var out []string
	if s.taskID != "" {
		out = append(out, s.taskID)
	}
	if s.predTaskID != "" {
		out = append(out, s.predTaskID)
	}
	if s.succTaskID != "" && s.succTaskID != s.predTaskID {
		out = append(out, s.succTaskID)
	}
	if len(s.subSteps) > 0 {
		seen := make(map[string]bool, len(out))
		for _, id := range out {
			seen[id] = true
		}
		for _, sub := range s.subSteps {
			for _, id := range sub.allEntityIDs() {
				if id != "" && !seen[id] {
					seen[id] = true
					out = append(out, id)
				}
			}
		}
	}
	return out
}

type clientConn struct {
	peerSlot     uint16
	rc           reqctx.RequestContext
	displayName  string
	role         string
	roleCanWrite atomic.Bool
	canWrite     atomic.Bool
	tokenExpMs   int64
	ws           *websocket.Conn
	sendTextCh   chan []byte
	sendBinCh    chan [TransientFrameBytes]byte
	closeOnce    sync.Once
	closed       chan struct{}
}

// closeWithCode marks the session closed (stopping writePump) and runs the close handshake in the background.
// The handshake waits for the peer's close reply; doing it inline would let a client that stopped reading stall
// the room loop (and every other session in it). The library bounds the handshake with its own timeouts and then
// tears down the socket, so the goroutine always exits.
func (c *clientConn) closeWithCode(code websocket.StatusCode, reason string) {
	c.closeOnce.Do(func() {
		close(c.closed)
		go func() { _ = c.ws.Close(code, reason) }()
	})
}

func (c *clientConn) isClosing() bool {
	select {
	case <-c.closed:
		return true
	default:
		return false
	}
}

type roomAction struct {
	fn func(r *ProjectRoom)
}

type ProjectRoom struct {
	tenantID    string
	workspaceID string
	projectID   string
	prjSvc      project.Service
	coord       *Coordinator

	cmdCh        chan roomAction
	stopCh       chan struct{}
	lastActiveMs atomic.Int64
	currentRev   atomic.Int64

	projectWritable    bool
	projectStatus      string
	nextSlot           uint16
	sessions           map[uint16]*clientConn
	globalBreakRev     int64
	entityExternalRev  map[string]int64            // entityID -> latest untracked external mutation rev
	peerEntityBreakRev map[string]map[string]int64 // actorID -> entityID -> latest rev mutated by another actor
	undoStack          map[string][]inverseStep
	redoStack          map[string][]inverseStep
	stopOnce           sync.Once
}

func (r *ProjectRoom) postAction(act roomAction) bool {
	select {
	case r.cmdCh <- act:
		return true
	case <-r.stopCh:
		return false
	}
}

func (r *ProjectRoom) stop() {
	r.stopOnce.Do(func() {
		close(r.stopCh)
	})
}

type Coordinator struct {
	prjSvc         project.Service
	activeCounter  *atomic.Int64
	allowedOrigins []string
	mode           string
	nowFunc        func() int64

	mu    sync.RWMutex
	rooms map[string]*ProjectRoom // "<tenantID>:<projectID>"
}

func NewCoordinator(prjSvc project.Service, activeCounter *atomic.Int64, allowedOrigins []string) *Coordinator {
	return &Coordinator{
		prjSvc:         prjSvc,
		activeCounter:  activeCounter,
		allowedOrigins: allowedOrigins,
		mode:           "local",
		nowFunc:        func() int64 { return time.Now().UTC().UnixMilli() },
		rooms:          make(map[string]*ProjectRoom),
	}
}

func (c *Coordinator) SetMode(mode string) {
	if mode != "" {
		c.mode = strings.ToLower(strings.TrimSpace(mode))
	}
}

// EvictProjectRoom disconnects all peers and tears down the in-memory room when a project is deleted.
func (c *Coordinator) EvictProjectRoom(tenantID, projectID string) {
	key := tenantID + ":" + projectID
	c.mu.Lock()
	rm, ok := c.rooms[key]
	if ok {
		delete(c.rooms, key)
		if c.activeCounter != nil {
			c.activeCounter.Add(-1)
		}
	}
	c.mu.Unlock()
	if !ok {
		return
	}
	rm.postAction(roomAction{fn: func(room *ProjectRoom) {
		for slot, sess := range room.sessions {
			delete(room.sessions, slot)
			sess.closeWithCode(websocket.StatusNormalClosure, "PROJECT_DELETED")
		}
	}})
	rm.stop()
}

func (c *Coordinator) nowMs() int64 { return c.nowFunc() }

func (c *Coordinator) getOrCreateRoom(ctx context.Context, tenantID, workspaceID, projectID string) (*ProjectRoom, error) {
	key := tenantID + ":" + projectID
	c.mu.RLock()
	rm, ok := c.rooms[key]
	c.mu.RUnlock()
	if ok {
		rm.lastActiveMs.Store(c.nowMs())
		return rm, nil
	}

	agg, err := c.prjSvc.LoadRoomAggregate(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if existing, exists := c.rooms[key]; exists {
		existing.lastActiveMs.Store(c.nowMs())
		return existing, nil
	}
	rm = &ProjectRoom{
		tenantID:           tenantID,
		workspaceID:        workspaceID,
		projectID:          projectID,
		prjSvc:             c.prjSvc,
		coord:              c,
		cmdCh:              make(chan roomAction, 128),
		stopCh:             make(chan struct{}),
		projectWritable:    agg.Project.Status != project.ProjectArchived && agg.Project.Status != project.ProjectCompleted,
		projectStatus:      agg.Project.Status,
		sessions:           make(map[uint16]*clientConn),
		entityExternalRev:  make(map[string]int64),
		peerEntityBreakRev: make(map[string]map[string]int64),
		undoStack:          make(map[string][]inverseStep),
		redoStack:          make(map[string][]inverseStep),
	}
	rm.currentRev.Store(agg.Project.Rev)
	rm.lastActiveMs.Store(c.nowMs())
	c.rooms[key] = rm
	if c.activeCounter != nil {
		c.activeCounter.Add(1)
	}
	go rm.loop()
	return rm, nil
}

func (r *ProjectRoom) loop() {
	idleTicker := time.NewTicker(30 * time.Second)
	defer idleTicker.Stop()
	for {
		select {
		case act := <-r.cmdCh:
			r.lastActiveMs.Store(r.coord.nowMs())
			act.fn(r)
		case <-idleTicker.C:
			if len(r.sessions) == 0 && r.coord.nowMs()-r.lastActiveMs.Load() > 300_000 {
				r.coord.evictRoom(r.tenantID, r.projectID, r)
				return
			}
		case <-r.stopCh:
			return
		}
	}
}

func (c *Coordinator) evictRoom(tenantID, projectID string, target *ProjectRoom) {
	key := tenantID + ":" + projectID
	c.mu.Lock()
	if cur, ok := c.rooms[key]; ok && cur == target {
		delete(c.rooms, key)
		if c.activeCounter != nil {
			c.activeCounter.Add(-1)
		}
	}
	c.mu.Unlock()
	target.stop()
}

// ServeWS upgrades and manages a collaborative WebSocket connection (`GET /ws/v1/projects/:projectId`).
func (c *Coordinator) ServeWS(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext, workspaceID, role, displayName string, tokenExpMs int64, projectID string) {
	// D04 §5.1 Security Rule: Reject token passed in URL query string!
	q := r.URL.Query()
	if q.Get("token") != "" || q.Get("access_token") != "" || q.Get("key") != "" {
		errs.WriteError(w, r, errs.New("PHG_CLB_QUERY_TOKEN_FORBIDDEN", http.StatusBadRequest, "QUERY_TOKEN_FORBIDDEN", "禁止在 URL Query 中传递访问凭证"))
		return
	}

	if !c.isAllowedOrigin(r) {
		errs.WriteError(w, r, errs.New("PHG_CLB_ORIGIN_FORBIDDEN", http.StatusForbidden, "CSWSH_ORIGIN_REJECTED", "跨域 WebSocket Origin 校验未通过"))
		return
	}

	lastSeenRev, _ := strconv.ParseInt(strings.TrimSpace(q.Get("lastSeenRev")), 10, 64)

	rm, err := c.getOrCreateRoom(r.Context(), rc.TenantID, workspaceID, projectID)
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:       []string{"phg.collab.v1"},
		InsecureSkipVerify: true, // Origin already strictly validated above
	})
	if err != nil {
		return
	}
	ws.SetReadLimit(MaxCommandBytes)

	role = strings.ToLower(strings.TrimSpace(role))
	roleCanWrite := role != "" && role != "viewer" && role != "commenter" && (!rc.IsKeyOrAgent() || rc.HasScope("task:write"))
	projectWritable := true
	if prj, pErr := c.prjSvc.GetProject(r.Context(), rc, projectID); pErr == nil && prj != nil {
		if prj.Status == project.ProjectArchived || prj.Status == project.ProjectCompleted {
			projectWritable = false
		}
	}
	conn := &clientConn{
		rc:          rc,
		displayName: displayName,
		role:        role,
		tokenExpMs:  tokenExpMs,
		ws:          ws,
		sendTextCh:  make(chan []byte, 64),
		sendBinCh:   make(chan [TransientFrameBytes]byte, 64),
		closed:      make(chan struct{}),
	}
	conn.roleCanWrite.Store(roleCanWrite)
	conn.canWrite.Store(roleCanWrite && projectWritable)

	joined := make(chan struct{})
	if !rm.postAction(roomAction{fn: func(room *ProjectRoom) {
		for attempts := 0; attempts < 65535; attempts++ {
			room.nextSlot++
			if room.nextSlot == 0 {
				room.nextSlot = 1
			}
			if _, occupied := room.sessions[room.nextSlot]; !occupied {
				break
			}
		}
		conn.peerSlot = room.nextSlot
		room.sessions[conn.peerSlot] = conn

		peers := make([]PeerMeta, 0, len(room.sessions))
		for _, s := range room.sessions {
			peers = append(peers, PeerMeta{
				U:           s.peerSlot,
				ActorID:     s.rc.ActorID,
				DisplayName: s.displayName,
				CanWrite:    s.canWrite.Load(),
			})
		}
		curRev := room.currentRev.Load()
		syncMode := "incremental_delta"
		if lastSeenRev > 0 && curRev > lastSeenRev {
			syncMode = "full_reload_required"
		}
		welcome := roomWelcomeFrame{
			T:            "room.welcome",
			ProjectID:    projectID,
			SelfPeerSlot: conn.peerSlot,
			CanWrite:     conn.canWrite.Load(),
			MyRole:       role,
			CurrentRev:   curRev,
			PersistedRev: curRev,
			SyncMode:     syncMode,
			UndoDepth:    len(room.undoStack[rc.ActorID]),
			RedoDepth:    len(room.redoStack[rc.ActorID]),
			Peers:        peers,
		}
		if b, mErr := json.Marshal(welcome); mErr == nil {
			select {
			case conn.sendTextCh <- b:
			default:
			}
		}
		close(joined)
	}}) {
		_ = ws.Close(websocket.StatusTryAgainLater, "ROOM_EVICTED")
		return
	}
	select {
	case <-joined:
	case <-rm.stopCh:
		_ = ws.Close(websocket.StatusTryAgainLater, "ROOM_EVICTED")
		return
	}

	go conn.writePump(c)
	conn.readPump(rm)
}

func (c *clientConn) writePump(coord *Coordinator) {
	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-c.closed:
			return
		case msg := <-c.sendTextCh:
			// select picks randomly among ready cases, so re-check closed to never write after a close started.
			if c.isClosing() {
				return
			}
			if c.tokenExpMs > 0 && coord.nowMs() >= c.tokenExpMs {
				c.closeWithCode(websocket.StatusCode(4401), "TOKEN_EXPIRED")
				return
			}
			wCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := c.ws.Write(wCtx, websocket.MessageText, msg)
			cancel()
			if err != nil {
				c.closeWithCode(websocket.StatusGoingAway, "write_error")
				return
			}
		case bin := <-c.sendBinCh:
			if c.isClosing() {
				return
			}
			wCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			err := c.ws.Write(wCtx, websocket.MessageBinary, bin[:])
			cancel()
			if err != nil {
				c.closeWithCode(websocket.StatusGoingAway, "write_error")
				return
			}
		case <-ticker.C:
			if c.isClosing() {
				return
			}
			if c.tokenExpMs > 0 && coord.nowMs() >= c.tokenExpMs {
				c.closeWithCode(websocket.StatusCode(4401), "TOKEN_EXPIRED")
				return
			}
			pCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := c.ws.Ping(pCtx)
			cancel()
			if err != nil {
				c.closeWithCode(websocket.StatusGoingAway, "ping_timeout")
				return
			}
		}
	}
}

func (c *clientConn) readPump(rm *ProjectRoom) {
	defer func() {
		rm.postAction(roomAction{fn: func(room *ProjectRoom) {
			delete(room.sessions, c.peerSlot)
		}})
		c.closeWithCode(websocket.StatusNormalClosure, "bye")
	}()

	actorPacked, _ := id.Pack16Bytes(c.rc.ActorID)

	for {
		msgType, data, err := c.ws.Read(context.Background())
		if err != nil {
			return
		}
		// Per-frame token expiration verification (D04 v1.1.0 §5.1)
		if c.tokenExpMs > 0 && rm.coord.nowMs() >= c.tokenExpMs {
			c.sendNack("", "PHG_CLB_TOKEN_EXPIRED", "访问令牌已过期，请刷新会话", false, nil)
			c.closeWithCode(websocket.StatusCode(4401), "TOKEN_EXPIRED")
			return
		}

		if msgType == websocket.MessageBinary {
			if len(data) > 64 {
				c.sendNack("", "PHG_CLB_FRAME_TOO_LARGE", "二进制瞬态帧超过 64 Bytes 红线", false, nil)
				c.closeWithCode(websocket.StatusMessageTooBig, "TRANSIENT_TOO_LARGE")
				return
			}
			if len(data) != TransientFrameBytes || data[0] != TransientMagicByte || !c.canWrite.Load() {
				continue
			}
			var frame [TransientFrameBytes]byte
			copy(frame[:], data)
			// Server authoritatively stamps peerSlot & 16-byte packed ActorID (prevents peer spoofing!)
			binary.BigEndian.PutUint16(frame[2:4], c.peerSlot)
			copy(frame[4:20], actorPacked[:])

			rm.postAction(roomAction{fn: func(room *ProjectRoom) {
				for slot, peer := range room.sessions {
					if slot == c.peerSlot {
						continue
					}
					select {
					case peer.sendBinCh <- frame:
					default:
					}
				}
			}})
			continue
		}

		if msgType == websocket.MessageText {
			if len(data) > MaxCommandBytes {
				c.sendNack("", "PHG_CLB_FRAME_TOO_LARGE", "命令帧超出最大长度", false, nil)
				continue
			}
			var raw map[string]any
			if err := json.Unmarshal(data, &raw); err != nil {
				c.sendNack("", "PHG_CLB_MALFORMED_CMD", "JSON 命令解析失败", false, nil)
				continue
			}
			reqID, _ := raw["reqId"].(string)
			if _, hasSortKey := raw["sortKey"]; hasSortKey {
				c.sendNack(reqID, "PHG_CLB_CLIENT_SORTKEY_FORBIDDEN", "禁止客户端直接提交 sortKey", false, nil)
				continue
			}
			if !c.canWrite.Load() {
				c.sendNack(reqID, "PHG_AUTH_FORBIDDEN", "当前会话为只读权限，无法修改排期", false, nil)
				continue
			}
			rm.postAction(roomAction{fn: func(room *ProjectRoom) {
				room.handleAuthoritativeCmd(c, raw)
			}})
		}
	}
}

func (c *clientConn) sendNack(reqID, code, message string, retryable bool, details map[string]any) {
	errBody := map[string]any{
		"code":      code,
		"message":   message,
		"retryable": retryable,
	}
	if len(details) > 0 {
		errBody["details"] = details
	}
	payload, _ := json.Marshal(map[string]any{
		"t":     "nack",
		"reqId": reqID,
		"ok":    false,
		"error": errBody,
	})
	select {
	case c.sendTextCh <- payload:
	default:
	}
}

func (r *ProjectRoom) handleAuthoritativeCmd(sender *clientConn, raw map[string]any) {
	ctx := context.Background()
	reqID, _ := raw["reqId"].(string)
	op, _ := raw["op"].(string)
	var baseRevPtr *int64
	if rawBase, ok := raw["baseRev"]; ok && rawBase != nil {
		if bv := int64(intFromAny(rawBase, 0)); bv > 0 {
			baseRevPtr = &bv
		}
	}

	var delta *project.MutationDelta
	var needsResync bool
	var err error

	switch op {
	case "task.reschedule":
		taskID, _ := raw["taskId"].(string)
		cSlot := intFromAny(raw["constraintStartSlot"], -1)
		var durPtr *int
		if v, ok := raw["durationHalfDays"]; ok && v != nil {
			d := intFromAny(v, 2)
			durPtr = &d
		}
		prevTask, _ := r.prjSvc.GetTask(ctx, sender.rc, r.projectID, taskID)
		delta, err = r.prjSvc.RescheduleTask(ctx, sender.rc, project.RescheduleTaskCmd{
			ProjectID:           r.projectID,
			TaskID:              taskID,
			BaseRev:             baseRevPtr,
			ConstraintStartSlot: cSlot,
			DurationHalfDays:    durPtr,
		})
		if err == nil && prevTask != nil {
			r.markEntityMutatedByActor(sender.rc.ActorID, []string{taskID}, delta.NewRev)
			r.undoStack[sender.rc.ActorID] = appendBoundedUndo(r.undoStack[sender.rc.ActorID], inverseStep{
				kind:           "reschedule",
				taskID:         taskID,
				entityIDs:      []string{taskID},
				prevConstraint: prevTask.ConstraintStartSlot,
				prevDuration:   prevTask.DurationHalfDays,
				appliedAtRev:   delta.NewRev,
			})
			r.redoStack[sender.rc.ActorID] = nil
		}

	case "task.move":
		taskID, _ := raw["taskId"].(string)
		targetParent, _ := raw["targetParentId"].(string)
		afterID, _ := raw["afterTaskId"].(string)
		beforeID, _ := raw["beforeTaskId"].(string)
		mode, _ := raw["mode"].(string)
		normMode := strings.ToLower(strings.TrimSpace(mode))
		if normMode == "" {
			normMode = "wbs"
		}
		targetStatus, _ := raw["targetStatus"].(string)
		var pPtr *string
		if strings.TrimSpace(targetParent) != "" {
			tp := strings.TrimSpace(targetParent)
			pPtr = &tp
		}
		prevPos, prevTask, _ := r.captureTaskPosition(ctx, sender.rc, taskID, normMode)
		delta, err = r.prjSvc.MoveTask(ctx, sender.rc, project.MoveTaskCmd{
			ProjectID:       r.projectID,
			TaskID:          taskID,
			BaseRev:         baseRevPtr,
			Mode:            normMode,
			NewParentTaskID: pPtr,
			TargetStatus:    targetStatus,
			AfterTaskID:     afterID,
			BeforeTaskID:    beforeID,
		})
		if err == nil && prevTask != nil {
			r.markEntityMutatedByActor(sender.rc.ActorID, []string{taskID}, delta.NewRev)
			step := inverseStep{
				kind:         "move",
				taskID:       taskID,
				entityIDs:    []string{taskID},
				moveMode:     normMode,
				prevParentID: prevPos.parentID,
				prevAfterID:  prevPos.afterID,
				prevBeforeID: prevPos.beforeID,
				appliedAtRev: delta.NewRev,
			}
			if normMode == "kanban" {
				step.prevStatus = prevTask.Status
				step.prevProgress = prevTask.ProgressPct
				step.prevBlockedReason = prevTask.BlockedReason
				step.prevActualStart = cloneIntPtr(prevTask.ActualStartSlot)
				step.prevActualEnd = cloneIntPtr(prevTask.ActualEndSlot)
			}
			r.undoStack[sender.rc.ActorID] = appendBoundedUndo(r.undoStack[sender.rc.ActorID], step)
			r.redoStack[sender.rc.ActorID] = nil
		}

	case "task.status_change":
		taskID, _ := raw["taskId"].(string)
		st, _ := raw["status"].(string)
		var pctPtr *int
		if rawPct, hasPct := raw["progressPct"]; hasPct && rawPct != nil {
			p := intFromAny(rawPct, -1)
			if p >= 0 {
				pctPtr = &p
			}
		}
		blockedReason, _ := raw["blockedReason"].(string)
		prevTask, _ := r.prjSvc.GetTask(ctx, sender.rc, r.projectID, taskID)
		delta, err = r.prjSvc.TransitionTaskStatus(ctx, sender.rc, project.TransitionTaskCmd{
			ProjectID:     r.projectID,
			TaskID:        taskID,
			BaseRev:       baseRevPtr,
			TargetStatus:  st,
			ProgressPct:   pctPtr,
			BlockedReason: blockedReason,
		})
		if err == nil && prevTask != nil {
			r.markEntityMutatedByActor(sender.rc.ActorID, []string{taskID}, delta.NewRev)
			r.undoStack[sender.rc.ActorID] = appendBoundedUndo(r.undoStack[sender.rc.ActorID], inverseStep{
				kind:              "status",
				taskID:            taskID,
				entityIDs:         []string{taskID},
				prevStatus:        prevTask.Status,
				prevProgress:      prevTask.ProgressPct,
				prevBlockedReason: prevTask.BlockedReason,
				prevActualStart:   cloneIntPtr(prevTask.ActualStartSlot),
				prevActualEnd:     cloneIntPtr(prevTask.ActualEndSlot),
				appliedAtRev:      delta.NewRev,
			})
			r.redoStack[sender.rc.ActorID] = nil
		}

	case "dependency.link":
		predID, _ := raw["predTaskId"].(string)
		succID, _ := raw["succTaskId"].(string)
		depTypeStr, _ := raw["depType"].(string)
		depType := cpm.DepType(depTypeStr)
		if depType == "" {
			depType = cpm.DepFS
		}
		lag := intFromAny(raw["lagHalfDays"], 0)
		delta, err = r.prjSvc.LinkDependency(ctx, sender.rc, project.LinkDependencyCmd{
			ProjectID:   r.projectID,
			BaseRev:     baseRevPtr,
			PredTaskID:  predID,
			SuccTaskID:  succID,
			DepType:     depType,
			LagHalfDays: lag,
		})
		if err == nil && delta != nil && delta.CreatedID != "" {
			eids := []string{predID, succID}
			r.markEntityMutatedByActor(sender.rc.ActorID, eids, delta.NewRev)
			r.undoStack[sender.rc.ActorID] = appendBoundedUndo(r.undoStack[sender.rc.ActorID], inverseStep{
				kind:         "dep_unlink",
				depID:        delta.CreatedID,
				predTaskID:   predID,
				succTaskID:   succID,
				depType:      depType,
				lagHalfDays:  lag,
				entityIDs:    eids,
				appliedAtRev: delta.NewRev,
			})
			r.redoStack[sender.rc.ActorID] = nil
		}

	case "dependency.unlink":
		depID, _ := raw["depId"].(string)
		prevDep := r.findDepByID(ctx, depID)
		delta, err = r.prjSvc.UnlinkDependency(ctx, sender.rc, r.projectID, depID, baseRevPtr)
		if err == nil && prevDep != nil {
			eids := []string{prevDep.PredTaskID, prevDep.SuccTaskID}
			r.markEntityMutatedByActor(sender.rc.ActorID, eids, delta.NewRev)
			r.undoStack[sender.rc.ActorID] = appendBoundedUndo(r.undoStack[sender.rc.ActorID], inverseStep{
				kind:         "dep_link",
				depID:        prevDep.ID,
				predTaskID:   prevDep.PredTaskID,
				succTaskID:   prevDep.SuccTaskID,
				depType:      prevDep.Type,
				lagHalfDays:  prevDep.LagHalfDays,
				entityIDs:    eids,
				appliedAtRev: delta.NewRev,
			})
			r.redoStack[sender.rc.ActorID] = nil
		}

	case "collab.undo":
		delta, needsResync, err = r.applyUserUndoOrRedo(ctx, sender, true)

	case "collab.redo":
		delta, needsResync, err = r.applyUserUndoOrRedo(ctx, sender, false)

	default:
		sender.sendNack(reqID, "PHG_CLB_UNSUPPORTED_OP", "未知的协同操作类型: "+op, false, nil)
		return
	}

	if err != nil {
		appErr := errs.AsAppError(err)
		details := appErr.ToErrorBody().Details
		if op == "collab.undo" || op == "collab.redo" {
			cloned := make(map[string]any, len(details)+2)
			for k, v := range details {
				cloned[k] = v
			}
			cloned["undoDepth"] = len(r.undoStack[sender.rc.ActorID])
			cloned["redoDepth"] = len(r.redoStack[sender.rc.ActorID])
			details = cloned
		}
		sender.sendNack(reqID, appErr.Code, appErr.Message, appErr.Retryable, details)
		return
	}

	if delta != nil {
		r.currentRev.Store(delta.NewRev)
		if needsResync {
			r.broadcastResync(op, delta.NewRev)
		} else {
			r.broadcastDelta(reqID, sender.rc.ActorID, op, delta)
		}
	}
}

func (r *ProjectRoom) markEntityMutatedByActor(actorID string, entityIDs []string, newRev int64) {
	if len(entityIDs) == 0 || newRev <= 0 {
		return
	}
	actors := make(map[string]struct{}, len(r.undoStack)+len(r.redoStack))
	for a, st := range r.undoStack {
		if len(st) > 0 && a != actorID {
			actors[a] = struct{}{}
		}
	}
	for a, st := range r.redoStack {
		if len(st) > 0 && a != actorID {
			actors[a] = struct{}{}
		}
	}
	for other := range actors {
		pm := r.peerEntityBreakRev[other]
		if pm == nil {
			pm = make(map[string]int64, len(entityIDs))
			r.peerEntityBreakRev[other] = pm
		}
		for _, eid := range entityIDs {
			if eid != "" && newRev > pm[eid] {
				pm[eid] = newRev
			}
		}
	}
}

func (r *ProjectRoom) isStepSuperseded(actor string, step inverseStep) bool {
	if r.globalBreakRev > step.appliedAtRev {
		return true
	}
	peerMap := r.peerEntityBreakRev[actor]
	for _, eid := range step.allEntityIDs() {
		if eid == "" {
			continue
		}
		if r.entityExternalRev[eid] > step.appliedAtRev {
			return true
		}
		if peerMap != nil && peerMap[eid] > step.appliedAtRev {
			return true
		}
	}
	return false
}

func (r *ProjectRoom) applyUserUndoOrRedo(ctx context.Context, sender *clientConn, isUndo bool) (*project.MutationDelta, bool, error) {
	actor := sender.rc.ActorID
	var src []inverseStep
	var dst []inverseStep
	if isUndo {
		src = r.undoStack[actor]
		if len(src) == 0 {
			return nil, false, errs.New("PHG_CLB_UNDO_EMPTY", http.StatusConflict, "NOTHING_TO_UNDO", "当前没有可撤销的操作")
		}
		dst = r.redoStack[actor]
	} else {
		src = r.redoStack[actor]
		if len(src) == 0 {
			return nil, false, errs.New("PHG_CLB_REDO_EMPTY", http.StatusConflict, "NOTHING_TO_REDO", "当前没有可重做的操作")
		}
		dst = r.undoStack[actor]
	}

	step := src[len(src)-1]
	popped := src[:len(src)-1]
	savePopped := func() {
		if isUndo {
			r.undoStack[actor] = popped
		} else {
			r.redoStack[actor] = popped
		}
	}

	if r.isStepSuperseded(actor, step) {
		savePopped()
		return nil, false, errs.New("PHG_CLB_UNDO_SUPERSEDED", http.StatusConflict, "SUPERSEDED_BY_TEAMMATE", "队友或外部变更已更新该任务，为防误覆盖已跳过撤销")
	}

	delta, inv, needsResync, err := r.executeStep(ctx, sender.rc, step, isUndo, nil)
	if err != nil {
		appErr := errs.AsAppError(err)
		if !appErr.Retryable && (appErr.HTTPStatus == http.StatusConflict || appErr.HTTPStatus == http.StatusNotFound) {
			savePopped()
		}
		return nil, false, err
	}

	if delta != nil {
		r.markEntityMutatedByActor(actor, inv.allEntityIDs(), delta.NewRev)
	}
	dst = appendBoundedUndo(dst, inv)

	if isUndo {
		r.undoStack[actor] = popped
		r.redoStack[actor] = dst
	} else {
		r.redoStack[actor] = popped
		r.undoStack[actor] = dst
	}
	return delta, needsResync, nil
}

func (r *ProjectRoom) executeStep(
	ctx context.Context,
	rc reqctx.RequestContext,
	step inverseStep,
	isUndo bool,
	idMap map[string]string,
) (*project.MutationDelta, inverseStep, bool, error) {
	mapID := func(v string) string {
		if idMap != nil {
			if mapped, ok := idMap[v]; ok && mapped != "" {
				return mapped
			}
		}
		return v
	}

	switch step.kind {
	case "reschedule":
		tid := mapID(step.taskID)
		curTask, err := r.prjSvc.GetTask(ctx, rc, r.projectID, tid)
		if err != nil {
			return nil, inverseStep{}, false, err
		}
		dur := step.prevDuration
		delta, err := r.prjSvc.RescheduleTask(ctx, rc, project.RescheduleTaskCmd{
			ProjectID:           r.projectID,
			TaskID:              tid,
			ConstraintStartSlot: step.prevConstraint,
			DurationHalfDays:    &dur,
		})
		if err != nil {
			return nil, inverseStep{}, false, err
		}
		return delta, inverseStep{
			kind:           "reschedule",
			taskID:         tid,
			entityIDs:      []string{tid},
			prevConstraint: curTask.ConstraintStartSlot,
			prevDuration:   curTask.DurationHalfDays,
			appliedAtRev:   delta.NewRev,
		}, false, nil

	case "status":
		tid := mapID(step.taskID)
		curTask, err := r.prjSvc.GetTask(ctx, rc, r.projectID, tid)
		if err != nil {
			return nil, inverseStep{}, false, err
		}
		pct := step.prevProgress
		startOv := cloneIntPtr(step.prevActualStart)
		endOv := cloneIntPtr(step.prevActualEnd)
		delta, err := r.prjSvc.TransitionTaskStatus(ctx, rc, project.TransitionTaskCmd{
			ProjectID:               r.projectID,
			TaskID:                  tid,
			TargetStatus:            step.prevStatus,
			ProgressPct:             &pct,
			BlockedReason:           step.prevBlockedReason,
			ActualStartSlotOverride: &startOv,
			ActualEndSlotOverride:   &endOv,
		})
		if err != nil {
			return nil, inverseStep{}, false, err
		}
		return delta, inverseStep{
			kind:              "status",
			taskID:            tid,
			entityIDs:         []string{tid},
			prevStatus:        curTask.Status,
			prevProgress:      curTask.ProgressPct,
			prevBlockedReason: curTask.BlockedReason,
			prevActualStart:   cloneIntPtr(curTask.ActualStartSlot),
			prevActualEnd:     cloneIntPtr(curTask.ActualEndSlot),
			appliedAtRev:      delta.NewRev,
		}, step.prevBlockedReason != "", nil

	case "move":
		tid := mapID(step.taskID)
		normMode := step.moveMode
		if normMode == "" {
			normMode = "wbs"
		}
		curPos, curTask, err := r.captureTaskPosition(ctx, rc, tid, normMode)
		if err != nil {
			return nil, inverseStep{}, false, err
		}
		var delta *project.MutationDelta
		if normMode == "kanban" {
			afterID, beforeID := r.resolveValidKanbanAnchors(ctx, tid, step.prevStatus, mapID(step.prevAfterID), mapID(step.prevBeforeID))
			cmd := project.MoveTaskCmd{
				ProjectID:    r.projectID,
				TaskID:       tid,
				Mode:         "kanban",
				TargetStatus: step.prevStatus,
				AfterTaskID:  afterID,
				BeforeTaskID: beforeID,
			}
			if step.prevStatus != "" && step.prevStatus != curTask.Status {
				pct := step.prevProgress
				startOv := cloneIntPtr(step.prevActualStart)
				endOv := cloneIntPtr(step.prevActualEnd)
				cmd.ProgressPct = &pct
				cmd.BlockedReason = step.prevBlockedReason
				cmd.ActualStartSlotOverride = &startOv
				cmd.ActualEndSlotOverride = &endOv
			}
			delta, err = r.prjSvc.MoveTask(ctx, rc, cmd)
			if err != nil {
				return nil, inverseStep{}, false, err
			}
			return delta, inverseStep{
				kind:              "move",
				taskID:            tid,
				entityIDs:         []string{tid},
				moveMode:          "kanban",
				prevStatus:        curTask.Status,
				prevProgress:      curTask.ProgressPct,
				prevBlockedReason: curTask.BlockedReason,
				prevActualStart:   cloneIntPtr(curTask.ActualStartSlot),
				prevActualEnd:     cloneIntPtr(curTask.ActualEndSlot),
				prevAfterID:       curPos.afterID,
				prevBeforeID:      curPos.beforeID,
				appliedAtRev:      delta.NewRev,
			}, step.prevBlockedReason != "", nil
		}
		parentStr := mapID(step.prevParentID)
		var pPtr *string
		if parentStr != "" {
			pPtr = &parentStr
		}
		afterID, beforeID := r.resolveValidWBSAnchors(ctx, tid, parentStr, mapID(step.prevAfterID), mapID(step.prevBeforeID))
		delta, err = r.prjSvc.MoveTask(ctx, rc, project.MoveTaskCmd{
			ProjectID:       r.projectID,
			TaskID:          tid,
			Mode:            "wbs",
			NewParentTaskID: pPtr,
			AfterTaskID:     afterID,
			BeforeTaskID:    beforeID,
		})
		if err != nil {
			return nil, inverseStep{}, false, err
		}
		return delta, inverseStep{
			kind:         "move",
			taskID:       tid,
			entityIDs:    []string{tid},
			moveMode:     "wbs",
			prevParentID: curPos.parentID,
			prevAfterID:  curPos.afterID,
			prevBeforeID: curPos.beforeID,
			appliedAtRev: delta.NewRev,
		}, false, nil

	case "dep_unlink":
		found := r.findDepByIDOrEndpoints(ctx, mapID(step.depID), mapID(step.predTaskID), mapID(step.succTaskID))
		if found == nil {
			return nil, inverseStep{}, false, errs.New("PHG_CPM_DEPENDENCY_NOT_FOUND", http.StatusNotFound, "DEPENDENCY_NOT_FOUND", "依赖边不存在")
		}
		delta, err := r.prjSvc.UnlinkDependency(ctx, rc, r.projectID, found.ID, nil)
		if err != nil {
			return nil, inverseStep{}, false, err
		}
		return delta, inverseStep{
			kind:         "dep_link",
			depID:        found.ID,
			predTaskID:   found.PredTaskID,
			succTaskID:   found.SuccTaskID,
			depType:      found.Type,
			lagHalfDays:  found.LagHalfDays,
			entityIDs:    []string{found.PredTaskID, found.SuccTaskID},
			appliedAtRev: delta.NewRev,
		}, false, nil

	case "dep_link":
		pred := mapID(step.predTaskID)
		succ := mapID(step.succTaskID)
		dt := step.depType
		if dt == "" {
			dt = cpm.DepFS
		}
		delta, err := r.prjSvc.LinkDependency(ctx, rc, project.LinkDependencyCmd{
			ProjectID:   r.projectID,
			PredTaskID:  pred,
			SuccTaskID:  succ,
			DepType:     dt,
			LagHalfDays: step.lagHalfDays,
		})
		if err != nil {
			return nil, inverseStep{}, false, err
		}
		if idMap != nil && step.depID != "" && delta.CreatedID != "" {
			idMap[step.depID] = delta.CreatedID
		}
		return delta, inverseStep{
			kind:         "dep_unlink",
			depID:        delta.CreatedID,
			predTaskID:   pred,
			succTaskID:   succ,
			depType:      dt,
			lagHalfDays:  step.lagHalfDays,
			entityIDs:    []string{pred, succ},
			appliedAtRev: delta.NewRev,
		}, false, nil

	case "dep_update":
		found := r.findDepByIDOrEndpoints(ctx, mapID(step.depID), mapID(step.predTaskID), mapID(step.succTaskID))
		if found == nil {
			return nil, inverseStep{}, false, errs.New("PHG_CPM_DEPENDENCY_NOT_FOUND", http.StatusNotFound, "DEPENDENCY_NOT_FOUND", "依赖边不存在")
		}
		delta, err := r.prjSvc.UpdateDependency(ctx, rc, project.UpdateDependencyCmd{
			ProjectID:   r.projectID,
			DepID:       found.ID,
			DepType:     step.depType,
			LagHalfDays: step.lagHalfDays,
		})
		if err != nil {
			return nil, inverseStep{}, false, err
		}
		return delta, inverseStep{
			kind:         "dep_update",
			depID:        found.ID,
			predTaskID:   found.PredTaskID,
			succTaskID:   found.SuccTaskID,
			depType:      found.Type,
			lagHalfDays:  found.LagHalfDays,
			entityIDs:    []string{found.PredTaskID, found.SuccTaskID},
			appliedAtRev: delta.NewRev,
		}, true, nil

	case "task.update":
		if step.updatePatch == nil {
			return nil, inverseStep{}, false, errs.New("PHG_CLB_UNDO_INVALID", http.StatusConflict, "EMPTY_UPDATE_PATCH", "无效的撤销载荷")
		}
		tid := mapID(step.taskID)
		curTask, err := r.prjSvc.GetTask(ctx, rc, r.projectID, tid)
		if err != nil {
			return nil, inverseStep{}, false, err
		}
		forwardPatch := captureForwardUpdatePatch(curTask, step.updatePatch)
		cmd := project.UpdateTaskCmd{
			ProjectID:                  r.projectID,
			TaskID:                     tid,
			Title:                      cloneStrPtr(step.updatePatch.Title),
			Description:                cloneStrPtr(step.updatePatch.Description),
			InternalNote:               cloneStrPtr(step.updatePatch.InternalNote),
			BlockedReason:              cloneStrPtr(step.updatePatch.BlockedReason),
			Priority:                   cloneStrPtr(step.updatePatch.Priority),
			AssigneeID:                 cloneDoubleStrPtr(step.updatePatch.AssigneeID),
			MilestoneID:                cloneDoubleStrPtr(step.updatePatch.MilestoneID),
			AllocationPct:              cloneIntPtr(step.updatePatch.AllocationPct),
			DurationHalfDays:           cloneIntPtr(step.updatePatch.DurationHalfDays),
			ConstraintStartSlot:        cloneIntPtr(step.updatePatch.ConstraintStartSlot),
			ProgressPct:                cloneIntPtr(step.updatePatch.ProgressPct),
			ItemType:                   cloneStrPtr(step.updatePatch.ItemType),
			ActualStartSlot:            cloneDoubleIntPtr(step.updatePatch.ActualStartSlot),
			ActualEndSlot:              cloneDoubleIntPtr(step.updatePatch.ActualEndSlot),
			PlannedHoursOverrideTenths: cloneDoubleIntPtr(step.updatePatch.PlannedHoursTenths),
		}
		delta, err := r.prjSvc.UpdateTask(ctx, rc, cmd)
		if err != nil {
			return nil, inverseStep{}, false, err
		}
		if step.updatePatch.PrevStatus != "" {
			if afterTask, gErr := r.prjSvc.GetTask(ctx, rc, r.projectID, tid); gErr == nil && afterTask != nil && afterTask.Status != step.updatePatch.PrevStatus {
				tCmd := project.TransitionTaskCmd{
					ProjectID:               r.projectID,
					TaskID:                  tid,
					TargetStatus:            step.updatePatch.PrevStatus,
					ProgressPct:             cloneIntPtr(step.updatePatch.ProgressPct),
					ActualStartSlotOverride: cloneDoubleIntPtr(step.updatePatch.ActualStartSlot),
					ActualEndSlotOverride:   cloneDoubleIntPtr(step.updatePatch.ActualEndSlot),
				}
				if step.updatePatch.BlockedReason != nil {
					tCmd.BlockedReason = *step.updatePatch.BlockedReason
				}
				if td, tErr := r.prjSvc.TransitionTaskStatus(ctx, rc, tCmd); tErr == nil && td != nil {
					delta = td
				}
			}
		}
		return delta, inverseStep{
			kind:         "task.update",
			taskID:       tid,
			entityIDs:    []string{tid},
			updatePatch:  forwardPatch,
			appliedAtRev: delta.NewRev,
		}, true, nil

	case "task.delete":
		tid := mapID(step.taskID)
		pos, curTask, err := r.captureTaskPosition(ctx, rc, tid, "wbs")
		if err != nil {
			return nil, inverseStep{}, false, err
		}
		snap := snapshotFromTask(curTask, pos)
		delta, err := r.prjSvc.DeleteTasks(ctx, rc, project.DeleteTasksCmd{
			ProjectID: r.projectID,
			TaskIDs:   []string{tid},
		})
		if err != nil {
			return nil, inverseStep{}, false, err
		}
		return delta, inverseStep{
			kind:         "task.create",
			taskID:       tid,
			entityIDs:    []string{tid},
			taskSnapshot: snap,
			appliedAtRev: delta.NewRev,
		}, true, nil

	case "task.create":
		if step.taskSnapshot == nil {
			return nil, inverseStep{}, false, errs.New("PHG_CLB_UNDO_INVALID", http.StatusConflict, "EMPTY_TASK_SNAPSHOT", "缺少任务恢复快照")
		}
		snap := step.taskSnapshot
		parentStr := ""
		if snap.ParentTaskID != nil {
			parentStr = mapID(*snap.ParentTaskID)
		}
		var pPtr *string
		if parentStr != "" {
			pPtr = &parentStr
		}
		afterID, beforeID := r.resolveValidWBSAnchors(ctx, "", parentStr, mapID(snap.AfterTaskID), mapID(snap.BeforeTaskID))
		var mPtr *string
		if snap.MilestoneID != nil && *snap.MilestoneID != "" && r.milestoneExists(ctx, *snap.MilestoneID) {
			mv := *snap.MilestoneID
			mPtr = &mv
		}
		dur := snap.DurationHalfDays
		cStart := snap.ConstraintStartSlot
		pct := snap.ProgressPct
		delta, err := r.prjSvc.CreateTask(ctx, rc, project.CreateTaskCmd{
			ProjectID:                  r.projectID,
			ParentTaskID:               pPtr,
			MilestoneID:                mPtr,
			AfterTaskID:                afterID,
			BeforeTaskID:               beforeID,
			Title:                      snap.Title,
			Description:                snap.Description,
			InternalNote:               snap.InternalNote,
			Status:                     snap.Status,
			Priority:                   snap.Priority,
			AssigneeID:                 cloneStrPtr(snap.AssigneeID),
			AllocationPct:              snap.AllocationPct,
			DurationHalfDays:           &dur,
			ConstraintStartSlot:        &cStart,
			ProgressPct:                &pct,
			ItemType:                   snap.ItemType,
			ActualStartSlot:            cloneIntPtr(snap.ActualStartSlot),
			ActualEndSlot:              cloneIntPtr(snap.ActualEndSlot),
			PlannedHoursOverrideTenths: cloneIntPtr(snap.PlannedHoursTenths),
		})
		if err != nil {
			return nil, inverseStep{}, false, err
		}
		createdID := delta.CreatedID
		if idMap != nil && snap.OrigTaskID != "" && createdID != "" {
			idMap[snap.OrigTaskID] = createdID
		}
		return delta, inverseStep{
			kind:         "task.delete",
			taskID:       createdID,
			entityIDs:    []string{createdID},
			appliedAtRev: delta.NewRev,
		}, true, nil

	case "compound":
		if len(step.subSteps) == 0 {
			return nil, inverseStep{}, false, errs.New("PHG_CLB_UNDO_INVALID", http.StatusConflict, "EMPTY_COMPOUND_STEP", "复合撤销步骤为空")
		}
		subIDMap := make(map[string]string)
		inverses := make([]inverseStep, 0, len(step.subSteps))
		var latestDelta *project.MutationDelta
		if isUndo {
			for i := len(step.subSteps) - 1; i >= 0; i-- {
				d, inv, _, err := r.executeStep(ctx, rc, step.subSteps[i], true, subIDMap)
				if err != nil {
					return latestDelta, inverseStep{}, true, err
				}
				if d != nil {
					latestDelta = d
				}
				inverses = append(inverses, inv)
			}
			slices.Reverse(inverses)
		} else {
			for i := 0; i < len(step.subSteps); i++ {
				d, inv, _, err := r.executeStep(ctx, rc, step.subSteps[i], false, subIDMap)
				if err != nil {
					return latestDelta, inverseStep{}, true, err
				}
				if d != nil {
					latestDelta = d
				}
				inverses = append(inverses, inv)
			}
		}
		var newRev int64
		if latestDelta != nil {
			newRev = latestDelta.NewRev
		}
		seen := make(map[string]bool)
		var entities []string
		for _, inv := range inverses {
			for _, eid := range inv.allEntityIDs() {
				if eid != "" && !seen[eid] {
					seen[eid] = true
					entities = append(entities, eid)
				}
			}
		}
		return latestDelta, inverseStep{
			kind:         "compound",
			entityIDs:    entities,
			subSteps:     inverses,
			appliedAtRev: newRev,
		}, true, nil

	default:
		return nil, inverseStep{}, false, errs.New("PHG_CLB_UNDO_INVALID", http.StatusConflict, "UNKNOWN_UNDO_KIND", "未知的撤销类型: "+step.kind)
	}
}

type taskPosSnapshot struct {
	parentID string
	afterID  string
	beforeID string
}

func (r *ProjectRoom) captureTaskPosition(ctx context.Context, _ reqctx.RequestContext, taskID, mode string) (taskPosSnapshot, *project.Task, error) {
	agg, err := r.prjSvc.LoadRoomAggregate(ctx, r.tenantID, r.projectID)
	if err != nil {
		return taskPosSnapshot{}, nil, err
	}
	var target *project.Task
	for i := range agg.Tasks {
		if agg.Tasks[i].ID == taskID {
			cp := agg.Tasks[i]
			target = &cp
			break
		}
	}
	if target == nil {
		return taskPosSnapshot{}, nil, errs.New(project.CodeProjectNotFound, http.StatusNotFound, "TASK_NOT_FOUND", "任务不存在")
	}

	var pos taskPosSnapshot
	if target.ParentTaskID != nil {
		pos.parentID = *target.ParentTaskID
	}

	if mode == "kanban" {
		col := make([]project.Task, 0)
		for _, t := range agg.Tasks {
			if t.Status == target.Status {
				col = append(col, t)
			}
		}
		slices.SortFunc(col, func(a, b project.Task) int {
			if c := strings.Compare(a.KanbanSortKey, b.KanbanSortKey); c != 0 {
				return c
			}
			return strings.Compare(a.ID, b.ID)
		})
		for i, t := range col {
			if t.ID == taskID {
				if i > 0 {
					pos.afterID = col[i-1].ID
				}
				if i+1 < len(col) {
					pos.beforeID = col[i+1].ID
				}
				break
			}
		}
		return pos, target, nil
	}

	sibs := make([]project.Task, 0)
	for _, t := range agg.Tasks {
		p := ""
		if t.ParentTaskID != nil {
			p = *t.ParentTaskID
		}
		if p == pos.parentID {
			sibs = append(sibs, t)
		}
	}
	slices.SortFunc(sibs, func(a, b project.Task) int {
		if c := strings.Compare(a.SortKey, b.SortKey); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	for i, t := range sibs {
		if t.ID == taskID {
			if i > 0 {
				pos.afterID = sibs[i-1].ID
			}
			if i+1 < len(sibs) {
				pos.beforeID = sibs[i+1].ID
			}
			break
		}
	}
	return pos, target, nil
}

func (r *ProjectRoom) resolveValidWBSAnchors(ctx context.Context, excludeTaskID, parentID, afterID, beforeID string) (string, string) {
	if afterID == "" && beforeID == "" {
		return "", ""
	}
	agg, err := r.prjSvc.LoadRoomAggregate(ctx, r.tenantID, r.projectID)
	if err != nil {
		return "", ""
	}
	sibSet := make(map[string]bool)
	for _, t := range agg.Tasks {
		if t.ID == excludeTaskID {
			continue
		}
		p := ""
		if t.ParentTaskID != nil {
			p = *t.ParentTaskID
		}
		if p == parentID {
			sibSet[t.ID] = true
		}
	}
	if afterID != "" && sibSet[afterID] {
		return afterID, ""
	}
	if beforeID != "" && sibSet[beforeID] {
		return "", beforeID
	}
	return "", ""
}

func (r *ProjectRoom) resolveValidKanbanAnchors(ctx context.Context, excludeTaskID, status, afterID, beforeID string) (string, string) {
	if afterID == "" && beforeID == "" {
		return "", ""
	}
	agg, err := r.prjSvc.LoadRoomAggregate(ctx, r.tenantID, r.projectID)
	if err != nil {
		return "", ""
	}
	colSet := make(map[string]bool)
	for _, t := range agg.Tasks {
		if t.ID == excludeTaskID {
			continue
		}
		if t.Status == status {
			colSet[t.ID] = true
		}
	}
	if afterID != "" && colSet[afterID] {
		return afterID, ""
	}
	if beforeID != "" && colSet[beforeID] {
		return "", beforeID
	}
	return "", ""
}

func (r *ProjectRoom) findDepByID(ctx context.Context, depID string) *cpm.DependencyEdge {
	return r.findDepByIDOrEndpoints(ctx, depID, "", "")
}

func (r *ProjectRoom) findDepByIDOrEndpoints(ctx context.Context, depID, predID, succID string) *cpm.DependencyEdge {
	agg, err := r.prjSvc.LoadRoomAggregate(ctx, r.tenantID, r.projectID)
	if err != nil {
		return nil
	}
	for _, d := range agg.Deps {
		if depID != "" && d.ID == depID {
			cp := d
			return &cp
		}
	}
	if predID != "" && succID != "" {
		for _, d := range agg.Deps {
			if d.PredTaskID == predID && d.SuccTaskID == succID {
				cp := d
				return &cp
			}
		}
	}
	return nil
}

func (r *ProjectRoom) milestoneExists(ctx context.Context, milestoneID string) bool {
	agg, err := r.prjSvc.LoadRoomAggregate(ctx, r.tenantID, r.projectID)
	if err != nil {
		return false
	}
	for _, m := range agg.Milestones {
		if m.ID == milestoneID {
			return true
		}
	}
	return false
}

func (r *ProjectRoom) broadcastDelta(originReqID, actorID, causeOp string, delta *project.MutationDelta) {
	for _, sess := range r.sessions {
		msg := map[string]any{
			"t":                  "room.delta",
			"projectId":          r.projectID,
			"originReqId":        originReqID,
			"actorId":            actorID,
			"causeOp":            causeOp,
			"baseRev":            delta.NewRev - 1,
			"newRev":             delta.NewRev,
			"undoDepth":          len(r.undoStack[sess.rc.ActorID]),
			"redoDepth":          len(r.redoStack[sess.rc.ActorID]),
			"changedTasks":       delta.ChangedTasks,
			"deletedTaskIds":     delta.DeletedTaskIDs,
			"changedDeps":        delta.ChangedDeps,
			"deletedDepIds":      delta.DeletedDepIDs,
			"rebalancedSiblings": delta.RebalancedSiblings,
			"rebalancedKanban":   delta.RebalancedKanban,
			"changedMilestones":  delta.ChangedMilestones,
			"criticalTaskIds":    delta.CriticalTaskIDs,
			"projectHealth":      delta.HealthStatus,
			"projectHealthScore": delta.HealthScore,
			"projectProgressPct": delta.ProgressPct,
			"projectStartSlot":   delta.ProjectStartSlot,
			"projectEndSlot":     delta.ProjectEndSlot,
		}
		if b, err := json.Marshal(msg); err == nil {
			select {
			case sess.sendTextCh <- b:
			default:
			}
		}
	}
}

func (r *ProjectRoom) broadcastResync(causeOp string, newRev int64) {
	for _, sess := range r.sessions {
		msg, err := json.Marshal(map[string]any{
			"t":         "room.resync_required",
			"projectId": r.projectID,
			"causeOp":   causeOp,
			"newRev":    newRev,
			"undoDepth": len(r.undoStack[sess.rc.ActorID]),
			"redoDepth": len(r.redoStack[sess.rc.ActorID]),
		})
		if err == nil {
			select {
			case sess.sendTextCh <- msg:
			default:
			}
		}
	}
}

func isGlobalBreakReason(reason string) bool {
	switch strings.TrimSpace(reason) {
	case "baseline.rollback", "baseline.reset", "approval.baseline.reset",
		"interop.import", "xlsx.import", "mspdi.import", "csv.import",
		"calendar.updated", "calendar.change",
		"project.restore", "project.reanchor":
		return true
	default:
		return false
	}
}

// BroadcastExternalMutation notifies active WS peers when a REST or AI mutation updates the project.
// Non-destructive layout mutations (e.g. "wbs.table_config.updated") never invalidate task undo stacks.
func (c *Coordinator) BroadcastExternalMutation(tenantID, projectID, causeOp string, newRev int64) {
	if strings.TrimSpace(causeOp) == "wbs.table_config.updated" {
		c.BroadcastExternalMutationWithScope(tenantID, projectID, causeOp, newRev, nil, false)
		return
	}
	c.BroadcastExternalMutationWithScope(tenantID, projectID, causeOp, newRev, nil, isGlobalBreakReason(causeOp))
}

// BroadcastExternalMutationWithScope notifies active WS peers with per-entity or global causal invalidation.
func (c *Coordinator) BroadcastExternalMutationWithScope(tenantID, projectID, reason string, newRev int64, entityIDs []string, invalidateGlobal bool) {
	c.broadcastExternalMutationInternal(tenantID, projectID, reason, newRev, "", entityIDs, invalidateGlobal)
}

// BroadcastExternalMutationForActor behaves like BroadcastExternalMutationWithScope, except per-entity
// invalidation only marks OTHER users' undo steps as superseded so the actor's own REST edit does not
// self-invalidate their undo stack.
func (c *Coordinator) BroadcastExternalMutationForActor(tenantID, projectID, reason string, newRev int64, actorID string, entityIDs []string, invalidateGlobal bool) {
	c.broadcastExternalMutationInternal(tenantID, projectID, reason, newRev, actorID, entityIDs, invalidateGlobal)
}

func (c *Coordinator) broadcastExternalMutationInternal(tenantID, projectID, reason string, newRev int64, actorID string, entityIDs []string, invalidateGlobal bool) {
	key := tenantID + ":" + projectID
	c.mu.RLock()
	rm, ok := c.rooms[key]
	c.mu.RUnlock()
	if !ok {
		return
	}
	idsCopy := slices.Clone(entityIDs)
	rm.postAction(roomAction{fn: func(room *ProjectRoom) {
		if newRev > 0 && newRev >= room.currentRev.Load() {
			room.currentRev.Store(newRev)
		}
		if invalidateGlobal {
			if newRev > room.globalBreakRev {
				room.globalBreakRev = newRev
			}
		} else if len(idsCopy) > 0 {
			if actorID != "" {
				room.markEntityMutatedByActor(actorID, idsCopy, newRev)
			} else {
				for _, eid := range idsCopy {
					if eid != "" && newRev > room.entityExternalRev[eid] {
						room.entityExternalRev[eid] = newRev
					}
				}
			}
		}
		room.broadcastResync(reason, newRev)
	}})
}

// RecordExternalUndo appends a REST or AI mutation step onto userID's unified undo stack in an active room
// and marks affected entities as mutated for other peers so their conflicting steps are safely superseded.
func (c *Coordinator) RecordExternalUndo(tenantID, projectID, userID string, step ExternalUndoStep) {
	if userID == "" || step.Kind == "" {
		return
	}
	key := tenantID + ":" + projectID
	c.mu.RLock()
	rm, ok := c.rooms[key]
	c.mu.RUnlock()
	if !ok {
		return
	}
	inv := convertExternalUndoStep(step)
	causeOp := step.CauseOp
	if causeOp == "" {
		causeOp = step.Kind
	}
	skipNotify := step.SkipNotify
	rm.postAction(roomAction{fn: func(room *ProjectRoom) {
		if inv.appliedAtRev > 0 && inv.appliedAtRev >= room.currentRev.Load() {
			room.currentRev.Store(inv.appliedAtRev)
		}
		room.markEntityMutatedByActor(userID, inv.allEntityIDs(), inv.appliedAtRev)
		room.undoStack[userID] = appendBoundedUndo(room.undoStack[userID], inv)
		room.redoStack[userID] = nil
		if !skipNotify {
			for _, sess := range room.sessions {
				if sess.rc.ActorID != userID {
					continue
				}
				msg, err := json.Marshal(map[string]any{
					"t":         "room.resync_required",
					"projectId": room.projectID,
					"causeOp":   causeOp,
					"newRev":    inv.appliedAtRev,
					"undoDepth": len(room.undoStack[userID]),
					"redoDepth": len(room.redoStack[userID]),
				})
				if err == nil {
					select {
					case sess.sendTextCh <- msg:
					default:
					}
				}
			}
		}
	}})
}

// UpdateProjectWritable recomputes effective canWrite = roleCanWrite && writable for every connected
// session in the project room and pushes a live session.perm_updated frame.
func (c *Coordinator) UpdateProjectWritable(tenantID, projectID string, writable bool, projectStatus string) {
	key := tenantID + ":" + projectID
	c.mu.RLock()
	rm, ok := c.rooms[key]
	c.mu.RUnlock()
	if !ok {
		return
	}
	rm.postAction(roomAction{fn: func(room *ProjectRoom) {
		room.projectWritable = writable
		if projectStatus != "" {
			room.projectStatus = projectStatus
		}
		wCopy := writable
		for _, sess := range room.sessions {
			eff := sess.roleCanWrite.Load() && writable
			sess.canWrite.Store(eff)
			if permMsg, err := json.Marshal(sessionPermUpdatedFrame{
				T:               "session.perm_updated",
				ProjectID:       projectID,
				CanWrite:        eff,
				MyRole:          sess.role,
				ProjectWritable: &wCopy,
				ProjectStatus:   projectStatus,
			}); err == nil {
				select {
				case sess.sendTextCh <- permMsg:
				default:
				}
			}
		}
	}})
}

// Implement ext.CollabSessionRevoker (D01 §6.5 & D04 §5.6 — 0ms live WS revocation & demotion!)
// RevokeActor closes the actor's sessions in every room of the workspace (or tenant when workspaceID is empty);
// it is meant for losing workspace membership, not for project-level permission changes.
func (c *Coordinator) RevokeActor(_ context.Context, tenantID, workspaceID, actorID, reason string) error {
	c.mu.RLock()
	rooms := make([]*ProjectRoom, 0, len(c.rooms))
	for _, rm := range c.rooms {
		if rm.tenantID == tenantID && (workspaceID == "" || rm.workspaceID == workspaceID) {
			rooms = append(rooms, rm)
		}
	}
	c.mu.RUnlock()

	for _, rm := range rooms {
		closeActorSessions(rm, actorID, reason)
	}
	return nil
}

// RevokeActorInProject closes the actor's sessions in a single project room only, so a project-level
// visibility or membership change never disconnects the user from the workspace's other projects.
func (c *Coordinator) RevokeActorInProject(_ context.Context, tenantID, projectID, actorID, reason string) error {
	c.mu.RLock()
	rm, ok := c.rooms[tenantID+":"+projectID]
	c.mu.RUnlock()
	if ok {
		closeActorSessions(rm, actorID, reason)
	}
	return nil
}

func closeActorSessions(rm *ProjectRoom, actorID, reason string) {
	rm.postAction(roomAction{fn: func(room *ProjectRoom) {
		for slot, sess := range room.sessions {
			if sess.rc.ActorID == actorID {
				delete(room.sessions, slot)
				sess.closeWithCode(websocket.StatusCode(4403), reason)
			}
		}
	}})
}

// UpdateUserProjectPermission updates a connected actor's effective project role and write capability
// in the target project room and immediately emits a session.perm_updated frame.
func (c *Coordinator) UpdateUserProjectPermission(ctx context.Context, tenantID, projectID, actorID, role string) error {
	key := tenantID + ":" + projectID
	c.mu.RLock()
	rm, ok := c.rooms[key]
	c.mu.RUnlock()
	if !ok {
		return nil
	}

	normRole := strings.ToLower(strings.TrimSpace(role))
	isReadOnlyProject := false
	if c.prjSvc != nil {
		if prj, err := c.prjSvc.GetProject(ctx, reqctx.RequestContext{
			TenantID:      tenantID,
			ActorID:       actorID,
			PrincipalType: reqctx.PrincipalSystem,
		}, projectID); err == nil && prj != nil {
			if prj.Status == project.ProjectArchived || prj.Status == project.ProjectCompleted {
				isReadOnlyProject = true
			}
		}
	}

	rm.postAction(roomAction{fn: func(room *ProjectRoom) {
		room.projectWritable = !isReadOnlyProject
		for _, sess := range room.sessions {
			if sess.rc.ActorID == actorID {
				roleCanWrite := normRole != "" &&
					normRole != "viewer" &&
					normRole != "commenter" &&
					(!sess.rc.IsKeyOrAgent() || sess.rc.HasScope("task:write"))
				sess.role = normRole
				sess.roleCanWrite.Store(roleCanWrite)
				canWrite := !isReadOnlyProject && roleCanWrite
				sess.canWrite.Store(canWrite)
				if permMsg, err := json.Marshal(sessionPermUpdatedFrame{
					T:         "session.perm_updated",
					ProjectID: projectID,
					CanWrite:  canWrite,
					MyRole:    normRole,
				}); err == nil {
					select {
					case sess.sendTextCh <- permMsg:
					default:
					}
				}
			}
		}
	}})
	return nil
}

func (c *Coordinator) RevokeAPIKey(_ context.Context, tenantID, keyID string) error {
	c.mu.RLock()
	rooms := make([]*ProjectRoom, 0, len(c.rooms))
	for _, rm := range c.rooms {
		if rm.tenantID == tenantID {
			rooms = append(rooms, rm)
		}
	}
	c.mu.RUnlock()

	for _, rm := range rooms {
		rm.postAction(roomAction{fn: func(room *ProjectRoom) {
			for slot, sess := range room.sessions {
				if sess.rc.KeyID == keyID {
					delete(room.sessions, slot)
					sess.closeWithCode(websocket.StatusCode(4401), "API_KEY_REVOKED")
				}
			}
		}})
	}
	return nil
}

func (c *Coordinator) isAllowedOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	if len(c.allowedOrigins) > 0 {
		for _, ao := range c.allowedOrigins {
			if strings.EqualFold(origin, strings.TrimRight(strings.TrimSpace(ao), "/")) {
				return true
			}
		}
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	if c.mode != "saas" {
		hn := strings.ToLower(u.Hostname())
		if hn == "127.0.0.1" || hn == "localhost" || hn == "::1" {
			return true
		}
	}
	return false
}

func appendBoundedUndo(stack []inverseStep, item inverseStep) []inverseStep {
	stack = append(stack, item)
	if len(stack) > 50 {
		stack = stack[len(stack)-50:]
	}
	return stack
}

func intFromAny(v any, def int) int {
	switch val := v.(type) {
	case float64:
		return int(val)
	case int:
		return val
	case int64:
		return int(val)
	default:
		return def
	}
}

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneStrPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneDoubleStrPtr(pp **string) **string {
	if pp == nil {
		return nil
	}
	inner := cloneStrPtr(*pp)
	return &inner
}

func cloneDoubleIntPtr(pp **int) **int {
	if pp == nil {
		return nil
	}
	inner := cloneIntPtr(*pp)
	return &inner
}

func cloneUpdatePatch(p *TaskUpdateUndoPatch) *TaskUpdateUndoPatch {
	if p == nil {
		return nil
	}
	return &TaskUpdateUndoPatch{
		Title:               cloneStrPtr(p.Title),
		Description:         cloneStrPtr(p.Description),
		InternalNote:        cloneStrPtr(p.InternalNote),
		BlockedReason:       cloneStrPtr(p.BlockedReason),
		Priority:            cloneStrPtr(p.Priority),
		AssigneeID:          cloneDoubleStrPtr(p.AssigneeID),
		MilestoneID:         cloneDoubleStrPtr(p.MilestoneID),
		AllocationPct:       cloneIntPtr(p.AllocationPct),
		DurationHalfDays:    cloneIntPtr(p.DurationHalfDays),
		ConstraintStartSlot: cloneIntPtr(p.ConstraintStartSlot),
		ProgressPct:         cloneIntPtr(p.ProgressPct),
		ItemType:            cloneStrPtr(p.ItemType),
		ActualStartSlot:     cloneDoubleIntPtr(p.ActualStartSlot),
		ActualEndSlot:       cloneDoubleIntPtr(p.ActualEndSlot),
		PlannedHoursTenths:  cloneDoubleIntPtr(p.PlannedHoursTenths),
		PrevStatus:          p.PrevStatus,
	}
}

func cloneTaskSnapshot(s *TaskCreateSnapshot) *TaskCreateSnapshot {
	if s == nil {
		return nil
	}
	cp := *s
	cp.ParentTaskID = cloneStrPtr(s.ParentTaskID)
	cp.MilestoneID = cloneStrPtr(s.MilestoneID)
	cp.AssigneeID = cloneStrPtr(s.AssigneeID)
	cp.ActualStartSlot = cloneIntPtr(s.ActualStartSlot)
	cp.ActualEndSlot = cloneIntPtr(s.ActualEndSlot)
	cp.PlannedHoursTenths = cloneIntPtr(s.PlannedHoursTenths)
	return &cp
}

func convertExternalUndoStep(s ExternalUndoStep) inverseStep {
	out := inverseStep{
		kind:              s.Kind,
		taskID:            s.TaskID,
		entityIDs:         slices.Clone(s.EntityIDs),
		appliedAtRev:      s.AppliedAtRev,
		prevConstraint:    s.PrevConstraint,
		prevDuration:      s.PrevDuration,
		prevStatus:        s.PrevStatus,
		prevProgress:      s.PrevProgress,
		prevBlockedReason: s.PrevBlockedReason,
		prevActualStart:   cloneIntPtr(s.PrevActualStart),
		prevActualEnd:     cloneIntPtr(s.PrevActualEnd),
		moveMode:          s.MoveMode,
		prevParentID:      s.PrevParentID,
		prevAfterID:       s.PrevAfterID,
		prevBeforeID:      s.PrevBeforeID,
		depID:             s.DepID,
		predTaskID:        s.PredTaskID,
		succTaskID:        s.SuccTaskID,
		depType:           s.DepType,
		lagHalfDays:       s.LagHalfDays,
		updatePatch:       cloneUpdatePatch(s.UpdatePatch),
		taskSnapshot:      cloneTaskSnapshot(s.TaskSnapshot),
	}
	if len(s.SubSteps) > 0 {
		out.subSteps = make([]inverseStep, len(s.SubSteps))
		for i, sub := range s.SubSteps {
			out.subSteps[i] = convertExternalUndoStep(sub)
		}
	}
	return out
}

func captureForwardUpdatePatch(cur *project.Task, undoPatch *TaskUpdateUndoPatch) *TaskUpdateUndoPatch {
	fwd := &TaskUpdateUndoPatch{}
	if undoPatch.Title != nil {
		v := cur.Title
		fwd.Title = &v
	}
	if undoPatch.Description != nil {
		v := cur.Description
		fwd.Description = &v
	}
	if undoPatch.InternalNote != nil {
		v := cur.InternalNote
		fwd.InternalNote = &v
	}
	if undoPatch.BlockedReason != nil {
		v := cur.BlockedReason
		fwd.BlockedReason = &v
	}
	if undoPatch.Priority != nil {
		v := cur.Priority
		fwd.Priority = &v
	}
	if undoPatch.AssigneeID != nil {
		v := cloneStrPtr(cur.AssigneeID)
		fwd.AssigneeID = &v
	}
	if undoPatch.MilestoneID != nil {
		v := cloneStrPtr(cur.MilestoneID)
		fwd.MilestoneID = &v
	}
	if undoPatch.AllocationPct != nil {
		v := cur.AllocationPct
		fwd.AllocationPct = &v
	}
	if undoPatch.DurationHalfDays != nil {
		v := cur.DurationHalfDays
		fwd.DurationHalfDays = &v
	}
	if undoPatch.ConstraintStartSlot != nil {
		v := cur.ConstraintStartSlot
		fwd.ConstraintStartSlot = &v
	}
	if undoPatch.ProgressPct != nil {
		v := cur.ProgressPct
		fwd.ProgressPct = &v
	}
	if undoPatch.ItemType != nil {
		v := cur.ItemType
		fwd.ItemType = &v
	}
	if undoPatch.ActualStartSlot != nil {
		v := cloneIntPtr(cur.ActualStartSlot)
		fwd.ActualStartSlot = &v
	}
	if undoPatch.ActualEndSlot != nil {
		v := cloneIntPtr(cur.ActualEndSlot)
		fwd.ActualEndSlot = &v
	}
	if undoPatch.PlannedHoursTenths != nil {
		v := cloneIntPtr(cur.PlannedHoursOverrideTenths)
		fwd.PlannedHoursTenths = &v
	}
	if undoPatch.PrevStatus != "" {
		fwd.PrevStatus = cur.Status
	}
	return fwd
}

func snapshotFromTask(t *project.Task, pos taskPosSnapshot) *TaskCreateSnapshot {
	if t == nil {
		return nil
	}
	return &TaskCreateSnapshot{
		OrigTaskID:          t.ID,
		ParentTaskID:        cloneStrPtr(t.ParentTaskID),
		MilestoneID:         cloneStrPtr(t.MilestoneID),
		AfterTaskID:         pos.afterID,
		BeforeTaskID:        pos.beforeID,
		Title:               t.Title,
		Description:         t.Description,
		InternalNote:        t.InternalNote,
		Status:              t.Status,
		Priority:            t.Priority,
		AssigneeID:          cloneStrPtr(t.AssigneeID),
		AllocationPct:       t.AllocationPct,
		DurationHalfDays:    t.DurationHalfDays,
		ConstraintStartSlot: t.ConstraintStartSlot,
		ProgressPct:         t.ProgressPct,
		ItemType:            t.ItemType,
		ActualStartSlot:     cloneIntPtr(t.ActualStartSlot),
		ActualEndSlot:       cloneIntPtr(t.ActualEndSlot),
		PlannedHoursTenths:  cloneIntPtr(t.PlannedHoursOverrideTenths),
	}
}
