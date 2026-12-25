package neotest

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// TestScansArePublic: the scan routes answer as neo's PUBLIC rules do. Without an Authorization header they are
// answered, a credential neo does not know is refused with 401, and one it knows is answered; org_id needs a sign-in.
func TestScansArePublic(t *testing.T) {
	srv := New(t)
	const key = "neo_pat_0123456789abcdefghijABCDEFGHIJ0123456789abc"
	srv.APIKeys = map[string][]string{key: ReadOnly}
	call := func(method, path, authorization, body string) (int, map[string]any) {
		t.Helper()
		req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp.StatusCode, out
	}

	code, scan := call("POST", "/v1/scans", "", `{"url":"shop.wrenslot.test"}`)
	id, _ := scan["id"].(string)
	if code != http.StatusOK || id == "" || scan["status"] != "queued" {
		t.Fatalf("StartScan without a credential: %d %v", code, scan)
	}
	for range 2 { // running at the first read, finished at the second
		if code, scan = call("GET", "/v1/scans/"+id, "", ""); code != http.StatusOK {
			t.Fatalf("GetScan without a credential: %d %v", code, scan)
		}
	}
	if code, scan = call("GET", "/v1/score/shop.wrenslot.test", "", ""); code != http.StatusOK ||
		scan["score"] != float64(ScanScore) {
		t.Fatalf("GetScoreReport without a credential: %d %v", code, scan)
	}

	for _, c := range []struct{ method, path, body string }{
		{"POST", "/v1/scans", `{"url":"docs.wrenslot.test"}`},
		{"GET", "/v1/scans/" + id, ""},
		{"GET", "/v1/score/shop.wrenslot.test", ""},
	} {
		if code, out := call(c.method, c.path, "Bearer neo_pat_unknown", c.body); code != http.StatusUnauthorized {
			t.Errorf("%s %s with an unknown credential: %d %v, want 401", c.method, c.path, code, out)
		}
		if code, out := call(c.method, c.path, "Bearer "+key, c.body); code != http.StatusOK {
			t.Errorf("%s %s with a known credential: %d %v", c.method, c.path, code, out)
		}
	}

	org := `{"url":"blog.wrenslot.test","orgId":"` + OrgID + `"}`
	if code, out := call("POST", "/v1/scans", "", org); code != http.StatusUnauthorized {
		t.Errorf("StartScan with org_id and no credential: %d %v, want 401", code, out)
	}
	if code, out := call("POST", "/v1/scans", "Bearer "+key, org); code != http.StatusBadRequest {
		t.Errorf("StartScan with org_id and an API key: %d %v, want 400", code, out)
	}
	// The unknown credential never reached StartScan.
	if n := len(srv.ScanRequests()); n != 4 {
		t.Errorf("StartScan received %d bodies, want 4", n)
	}
}
