package mattermost

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeMM struct {
	byID    map[string]*User
	byEmail map[string]*User
	teamID  string
	joins   map[string]bool
}

func newFakeMM() *fakeMM {
	return &fakeMM{
		byID:    map[string]*User{},
		byEmail: map[string]*User{},
		joins:   map[string]bool{},
	}
}

func (f *fakeMM) seed(u User) {
	cp := u
	f.byID[u.ID] = &cp
	if u.Email != "" {
		f.byEmail[strings.ToLower(u.Email)] = &cp
	}
}

func (f *fakeMM) handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/api/v4/users/email/", func(w http.ResponseWriter, r *http.Request) {
		email := strings.TrimPrefix(r.URL.Path, "/api/v4/users/email/")
		u, ok := f.byEmail[strings.ToLower(email)]
		if !ok {
			http.Error(w, `{"id":"app.user.missing"}`, http.StatusNotFound)
			return
		}
		writeJSON(w, u)
	})

	mux.HandleFunc("/api/v4/users/", func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/api/v4/users/")
		if strings.HasSuffix(rest, "/active") && r.Method == http.MethodPut {
			id := strings.TrimSuffix(rest, "/active")
			u, ok := f.byID[id]
			if !ok {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			var body struct {
				Active bool `json:"active"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if !body.Active {
				u.DeleteAt = 1
			} else {
				u.DeleteAt = 0
			}
			writeJSON(w, map[string]string{"status": "OK"})
			return
		}
		if r.Method == http.MethodGet {
			u, ok := f.byID[rest]
			if !ok {
				http.Error(w, `{"id":"app.user.missing"}`, http.StatusNotFound)
				return
			}
			writeJSON(w, u)
			return
		}
		http.Error(w, "unsupported", http.StatusMethodNotAllowed)
	})

	mux.HandleFunc("/api/v4/users", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Username string `json:"username"`
			Email    string `json:"email"`
			Password string `json:"password"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		if body.Password == "" {
			http.Error(w, `{"id":"model.user.is_valid.pwd.app_error"}`, http.StatusBadRequest)
			return
		}
		id := "newid_" + body.Username
		u := User{ID: id, Username: body.Username, Email: body.Email}
		f.seed(u)
		writeJSON(w, &u)
	})

	mux.HandleFunc("/api/v4/teams/", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/members") || r.Method != http.MethodPost {
			http.Error(w, "unsupported", http.StatusNotFound)
			return
		}
		var body struct {
			TeamID string `json:"team_id"`
			UserID string `json:"user_id"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		if body.TeamID != f.teamID {
			http.Error(w, "wrong team", http.StatusForbidden)
			return
		}
		f.joins[body.UserID] = true
		writeJSON(w, map[string]string{"user_id": body.UserID, "team_id": body.TeamID})
	})

	return mux
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func startFake(t *testing.T, fake *fakeMM, teamID string) *Client {
	t.Helper()
	fake.teamID = teamID
	srv := httptest.NewServer(fake.handler())
	t.Cleanup(srv.Close)
	return &Client{
		apiURL: srv.URL + "/api/v4",
		token:  "fake-token",
		teamID: teamID,
		http:   srv.Client(),
	}
}

func TestEnsureUser_NotConfigured(t *testing.T) {
	res, err := EnsureUser(context.Background(), nil, "kimura", "kimura@example.com", "Kimura", "active", "")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if res.Action != "skipped-not-configured" {
		t.Fatalf("action = %q, want skipped-not-configured", res.Action)
	}
}

func TestEnsureUser_ExistingIDValid(t *testing.T) {
	fake := newFakeMM()
	fake.seed(User{ID: "abc123", Username: "kimura", Email: "kimura@example.com"})
	c := startFake(t, fake, "team1")

	res, err := EnsureUser(context.Background(), c, "kimura", "kimura@example.com", "Kimura", "active", "abc123")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if res.Action != "ok" || res.UserID != "abc123" || res.TempPW != "" {
		t.Fatalf("got %+v", res)
	}
}

func TestEnsureUser_StaleIDLinkByEmail(t *testing.T) {
	fake := newFakeMM()
	fake.seed(User{ID: "real_id_xyz", Username: "kimura", Email: "kimura@example.com"})
	c := startFake(t, fake, "team1")

	res, err := EnsureUser(context.Background(), c, "kimura", "kimura@example.com", "Kimura", "active", "stale_old_id")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if res.Action != "linked-by-email" || res.UserID != "real_id_xyz" {
		t.Fatalf("got %+v", res)
	}
}

func TestEnsureUser_StaleIDLinkByEmailAndDeactivate(t *testing.T) {
	fake := newFakeMM()
	fake.seed(User{ID: "real_id_xyz", Username: "suzuki", Email: "suzuki@example.com"})
	c := startFake(t, fake, "team1")

	res, err := EnsureUser(context.Background(), c, "suzuki", "suzuki@example.com", "Suzuki", "disabled", "stale_old_id")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if res.Action != "linked-by-email-and-deactivated" {
		t.Fatalf("action = %q, want linked-by-email-and-deactivated", res.Action)
	}
	if fake.byID["real_id_xyz"].DeleteAt == 0 {
		t.Fatalf("expected MM user deactivated")
	}
}

func TestEnsureUser_CreateNew(t *testing.T) {
	fake := newFakeMM()
	c := startFake(t, fake, "team1")

	res, err := EnsureUser(context.Background(), c, "newhire", "newhire@example.com", "New Hire", "active", "")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if res.Action != "created" || res.UserID != "newid_newhire" || res.TempPW == "" {
		t.Fatalf("got %+v", res)
	}
	if !fake.joins["newid_newhire"] {
		t.Fatalf("expected join team")
	}
	if fake.byID["newid_newhire"].DeleteAt != 0 {
		t.Fatalf("active user should not be deactivated")
	}
}

func TestEnsureUser_CreateAndDeactivate(t *testing.T) {
	fake := newFakeMM()
	c := startFake(t, fake, "team1")

	res, err := EnsureUser(context.Background(), c, "retiree", "retiree@example.com", "Retiree", "disabled", "")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if res.Action != "created-and-deactivated" {
		t.Fatalf("action = %q, want created-and-deactivated", res.Action)
	}
	if fake.byID["newid_retiree"].DeleteAt == 0 {
		t.Fatalf("expected MM user deactivated for disabled status")
	}
}

func TestEnsureUser_MissingEmail(t *testing.T) {
	fake := newFakeMM()
	c := startFake(t, fake, "team1")

	_, err := EnsureUser(context.Background(), c, "noemail", "", "No Email", "active", "")
	if err == nil {
		t.Fatalf("expected error when email is missing")
	}
}

func TestClient_Deactivate(t *testing.T) {
	fake := newFakeMM()
	fake.seed(User{ID: "u1", Username: "a", Email: "a@x"})
	c := startFake(t, fake, "team1")

	if err := c.Deactivate(context.Background(), "u1"); err != nil {
		t.Fatalf("err = %v", err)
	}
	if fake.byID["u1"].DeleteAt == 0 {
		t.Fatalf("expected DeleteAt non-zero after Deactivate")
	}
}

func TestEnsureUserExistingDisabledDeactivatesWithoutRelink(t *testing.T) {
	fake := newFakeMM()
	fake.seed(User{ID: "u1", Username: "former", Email: "former@example.com"})
	c := startFake(t, fake, "team1")

	res, err := EnsureUser(context.Background(), c, "former", "former@example.com", "Former", "disabled", "u1")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if res.Action != "deactivated" || fake.byID["u1"].DeleteAt == 0 {
		t.Fatalf("got result=%+v user=%+v", res, fake.byID["u1"])
	}
}

func TestEnsureUserDoesNotImplicitlyReactivate(t *testing.T) {
	fake := newFakeMM()
	fake.seed(User{ID: "u1", Username: "former", Email: "former@example.com", DeleteAt: 1})
	c := startFake(t, fake, "team1")

	res, err := EnsureUser(context.Background(), c, "former", "former@example.com", "Former", "active", "u1")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if res.Action != "ok-inactive" || res.Warning == "" || fake.byID["u1"].DeleteAt == 0 {
		t.Fatalf("got result=%+v user=%+v", res, fake.byID["u1"])
	}
}

func TestClientActivate(t *testing.T) {
	fake := newFakeMM()
	fake.seed(User{ID: "u1", Username: "a", Email: "a@x", DeleteAt: 1})
	c := startFake(t, fake, "team1")

	if err := c.Activate(context.Background(), "u1"); err != nil {
		t.Fatalf("err = %v", err)
	}
	if fake.byID["u1"].DeleteAt != 0 {
		t.Fatalf("expected DeleteAt zero after Activate")
	}
}

func TestNormalizeAPIURL(t *testing.T) {
	cases := []struct{ in, want string }{
		{"https://mm.example.com", "https://mm.example.com/api/v4"},
		{"https://mm.example.com/", "https://mm.example.com/api/v4"},
		{"https://mm.example.com/api/v4", "https://mm.example.com/api/v4"},
		{"https://mm.example.com/api/v4/", "https://mm.example.com/api/v4"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := normalizeAPIURL(tc.in); got != tc.want {
			t.Errorf("normalizeAPIURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSplitDisplayName(t *testing.T) {
	cases := []struct{ in, first, last string }{
		{"", "", ""},
		{"木村", "木村", ""},
		{"丁 晓婷", "丁", "晓婷"},
		{"Foo Bar Baz", "Foo", "Bar Baz"},
	}
	for _, tc := range cases {
		f, l := splitDisplayName(tc.in)
		if f != tc.first || l != tc.last {
			t.Errorf("splitDisplayName(%q) = (%q, %q), want (%q, %q)", tc.in, f, l, tc.first, tc.last)
		}
	}
}

func TestClientDeactivateClassifiesNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/gone/") {
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
			return
		}
		http.Error(w, `{"message":"boom"}`, http.StatusInternalServerError)
	}))
	defer srv.Close()
	c := NewClient(Config{APIURL: srv.URL, BotToken: "t"})
	if err := c.Deactivate(context.Background(), "gone"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("404 应包装 ErrUserNotFound: %v", err)
	}
	if err := c.Deactivate(context.Background(), "u500"); err == nil || errors.Is(err, ErrUserNotFound) || !strings.Contains(err.Error(), "500") {
		t.Fatalf("500 应是普通错误: %v", err)
	}
}
