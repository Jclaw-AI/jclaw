package call

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

const callPrincipalQueryPattern = `(?s)SELECT\s+u\.username,.*u\.metadata->>'test_cohort'.*WHERE lower\(u\.username\) = lower\(\$1\)`

func callPrincipalRows(username, principalType, cohort string, userActive, profileActive, directoryVisible bool) *sqlmock.Rows {
	return sqlmock.NewRows([]string{"username", "principal_type", "test_cohort", "user_active", "profile_active", "directory_visible"}).
		AddRow(username, principalType, cohort, userActive, profileActive, directoryVisible)
}

func TestValidateActiveCallParticipantsRejectsHiddenPrincipal(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mock.ExpectQuery(callPrincipalQueryPattern).WithArgs("alice").
		WillReturnRows(callPrincipalRows("alice", "employee", "", true, true, true))
	mock.ExpectQuery(callPrincipalQueryPattern).
		WithArgs("former").
		WillReturnRows(callPrincipalRows("former", "employee", "", false, false, false))

	svc := &Service{db: db, boundary: orgboundary.New(nil)}
	err = svc.validateActiveCallParticipants(context.Background(), "alice", []string{"alice", "former"})
	if err == nil || !regexp.MustCompile(`former.*不能发起通话`).MatchString(err.Error()) {
		t.Fatalf("error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestValidateActiveCallParticipantsAcceptsVisibleEmployee(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mock.ExpectQuery(callPrincipalQueryPattern).WithArgs("alice").
		WillReturnRows(callPrincipalRows("alice", "employee", "", true, true, true))
	mock.ExpectQuery(callPrincipalQueryPattern).WithArgs("bob").
		WillReturnRows(callPrincipalRows("bob", "employee", "", true, true, true))

	svc := &Service{db: db, boundary: orgboundary.New(nil)}
	if err := svc.validateActiveCallParticipants(context.Background(), "alice", []string{"alice", "bob"}); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestValidateActiveCallParticipantsAcceptsSameTestCohort(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mock.ExpectQuery(callPrincipalQueryPattern).WithArgs("zhangsan").
		WillReturnRows(callPrincipalRows("zhangsan", "test", "qa", true, true, false))
	mock.ExpectQuery(callPrincipalQueryPattern).WithArgs("lisi").
		WillReturnRows(callPrincipalRows("lisi", "test", "QA", true, true, false))

	svc := &Service{db: db, boundary: orgboundary.New(nil)}
	if err := svc.validateActiveCallParticipants(context.Background(), "zhangsan", []string{"lisi"}); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestValidateActiveCallParticipantsRejectsCrossDomain(t *testing.T) {
	tests := []struct {
		name              string
		callerType        string
		callerCohort      string
		participantType   string
		participantCohort string
	}{
		{name: "employee to test", callerType: "employee", participantType: "test", participantCohort: "qa"},
		{name: "test to employee", callerType: "test", callerCohort: "qa", participantType: "employee"},
		{name: "different test cohort", callerType: "test", callerCohort: "qa", participantType: "test", participantCohort: "canary"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()

			callerVisible := tt.callerType == "employee"
			participantVisible := tt.participantType == "employee"
			mock.ExpectQuery(callPrincipalQueryPattern).WithArgs("caller").
				WillReturnRows(callPrincipalRows("caller", tt.callerType, tt.callerCohort, true, true, callerVisible))
			mock.ExpectQuery(callPrincipalQueryPattern).WithArgs("recipient").
				WillReturnRows(callPrincipalRows("recipient", tt.participantType, tt.participantCohort, true, true, participantVisible))

			svc := &Service{db: db, boundary: orgboundary.New(nil)}
			err = svc.validateActiveCallParticipants(context.Background(), "caller", []string{"recipient"})
			if err == nil || !regexp.MustCompile(`recipient.*不在同一可通话范围`).MatchString(err.Error()) {
				t.Fatalf("error = %v", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestResolveInitiatorParticipantsRejectsCrossDomainMattermostChannel(t *testing.T) {
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v4/channels/channel1/members":
			_, _ = w.Write([]byte(`[{"user_id":"caller-id"},{"user_id":"same-id"},{"user_id":"employee-id"},{"user_id":"other-test-id"}]`))
		case "/api/v4/users/ids":
			_, _ = w.Write([]byte(`[
				{"id":"caller-id","username":"zhangsan"},
				{"id":"same-id","username":"lisi"},
				{"id":"employee-id","username":"employee"},
				{"id":"other-test-id","username":"canary"}
			]`))
		default:
			t.Fatalf("unexpected Mattermost path %s", r.URL.Path)
		}
	}))
	defer mm.Close()

	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery(callPrincipalQueryPattern).WithArgs("zhangsan").
		WillReturnRows(callPrincipalRows("zhangsan", "test", "qa", true, true, false))
	mock.ExpectQuery(callPrincipalQueryPattern).WithArgs("lisi").
		WillReturnRows(callPrincipalRows("lisi", "test", "qa", true, true, false))
	mock.ExpectQuery(callPrincipalQueryPattern).WithArgs("employee").
		WillReturnRows(callPrincipalRows("employee", "employee", "", true, true, true))

	svc := &Service{db: db, config: Config{MattermostAPIURL: mm.URL, MattermostBotToken: "bot-token"}}
	req := httptest.NewRequest(http.MethodPost, "/api/pwa-call/token", nil)
	participants, err := svc.resolveInitiatorParticipants(context.Background(), req, requestauth.Identity{}, "channel1", "zhangsan", nil)
	if err == nil || !regexp.MustCompile(`不同身份范围|employee.*不在同一可通话范围`).MatchString(err.Error()) {
		t.Fatalf("participants = %#v, error = %v, want cross-domain rejection", participants, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
