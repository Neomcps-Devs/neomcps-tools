package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestGeneratedCallSendsBodyQueryAndHeader(t *testing.T) {
	var got *http.Request
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		b, _ := io.ReadAll(r.Body)
		body = nil
		_ = json.Unmarshal(b, &body)
		_, _ = io.WriteString(w, `{"id":"0193f6a2-1000-7000-8000-000000000001","status":"queued","unknownField":1}`)
	}))
	defer srv.Close()
	c := newClient(t, srv, nil)

	b, _, err := c.StartBuild(context.Background(), &StartBuildRequest{DomainID: Ptr("0193f6a2-d000-7000-8000-000000000001"),
		Autonomy: Ptr("")}, &StartBuildParams{IdempotencyKey: "0193f6a2-ffff-7000-8000-000000000001"})
	if err != nil {
		t.Fatal(err)
	}
	if b.Status != "queued" || got.Method != http.MethodPost || got.URL.Path != "/v1/builds" ||
		got.Header.Get("Idempotency-Key") != "0193f6a2-ffff-7000-8000-000000000001" {
		t.Fatalf("build %+v, request %s %s %v", b, got.Method, got.URL, got.Header)
	}
	if len(body) != 2 || body["domainId"] != "0193f6a2-d000-7000-8000-000000000001" || body["autonomy"] != "" {
		t.Fatalf("body = %v: only the fields set are sent, an empty one too", body)
	}

	if _, _, err := c.StartBuild(context.Background(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(body) != 0 || got.Header.Get("Idempotency-Key") != "" {
		t.Fatalf("a call without body or params sent %v %v", body, got.Header)
	}

	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if _, _, err := c.ListDomains(context.Background(), "wren slot", &ListDomainsParams{IncludeDrafts: true, PageSize: 2,
		PageToken: "2"}); err != nil {
		t.Fatal(err)
	}
	if got.URL.EscapedPath() != "/v1/orgs/wren%20slot/workspaces" ||
		got.URL.RawQuery != "includeDrafts=true&pageSize=2&pageToken=2" {
		t.Fatalf("request %s", got.URL)
	}
	if _, _, err := c.ListAuditEvents(context.Background(), "wrenslot", &ListAuditEventsParams{StartTime: since,
		ExcludeActions: []string{"audit.viewed", "audit.exported"}}); err != nil {
		t.Fatal(err)
	}
	if got.URL.RawQuery != "excludeActions=audit.viewed&excludeActions=audit.exported&startTime=2026-12-01T00%3A00%3A00Z" {
		t.Fatalf("query = %s", got.URL.RawQuery)
	}
}

func TestGeneratedCallRefusesAnAnswerItCannotRead(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"membersCount":"many"}`)
	}))
	defer srv.Close()
	_, resp, err := newClient(t, srv, nil).GetOrganization(context.Background(), "wrenslot")
	if err == nil || resp == nil {
		t.Fatalf("err = %v, resp = %v", err, resp)
	}
}
