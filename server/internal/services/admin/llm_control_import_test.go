package admin

import "testing"

func TestIsMaskedSecret(t *testing.T) {
	cases := map[string]bool{
		"":                  false,
		"sk-realkey123456":  false,
		"deepseek-plainkey": false,
		"***":               true,
		"sk-1…345":          true,
		"abcd…xyz":          true,
	}
	for in, want := range cases {
		if got := isMaskedSecret(in); got != want {
			t.Errorf("isMaskedSecret(%q)=%v want %v", in, got, want)
		}
	}

	for _, key := range []string{"sk-1234567890abcdef", "supersecretkey"} {
		if m := maskSecret(key); !isMaskedSecret(m) {
			t.Errorf("maskSecret(%q)=%q not recognized as masked", key, m)
		}
	}
}

func TestProviderKeyFromBase(t *testing.T) {
	cases := map[string]string{
		"https://api.openai.com/v1":                   "api-openai-com",
		"https://llm.example.com/v1/chat/completions": "llm-example-com",
		"api.example.org/v1":                          "api-example-org",
	}
	for base, want := range cases {
		if got := providerKeyFromBase(base); got != want {
			t.Errorf("providerKeyFromBase(%q)=%q want %q", base, got, want)
		}
	}

	if got := providerKeyFromBase("https://llm.example.net:8080/v1"); got == "" || got == "provider" {
		t.Errorf("unknown host slug should sanitize host, got %q", got)
	}
}

func TestHostOf(t *testing.T) {
	if h := hostOf("https://api.deepseek.com/v1/chat/completions"); h != "api.deepseek.com" {
		t.Errorf("hostOf full url = %q", h)
	}
	if h := hostOf("api.example.org/v1"); h != "api.example.org" {
		t.Errorf("hostOf schemeless = %q", h)
	}
	if h := hostOf(""); h != "" {
		t.Errorf("hostOf empty = %q", h)
	}
}
