package commands

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/auth"
	"github.com/Neomcps-Devs/neomcps-tools/cli/internal/neotest"
)

// The signed-in owner lists a domain in the MCP Registry: the listing as it is, the terms said before they are
// accepted, the TXT record once neo made the key, the check once it is in DNS, and turning it off.
func TestDomainsRegistryFromASignIn(t *testing.T) {
	srv, in, _ := neo(t)
	mustRun(t, in, "login")
	const host, slug = "shop.wrenslot.test", "shop-wrenslot-test"

	r := mustRun(t, in, "domains", "registry", host)
	if !strings.HasPrefix(r.stdout, "MCP Registry listing of shop.wrenslot.test: Not listed.\n") ||
		!strings.Contains(r.stdout, "  Name         test.wrenslot.shop/mcp\n") ||
		!strings.Contains(r.stdout, "  Endpoint     https://shop-wrenslot-test.neomcps.site/mcp\n") ||
		!strings.Contains(r.stdout, "To list it, read the registry's terms at "+srv.TermsURL()+
			", then: neomcps domains registry shop.wrenslot.test --on --accept-terms\n") {
		t.Fatalf("registry =\n%s", r.stdout)
	}

	r = in.run(t, "domains", "registry", host, "--on")
	if r.code != 1 || !strings.Contains(r.stderr, "accepts the registry's terms on its behalf") ||
		!strings.Contains(r.stderr, srv.TermsURL()) || !strings.Contains(r.stderr, "with --accept-terms") {
		t.Fatalf("--on without --accept-terms: code %d, stderr %q", r.code, r.stderr)
	}
	if by := srv.RegistryAcceptedBy(slug); by != "" {
		t.Fatalf("--on without --accept-terms turned the listing on (%s)", by)
	}

	r = mustRun(t, in, "domains", "registry", host, "--on", "--accept-terms", "--wait", "1m")
	if !strings.HasPrefix(r.stdout, "MCP Registry listing of shop.wrenslot.test: Waiting for the DNS record.") ||
		!strings.Contains(r.stdout, "Add this TXT record to shop.wrenslot.test, then check it with: neomcps domains "+
			"registry shop.wrenslot.test --check\n") ||
		!strings.Contains(r.stdout, "  Type   TXT\n") ||
		!strings.Contains(r.stdout, "  Name   shop.wrenslot.test (the domain itself; most DNS providers call it @)\n") ||
		!strings.Contains(r.stdout, "  Value  "+neotest.RegistryKey+"\n") {
		t.Fatalf("--on --accept-terms --wait =\n%s", r.stdout)
	}
	if srv.RegistryAcceptedBy(slug) == "" {
		t.Fatal("the terms were not accepted by the sign-in")
	}

	r = mustRun(t, in, "domains", "registry", host, "--check")
	if !strings.Contains(r.stdout, "Waiting for the DNS record.") {
		t.Fatalf("--check before the record is in DNS =\n%s", r.stdout)
	}
	srv.AddRegistryRecord(slug)
	r = mustRun(t, in, "domains", "registry", host, "--check", "--wait", "1m")
	if !strings.HasPrefix(r.stdout, "MCP Registry listing of shop.wrenslot.test: Listed as test.wrenslot.shop/mcp, "+
		"version 1.0.0, published ") || strings.Contains(r.stdout, "TXT") {
		t.Fatalf("--check --wait =\n%s", r.stdout)
	}
	r = mustRun(t, in, "domains", "registry", slug, "--json")
	var got map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil || got["state"] != "listed" ||
		got["dnsValue"] != neotest.RegistryKey {
		t.Fatalf("--json = %s", r.stdout)
	}

	r = mustRun(t, in, "domains", "registry", host, "--off", "--wait", "1m")
	if !strings.HasPrefix(r.stdout, "MCP Registry listing of shop.wrenslot.test: Not listed.\n") {
		t.Fatalf("--off --wait =\n%s", r.stdout)
	}
}

// An API key shows, checks and turns a listing off, but never turns one on: accepting the registry's terms is a
// person's act, so the command says to sign in and sends nothing.
func TestDomainsRegistryAPIKeyNeverAcceptsTerms(t *testing.T) {
	srv := neotest.New(t)
	srv.APIKeys = map[string][]string{testKey: {"org.read", "domain.read", "domain.connect.read",
		"domain.live.toggle"}}
	in := invocation{env: map[string]string{auth.EnvHost: srv.URL, auth.EnvAPIKey: testKey}}
	r := mustRun(t, in, "domains", "registry", "docs.wrenslot.test")
	if !strings.HasPrefix(r.stdout, "MCP Registry listing of docs.wrenslot.test: Not listed.\n") {
		t.Fatalf("registry =\n%s", r.stdout)
	}
	r = in.run(t, "domains", "registry", "docs.wrenslot.test", "--on", "--accept-terms")
	if r.code != 1 || !strings.Contains(r.stderr, "only a person can do: sign in with neomcps login") {
		t.Fatalf("--on with an API key: code %d, stderr %q", r.code, r.stderr)
	}
	if by := srv.RegistryAcceptedBy("docs-wrenslot-test"); by != "" {
		t.Fatalf("an API key turned the listing on (%s)", by)
	}
	mustRun(t, in, "domains", "registry", "docs.wrenslot.test", "--off")
	mustRun(t, in, "domains", "registry", "docs.wrenslot.test", "--check")
}

// A sign-in without the listing's permissions is told how to add them; a domain the credential does not reach and
// a mistaken command line are refused before neo is asked to change anything.
func TestDomainsRegistryRefusals(t *testing.T) {
	srv, in, _ := neo(t)
	mustRun(t, in, "login", "--read-only")
	r := in.run(t, "domains", "registry", "shop.wrenslot.test")
	if r.code != 1 || !strings.Contains(r.stderr, "(HTTP 403, missing_permission)") ||
		!strings.Contains(r.stderr, "does not include domain.connect.read") {
		t.Fatalf("a read-only sign-in: code %d, stderr %q", r.code, r.stderr)
	}

	mustRun(t, in, "login", "--scopes", "org.read,domain.read,domain.connect.read")
	r = in.run(t, "domains", "registry", "shop.wrenslot.test", "--on", "--accept-terms")
	if r.code != 1 || !strings.Contains(r.stderr, "does not include domain.live.toggle") {
		t.Fatalf("--on without domain.live.toggle: code %d, stderr %q", r.code, r.stderr)
	}
	if by := srv.RegistryAcceptedBy("shop-wrenslot-test"); by != "" {
		t.Fatalf("a sign-in without domain.live.toggle turned the listing on (%s)", by)
	}

	if r := in.run(t, "domains", "registry", "pedalbrook.test"); r.code != 1 ||
		!strings.Contains(r.stderr, "the credential does not reach the domain pedalbrook.test") {
		t.Fatalf("another domain: code %d, stderr %q", r.code, r.stderr)
	}
	for _, args := range [][]string{
		{"--on", "--off"}, {"--off", "--check"}, {"--accept-terms"}, {"--wait", "-1s"},
	} {
		r := in.run(t, append([]string{"domains", "registry", "shop.wrenslot.test"}, args...)...)
		if r.code != 1 || !strings.Contains(r.stderr, "for usage") {
			t.Errorf("%v: code %d, stderr %q", args, r.code, r.stderr)
		}
	}
}

// A check neo's worker has not run by the end of --wait says so, and points at the command that shows the listing.
func TestDomainsRegistryCheckWaitsForTheCheck(t *testing.T) {
	srv, in, _ := neo(t)
	const host, slug = "shop.wrenslot.test", "shop-wrenslot-test"
	mustRun(t, in, "login")
	mustRun(t, in, "domains", "registry", host, "--on", "--accept-terms", "--wait", "1m")
	srv.AddRegistryRecord(slug)
	srv.RegistryReads = 1 << 20
	r := in.run(t, "domains", "registry", host, "--check", "--wait", "1ms")
	want := "neomcps: neo is still working on the listing of shop.wrenslot.test after 1ms (the check has not run " +
		"yet): run neomcps domains registry shop.wrenslot.test to see it\n"
	if r.code != 1 || r.stdout != "" || r.stderr != want {
		t.Fatalf("code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
}
