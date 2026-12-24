package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// vectors is spec/oauth-vectors.json, which the CLI's and the Node SDK's tests both run and neo's authorization
// server agrees with.
type vectors struct {
	Issuer string `json:"issuer"`
	PKCE   struct {
		Octets        []int  `json:"verifier_octets"`
		CodeVerifier  string `json:"code_verifier"`
		CodeChallenge string `json:"code_challenge"`
		Verifiers     []struct {
			Verifier string `json:"verifier"`
			Valid    bool   `json:"valid"`
		} `json:"verifiers"`
	} `json:"pkce"`
	LoopbackRedirects struct {
		Cases []struct {
			Registered string `json:"registered"`
			Presented  string `json:"presented"`
			Match      bool   `json:"match"`
		} `json:"cases"`
	} `json:"loopback_redirects"`
	AuthorizationResponses struct {
		SentState string `json:"sent_state"`
		Cases     []struct {
			Query  string `json:"query"`
			Result string `json:"result"`
			Code   string `json:"code"`
			Error  string `json:"error"`
			Why    string `json:"why"`
		} `json:"cases"`
	} `json:"authorization_responses"`
	Device struct {
		Alphabet              string          `json:"alphabet"`
		AuthorizationResponse json.RawMessage `json:"authorization_response"`
		UserCodes             []struct {
			Entered    string  `json:"entered"`
			Normalized *string `json:"normalized"`
		} `json:"user_codes"`
		Polling struct {
			Cases []struct {
				Interval int      `json:"interval"`
				Answers  []string `json:"answers"`
				Waits    []int    `json:"waits"`
				Result   string   `json:"result"`
			} `json:"cases"`
		} `json:"polling"`
	} `json:"device"`
	TokenResponses struct {
		Cases []struct {
			Status int             `json:"status"`
			Body   json.RawMessage `json:"body"`
			Result string          `json:"result"`
			Scopes []string        `json:"scopes"`
			Error  string          `json:"error"`
			Why    string          `json:"why"`
		} `json:"cases"`
	} `json:"token_responses"`
}

func loadVectors(t *testing.T) vectors {
	t.Helper()
	b, err := os.ReadFile("../../../spec/oauth-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v vectors
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// vectorMetadata is the authorization server of the vectors, whose endpoints are srv's.
func vectorMetadata(v vectors, srv *httptest.Server) *Metadata {
	m := &Metadata{Resource: v.Issuer, Issuer: v.Issuer, ClientID: v.Issuer + clientDocumentPath}
	if srv != nil {
		m.TokenEndpoint = srv.URL + "/oauth/token"
		m.DeviceAuthorizationEndpoint = srv.URL + "/oauth/device"
	}
	return m
}

func TestVectorsPKCE(t *testing.T) {
	v := loadVectors(t).PKCE
	octets := make([]byte, len(v.Octets))
	for i, o := range v.Octets {
		octets[i] = byte(o)
	}
	if got := base64.RawURLEncoding.EncodeToString(octets); got != v.CodeVerifier {
		t.Fatalf("verifier of the octets = %q, want %q", got, v.CodeVerifier)
	}
	if got := pkceChallenge(v.CodeVerifier); got != v.CodeChallenge {
		t.Fatalf("pkceChallenge = %q, want %q", got, v.CodeChallenge)
	}
	// The verifiers the CLI makes are valid under the vectors' rule, checked here against every case first.
	for _, c := range v.Verifiers {
		if validVerifier(c.Verifier) != c.Valid {
			t.Errorf("validVerifier(%q) = %v, want %v", c.Verifier, !c.Valid, c.Valid)
		}
	}
	seen := map[string]bool{}
	for range 100 {
		ver := randomToken()
		if !validVerifier(ver) || seen[ver] {
			t.Fatalf("randomToken() = %q: not a fresh valid verifier", ver)
		}
		seen[ver] = true
	}
}

// validVerifier is RFC 7636's rule: 43 to 128 characters of [A-Za-z0-9-._~].
func validVerifier(s string) bool {
	if len(s) < 43 || len(s) > 128 {
		return false
	}
	return strings.Trim(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~") == ""
}

func TestVectorsLoopbackRedirects(t *testing.T) {
	v := loadVectors(t).LoopbackRedirects
	for _, c := range v.Cases {
		if redirectMatches(c.Registered, c.Presented) != c.Match {
			t.Errorf("redirectMatches(%q, %q) = %v, want %v", c.Registered, c.Presented, !c.Match, c.Match)
		}
	}
	// The redirect the CLI presents matches the one neo's first-party client registers, on whatever port it gets.
	srv := testServer(t)
	var presented []string
	for range 3 {
		_, err := newTestClient().Login(context.Background(), discover(t, srv.URL), LoginOptions{
			OpenBrowser: func(u string) error {
				au, _ := url.Parse(u)
				presented = append(presented, au.Query().Get("redirect_uri"))
				return follow(t, u)
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range presented {
		if !redirectMatches("http://127.0.0.1/callback", p) {
			t.Errorf("the CLI presents %q, which neo would refuse", p)
		}
	}
	if len(presented) != 3 || presented[0] == presented[1] {
		t.Fatalf("presented = %q: each sign-in listens on its own port", presented)
	}
}

// redirectMatches is RFC 8252 section 7.3 as the vectors state it: an exact match, except that a registered loopback
// http URI matches on any port.
func redirectMatches(registered, presented string) bool {
	if registered == presented {
		return true
	}
	r, err1 := url.Parse(registered)
	p, err2 := url.Parse(presented)
	if err1 != nil || err2 != nil || r.Scheme != "http" || p.Scheme != "http" || p.User != nil {
		return false
	}
	loopback := r.Hostname() == "127.0.0.1" || r.Hostname() == "::1" || r.Hostname() == "localhost"
	if !loopback || p.Hostname() != r.Hostname() || strings.Contains(presented, "#") {
		return false
	}
	return p.Path == r.Path && p.RawQuery == r.RawQuery
}

func TestVectorsAuthorizationResponses(t *testing.T) {
	all := loadVectors(t)
	v := all.AuthorizationResponses
	for _, c := range v.Cases {
		q, err := url.ParseQuery(c.Query)
		if err != nil {
			t.Fatal(err)
		}
		code, err := parseAuthorizationResponse(q, v.SentState, all.Issuer)
		var ae *AuthorizationError
		switch c.Result {
		case "code":
			if err != nil || code != c.Code {
				t.Errorf("%s: code %q, err %v", c.Query, code, err)
			}
		case "error":
			if !errors.As(err, &ae) || ae.Code != c.Error || code != "" {
				t.Errorf("%s: err %v, want the authorization error %s", c.Query, err, c.Error)
			}
		case "refused":
			if !errors.Is(err, errRefusedAnswer) || code != "" {
				t.Errorf("%s (%s): code %q, err %v, want it refused", c.Query, c.Why, code, err)
			}
		default:
			t.Fatalf("unknown result %q", c.Result)
		}
	}
}

func TestVectorsDeviceAuthorizationAndUserCodes(t *testing.T) {
	all := loadVectors(t)
	v := all.Device
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.PostForm.Get("client_id") != all.Issuer+clientDocumentPath || r.PostForm.Get("resource") != all.Issuer {
			t.Errorf("device authorization form = %v", r.PostForm)
		}
		_, _ = w.Write(v.AuthorizationResponse)
	}))
	defer srv.Close()
	d, err := newTestClient().authorizeDevice(context.Background(), vectorMetadata(all, srv), nil, "")
	if err != nil {
		t.Fatal(err)
	}
	var want deviceAuthorization
	_ = json.Unmarshal(v.AuthorizationResponse, &want)
	if *d != want {
		t.Fatalf("device authorization = %+v, want %+v", *d, want)
	}
	// The CLI shows the user code as neo sent it; that is a code the person can enter, under the vectors' rule.
	for _, c := range v.UserCodes {
		got, ok := normalizeUserCode(c.Entered, v.Alphabet)
		if c.Normalized == nil && ok || c.Normalized != nil && (!ok || got != *c.Normalized) {
			t.Errorf("normalizeUserCode(%q) = %q, %v; want %v", c.Entered, got, ok, c.Normalized)
		}
	}
	var prompt strings.Builder
	_, err = newTestClient().loginWithCode(context.Background(), vectorMetadata(all, srv), LoginOptions{
		Prompt: &prompt, Sleep: func(context.Context, time.Duration) error { return errors.New("stop") },
	})
	if err == nil || !strings.Contains(prompt.String(), "\n  "+d.UserCode+"\n") {
		t.Fatalf("prompt = %q", prompt.String())
	}
	if _, ok := normalizeUserCode(d.UserCode, v.Alphabet); !ok {
		t.Fatalf("the code shown, %q, cannot be entered", d.UserCode)
	}
}

// normalizeUserCode is the vectors' entry rule: case, spaces and dashes ignored, 8 letters of the alphabet.
func normalizeUserCode(entered, alphabet string) (string, bool) {
	s := strings.ToUpper(strings.NewReplacer(" ", "", "-", "").Replace(entered))
	if len(s) != 8 || strings.Trim(s, alphabet) != "" {
		return "", false
	}
	return s, true
}

func TestVectorsDevicePolling(t *testing.T) {
	all := loadVectors(t)
	for i, c := range all.Device.Polling.Cases {
		answers := slices.Clone(c.Answers)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseForm()
			if r.PostForm.Get("grant_type") != grantDeviceCode || r.PostForm.Get("device_code") != "neo_odc_v" {
				t.Errorf("case %d: poll form = %v", i, r.PostForm)
			}
			a := answers[0]
			answers = answers[1:]
			w.Header().Set("Content-Type", "application/json")
			if a == "token" {
				_, _ = w.Write([]byte(`{"access_token":"neo_oat_v","token_type":"Bearer","expires_in":3600,` +
					`"refresh_token":"neo_ort_v","scope":"org.read"}`))
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"` + a + `"}`))
		}))
		var waits []int
		wait := func(_ context.Context, d time.Duration) error {
			waits = append(waits, int(d/time.Second))
			return nil
		}
		d := &deviceAuthorization{DeviceCode: "neo_odc_v", ExpiresIn: 600, Interval: int64(c.Interval)}
		r, err := newTestClient().pollDevice(context.Background(), vectorMetadata(all, srv), d, wait)
		srv.Close()
		if !slices.Equal(waits, c.Waits) || len(answers) != 0 {
			t.Errorf("case %d: waits %v, want %v; %d answers unused", i, waits, c.Waits, len(answers))
		}
		var oe *OAuthError
		switch c.Result {
		case "token":
			if err != nil || r.Tokens.AccessToken != "neo_oat_v" {
				t.Errorf("case %d: %+v, %v", i, r, err)
			}
		case "denied", "expired", "error":
			last := c.Answers[len(c.Answers)-1]
			if want, ok := map[string]string{"denied": "access_denied", "expired": "expired_token"}[c.Result]; ok &&
				want != last {
				t.Fatalf("case %d: result %s ends with %s", i, c.Result, last)
			}
			if !errors.As(err, &oe) || oe.Code != last || r != nil {
				t.Errorf("case %d: err %v, want %s", i, err, last)
			}
		default:
			t.Fatalf("unknown result %q", c.Result)
		}
	}
}

func TestVectorsTokenResponses(t *testing.T) {
	all := loadVectors(t)
	for i, c := range all.TokenResponses.Cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(c.Status)
			_, _ = w.Write(c.Body)
		}))
		client := newTestClient()
		before := time.Now().Truncate(time.Second)
		r, err := client.Refresh(context.Background(), vectorMetadata(all, srv), all.Issuer+clientDocumentPath,
			"neo_ort_"+strconv.Itoa(i))
		srv.Close()
		var oe *OAuthError
		switch c.Result {
		case "ok":
			if err != nil {
				t.Errorf("case %d: %v", i, err)
				continue
			}
			var body struct {
				AccessToken  string `json:"access_token"`
				RefreshToken string `json:"refresh_token"`
			}
			_ = json.Unmarshal(c.Body, &body)
			exp := r.Tokens.ExpiresAt
			if !slices.Equal(r.Scopes, c.Scopes) || r.Tokens.AccessToken != body.AccessToken ||
				r.Tokens.RefreshToken != body.RefreshToken || r.Tokens.TokenType != "Bearer" ||
				exp.Before(before.Add(time.Hour)) || exp.After(time.Now().Add(time.Hour)) {
				t.Errorf("case %d: %+v %v", i, r.Tokens, r.Scopes)
			}
		case "invalid":
			if err == nil || errors.As(err, &oe) {
				t.Errorf("case %d (%s): err %v, want an invalid response", i, c.Why, err)
			}
		case "error":
			if !errors.As(err, &oe) || oe.Code != c.Error || oe.StatusCode != c.Status {
				t.Errorf("case %d: err %v, want %s", i, err, c.Error)
			}
		default:
			t.Fatalf("unknown result %q", c.Result)
		}
	}
}
