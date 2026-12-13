package httpserver_test

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/platform/events"
)

func errReason(env map[string]any) string {
	e, _ := env["error"].(map[string]any)
	d, _ := e["details"].(map[string]any)
	r, _ := d["reason"].(string)
	return r
}

func TestCalendarEditingHTTPWorkflow(t *testing.T) {
	st := newTimesheetHTTPStack(t)
	defer st.cleanup()
	base := st.ts.URL + "/api/v1"

	var mu sync.Mutex
	var calEvents []events.Event
	unsub := st.bus.Subscribe(func(_ context.Context, ev events.Event) {
		if ev.Type == events.CalendarChanged {
			mu.Lock()
			calEvents = append(calEvents, ev)
			mu.Unlock()
		}
	})
	defer unsub()

	code, meEnv, _, _ := doJSON(t, http.MethodGet, base+"/auth/me", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /auth/me: %d", code)
	}
	wsID := meEnv["data"].(map[string]any)["workspaces"].([]any)[0].(map[string]any)["id"].(string)

	code, invEnv, rawInv, _ := doJSON(t, http.MethodPost, base+"/workspaces/"+wsID+"/members/invite", "", map[string]any{
		"email": "cal-member@example.com", "displayName": "日历成员", "role": "member",
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("invite member: %d %s", code, rawInv)
	}
	code, loginEnv, rawLogin, _ := doJSON(t, http.MethodPost, base+"/auth/login", "", map[string]any{
		"email": "cal-member@example.com", "password": invEnv["data"].(map[string]any)["temporaryPassword"],
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("member login: %d %s", code, rawLogin)
	}
	memberToken := loginEnv["data"].(map[string]any)["accessToken"].(string)

	// 1. Catalogue lists builtin calendars with overrides and usage counts.
	code, listEnv, rawList, _ := doJSON(t, http.MethodGet, base+"/workspaces/"+wsID+"/calendars", memberToken, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("list calendars: %d %s", code, rawList)
	}
	calIDs := map[string]string{}
	for _, c := range listEnv["data"].(map[string]any)["calendars"].([]any) {
		cm := c.(map[string]any)
		if _, ok := cm["overrides"].([]any); !ok {
			t.Fatalf("overrides must always be an array: %v", cm)
		}
		if _, ok := cm["projectCount"].(float64); !ok {
			t.Fatalf("projectCount missing: %v", cm)
		}
		if cm["isBuiltin"] == true {
			calIDs[cm["code"].(string)] = cm["id"].(string)
		}
	}
	stdID, sprintID := calIDs["standard-5day-intl"], calIDs["sprint-6day-cn"]
	if stdID == "" || sprintID == "" {
		t.Fatalf("builtin calendars missing: %v", calIDs)
	}

	// 2. Create: authz and validation.
	code, _, _, _ = doJSON(t, http.MethodPost, base+"/workspaces/"+wsID+"/calendars", memberToken, map[string]any{"name": "996", "workweekMask": 126}, nil)
	if code != http.StatusForbidden {
		t.Fatalf("member create must be 403, got %d", code)
	}
	for mask, reason := range map[int]string{0: "NO_WORKING_DAYS", 300: "INVALID_WORKWEEK_MASK", -1: "INVALID_WORKWEEK_MASK"} {
		code, env, raw, _ := doJSON(t, http.MethodPost, base+"/workspaces/"+wsID+"/calendars", "", map[string]any{"name": "坏掩码", "workweekMask": mask}, nil)
		if code != http.StatusUnprocessableEntity || errReason(env) != reason {
			t.Fatalf("mask %d: want 422 %s, got %d %s", mask, reason, code, raw)
		}
	}
	code, env, raw, _ := doJSON(t, http.MethodPost, base+"/workspaces/"+wsID+"/calendars", "", map[string]any{
		"name": "996 冲刺", "workweekMask": 126, "overrides": []map[string]any{{"date": "2026-06-07", "mode": "work", "label": "周日加班"}},
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create calendar: %d %s", code, raw)
	}
	created := env["data"].(map[string]any)
	if created["workweekMask"].(float64) != 126 || len(created["overrides"].([]any)) != 1 || created["isBuiltin"] != false {
		t.Fatalf("unexpected created calendar: %v", created)
	}
	customID := created["id"].(string)

	code, env, raw, _ = doJSON(t, http.MethodPatch, base+"/workspaces/"+wsID+"/calendars/"+customID, "", map[string]any{"name": "996 冲刺（改）", "workweekMask": 127}, nil)
	if code != http.StatusOK || env["data"].(map[string]any)["workweekMask"].(float64) != 127 {
		t.Fatalf("patch calendar: %d %s", code, raw)
	}
	code, env, raw, _ = doJSON(t, http.MethodPatch, base+"/workspaces/"+wsID+"/calendars/"+stdID, "", map[string]any{"workweekMask": 126}, nil)
	if code != http.StatusForbidden || errReason(env) != "builtin" {
		t.Fatalf("patch builtin must be 403 builtin: %d %s", code, raw)
	}

	// 3. Project on Mon–Fri with a 6-working-day task starting Monday 2026-06-01.
	code, env, raw, _ = doJSON(t, http.MethodPost, base+"/workspaces/"+wsID+"/projects", "", map[string]any{
		"code": "CALHTTP", "name": "日历接口项目", "calendarId": stdID, "anchorStartDate": "2026-06-01", "startImmediately": true,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create project: %d %s", code, raw)
	}
	prj := env["data"].(map[string]any)["project"].(map[string]any)
	pid, prjName := prj["id"].(string), prj["name"].(string)
	code, env, raw, _ = doJSON(t, http.MethodPost, base+"/projects/"+pid+"/tasks", "", map[string]any{"title": "跨周末任务", "durationHalfDays": 12}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create task: %d %s", code, raw)
	}
	taskID := env["data"].(map[string]any)["createdId"].(string)
	taskEnd := func() float64 {
		t.Helper()
		code, env, raw, _ := doJSON(t, http.MethodGet, base+"/projects/"+pid+"/tasks/"+taskID, "", nil, nil)
		if code != http.StatusOK {
			t.Fatalf("get task: %d %s", code, raw)
		}
		return env["data"].(map[string]any)["endSlot"].(float64)
	}
	end5 := taskEnd()

	// 4. Switching to Mon–Sat recomputes the schedule earlier.
	code, _, _, _ = doJSON(t, http.MethodPost, base+"/projects/"+pid+"/calendar", memberToken, map[string]any{"calendarId": sprintID}, nil)
	if code != http.StatusForbidden && code != http.StatusNotFound {
		t.Fatalf("member switch must be refused, got %d", code)
	}
	code, env, raw, _ = doJSON(t, http.MethodPost, base+"/projects/"+pid+"/calendar", "", map[string]any{"calendarId": sprintID}, nil)
	if code != http.StatusOK {
		t.Fatalf("switch calendar: %d %s", code, raw)
	}
	data := env["data"].(map[string]any)
	if data["project"].(map[string]any)["calendarId"] != sprintID || data["calendar"].(map[string]any)["id"] != sprintID {
		t.Fatalf("unexpected switch response: %v", data)
	}
	if end6 := taskEnd(); end6 >= end5 {
		t.Fatalf("6-day calendar must finish earlier: %v >= %v", end6, end5)
	}
	if code, _, raw, _ = doJSON(t, http.MethodPost, base+"/projects/"+pid+"/calendar", "", map[string]any{"calendarId": stdID}, nil); code != http.StatusOK {
		t.Fatalf("switch back: %d %s", code, raw)
	}

	// 5. Saturday overtime from the gantt: the builtin calendar is cloned, then the action is idempotent.
	code, env, raw, _ = doJSON(t, http.MethodPost, base+"/projects/"+pid+"/calendar/overrides", "", map[string]any{"date": "2026-06-06", "mode": "work", "label": "周六加班"}, nil)
	if code != http.StatusOK {
		t.Fatalf("upsert override: %d %s", code, raw)
	}
	data = env["data"].(map[string]any)
	clonedCal := data["calendar"].(map[string]any)
	if data["cloned"] != true || clonedCal["id"] == stdID || !strings.Contains(clonedCal["name"].(string), prjName) {
		t.Fatalf("builtin calendar must be cloned for the project: %v", data)
	}
	rev := data["rev"].(float64)
	if taskEnd() >= end5 {
		t.Fatal("overtime Saturday must pull the task earlier")
	}
	code, env, raw, _ = doJSON(t, http.MethodPost, base+"/projects/"+pid+"/calendar/overrides", "", map[string]any{"date": "2026-06-06", "mode": "work", "label": "周六加班"}, nil)
	if code != http.StatusOK || env["data"].(map[string]any)["cloned"] != false || env["data"].(map[string]any)["rev"].(float64) != rev {
		t.Fatalf("identical upsert must be a no-op: %d %s", code, raw)
	}
	code, env, raw, _ = doJSON(t, http.MethodPost, base+"/projects/"+pid+"/calendar/overrides", "", map[string]any{"date": "2026-06-31", "mode": "work"}, nil)
	if code != http.StatusUnprocessableEntity || errReason(env) != "INVALID_OVERRIDE_DATE" {
		t.Fatalf("invalid date must be 422: %d %s", code, raw)
	}
	code, env, raw, _ = doJSON(t, http.MethodDelete, base+"/projects/"+pid+"/calendar/overrides", "", map[string]any{"date": "2026-06-06"}, nil)
	if code != http.StatusOK || env["data"].(map[string]any)["cloned"] != false {
		t.Fatalf("remove override: %d %s", code, raw)
	}
	if taskEnd() != end5 {
		t.Fatal("removing the overtime must restore the Mon–Fri finish")
	}
	if code, _, raw, _ = doJSON(t, http.MethodDelete, base+"/projects/"+pid+"/calendar/overrides?date=2026-06-06", "", nil, nil); code != http.StatusOK {
		t.Fatalf("removing a missing override must succeed as a no-op: %d %s", code, raw)
	}

	// 6. Explicit clone, then deletion rules.
	code, env, raw, _ = doJSON(t, http.MethodPost, base+"/projects/"+pid+"/calendar/clone", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("clone: %d %s", code, raw)
	}
	currentCalID := env["data"].(map[string]any)["id"].(string)
	if currentCalID == clonedCal["id"] {
		t.Fatal("explicit clone must create a new calendar")
	}
	code, env, raw, _ = doJSON(t, http.MethodDelete, base+"/workspaces/"+wsID+"/calendars/"+currentCalID, "", nil, nil)
	if code != http.StatusConflict || errReason(env) != "in_use" {
		t.Fatalf("in-use delete must be 409 in_use: %d %s", code, raw)
	}
	projects := env["error"].(map[string]any)["details"].(map[string]any)["projects"].([]any)
	if len(projects) != 1 || projects[0].(map[string]any)["id"] != pid {
		t.Fatalf("in-use refusal must list the project: %v", projects)
	}
	code, env, raw, _ = doJSON(t, http.MethodDelete, base+"/workspaces/"+wsID+"/calendars/"+stdID, "", nil, nil)
	if code != http.StatusForbidden || errReason(env) != "builtin" {
		t.Fatalf("builtin delete must be 403 builtin: %d %s", code, raw)
	}
	for _, unused := range []string{clonedCal["id"].(string), customID} {
		if code, _, raw, _ = doJSON(t, http.MethodDelete, base+"/workspaces/"+wsID+"/calendars/"+unused, "", nil, nil); code != http.StatusOK {
			t.Fatalf("delete unused calendar: %d %s", code, raw)
		}
	}

	_ = st.bus.Drain(context.Background())
	mu.Lock()
	defer mu.Unlock()
	// switch, switch back, override set, override remove, clone; no-ops publish nothing.
	if len(calEvents) != 5 {
		t.Fatalf("expected 5 calendar.changed events, got %d", len(calEvents))
	}
	for _, ev := range calEvents {
		if ev.ProjectID != pid || ev.TargetID == "" {
			t.Fatalf("calendar.changed must carry projectId and calendarId: %+v", ev)
		}
	}
}
