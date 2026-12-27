// Package neotest is a synthetic neo for the CLI's tests, on an httptest server: the protected resource and
// authorization server metadata, /oauth/authorize (the consent screen answers at once), /oauth/device and the /device
// page, /oauth/token with PKCE, rotating refresh tokens and reuse detection, /oauth/revoke, and the REST calls the
// commands make, scans included (public, as at neo, and under neo's public scan policy: a recent scan is reused, one
// in flight is shared, fresh scans count toward a per-client quota). It knows neo's two first-party clients, the
// CLI's and the Node SDK's, so cli/internal/fakeneo runs the live suite against it. Its organization, people and
// domains are invented.
package neotest

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Scopes are the permission ids the fake server offers; ReadOnly is what it grants when a client asks for none.
var (
	Scopes = []string{"org.read", "org.members.read", "org.audit.read", "domain.read", "domain.update",
		"domain.live.toggle", "domain.build", "domain.pages.write", "domain.mcp.write", "domain.insights.read",
		"domain.connect.read"}
	ReadOnly = []string{"org.read", "domain.read", "domain.insights.read"}
)

// The fake organization and the person who signs in.
const (
	OrgID        = "0193f6a2-6c1e-7c3a-9a41-2f0e6b7d5c11"
	OrgSlug      = "wrenslot"
	OrgName      = "Wrenslot"
	AccountID    = "0193f6a2-0000-7000-8000-00000000a11a"
	AccountName  = "Ana García"
	AccountEmail = "ana@wrenslot.test"
	UserCode     = "BCDF-GHJK"
)

// Domain is a domain of the fake organization.
type Domain struct {
	ID, Host, Name string
}

// Server is the fake neo. Set its exported fields before the first request; read its records with the methods.
type Server struct {
	*httptest.Server

	// Deny makes the consent screen answer access_denied.
	Deny bool
	// RedirectIssuer replaces iss on the redirect to the client (a mix-up).
	RedirectIssuer string
	// DeviceAnswers are the errors device polls get before the token.
	DeviceAnswers []string
	// RefreshDelay holds each refresh answer back, after the presented token is spent.
	RefreshDelay time.Duration
	// AllDomains is the consent screen's domain choice; otherwise the grant lists every domain in Domains.
	AllDomains bool
	// Domains are the organization's domains.
	Domains []Domain
	// PageSize is how many domains one ListDomains page holds (default 50).
	PageSize int
	// APIKeys are the API keys neo accepts, with their scopes.
	APIKeys map[string][]string
	// DeviceInterval is the polling interval, in seconds, that device authorizations ask for (default 5).
	DeviceInterval int
	// ConfirmDevice keeps device codes pending until the person opens the /device page with the code, as on neo;
	// otherwise the code is approved at once.
	ConfirmDevice bool
	// ScanReads is how many reads (GetScan) a scan takes to finish once started (default 2): it is queued when it
	// starts, running while it is read, and finished at that read.
	ScanReads int
	// RegistryReads is how many reads of a listing (GetRegistryListing) the sync that turning it on or off, or
	// checking it, queued takes to run (default 2), as neo's worker picks it up a moment later.
	RegistryReads int
	// ScanQuota is how many fresh scans the server starts; past it StartScan answers 429 with a QuotaExceeded detail,
	// as neo's public policy does past a client's limit. 0 means no limit.
	ScanQuota int
	// ScanError makes every scan fail with this error.
	ScanError string

	mu        sync.Mutex
	codes     map[string]*pendingCode
	devices   map[string]*pendingDevice
	grants    map[string]*grant
	refresh   map[string]*refreshToken
	access    map[string]*accessToken
	authorize []url.Values
	forms     []url.Values
	refreshes int
	revokes   int
	scans     []*scanRecord
	scanStart []map[string]any
	listings  map[string]*listing
	dnsAdded  map[string]bool
}

// RegistryKey is the TXT value of every listing's key: the public half of an Ed25519 key, as neo shows it.
const RegistryKey = "v=MCPv1; k=ed25519; p=XbTFoTIlC3AoidsqkguOIHcNwJS7BVWxGP76AlhBzcQ="

// listing is a domain's MCP Registry listing. It moves as neo's worker moves it: turning it on (preparing), off
// (retiring) or checking it queues a sync, a new runId, and answers the listing as it stands. The sync runs at the
// RegistryReads-th read after that and moves checkedAt: it makes the key
// (waiting_for_dns), publishes the listing once its record is in DNS (AddRegistryRecord: listed) or removes a
// listing turned off.
type listing struct {
	state       string
	acceptedBy  string
	publishedAt time.Time
	checkedAt   time.Time
	runs        int // syncs queued
	pending     int // reads until the queued sync runs; 0: none is queued
}

// queue queues a sync of l; the caller holds s.mu.
func (s *Server) queue(l *listing) {
	l.runs++
	l.pending = 2
	if s.RegistryReads > 0 {
		l.pending = s.RegistryReads
	}
}

// read is one read of the listing of d by the console or the CLI, which runs the queued sync when its turn comes;
// the caller holds s.mu.
func (s *Server) read(d Domain) {
	l := s.listings[Slug(d)]
	if l == nil || l.pending == 0 {
		return
	}
	if l.pending--; l.pending > 0 {
		return
	}
	now := time.Now().UTC()
	if !now.After(l.checkedAt) {
		now = l.checkedAt.Add(time.Microsecond)
	}
	l.checkedAt = now
	switch {
	case l.state == "preparing":
		l.state = "waiting_for_dns"
	case l.state == "waiting_for_dns" && s.dnsAdded[Slug(d)]:
		l.state, l.publishedAt = "listed", now.Truncate(time.Second)
	case l.state == "retiring":
		delete(s.listings, Slug(d))
	}
}

// The synthetic report every successful scan has: a score out of 100, its grade, and neo's four layers.
const (
	ScanScore      = 72
	ScanGrade      = "B"
	ScanGradeLabel = "Competitive"
	ScanChecks     = 40
)

// ScanLayers are the layers of every successful scan, in neo's order; payments does not apply.
var ScanLayers = []map[string]any{
	{"id": "discovery", "name": "Discovery", "points": 14, "weight": 20, "performance": "Partial"},
	{"id": "accessibility", "name": "Access", "points": 21, "weight": 30, "performance": "Partial"},
	{"id": "usability", "name": "Usability", "points": 37, "weight": 40, "performance": "Strong"},
	{"id": "payments", "name": "Payments", "points": 0, "weight": 10, "na": true, "performance": "N/A"},
}

// ScanFreshFor is how long a successful scan is reused (neo's NEO_SCAN_FRESH_FOR).
const ScanFreshFor = 24 * time.Hour

type scanRecord struct {
	id, host, url string
	status        string
	reads         int
	scannedAt     time.Time
}

type pendingCode struct {
	clientID, redirectURI, challenge, resource string
	scopes                                     []string
}

type pendingDevice struct {
	clientID  string
	scopes    []string
	polls     int
	confirmed bool
	done      bool
}

type grant struct {
	id       string
	clientID string
	scopes   []string
	revoked  bool
	reused   bool
}

type refreshToken struct {
	grant *grant
	used  bool
}

type accessToken struct {
	grant   *grant
	expires time.Time
}

// New starts a fake neo with two domains; it stops when the test ends.
func New(t testing.TB) *Server {
	t.Helper()
	s := Start()
	t.Cleanup(s.Close)
	return s
}

// Start starts a fake neo with two domains for a command (cli/internal/fakeneo); Close stops it. Tests use New.
func Start() *Server {
	s := &Server{
		Domains: []Domain{
			{ID: "0193f6a2-d000-7000-8000-000000000001", Host: "shop.wrenslot.test", Name: "Wrenslot shop"},
			{ID: "0193f6a2-d000-7000-8000-000000000002", Host: "docs.wrenslot.test", Name: "Wrenslot docs"},
		},
		codes:    map[string]*pendingCode{},
		listings: map[string]*listing{},
		dnsAdded: map[string]bool{},
		devices:  map[string]*pendingDevice{},
		grants:   map[string]*grant{},
		refresh:  map[string]*refreshToken{},
		access:   map[string]*accessToken{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", s.resourceMetadata)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", s.serverMetadata)
	mux.HandleFunc("GET /oauth/authorize", s.authorizeHandler)
	mux.HandleFunc("POST /oauth/device", s.deviceHandler)
	mux.HandleFunc("GET /device", s.devicePage)
	mux.HandleFunc("POST /oauth/token", s.tokenHandler)
	mux.HandleFunc("POST /oauth/revoke", s.revokeHandler)
	mux.HandleFunc("GET /v1/access/current", s.withGrant(nil, s.currentAccess))
	mux.HandleFunc("GET /v1/orgs/{org}", s.withGrant([]string{"org.read"}, s.organization))
	mux.HandleFunc("GET /v1/orgs/{org}/workspaces", s.withGrant([]string{"org.read"}, s.listDomains))
	mux.HandleFunc("GET /v1/orgs/{org}/members", s.withGrant([]string{"org.members.read"}, s.listMembers))
	mux.HandleFunc("POST /v1/builds", s.withGrant([]string{"domain.build"}, s.startBuild))
	mux.HandleFunc("GET /v1/fronts/{slug}/registry-listing", s.withGrant([]string{"domain.connect.read"},
		s.getListing))
	mux.HandleFunc("PATCH /v1/fronts/{slug}/registry-listing", s.withGrant([]string{"domain.live.toggle"},
		s.updateListing))
	mux.HandleFunc("POST /v1/fronts/{slug}/registry-listing:check", s.withGrant([]string{"domain.live.toggle"},
		s.checkListing))
	// Scans are public at neo: they need no permission, and no credential either.
	mux.HandleFunc("POST /v1/scans", s.public(s.startScan))
	mux.HandleFunc("GET /v1/scans/{id}", s.public(s.getScan))
	mux.HandleFunc("GET /v1/score/{domain}", s.public(s.scoreReport))
	s.Server = httptest.NewServer(mux)
	return s
}

// ClientID is the CLI's client id at this server.
func (s *Server) ClientID() string { return s.URL + "/oauth/clients/cli.json" }

// SDKClientID is the Node SDK's client id at this server (auth.loopback's default, and auth.device's).
func (s *Server) SDKClientID() string { return s.URL + "/oauth/clients/node-sdk.json" }

// firstParty reports whether id is one of neo's own clients, the only ones this server knows.
func (s *Server) firstParty(id string) bool { return id == s.ClientID() || id == s.SDKClientID() }

// AuthorizeRequests are the queries /oauth/authorize received.
func (s *Server) AuthorizeRequests() []url.Values {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.authorize)
}

// TokenForms are the forms /oauth/token, /oauth/device and /oauth/revoke received, in order.
func (s *Server) TokenForms() []url.Values {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.forms)
}

// Refreshes counts the refresh token grants answered with a new pair.
func (s *Server) Refreshes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refreshes
}

// Revocations counts the calls to /oauth/revoke.
func (s *Server) Revocations() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.revokes
}

// Grants returns the ids of the live and the revoked grants, and whether any ended for refresh token reuse.
func (s *Server) Grants() (live, revoked []string, reused bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, g := range s.grants {
		if g.revoked {
			revoked = append(revoked, id)
		} else {
			live = append(live, id)
		}
		reused = reused || g.reused
	}
	slices.Sort(live)
	slices.Sort(revoked)
	return live, revoked, reused
}

// ExpireAccessTokens makes every access token issued so far stop working, as an hour passing would.
func (s *Server) ExpireAccessTokens() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.access {
		a.expires = time.Now().Add(-time.Second)
	}
}

// RevokeAll ends every grant, as disconnecting in the app does.
func (s *Server) RevokeAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, g := range s.grants {
		g.revoked = true
	}
}

func (s *Server) resourceMetadata(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 s.URL,
		"authorization_servers":    []string{s.URL},
		"scopes_supported":         Scopes,
		"bearer_methods_supported": []string{"header"},
		"resource_name":            "neo API",
	})
}

func (s *Server) serverMetadata(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                         s.URL,
		"authorization_endpoint":                         s.URL + "/oauth/authorize",
		"token_endpoint":                                 s.URL + "/oauth/token",
		"registration_endpoint":                          s.URL + "/oauth/register",
		"revocation_endpoint":                            s.URL + "/oauth/revoke",
		"device_authorization_endpoint":                  s.URL + "/oauth/device",
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token", "urn:ietf:params:oauth:grant-type:device_code"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none", "private_key_jwt"},
		"scopes_supported":                               Scopes,
		"client_id_metadata_document_supported":          true,
		"authorization_response_iss_parameter_supported": true,
	})
}

// authorizeHandler validates the request as neo does, then plays the consent screen: it redirects to the loopback
// client with a code, or with access_denied.
func (s *Server) authorizeHandler(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.mu.Lock()
	s.authorize = append(s.authorize, q)
	s.mu.Unlock()
	redirect, err := url.Parse(q.Get("redirect_uri"))
	switch {
	case err != nil || redirect.Scheme != "http" || redirect.Hostname() != "127.0.0.1" || redirect.Path != "/callback":
		http.Error(w, "redirect_uri is not a loopback callback", http.StatusBadRequest)
		return
	case q.Get("response_type") != "code", !s.firstParty(q.Get("client_id")), q.Get("resource") != s.URL,
		q.Get("code_challenge_method") != "S256", q.Get("code_challenge") == "", q.Get("state") == "":
		http.Error(w, "invalid authorization request", http.StatusBadRequest)
		return
	}
	back := url.Values{"state": {q.Get("state")}, "iss": {s.URL}}
	if s.RedirectIssuer != "" {
		back.Set("iss", s.RedirectIssuer)
	}
	if s.Deny {
		back.Set("error", "access_denied")
	} else {
		code := "neo_oac_" + random()
		s.mu.Lock()
		s.codes[code] = &pendingCode{clientID: q.Get("client_id"), redirectURI: q.Get("redirect_uri"),
			challenge: q.Get("code_challenge"), resource: q.Get("resource"), scopes: approve(q.Get("scope"))}
		s.mu.Unlock()
		back.Set("code", code)
	}
	redirect.RawQuery = back.Encode()
	http.Redirect(w, r, redirect.String(), http.StatusFound)
}

func (s *Server) deviceHandler(w http.ResponseWriter, r *http.Request) {
	form := s.form(r)
	if !s.firstParty(form.Get("client_id")) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unauthorized_client"})
		return
	}
	code := "neo_odc_" + random()
	s.mu.Lock()
	s.devices[code] = &pendingDevice{clientID: form.Get("client_id"), scopes: approve(form.Get("scope"))}
	s.mu.Unlock()
	interval := s.DeviceInterval
	if interval == 0 {
		interval = 5
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"device_code":               code,
		"user_code":                 UserCode,
		"verification_uri":          s.URL + "/device",
		"verification_uri_complete": s.URL + "/device?user_code=" + UserCode,
		"expires_in":                600,
		"interval":                  interval,
	})
}

// devicePage is neo's /device page, where the person confirms a code: opened with the code, it approves every device
// authorization pending under it.
func (s *Server) devicePage(w http.ResponseWriter, r *http.Request) {
	msg := "Enter the code your device shows."
	if r.URL.Query().Get("user_code") == UserCode {
		s.mu.Lock()
		for _, d := range s.devices {
			if !d.done {
				d.confirmed = true
			}
		}
		s.mu.Unlock()
		msg = "Your device is connected."
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = fmt.Fprintf(w, "<!doctype html>\n<p>%s</p>\n", msg)
}

func (s *Server) tokenHandler(w http.ResponseWriter, r *http.Request) {
	form := s.form(r)
	if !s.firstParty(form.Get("client_id")) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
		return
	}
	switch form.Get("grant_type") {
	case "authorization_code":
		s.mu.Lock()
		c, ok := s.codes[form.Get("code")]
		delete(s.codes, form.Get("code"))
		s.mu.Unlock()
		sum := sha256.Sum256([]byte(form.Get("code_verifier")))
		if !ok || c.clientID != form.Get("client_id") || c.redirectURI != form.Get("redirect_uri") ||
			base64.RawURLEncoding.EncodeToString(sum[:]) != c.challenge {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		if res := form.Get("resource"); res != "" && res != c.resource {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_target"})
			return
		}
		s.issue(w, s.newGrant(c.scopes, c.clientID))
	case "urn:ietf:params:oauth:grant-type:device_code":
		s.mu.Lock()
		d, ok := s.devices[form.Get("device_code")]
		answer := "invalid_grant"
		if ok && !d.done && d.clientID == form.Get("client_id") {
			answer = ""
			switch {
			case d.polls < len(s.DeviceAnswers):
				answer = s.DeviceAnswers[d.polls]
			case s.ConfirmDevice && !d.confirmed:
				answer = "authorization_pending"
			default:
				d.done = true
			}
			d.polls++
		}
		s.mu.Unlock()
		if answer != "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": answer})
			return
		}
		s.issue(w, s.newGrant(d.scopes, d.clientID))
	case "refresh_token":
		s.mu.Lock()
		rt, ok := s.refresh[form.Get("refresh_token")]
		var g *grant
		switch {
		case !ok:
		case rt.used:
			rt.grant.revoked, rt.grant.reused = true, true
		case !rt.grant.revoked && rt.grant.clientID == form.Get("client_id"):
			rt.used = true
			g = rt.grant
		}
		s.mu.Unlock()
		if g == nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant",
				"error_description": "This connection has ended. Sign in again."})
			return
		}
		time.Sleep(s.RefreshDelay)
		s.mu.Lock()
		s.refreshes++
		s.mu.Unlock()
		s.issue(w, g)
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
	}
}

func (s *Server) revokeHandler(w http.ResponseWriter, r *http.Request) {
	form := s.form(r)
	s.mu.Lock()
	s.revokes++
	if rt, ok := s.refresh[form.Get("token")]; ok {
		rt.grant.revoked = true
	}
	s.mu.Unlock()
	w.WriteHeader(http.StatusOK)
}

// form reads and records an OAuth form.
func (s *Server) form(r *http.Request) url.Values {
	_ = r.ParseForm()
	s.mu.Lock()
	s.forms = append(s.forms, r.PostForm)
	s.mu.Unlock()
	return r.PostForm
}

func (s *Server) newGrant(scopes []string, clientID string) *grant {
	s.mu.Lock()
	defer s.mu.Unlock()
	g := &grant{id: fmt.Sprintf("0193f6a2-9b40-7e55-8a1d-%012d", len(s.grants)+1), clientID: clientID, scopes: scopes}
	s.grants[g.id] = g
	return g
}

// issue answers a new token pair of g.
func (s *Server) issue(w http.ResponseWriter, g *grant) {
	const ttl = time.Hour
	at, rt := "neo_oat_"+random(), "neo_ort_"+random()
	s.mu.Lock()
	s.access[at] = &accessToken{grant: g, expires: time.Now().Add(ttl)}
	s.refresh[rt] = &refreshToken{grant: g}
	s.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  at,
		"token_type":    "Bearer",
		"expires_in":    int(ttl / time.Second),
		"refresh_token": rt,
		"scope":         strings.Join(g.scopes, " "),
	})
}

// approve is the consent screen's choice: what the client asked for, of the scopes neo offers, or the read-only
// preset.
func approve(scope string) []string {
	var out []string
	for _, s := range strings.Fields(scope) {
		if slices.Contains(Scopes, s) {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return slices.Clone(ReadOnly)
	}
	return out
}

// withGrant checks the bearer of a REST call and the permission the operation needs.
func (s *Server) withGrant(needs []string, h func(http.ResponseWriter, *http.Request, *grant)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		value := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		s.mu.Lock()
		var g *grant
		if a, ok := s.access[value]; ok && time.Now().Before(a.expires) && !a.grant.revoked {
			g = a.grant
		} else if scopes, ok := s.APIKeys[value]; ok {
			g = &grant{id: "0193f6a2-4b00-7000-8000-00000000000b", scopes: scopes}
		}
		s.mu.Unlock()
		if g == nil {
			signedOut(w)
			return
		}
		for _, p := range needs {
			if !slices.Contains(g.scopes, p) {
				writeJSON(w, http.StatusForbidden, refusal("missing_permission",
					"You don't have access to this. Ask an admin of "+OrgName+".",
					map[string]string{"permission": p, "permission_label": "", "org": OrgName}))
				return
			}
		}
		h(w, r, g)
	}
}

// public serves an operation neo answers for anyone (a PUBLIC access rule): a request without an Authorization header
// gets h with no grant, and one with a credential is checked as withGrant checks it, since neo refuses a credential
// it does not know (401) wherever it is sent.
func (s *Server) public(h func(http.ResponseWriter, *http.Request, *grant)) http.HandlerFunc {
	checked := s.withGrant(nil, h)
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			h(w, r, nil)
			return
		}
		checked(w, r)
	}
}

func (s *Server) currentAccess(w http.ResponseWriter, _ *http.Request, g *grant) {
	domains := []map[string]any{}
	for _, d := range s.Domains {
		domains = append(domains, map[string]any{"id": d.ID, "host": d.Host, "name": d.Name, "available": true})
	}
	body := map[string]any{
		"id": g.id, "kind": "personal", "origin": "oauth", "audience": "api",
		"accountId": AccountID, "accountName": AccountName, "accountEmail": AccountEmail, "role": nil,
		"organization": map[string]string{"id": OrgID, "slug": OrgSlug, "name": OrgName},
		"allDomains":   s.AllDomains, "domains": domains, "scopes": g.scopes,
		"expiresAt": time.Now().Add(90 * 24 * time.Hour).UTC().Format(time.RFC3339),
	}
	switch g.clientID {
	case "":
		body["origin"] = "api_key"
	case s.SDKClientID():
		body["client"] = map[string]string{"id": g.clientID, "kind": "first_party", "name": "neomcps Node SDK"}
	default:
		body["client"] = map[string]string{"id": g.clientID, "kind": "first_party", "name": "neomcps CLI"}
	}
	writeJSON(w, http.StatusOK, body)
}

func (s *Server) organization(w http.ResponseWriter, r *http.Request, _ *grant) {
	if org := r.PathValue("org"); org != OrgID && org != OrgSlug {
		writeJSON(w, http.StatusNotFound, map[string]any{"code": 5, "message": "Not found.", "details": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": OrgID, "slug": OrgSlug, "name": OrgName, "kind": "team",
		"status": "active", "planName": "Free", "membersCount": 3, "domainsCount": len(s.Domains),
		"createdAt": "2026-12-01T10:30:00Z", "deletedAt": nil})
}

func (s *Server) listDomains(w http.ResponseWriter, r *http.Request, _ *grant) {
	if r.PathValue("org") != OrgID {
		writeJSON(w, http.StatusNotFound, map[string]any{"code": 5, "message": "Not found.", "details": []any{}})
		return
	}
	size := s.PageSize
	if size == 0 {
		size = 50
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("pageToken"))
	end := min(offset+size, len(s.Domains))
	page := []map[string]any{}
	for i, d := range s.Domains[offset:end] {
		page = append(page, map[string]any{"id": d.ID, "host": d.Host, "name": d.Name, "slug": Slug(d), "orgId": OrgID,
			"orgSlug": OrgSlug, "verification": "verified", "live": i%2 == 0, "score": 60 + i,
			"address": "https://" + strings.ReplaceAll(d.Host, ".", "-") + ".neomcps.site", "draftExpiresAt": nil})
	}
	next := ""
	if end < len(s.Domains) {
		next = strconv.Itoa(end)
	}
	writeJSON(w, http.StatusOK, map[string]any{"domains": page, "nextPageToken": next})
}

func (s *Server) listMembers(w http.ResponseWriter, r *http.Request, _ *grant) {
	if r.PathValue("org") != OrgID {
		writeJSON(w, http.StatusNotFound, map[string]any{"code": 5, "message": "Not found.", "details": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": []map[string]any{{"id": AccountID, "name": AccountName,
		"email": AccountEmail, "status": "active"}}, "nextPageToken": ""})
}

func (s *Server) startBuild(w http.ResponseWriter, r *http.Request, _ *grant) {
	var body struct {
		DomainID string `json:"domainId"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	for _, d := range s.Domains {
		if d.ID == body.DomainID {
			writeJSON(w, http.StatusOK, map[string]any{"id": "0193f6a2-b000-7000-8000-000000000001",
				"domainId": d.ID, "domain": d.Host, "orgId": OrgID, "orgSlug": OrgSlug, "frontSlug": "wrenslot-shop",
				"status": "queued", "url": "https://" + d.Host, "createdAt": time.Now().UTC().Format(time.RFC3339)})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"code": 5, "message": "Not found.", "details": []any{}})
}

// Slug is a domain's agent address name (its front slug): the host with dashes for dots.
func Slug(d Domain) string { return strings.ReplaceAll(d.Host, ".", "-") }

// ServerName is a domain's name in the MCP Registry: its host reversed, then /mcp.
func ServerName(d Domain) string {
	labels := strings.Split(d.Host, ".")
	slices.Reverse(labels)
	return strings.Join(labels, ".") + "/mcp"
}

// TermsURL is the registry's terms the fake names.
func (s *Server) TermsURL() string { return s.URL + "/registry/terms" }

// AddRegistryRecord puts the listing's TXT record of the domain with slug in DNS.
func (s *Server) AddRegistryRecord(slug string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dnsAdded[slug] = true
}

// RegistryAcceptedBy is the grant that accepted the registry's terms for the domain with slug, "" without a listing.
func (s *Server) RegistryAcceptedBy(slug string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.listings[slug]; l != nil {
		return l.acceptedBy
	}
	return ""
}

// frontDomain is the domain whose front slug the request names, or answers 404.
func (s *Server) frontDomain(w http.ResponseWriter, r *http.Request) (Domain, bool) {
	for _, d := range s.Domains {
		if Slug(d) == r.PathValue("slug") {
			return d, true
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"code": 5, "message": "Not found.", "details": []any{}})
	return Domain{}, false
}

// listingView is neo's RegistryListing of d; the caller holds s.mu.
func (s *Server) listingView(d Domain) map[string]any {
	view := map[string]any{"available": true, "enabled": false, "state": "off", "serverName": ServerName(d),
		"dnsName": d.Host, "dnsAtRoot": true, "title": d.Name, "description": "Book a table at " + d.Name + ".",
		"remoteUrl": "https://" + Slug(d) + ".neomcps.site/mcp", "websiteUrl": "https://" + d.Host,
		"termsUrl": s.TermsURL()}
	l := s.listings[Slug(d)]
	if l == nil {
		return view
	}
	view["enabled"], view["state"] = l.state != "retiring", l.state
	view["runId"] = fmt.Sprintf("01a2b689-0000-7000-8000-%012d", l.runs)
	if !l.checkedAt.IsZero() {
		view["checkedAt"] = l.checkedAt.Format(time.RFC3339Nano)
	}
	if l.state != "preparing" {
		view["dnsValue"] = RegistryKey
	}
	if l.state == "listed" {
		view["publishedVersion"], view["publishedAt"] = "1.0.0", l.publishedAt.Format(time.RFC3339)
		view["registryUrl"] = "https://registry.test/v0/servers?search=" + ServerName(d)
	}
	return view
}

func (s *Server) getListing(w http.ResponseWriter, r *http.Request, _ *grant) {
	d, ok := s.frontDomain(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.read(d)
	writeJSON(w, http.StatusOK, s.listingView(d))
}

func (s *Server) updateListing(w http.ResponseWriter, r *http.Request, g *grant) {
	d, ok := s.frontDomain(w, r)
	if !ok {
		return
	}
	var body struct {
		Enabled     bool `json:"enabled"`
		AcceptTerms bool `json:"acceptTerms"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.listings[Slug(d)]
	switch {
	case body.Enabled && g.clientID == "":
		// Turning a listing on accepts the registry's terms, a person's act: neo refuses an API key.
		writeJSON(w, http.StatusForbidden, refusal("api_key_not_allowed", "API keys can't do this. Use the app.",
			map[string]string{}))
		return
	case body.Enabled && !body.AcceptTerms:
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": 9,
			"message": "Accept the registry's terms to list " + d.Host + ".", "details": []any{}})
		return
	case body.Enabled && l == nil:
		l = &listing{state: "preparing", acceptedBy: g.id}
		s.listings[Slug(d)] = l
		s.queue(l)
	case !body.Enabled && l != nil:
		l.state = "retiring"
		s.queue(l)
	}
	writeJSON(w, http.StatusOK, s.listingView(d))
}

func (s *Server) checkListing(w http.ResponseWriter, r *http.Request, _ *grant) {
	d, ok := s.frontDomain(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// neo queues a sync of a listing and answers it as it stands; without one nothing changes.
	if l := s.listings[Slug(d)]; l != nil {
		s.queue(l)
	}
	writeJSON(w, http.StatusOK, s.listingView(d))
}

// ScanRequests are the bodies StartScan received, in order.
func (s *Server) ScanRequests() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.scanStart)
}

// startScan is StartScan under neo's public policy: a request naming org_id is refused, from a bearer credential
// because neo's API keys and OAuth connections both scan publicly, and without one because it needs a sign-in; a scan
// of the site in flight or successful within ScanFreshFor is answered with reused set, and a fresh scan past
// ScanQuota is refused.
func (s *Server) startScan(w http.ResponseWriter, r *http.Request, g *grant) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scanStart = append(s.scanStart, body)
	if org, _ := body["orgId"].(string); org != "" {
		if g == nil {
			signedOut(w)
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": 3,
			"message": "API keys scan publicly. Leave out org_id.", "details": []any{}})
		return
	}
	raw, _ := body["url"].(string)
	host := scanHost(raw)
	if host == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": 3,
			"message": "Enter a web address, such as example.com.", "details": []any{}})
		return
	}
	for i := len(s.scans) - 1; i >= 0; i-- {
		sc := s.scans[i]
		if sc.host != host {
			continue
		}
		if sc.status == "queued" || sc.status == "running" ||
			(sc.status == "succeeded" && time.Since(sc.scannedAt) < ScanFreshFor) {
			writeJSON(w, http.StatusOK, s.scanJSON(sc, true))
			return
		}
	}
	fresh := 0
	for _, sc := range s.scans {
		if sc.status != "failed" {
			fresh++
		}
	}
	if s.ScanQuota > 0 && fresh >= s.ScanQuota {
		const window, after = time.Hour, 20 * time.Minute
		w.Header().Set("Retry-After", strconv.Itoa(int(after/time.Second)))
		message := fmt.Sprintf("You have started %d new scans in the last hour, the most one visitor can start. You "+
			"can start another in about 20 minutes.", s.ScanQuota)
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"code": 8, "message": message,
			"details": []any{map[string]any{"@type": "type.googleapis.com/neo.v1.QuotaExceeded", "kind": "scan",
				"limit": s.ScanQuota, "windowSeconds": strconv.Itoa(int(window / time.Second)),
				"retryAt":           time.Now().Add(after).UTC().Format(time.RFC3339),
				"retryAfterSeconds": strconv.Itoa(int(after / time.Second))}}})
		return
	}
	sc := &scanRecord{id: fmt.Sprintf("0193f6a2-5c00-7000-8000-%012d", len(s.scans)+1), host: host, url: raw,
		status: "queued"}
	s.scans = append(s.scans, sc)
	writeJSON(w, http.StatusOK, s.scanJSON(sc, false))
}

// getScan is GetScan: each read moves the scan on, from queued through running to finished at ScanReads.
func (s *Server) getScan(w http.ResponseWriter, r *http.Request, _ *grant) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sc := range s.scans {
		if sc.id != r.PathValue("id") {
			continue
		}
		if sc.status == "queued" || sc.status == "running" {
			sc.reads++
			sc.status = "running"
			if sc.reads >= s.scanReads() {
				sc.status, sc.scannedAt = "succeeded", time.Now().UTC().Truncate(time.Second)
				if s.ScanError != "" {
					sc.status = "failed"
				}
			}
		}
		writeJSON(w, http.StatusOK, s.scanJSON(sc, false))
		return
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"code": 5, "message": "Scan not found.", "details": []any{}})
}

// scoreReport is GetScoreReport: the latest successful scan of the domain.
func (s *Server) scoreReport(w http.ResponseWriter, r *http.Request, _ *grant) {
	s.mu.Lock()
	defer s.mu.Unlock()
	host := scanHost(r.PathValue("domain"))
	for i := len(s.scans) - 1; i >= 0; i-- {
		if sc := s.scans[i]; sc.host == host && sc.status == "succeeded" {
			writeJSON(w, http.StatusOK, s.scanJSON(sc, false))
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"code": 5, "message": "This domain has no score yet.",
		"details": []any{}})
}

func (s *Server) scanReads() int {
	if s.ScanReads > 0 {
		return s.ScanReads
	}
	return 2
}

// scanJSON is a scan as neo answers it; s.mu is held.
func (s *Server) scanJSON(sc *scanRecord, reused bool) map[string]any {
	out := map[string]any{"id": sc.id, "domain": sc.host, "url": sc.url, "status": sc.status, "maxScore": 100,
		"checksTotal": ScanChecks, "checksDone": 0, "scoringVersion": 4}
	if reused {
		out["reused"] = true
	}
	switch sc.status {
	case "running":
		out["checksDone"] = ScanChecks * sc.reads / s.scanReads()
	case "succeeded":
		out["checksDone"] = ScanChecks
		out["finalUrl"] = "https://" + sc.host + "/"
		out["score"], out["grade"], out["gradeLabel"] = ScanScore, ScanGrade, ScanGradeLabel
		out["layers"] = ScanLayers
		out["scannedAt"] = sc.scannedAt.Format(time.RFC3339)
		out["durationMs"] = "41250"
		if next := sc.scannedAt.Add(ScanFreshFor); next.After(time.Now()) {
			out["nextFreshScanAt"] = next.Format(time.RFC3339)
		}
	case "failed":
		out["error"] = s.ScanError
	}
	return out
}

// scanHost is the host a scan names: a domain, or the host of a URL, in lower case; "" when there is none.
func scanHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// Approve is the person's browser at a synthetic neo: it opens u, an authorization URL (the consent screen answers
// at once) or the /device page with a code, and follows the redirect to the client's listener. It fails unless the
// last page answers 2xx.
func Approve(u string) error {
	resp, err := http.Get(u)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s answered %s: %s", resp.Request.URL.Redacted(), resp.Status, strings.TrimSpace(string(b)))
	}
	return nil
}

// signedOut is neo's answer to a call that needs a sign-in it did not get, or whose credential it does not know.
func signedOut(w http.ResponseWriter) {
	writeJSON(w, http.StatusUnauthorized, map[string]any{"code": 16, "message": "Sign in to continue.",
		"details": []any{}})
}

// refusal is neo's error body with a neo.v1.Refusal detail.
func refusal(reason, message string, params map[string]string) map[string]any {
	return map[string]any{"code": 7, "message": message, "details": []any{map[string]any{
		"@type": "type.googleapis.com/neo.v1.Refusal", "reason": reason, "message": message,
		"actionLabel": "", "actionPath": "", "params": params,
	}}}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// random is 43 characters, like neo's tokens.
func random() string {
	b := make([]byte, 22)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)[:43]
}
