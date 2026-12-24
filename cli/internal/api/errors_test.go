package api

import (
	"net/http"
	"net/url"
	"testing"
	"time"
)

func decode(t *testing.T, status int, header http.Header, body string) *Error {
	t.Helper()
	if header == nil {
		header = http.Header{}
	}
	base, _ := url.Parse("https://app.neomcps.com")
	return decodeError(&http.Response{StatusCode: status, Header: header}, []byte(body), base)
}

func TestDecodeErrorRefusal(t *testing.T) {
	e := decode(t, http.StatusForbidden, http.Header{"X-Request-Id": {"req-42"}}, `{
	  "code": 7,
	  "message": "API keys can't do this. Use the app.",
	  "details": [{"@type": "type.googleapis.com/neo.v1.Refusal", "reason": "api_key_not_allowed",
	    "message": "API keys can't do this. Use the app.", "actionLabel": "", "actionPath": "", "params": {}}]
	}`)
	if !e.HasStatus || e.Code != 7 || e.CodeName() != "permission_denied" {
		t.Fatalf("status = %v %d %q", e.HasStatus, e.Code, e.CodeName())
	}
	if e.Refusal == nil || e.Refusal.Reason != "api_key_not_allowed" {
		t.Fatalf("refusal = %+v", e.Refusal)
	}
	if e.RequestID != "req-42" || e.ActionURL != "" {
		t.Fatalf("request id %q, action %q", e.RequestID, e.ActionURL)
	}
	if got, want := e.Error(), "API keys can't do this. Use the app. (HTTP 403, api_key_not_allowed)"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}

func TestDecodeErrorPlanRefusal(t *testing.T) {
	e := decode(t, http.StatusForbidden, nil, `{"code": 7, "message": "Your plan has 1 domain. See plans to add more.",
	  "details": [{"@type": "type.googleapis.com/neo.v1.Refusal", "reason": "plan_limit",
	    "message": "Your plan has 1 domain.", "actionLabel": "See plans",
	    "actionPath": "/o/wrenslot/settings/billing?plan=pro", "params": {"org": "Wrenslot"},
	    "plan": {"reason": "plan_limit", "key": "domains", "limit": "1", "used": "1", "planId": "free",
	      "planName": "Free", "upgradePlanId": "pro", "contactSales": false, "resetsAt": null,
	      "canManageBilling": true}}]}`)
	if e.Refusal == nil || e.Refusal.Plan == nil {
		t.Fatalf("refusal = %+v", e.Refusal)
	}
	if p := e.Refusal.Plan; p.Limit != 1 || p.Used != 1 || p.UpgradePlanID != "pro" || !p.CanManageBilling {
		t.Fatalf("plan = %+v", p)
	}
	if want := "https://app.neomcps.com/o/wrenslot/settings/billing?plan=pro"; e.ActionURL != want {
		t.Fatalf("ActionURL = %q, want %q", e.ActionURL, want)
	}
	if e.Reason() != "plan_limit" {
		t.Fatalf("Reason() = %q", e.Reason())
	}
}

func TestDecodeErrorQuotaAndRetryAfter(t *testing.T) {
	e := decode(t, http.StatusTooManyRequests, nil, `{"code": 8, "message": "Too many builds. Try again later.",
	  "details": [{"@type": "type.googleapis.com/neo.v1.QuotaExceeded", "kind": "build", "limit": 3,
	    "windowSeconds": "3600", "retryAt": "2026-12-23T12:00:00Z", "retryAfterSeconds": "720"}]}`)
	if e.Quota == nil || e.Quota.Kind != "build" || e.Quota.Limit != 3 || e.Quota.WindowSeconds != 3600 {
		t.Fatalf("quota = %+v", e.Quota)
	}
	if e.RetryAfter != 720*time.Second {
		t.Fatalf("RetryAfter = %s (from the detail)", e.RetryAfter)
	}

	h := http.Header{"Retry-After": {"30"}}
	e = decode(t, http.StatusTooManyRequests, h, `{"code": 8, "message": "Slow down.", "details": []}`)
	if e.RetryAfter != 30*time.Second || e.CodeName() != "resource_exhausted" {
		t.Fatalf("RetryAfter = %s, code %q", e.RetryAfter, e.CodeName())
	}
}

func TestDecodeErrorInfo(t *testing.T) {
	e := decode(t, http.StatusPreconditionFailed, nil, `{"code": 9, "message": "The preview expired.",
	  "details": [{"@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": "preview_expired", "domain": "neo"}]}`)
	if e.Info == nil || e.Info.Domain != "neo" || e.Reason() != "preview_expired" {
		t.Fatalf("info = %+v, reason %q", e.Info, e.Reason())
	}
}

func TestDecodeErrorWithoutNeoBody(t *testing.T) {
	e := decode(t, http.StatusBadGateway, nil, "<html><body>bad gateway</body></html>")
	if e.HasStatus || e.Message != "Bad gateway" || e.Reason() != "" {
		t.Fatalf("error = %+v", e)
	}
	if got, want := e.Error(), "Bad gateway (HTTP 502)"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
	if string(e.Body) != "<html><body>bad gateway</body></html>" {
		t.Fatalf("body not kept: %q", e.Body)
	}

	e = decode(t, http.StatusNotFound, nil, `{"code": 5, "message": "", "details": []}`)
	if e.Message != "Not found" || e.CodeName() != "not_found" {
		t.Fatalf("empty message: %+v", e)
	}
}

func TestActionURLStaysOnHost(t *testing.T) {
	base, _ := url.Parse("https://app.neomcps.com")
	for _, p := range []string{"https://wrenslot.test/x", "//wrenslot.test/x", "settings", ""} {
		if got := actionURL(base, p); got != "" {
			t.Errorf("actionURL(%q) = %q, want none", p, got)
		}
	}
}

func TestParseRetryAfterDate(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	if got := parseRetryAfter(now.Add(90*time.Second).Format(http.TimeFormat), now); got != 90*time.Second {
		t.Fatalf("date form = %s", got)
	}
	if got := parseRetryAfter("soon", now); got != 0 {
		t.Fatalf("unreadable = %s", got)
	}
}
