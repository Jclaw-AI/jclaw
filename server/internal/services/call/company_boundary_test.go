package call

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

const callTestSubX = "11111111-1111-4111-8111-111111111111"

var callTestSamCompany = callTestSubX

func callTestBoundary() *orgboundary.Resolver {
	return orgboundary.NewStatic(
		map[string]string{"alice": orgboundary.HQCompanyID, "bob": orgboundary.HQCompanyID, "host": orgboundary.HQCompanyID, "boss": orgboundary.HQCompanyID, "sam": callTestSamCompany},
		[]orgboundary.Company{{ID: callTestSubX, Code: "subx", Name: "子公司X", Kind: "subsidiary"}},
		func(v orgboundary.Viewer) bool { return v.Username == "boss" })
}

func expectCallPrincipals(mock sqlmock.Sqlmock, usernames ...string) {
	for _, username := range usernames {
		mock.ExpectQuery(callPrincipalQueryPattern).WithArgs(username).
			WillReturnRows(callPrincipalRows(username, "employee", "", true, true, true))
	}
}

func TestCallCompanyBoundaryExplicitParticipants(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc := &Service{db: db, boundary: callTestBoundary()}
	ctx := context.Background()

	expectCallPrincipals(mock, "alice", "sam")
	if err := svc.validateActiveCallParticipants(ctx, "alice", []string{"alice", "sam"}); !errors.Is(err, errCallCrossCompany) {
		t.Errorf("和别家公司的人通话应拒, got %v", err)
	}
	expectCallPrincipals(mock, "alice", "bob")
	if err := svc.validateActiveCallParticipants(ctx, "alice", []string{"alice", "bob"}); err != nil {
		t.Errorf("对照:和本公司的人通话应放行, got %v", err)
	}
	expectCallPrincipals(mock, "boss", "sam")
	if err := svc.validateActiveCallParticipants(ctx, "boss", []string{"boss", "sam"}); err != nil {
		t.Errorf("对照:view_all 可和别家公司的人通话, got %v", err)
	}
}

func TestCallCompanyBoundaryInferredParticipants(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc := &Service{db: db, boundary: callTestBoundary()}
	expectCallPrincipals(mock, "alice", "bob", "sam")
	got, err := svc.filterActiveCallParticipants(context.Background(), "alice", []string{"bob", "sam"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "bob" {
		t.Errorf("推断参与人应只剩本公司的 bob, got %v", got)
	}
}
