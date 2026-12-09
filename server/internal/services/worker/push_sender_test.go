package worker

import "testing"

func TestAPNSHostPrefersTokenEnvironment(t *testing.T) {
	svc := &Service{config: Config{APNSProduction: true}}

	if got := svc.apnsHostForToken(PushTokenRecord{Environment: "development"}); got != apnsSandboxHost {
		t.Fatalf("development token host = %q, want %q", got, apnsSandboxHost)
	}
	if got := svc.apnsHostForToken(PushTokenRecord{Environment: "production"}); got != apnsProductionHost {
		t.Fatalf("production token host = %q, want %q", got, apnsProductionHost)
	}
	if got := svc.apnsHostForToken(PushTokenRecord{}); got != apnsProductionHost {
		t.Fatalf("legacy token host = %q, want config default %q", got, apnsProductionHost)
	}
}
