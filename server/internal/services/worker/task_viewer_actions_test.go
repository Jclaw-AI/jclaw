package worker

import (
	"net/http"
	"testing"
)

var viewerActionKeys = []string{"edit", "delete", "hard_delete", "complete", "start", "progress", "attach", "request_cancel", "rate", "manage"}

func viewerActionsExpect(user string, done bool) map[string]bool {
	all := func(v bool) map[string]bool {
		out := map[string]bool{}
		for _, k := range viewerActionKeys {
			out[k] = v
		}
		return out
	}
	switch user {
	case "aki", "zck", "tanaka", "lena":
		out := all(true)
		out["rate"] = done
		return out
	case "dora":
		out := all(true)
		out["hard_delete"], out["manage"], out["rate"] = false, false, false
		return out
	case "carol":
		out := all(false)
		out["edit"], out["delete"], out["attach"], out["request_cancel"], out["rate"] = true, true, true, true, done
		return out
	default:
		return all(false)
	}
}

func viewerActionsOf(t *testing.T, raw any) map[string]bool {
	t.Helper()
	m, ok := raw.(map[string]any)
	if !ok {
		t.Fatalf("viewer_actions 缺失或形状不对: %#v", raw)
	}
	out := map[string]bool{}
	for _, k := range viewerActionKeys {
		v, ok := m[k].(bool)
		if !ok {
			t.Fatalf("viewer_actions.%s 缺失: %#v", k, m)
		}
		out[k] = v
	}
	return out
}

func findTaskIn(t *testing.T, resp map[string]any, id string) map[string]any {
	t.Helper()
	tasks, _ := resp["tasks"].([]any)
	for _, raw := range tasks {
		if m, ok := raw.(map[string]any); ok && stringFromAny(m["id"]) == id {
			return m
		}
	}
	t.Fatalf("列表里找不到任务 %s: %#v", id, resp)
	return nil
}

func TestTaskViewerActionsPerRole(t *testing.T) {
	users := []string{"aki", "zck", "tanaka", "lena", "eve", "dora", "carol", "kimura"}
	for _, status := range []string{"open", "done"} {
		svc := newTaskActionAuthzService(t)
		rec := createAuthzTask(t, svc, status, nil)
		for _, user := range users {
			want := viewerActionsExpect(user, status == "done")
			sources := map[string]map[string]bool{}
			detail := authzDo(t, svc, http.MethodGet, "/api/tasks/"+rec.ID, "", user)
			task, _ := detail["task"].(map[string]any)
			sources["detail"] = viewerActionsOf(t, task["viewer_actions"])
			sources["page"] = viewerActionsOf(t, findTaskIn(t, authzDo(t, svc, http.MethodGet, "/api/tasks/page?scope=all&limit=50", "", user), rec.ID)["viewer_actions"])
			sources["list"] = viewerActionsOf(t, findTaskIn(t, authzDo(t, svc, http.MethodGet, "/api/tasks?limit=50", "", user), rec.ID)["viewer_actions"])
			for src, got := range sources {
				for _, k := range viewerActionKeys {
					if got[k] != want[k] {
						t.Errorf("[%s] %s %s.%s = %v, want %v (全量 %#v)", status, user, src, k, got[k], want[k], got)
					}
				}
			}
		}
	}
}

func TestTaskViewerActionsMatchGates(t *testing.T) {
	type gate struct {
		key, status, method, action, body string
	}
	gates := []gate{
		{"edit", "open", http.MethodPatch, "patch", `{"title":"改过的标题"}`},
		{"delete", "open", http.MethodDelete, "", `{}`},
		{"complete", "open", http.MethodPost, "complete", `{"completion_note":"做完了,交付见附件"}`},
		{"start", "open", http.MethodPost, "start", `{}`},
		{"progress", "open", http.MethodPost, "progress", `{"state":"normal","note":"进展正常"}`},
		{"rate", "done", http.MethodPost, "rate", `{"rating":4,"note":"不错"}`},
	}
	for _, g := range gates {
		svc := newTaskActionAuthzService(t)
		for _, user := range []string{"aki", "zck", "tanaka", "lena", "eve", "dora", "carol", "kimura"} {
			rec := createAuthzTask(t, svc, g.status, nil)
			detail := authzDo(t, svc, http.MethodGet, "/api/tasks/"+rec.ID, "", user)
			task, _ := detail["task"].(map[string]any)
			flag := viewerActionsOf(t, task["viewer_actions"])[g.key]
			code, resp := authzDoCode(t, svc, g.method, taskActionPath(rec.ID, g.action), g.body, user)
			allowed := !denied(resp)
			if flag != allowed {
				t.Errorf("%s %s: viewer_actions=%v 但闸门 allowed=%v (%d %#v)", user, g.key, flag, allowed, code, resp)
			}
		}
	}
}
