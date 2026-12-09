package sessionstate

import (
	"context"
	"database/sql/driver"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestRegisterWorksWithExpandedPerDeviceSchema(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectExec("UPDATE active_login_sessions SET").
		WithArgs("alice", "macos", "mac-1", "sid-1", "qr-login", "JClaw macOS", "ua", "192.0.2.1", sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("INSERT INTO active_login_sessions").
		WithArgs("alice", "macos", "mac-1", "sid-1", "qr-login", "JClaw macOS", "ua", "192.0.2.1", sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	err = Register(context.Background(), db, ActiveSession{Username: "alice", Platform: "macos", DeviceID: "mac-1", SessionID: "sid-1", AuthMethod: "qr-login", ClientName: "JClaw macOS", UserAgent: "ua", IP: "192.0.2.1", ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if err = mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRegisterFallsBackToLegacyTwoColumnConstraint(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	args := []driver.Value{"alice", "macos", "mac-2", "sid-2", "qr-login", "JClaw macOS", "ua", "192.0.2.2", sqlmock.AnyArg()}
	mock.ExpectExec("UPDATE active_login_sessions SET").WithArgs(args...).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("INSERT INTO active_login_sessions").WithArgs(args...).WillReturnError(errors.New("duplicate key value violates unique constraint active_login_sessions_username_platform_key"))
	mock.ExpectExec("UPDATE active_login_sessions SET").WithArgs(args...).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`(?s)UPDATE active_login_sessions SET.*device_id = \$3,.*WHERE username=\$1 AND platform=\$2`).WithArgs(args...).WillReturnResult(sqlmock.NewResult(0, 1))
	err = Register(context.Background(), db, ActiveSession{Username: "alice", Platform: "macos", DeviceID: "mac-2", SessionID: "sid-2", AuthMethod: "qr-login", ClientName: "JClaw macOS", UserAgent: "ua", IP: "192.0.2.2", ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if err = mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestClientIPSpoofedForwardingHeadersAreIgnoredFromUntrustedPeer(t *testing.T) {
	req := httptest.NewRequest("POST", "http://example.test/api/auth/qr/challenges", nil)
	req.RemoteAddr = "198.51.100.42:4321"
	req.Header.Set("Forwarded", `for=203.0.113.8`)
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	info := ClientInfoFromRequestWithTrustedProxies(req, "web", "browser", "Chrome", "qr-login", "127.0.0.1/32", "X-Forwarded-For")
	if info.IP != "198.51.100.42" {
		t.Fatalf("ip=%q", info.IP)
	}
}

func TestExportedClientIPProdChainIgnoresForgedFirstHop(t *testing.T) {
	req := httptest.NewRequest("POST", "http://example.test/api/desktop/login", nil)
	req.RemoteAddr = "127.0.0.1:41000"
	req.Header.Set("X-Forwarded-For", "1.1.1.1, 203.0.113.9, 127.0.0.1")
	if got := ClientIP(req, "127.0.0.1/32,::1/128", "X-Forwarded-For"); got != "203.0.113.9" {
		t.Fatalf("ip=%q want 203.0.113.9", got)
	}
	if got := ClientIP(nil, "127.0.0.1/32", "X-Forwarded-For"); got != "" {
		t.Fatalf("nil request ip=%q", got)
	}
}

func TestClientIPTrustedProxyStripsSpoofedLeftmostAddress(t *testing.T) {
	req := httptest.NewRequest("POST", "http://example.test/api/auth/qr/challenges", nil)
	req.RemoteAddr = "192.0.2.10:4321"
	req.Header.Set("X-Forwarded-For", "203.0.113.99, 198.51.100.42, 192.0.2.9")
	req.Header.Set("Forwarded", `for=192.0.2.250`)
	info := ClientInfoFromRequestWithTrustedProxies(req, "web", "browser", "Chrome", "qr-login", "192.0.2.0/24", "X-Forwarded-For")
	if info.IP != "198.51.100.42" {
		t.Fatalf("ip=%q", info.IP)
	}
}

func TestClientIPTrustedProxyParsesForwardedIPv6(t *testing.T) {
	req := httptest.NewRequest("POST", "http://example.test/api/auth/qr/challenges", nil)
	req.RemoteAddr = "127.0.0.1:4321"
	req.Header.Set("Forwarded", `for="[2001:db8::7]:4711";proto=https`)
	req.Header.Set("X-Forwarded-For", "192.0.2.250")
	info := ClientInfoFromRequestWithTrustedProxies(req, "web", "browser", "Chrome", "qr-login", "127.0.0.1/32", "Forwarded")
	if info.IP != "2001:db8::7" {
		t.Fatalf("ip=%q", info.IP)
	}
}

func TestRegisterHandlesConcurrentInsertOnPerDeviceSchema(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	args := []driver.Value{"alice", "web", "browser-1", "sid-2", "qr-login", "Chrome", "ua", "192.0.2.3", sqlmock.AnyArg()}
	mock.ExpectExec("UPDATE active_login_sessions SET").WithArgs(args...).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("INSERT INTO active_login_sessions").WithArgs(args...).WillReturnError(errors.New("duplicate key value violates unique constraint idx_active_login_sessions_user_platform_device"))
	mock.ExpectExec("UPDATE active_login_sessions SET").WithArgs(args...).WillReturnResult(sqlmock.NewResult(0, 1))
	err = Register(context.Background(), db, ActiveSession{Username: "alice", Platform: "web", DeviceID: "browser-1", SessionID: "sid-2", AuthMethod: "qr-login", ClientName: "Chrome", UserAgent: "ua", IP: "192.0.2.3", ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if err = mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRegisterNeverTakesOverAnotherDeviceOnPerDeviceConflict(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	args := []driver.Value{"alice", "web", "openmuse-1", "sid-3", "password", "", "ua", "192.0.2.4", sqlmock.AnyArg()}
	mock.ExpectExec("UPDATE active_login_sessions SET").WithArgs(args...).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("INSERT INTO active_login_sessions").WithArgs(args...).WillReturnError(errors.New(`duplicate key value violates unique constraint "idx_active_login_sessions_user_platform_device"`))
	mock.ExpectExec("UPDATE active_login_sessions SET").WithArgs(args...).WillReturnResult(sqlmock.NewResult(0, 0))
	err = Register(context.Background(), db, ActiveSession{Username: "alice", Platform: "web", DeviceID: "openmuse-1", SessionID: "sid-3", AuthMethod: "password", UserAgent: "ua", IP: "192.0.2.4", ExpiresAt: time.Now().Add(time.Hour)})
	if err == nil || !strings.Contains(err.Error(), "idx_active_login_sessions_user_platform_device") {
		t.Fatalf("err=%v, want the per-device conflict surfaced", err)
	}
	if err = mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestValidateSeparatesDevicesOnSamePlatform(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	mock.ExpectQuery("WHERE username = \\$1 AND platform = \\$2 AND device_id = \\$3").WithArgs("alice", "web", "browser-b").WillReturnRows(sqlmock.NewRows([]string{"session_id", "expires_at", "revoked_at"}).AddRow("sid-b", now.Add(time.Hour), nil))
	result, err := Validate(context.Background(), db, "alice", "web", "browser-b", "sid-b", now)
	if err != nil || !result.Active {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if err = mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyMissingDeviceIdentityIsNotEnforced(t *testing.T) {
	db, _, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	result, err := Validate(context.Background(), db, "alice", "web", "", "legacy-sid", time.Now())
	if err != nil || !result.Active || result.Reason != "legacy_session" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}
