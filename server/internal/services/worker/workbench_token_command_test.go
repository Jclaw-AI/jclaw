package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestWorkbenchTokenGenerateOnly(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := RunWorkbenchTokenCommand(context.Background(), []string{"-generate-only"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	token := strings.TrimSpace(stdout.String())
	if !strings.HasPrefix(token, "wbjc_") || len(token) < 40 || strings.Contains(token, "\n") {
		t.Fatalf("stdout 应只有一行令牌: %q", stdout.String())
	}
	sum := sha256.Sum256([]byte(token))
	if !strings.Contains(stderr.String(), "sha256: "+hex.EncodeToString(sum[:])) || !strings.Contains(stderr.String(), "hint:   wbjc_…"+token[len(token)-4:]) {
		t.Fatalf("stderr 应给出对得上的 sha256 与 hint: %s", stderr.String())
	}
	if strings.Contains(stderr.String(), token) {
		t.Fatal("明文不应出现在 stderr")
	}
}

func TestWorkbenchTokenUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"-generate-only", "-list"},
		{"-token-sha256", "not-hex", "-token-hint", "wbjc_…abcd", "-issued-by", "ops"},
		{"-token-sha256", strings.Repeat("a", 64), "-token-hint", "wbjc_…abcd"},
		{"-token-sha256", strings.Repeat("a", 64), "-token-hint", "wbjc_…abcd", "-issued-by", "ops", "-days", "0"},
		{"-revoke", "not-a-uuid", "-issued-by", "ops"},
		{"-revoke", "11111111-1111-4111-8111-111111111111"},
		{"-list", "extra"},
	} {
		var stdout, stderr bytes.Buffer
		if code := RunWorkbenchTokenCommand(context.Background(), args, &stdout, &stderr); code != 2 {
			t.Errorf("%v 应以 2 退出: %d %s", args, code, stderr.String())
		}
		if stdout.Len() != 0 {
			t.Errorf("%v 用法错误不应往 stdout 写: %q", args, stdout.String())
		}
	}
}
