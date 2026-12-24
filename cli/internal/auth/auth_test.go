package auth

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// testKey has the shape of a neo personal access token; it is not a real key.
const testKey = "neo_pat_0123456789abcdefghijABCDEFGHIJ0123456789abc"

func TestNewAPIKeyChecksShape(t *testing.T) {
	if _, err := NewAPIKey("neo_sa_0123456789abcdefghijABCDEFGHIJ0123456789abc", EnvAPIKey); err != nil {
		t.Fatalf("service key: %v", err)
	}
	for _, bad := range []string{"sk-live-1234", "", "neo_pat_abc def", "neo_pat_" + strings.Repeat("a", 200),
		"neo_ort_0123456789abcdefghijABCDEFGHIJ0123456789abc"} {
		_, err := NewAPIKey(bad, EnvAPIKey)
		if err == nil {
			t.Errorf("NewAPIKey(%q) succeeded", bad)
			continue
		}
		if !strings.Contains(err.Error(), EnvAPIKey) || (bad != "" && strings.Contains(err.Error(), bad)) {
			t.Errorf("NewAPIKey(%q) error %q: should name the source and never echo the value", bad, err)
		}
	}
}

func TestNewAPIKeyRefusesOAuthTokens(t *testing.T) {
	k, err := NewAPIKey(testKey, EnvAPIKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := Provider(k).(Refresher); ok {
		t.Fatal("an API key cannot be refreshed")
	}
	for _, tok := range []string{"neo_oat_0123456789abcdefghijABCDEFGHIJ0123456789abc",
		"neo_ort_0123456789abcdefghijABCDEFGHIJ0123456789abc"} {
		_, err = NewAPIKey(tok, EnvAPIKey)
		if err == nil || !strings.Contains(err.Error(), "holds an OAuth token, not an API key") ||
			strings.Contains(err.Error(), tok) {
			t.Errorf("NewAPIKey(%.8s...): %v", tok, err)
		}
	}
}

func TestNoCredentialsMessages(t *testing.T) {
	err := error(&NoCredentialsError{Host: DefaultHost})
	if !errors.Is(err, ErrNoCredentials) || err.Error() != "no credentials for https://app.neomcps.com: run "+
		"`neomcps login`, or set NEOMCPS_API_KEY to a neo API key" {
		t.Fatalf("err = %v", err)
	}
	err = &SignInEndedError{Profile: "wrenslot", Login: "neomcps login --org wrenslot"}
	if !errors.Is(err, ErrNoCredentials) || !strings.Contains(err.Error(), "run `neomcps login --org wrenslot`") {
		t.Fatalf("err = %v", err)
	}
}

func TestTokenNeverPrintsTheSecret(t *testing.T) {
	tok := Token{Scheme: "Bearer", Value: testKey, Source: EnvAPIKey}
	for _, f := range []string{"%v", "%+v", "%#v", "%s"} {
		if s := fmt.Sprintf(f, tok); strings.Contains(s, testKey) {
			t.Errorf("%s shows the secret: %s", f, s)
		}
	}
	if s := fmt.Sprintf("%v", []Token{tok}); strings.Contains(s, testKey) {
		t.Errorf("a slice of tokens shows the secret: %s", s)
	}
}

func TestTokenExpired(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	if (Token{}).Expired(now) {
		t.Fatal("a token without expiry expired")
	}
	if !(Token{Expiry: now}).Expired(now) || (Token{Expiry: now.Add(time.Minute)}).Expired(now) {
		t.Fatal("expiry is wrong")
	}
}
