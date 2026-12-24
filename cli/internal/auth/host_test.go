package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParseHost(t *testing.T) {
	ok := []struct{ in, want string }{
		{"", DefaultHost},
		{"app.neomcps.com", "https://app.neomcps.com"},
		{"https://app.neomcps.com/", "https://app.neomcps.com"},
		{"  https://App.Neomcps.com  ", "https://app.neomcps.com"},
		{"https://neo.wrenslot.test:8443", "https://neo.wrenslot.test:8443"},
		{"https://app.neomcps.com:443", "https://app.neomcps.com"},
		{"http://localhost:80", "http://localhost"},
		{"http://localhost:24000", "http://localhost:24000"},
		{"http://app.neo.localhost:24080", "http://app.neo.localhost:24080"},
		{"http://127.0.0.1:8080", "http://127.0.0.1:8080"},
		{"http://[::1]:8080", "http://[::1]:8080"},
	}
	for _, tc := range ok {
		u, err := ParseHost(tc.in)
		if err != nil {
			t.Errorf("ParseHost(%q): %v", tc.in, err)
			continue
		}
		if got := u.String(); got != tc.want {
			t.Errorf("ParseHost(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	bad := []struct{ in, want string }{
		{"http://app.neomcps.com", "use https"},
		{"http://10.0.0.5:8080", "use https"},
		{"ftp://app.neomcps.com", "https://"},
		{"https://", "no host name"},
		{"https://user:secret@app.neomcps.com", "credentials do not belong"},
		{"https://app.neomcps.com/?x=1", "without a query"},
		{"https://neo.wrenslot.test/api/", "without a path"},
	}
	for _, tc := range bad {
		_, err := ParseHost(tc.in)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("ParseHost(%q) error = %v, want it to mention %q", tc.in, err, tc.want)
		}
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("ParseHost(%q) error shows the password: %v", tc.in, err)
		}
	}
}

func TestNewHTTPClientDoesNotFollowRedirects(t *testing.T) {
	followed := false
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("/elsewhere", func(http.ResponseWriter, *http.Request) { followed = true })
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := NewHTTPClient(nil, time.Second)
	resp, err := c.Post(srv.URL+"/oauth/token", "application/x-www-form-urlencoded", strings.NewReader("a=1"))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusTemporaryRedirect || followed || c.Jar != nil {
		t.Fatalf("status %d, followed %v", resp.StatusCode, followed)
	}
}
