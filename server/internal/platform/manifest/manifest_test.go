package manifest

import (
	"strings"
	"testing"
)

func TestManifestValidateAcceptsValidManifest(t *testing.T) {
	m := Manifest{
		ID:      "crm-service",
		Name:    "客户管理",
		Type:    TypeUIApp,
		Version: "0.1.0",
		Health:  "healthz",
		Entry:   "",
		Menus: []MenuItem{
			{
				Key:   "crm.customers",
				Label: "客户",
				Path:  "customers",
				Children: []MenuItem{
					{Key: "crm.customers.detail", Label: "客户详情", Path: "/customers/detail"},
				},
			},
		},
	}

	if err := m.Validate(); err != nil {
		t.Fatalf("Validate() returned error: %v", err)
	}
	if got := m.HealthPath(); got != "/healthz" {
		t.Fatalf("HealthPath() = %q, want /healthz", got)
	}
	if got := m.EntryPath(); got != "/" {
		t.Fatalf("EntryPath() = %q, want /", got)
	}
}

func TestManifestValidateRejectsBadID(t *testing.T) {
	m := Manifest{
		ID:   "CRM Service",
		Name: "客户管理",
		Type: TypeUIApp,
	}

	err := m.Validate()
	if err == nil {
		t.Fatal("Validate() returned nil, want invalid id error")
	}
	if !strings.Contains(err.Error(), "lowercase letters") {
		t.Fatalf("Validate() error = %q, want lowercase id guidance", err.Error())
	}
}

func TestManifestValidateRejectsInvalidNestedMenu(t *testing.T) {
	m := Manifest{
		ID:   "crm",
		Name: "客户管理",
		Type: TypeUIApp,
		Menus: []MenuItem{
			{
				Key:   "crm.customers",
				Label: "客户",
				Path:  "/customers",
				Children: []MenuItem{
					{Key: "crm.customers.detail", Label: "客户详情"},
				},
			},
		},
	}

	err := m.Validate()
	if err == nil {
		t.Fatal("Validate() returned nil, want nested menu path error")
	}
	if !strings.Contains(err.Error(), "path is required") {
		t.Fatalf("Validate() error = %q, want path error", err.Error())
	}
}

func TestNormalizeBaseURLAndJoinURL(t *testing.T) {
	base, err := NormalizeBaseURL(" https://example.com/root/?debug=1#frag ")
	if err != nil {
		t.Fatalf("NormalizeBaseURL() returned error: %v", err)
	}

	if got := base.String(); got != "https://example.com/root" {
		t.Fatalf("NormalizeBaseURL() = %q, want https://example.com/root", got)
	}
	if got := JoinURL(base, "api/menu"); got != "https://example.com/root/api/menu" {
		t.Fatalf("JoinURL() = %q, want https://example.com/root/api/menu", got)
	}
}

func TestNormalizeBaseURLRejectsUnsupportedScheme(t *testing.T) {
	if _, err := NormalizeBaseURL("ftp://example.com"); err == nil {
		t.Fatal("NormalizeBaseURL() returned nil error, want unsupported scheme error")
	}
}

func TestManifestValidatesToolProviderContract(t *testing.T) {
	m := Manifest{
		ID: "attendance-tools", Name: "Attendance Tools", Type: TypeIntegration,
		ToolProvider: &ToolProviderContract{Protocol: "mcp", Transport: "streamable_http", Endpoint: "/mcp"},
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("valid tool provider rejected: %v", err)
	}
	m.ToolProvider.Transport = "stdio"
	if err := m.Validate(); err == nil {
		t.Fatal("stdio provider should be rejected from remote app manifest")
	}
}

func TestManifestValidatesEvidenceContractFieldsAsAGroup(t *testing.T) {
	base := Manifest{ID: "notes", Name: "Notes", Type: TypeIntegration}
	valid := base
	valid.API = APIContract{
		EvidenceContracts: "/agent/evidence-contracts.json", EvidenceContractsVersion: "jclaw.evidence_contracts.v1", EvidenceContractsRevision: "r1",
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid Evidence contract fields rejected: %v", err)
	}
	partialValues := []APIContract{
		{EvidenceContracts: "/agent/evidence-contracts.json"},
		{EvidenceContractsVersion: "jclaw.evidence_contracts.v1"},
		{EvidenceContractsRevision: "r1"},
		{EvidenceContracts: "/agent/evidence-contracts.json", EvidenceContractsVersion: "jclaw.evidence_contracts.v1"},
	}
	for index, api := range partialValues {
		candidate := base
		candidate.API = api
		if err := candidate.Validate(); err == nil || !strings.Contains(err.Error(), "all empty or all present") {
			t.Fatalf("partial Evidence fields case %d error=%v", index, err)
		}
	}
}

func TestManifestRejectsNonLocalEvidenceContractPath(t *testing.T) {
	for _, path := range []string{"agent/evidence-contracts.json", "//evil.example/contracts.json", "/contracts.json?redirect=evil"} {
		m := Manifest{ID: "notes", Name: "Notes", Type: TypeIntegration, API: APIContract{
			EvidenceContracts: path, EvidenceContractsVersion: "jclaw.evidence_contracts.v1", EvidenceContractsRevision: "r1",
		}}
		if err := m.Validate(); err == nil {
			t.Fatalf("unsafe Evidence contract path %q accepted", path)
		}
	}
}

func TestManifestValidatesEvalCaseFieldsAsAGroup(t *testing.T) {
	base := Manifest{ID: "notes", Name: "Notes", Type: TypeIntegration}
	valid := base
	valid.API = APIContract{
		EvalCases: "/agent/eval-cases.json", EvalCasesVersion: AppEvalCasesSchemaVersion, EvalCasesRevision: "r1",
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid eval case fields rejected: %v", err)
	}
	partialValues := []APIContract{
		{EvalCases: "/agent/eval-cases.json"},
		{EvalCasesVersion: AppEvalCasesSchemaVersion},
		{EvalCasesRevision: "r1"},
		{EvalCases: "/agent/eval-cases.json", EvalCasesVersion: AppEvalCasesSchemaVersion},
	}
	for index, api := range partialValues {
		candidate := base
		candidate.API = api
		if err := candidate.Validate(); err == nil || !strings.Contains(err.Error(), "all empty or all present") {
			t.Fatalf("partial eval fields case %d error=%v", index, err)
		}
	}
}

func TestManifestRejectsInvalidEvalCaseContract(t *testing.T) {
	tests := []struct {
		name     string
		path     string
		version  string
		revision string
	}{
		{name: "relative path", path: "agent/eval-cases.json", version: AppEvalCasesSchemaVersion, revision: "r1"},
		{name: "network path", path: "//evil.example/eval-cases.json", version: AppEvalCasesSchemaVersion, revision: "r1"},
		{name: "query", path: "/eval-cases.json?redirect=evil", version: AppEvalCasesSchemaVersion, revision: "r1"},
		{name: "unknown version", path: "/agent/eval-cases.json", version: "jclaw.agent.app-eval-cases.v2", revision: "r1"},
		{name: "control in revision", path: "/agent/eval-cases.json", version: AppEvalCasesSchemaVersion, revision: "r1\nnext"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			candidate := Manifest{ID: "notes", Name: "Notes", Type: TypeIntegration, API: APIContract{
				EvalCases: test.path, EvalCasesVersion: test.version, EvalCasesRevision: test.revision,
			}}
			if err := candidate.Validate(); err == nil {
				t.Fatal("invalid eval case contract accepted")
			}
		})
	}
}
