package app

// Read-only API tokens over HTTP: a bearer token reads GET routes with its role, every write, account, sign-in and
// CSRF route refuses it (role admin too), a wrong token is a plain 401, cookie sessions are unchanged, and the admin
// routes make, list and revoke tokens under the sensitive 2FA policy.

import (
	"strings"
	"testing"

	"github.com/sinaneysi/argus/internal/auth"
)

func bearer(tok string) map[string]string { return map[string]string{"Authorization": "Bearer " + tok} }

func TestAPITokenBearerReadsOnly(t *testing.T) {
	e := srvSetup(t)
	adm, _ := e.login("admin")
	ck := map[string]string{auth.COOKIE: adm}
	admTok, err := auth.CreateAPIToken("adm-read", "admin", "admin", 30, "", "", "totp")
	if err != nil {
		t.Fatal(err)
	}
	vwTok, _ := auth.CreateAPIToken("view-read", "viewer", "admin", 30, "", "", "totp")

	// GET routes: the token's role
	r := e.req("GET", "/api/v1/session", nil, nil, bearer(admTok))
	if m := v1JSON(t, r); r.status != 200 || m["user"] != "token:adm-read" || m["role"] != "admin" || m["csrf"] != "" {
		t.Fatal("session", r.status, r.body)
	}
	if r := e.req("GET", "/api/v1/admin/tokens", nil, nil, bearer(admTok)); r.status != 200 || strings.Contains(r.body, "token_hash") ||
		strings.Contains(r.body, admTok) || !strings.Contains(r.body, "view-read") {
		t.Fatal("admin read", r.status, r.body)
	}
	if r := e.req("GET", "/api/v1/admin/tokens", nil, nil, bearer(vwTok)); r.status != 403 {
		t.Fatal("viewer token on an admin read", r.status)
	}
	if r := e.req("GET", "/api/v1/nav", nil, nil, map[string]string{"Authorization": "bearer " + vwTok}); r.status != 200 {
		t.Fatal("scheme is case-insensitive", r.status, r.body)
	}

	// writes: refused before anything else, even with a cookie session and CSRF alongside, even role admin
	for _, p := range []string{"/api/v1/admin/tokens", "/api/v1/admin/tokens/revoke", "/api/v1/admin/save", "/api/v1/review/act",
		"/api/v1/account", "/api/v1/account/2fa/begin", "/api/v1/auth/login", "/api/v1/auth/logout", "/api/v1/theme", "/api/v1/nope", "/anything"} {
		r := e.v1Post(p, ck, map[string]any{"name": "x"}, bearer(admTok))
		if r.status != 403 || v1JSON(t, r)["error"] != "api tokens are read-only" {
			t.Errorf("POST %s: %d %s", p, r.status, r.body)
		}
	}
	// account, 2FA, sign-in, /me and the CSRF cookie: GET refused too
	for _, p := range []string{"/api/v1/me", "/api/v1/csrf", "/api/v1/account", "/api/v1/account/2fa", "/api/v1/account/stepup",
		"/api/v1/auth/options", "/api/v1/auth/mfa", "/auth/login", "/auth/callback"} {
		r := e.req("GET", p, nil, nil, bearer(admTok))
		if r.status != 403 || v1JSON(t, r)["error"] != "api tokens are read-only" {
			t.Errorf("GET %s: %d %s", p, r.status, r.body)
		}
	}
	// every route that answers without a session but health is in the refused list
	for p := range apiOpenGETs {
		if p != "/api/v1/health" && !tokenRefused(p) {
			t.Errorf("%s answers a bearer token", p)
		}
	}
	if r := e.req("GET", "/api/v1/health", nil, nil, bearer("junk")); r.status != 200 {
		t.Fatal("health", r.status)
	}

	// a wrong, revoked or malformed token: the same 401; a cookie alongside does not help
	auth.RevokeAPIToken("view-read", "admin", "", "totp")
	for _, tok := range []string{vwTok, admTok + "x", "argus_pat_nope", "", "Zm9v"} {
		r := e.req("GET", "/api/v1/status", ck, nil, bearer(tok))
		if r.status != 401 || v1JSON(t, r)["error"] != "invalid token" {
			t.Errorf("token %q: %d %s", tok, r.status, r.body)
		}
	}
	// downloads: token works, a wrong one is a JSON 401, never a redirect to sign-in
	if r := e.req("GET", "/cicd/summary.json", nil, nil, bearer(admTok)); r.status != 200 {
		t.Fatal("download", r.status, r.body)
	}
	if r := e.req("GET", "/inventory.csv", nil, nil, bearer("argus_pat_nope")); r.status != 401 || r.loc != "" {
		t.Fatal("download wrong token", r.status, r.loc)
	}

	// cookie sessions unchanged; another Authorization scheme (an edge's Basic) is not a token
	if r := e.req("GET", "/api/v1/session", ck, nil, nil); r.status != 200 || v1JSON(t, r)["user"] != "admin" {
		t.Fatal("cookie", r.status, r.body)
	}
	if r := e.req("GET", "/api/v1/me", ck, nil, map[string]string{"Authorization": "Basic eDp5"}); r.status != 200 {
		t.Fatal("basic + cookie", r.status, r.body)
	}
	if r := e.req("GET", "/api/v1/status", nil, nil, nil); r.status != 401 || v1JSON(t, r)["error"] != "login required" {
		t.Fatal("no session", r.status)
	}
}

func TestAPITokenAdminRoutes(t *testing.T) {
	e := srvSetup(t)
	adm, _ := e.login("admin")
	vw, _ := e.login("view.er")
	nomfa, _ := e.loginNoMFA("admin")
	ck := func(tok string) map[string]string { return map[string]string{auth.COOKIE: tok} }

	r := e.v1Post("/api/v1/admin/tokens", ck(adm), map[string]any{"name": "ci-read", "role": "viewer", "days": "30", "cidrs": "192.0.2.0/24"}, nil)
	m := v1JSON(t, r)
	tok, _ := m["token"].(string)
	if r.status != 200 || !strings.HasPrefix(tok, auth.APITokenPrefix) || m["name"] != "ci-read" {
		t.Fatal("create", r.status, r.body)
	}
	if r := e.req("GET", "/api/v1/admin/tokens", ck(adm), nil, nil); r.status != 200 || strings.Contains(r.body, tok) ||
		!strings.Contains(r.body, `"prefix":"`+tok[10:18]+`"`) || !strings.Contains(r.body, `"state":"active"`) {
		t.Fatal("list", r.status, r.body)
	}
	// the token is limited to its networks (the test client is 127.0.0.1)
	if r := e.req("GET", "/api/v1/status", nil, nil, bearer(tok)); r.status != 401 {
		t.Fatal("outside the networks", r.status)
	}
	if r := e.v1Post("/api/v1/admin/tokens", ck(adm), map[string]any{"name": "Bad Name"}, nil); r.status != 400 {
		t.Fatal("bad name", r.status, r.body)
	}
	if r := e.v1Post("/api/v1/admin/tokens", ck(adm), map[string]any{"name": "x", "days": "400"}, nil); r.status != 400 {
		t.Fatal("too long", r.status, r.body)
	}
	if r := e.v1Post("/api/v1/admin/tokens", ck(vw), map[string]any{"name": "x"}, nil); r.status != 403 {
		t.Fatal("viewer", r.status)
	}
	if r := e.v1Post("/api/v1/admin/tokens", ck(nomfa), map[string]any{"name": "x"}, nil); r.status != 403 || v1JSON(t, r)["mfa"] == nil {
		t.Fatal("2fa", r.status, r.body)
	}
	if r := e.v1Post("/api/v1/admin/tokens", ck(adm), map[string]any{"name": "x"}, map[string]string{"X-CSRF-Token": strings.Repeat("0", 24)}); r.status != 403 {
		t.Fatal("csrf", r.status)
	}
	if r := e.v1Post("/api/v1/admin/tokens/revoke", ck(adm), map[string]any{"name": "ci-read"}, nil); r.status != 200 {
		t.Fatal("revoke", r.status, r.body)
	}
	if r := e.v1Post("/api/v1/admin/tokens/revoke", ck(adm), map[string]any{"name": "ci-read"}, nil); r.status != 404 {
		t.Fatal("revoke twice", r.status)
	}
	old := DEMO
	DEMO = true
	defer func() { DEMO = old }()
	if r := e.v1Post("/api/v1/admin/tokens", ck(adm), map[string]any{"name": "demo"}, nil); r.status != 403 || v1JSON(t, r)["error"] != "Disabled in the demo" {
		t.Fatal("demo", r.status, r.body)
	}
}
