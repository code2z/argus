package auth

import (
	"errors"
	"strings"
	"testing"
)

func tokenUser(t *testing.T, name, role string, disabled int) {
	t.Helper()
	h, _ := HashPW("Password-12345")
	if _, err := Con().Exec("INSERT INTO users VALUES (?,?,?,?,0,0)", name, h, role, disabled); err != nil {
		t.Fatal(err)
	}
}

func TestAPITokenCreateLookupRevoke(t *testing.T) {
	setup(t)
	tokenUser(t, "boss", "admin", 0)
	tok, err := CreateAPIToken("ci-read", "viewer", "boss", 0, "", "192.0.2.1", "totp")
	if err != nil {
		t.Fatal(err)
	}
	if !reAPIToken.MatchString(tok) {
		t.Fatalf("format %q", tok)
	}
	var stored, prefix string
	Con().QueryRow("SELECT token_hash, prefix FROM api_tokens WHERE name='ci-read'").Scan(&stored, &prefix)
	if stored != tokenHash(tok) || strings.Contains(stored, tok[10:]) || prefix != tok[10:18] {
		t.Fatal("only the hash and the prefix are stored")
	}
	ls := APITokens()
	if len(ls) != 1 || ls[0].State(nowInt()) != "active" || ls[0].ExpiresAt-ls[0].CreatedAt != APITokenDefaultDays*86400 {
		t.Fatalf("list %+v", ls)
	}
	s := LookupAPIToken(tok, "198.51.100.9")
	if s == nil || s.Username != "token:ci-read" || s.Role != "viewer" || s.Source != "token" || s.MFAVia != "token" || !s.IsAPIToken() {
		t.Fatalf("session %+v", s)
	}
	var last int64
	var ip string
	Con().QueryRow("SELECT last_used_at, last_ip FROM api_tokens WHERE name='ci-read'").Scan(&last, &ip)
	if last == 0 || ip != "198.51.100.9" {
		t.Fatal("last use", last, ip)
	}
	// at most once a minute
	LookupAPIToken(tok, "198.51.100.10")
	Con().QueryRow("SELECT last_ip FROM api_tokens WHERE name='ci-read'").Scan(&ip)
	if ip != "198.51.100.9" {
		t.Fatal("touched again within 60 s", ip)
	}
	for _, bad := range []string{"", tok + "x", tok[:len(tok)-1] + "A", "argus_pat_short", strings.Replace(tok, "argus_pat_", "argus_pak_", 1)} {
		if LookupAPIToken(bad, "") != nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if _, err := CreateAPIToken("ci-read", "viewer", "boss", 0, "", "", ""); err == nil {
		t.Fatal("a second active token of the same name")
	}
	if err := RevokeAPIToken("ci-read", "boss", "", "totp"); err != nil {
		t.Fatal(err)
	}
	if LookupAPIToken(tok, "") != nil {
		t.Fatal("revoked token works")
	}
	if err := RevokeAPIToken("ci-read", "boss", "", ""); !errors.Is(err, ErrNoRow) {
		t.Fatal("revoke twice", err)
	}
	// the name of a revoked token can be used again
	if _, err := CreateAPIToken("ci-read", "viewer", "boss", 7, "", "", ""); err != nil {
		t.Fatal("reuse", err)
	}
	var n int
	Con().QueryRow("SELECT count(*) FROM auth_audit WHERE action LIKE 'apitoken.%'").Scan(&n)
	if n < 3 { // create, revoke, create; the refused use too
		t.Fatal("audit rows", n)
	}
}

func TestAPITokenRules(t *testing.T) {
	setup(t)
	tokenUser(t, "boss", "admin", 0)
	tokenUser(t, "reader", "viewer", 0)
	tokenUser(t, "gone", "admin", 1)
	for _, c := range []struct {
		name, role, by, cidrs string
		days                  int
	}{
		{"Bad_Name", "viewer", "boss", "", 0}, {strings.Repeat("a", 41), "viewer", "boss", "", 0}, {"x", "root", "boss", "", 0},
		{"x", "viewer", "boss", "", 366}, {"x", "viewer", "boss", "", -1}, {"x", "viewer", "boss", "10.0.0.0/33", 0},
		{"x", "viewer", "boss", "not-an-ip", 0}, {"x", "viewer", "reader", "", 0}, {"x", "viewer", "gone", "", 0}, {"x", "viewer", "nobody", "", 0},
	} {
		var refused ErrAPIToken
		if _, err := CreateAPIToken(c.name, c.role, c.by, c.days, c.cidrs, "", ""); !errors.As(err, &refused) {
			t.Errorf("%+v: %v", c, err)
		}
	}
	// expiry
	tok, _ := CreateAPIToken("short", "viewer", "boss", 1, "", "", "")
	old := Now
	Now = func() float64 { return old() + 86400 + 5 }
	if LookupAPIToken(tok, "") != nil {
		t.Error("expired token works")
	}
	Now = old
	if ls := APITokens(); ls[0].State(nowInt()+86400+5) != "expired" {
		t.Error("state")
	}
	// networks
	tok, _ = CreateAPIToken("netted", "viewer", "boss", 0, "192.0.2.0/24, 2001:db8::1", "", "")
	if LookupAPIToken(tok, "192.0.2.77") == nil || LookupAPIToken(tok, "2001:db8::1") == nil {
		t.Error("allowed address refused")
	}
	if LookupAPIToken(tok, "198.51.100.1") != nil || LookupAPIToken(tok, "") != nil {
		t.Error("address outside the list accepted")
	}
	var list string
	Con().QueryRow("SELECT allow_cidrs FROM api_tokens WHERE name='netted'").Scan(&list)
	if list != "192.0.2.0/24,2001:db8::1/128" {
		t.Error("normalised list", list)
	}
	// the owner: disabled or deleted stops it; no longer admin caps it at viewer
	tok, _ = CreateAPIToken("adm", "admin", "boss", 0, "", "", "")
	if s := LookupAPIToken(tok, ""); s == nil || s.Role != "admin" {
		t.Fatal("admin token")
	}
	SetRole("boss", "viewer")
	if s := LookupAPIToken(tok, ""); s == nil || s.Role != "viewer" {
		t.Fatal("owner demoted: viewer", s)
	}
	SetDisabled("boss", true)
	if LookupAPIToken(tok, "") != nil {
		t.Fatal("owner disabled: token works")
	}
	SetDisabled("boss", false)
	Con().Exec("DELETE FROM users WHERE username='boss'")
	if LookupAPIToken(tok, "") != nil {
		t.Fatal("owner deleted: token works")
	}
	// a CLI token has no owner
	tok, err := CreateAPIToken("boot", "admin", APITokenCLI, 30, "", "", "cli")
	if err != nil {
		t.Fatal(err)
	}
	if s := LookupAPIToken(tok, ""); s == nil || s.Role != "admin" {
		t.Fatal("cli token")
	}
	var denied int
	Con().QueryRow("SELECT count(*) FROM auth_audit WHERE action='apitoken.use' AND outcome='denied'").Scan(&denied)
	if denied == 0 {
		t.Fatal("refused use not audited")
	}
}
