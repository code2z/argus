package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/sinaneysi/argus/internal/auth"
)

// argus tokens on the volume's auth database: create prints the token once (stdout only), list never shows it, revoke
// ends it, and the token works until then.
func TestTokensCLI(t *testing.T) {
	vol := t.TempDir()
	env := filepath.Join(vol, "argus.env")
	os.WriteFile(env, []byte("COMPANY_NAME=Example\nARGUS_PUBLIC_URL=https://argus.example.com\nARGUS_LAYOUT=volume\nARGUS_STATE_DIR="+vol+"\n"), 0o600)
	oldDB := auth.DB
	t.Cleanup(func() { auth.DB = oldDB; auth.Reset() })
	call := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := run(append(append([]string{"tokens"}, args...), "-file", env), &out, &errb)
		return code, out.String(), errb.String()
	}
	code, out, errs := call("create", "-name", "boot", "-role", "admin", "-days", "30", "-cidr", "192.0.2.0/24")
	tok := strings.TrimSpace(out)
	if code != 0 || !regexp.MustCompile(`^argus_pat_[A-Za-z0-9_-]{43}$`).MatchString(tok) || !strings.Contains(errs, "shown once") {
		t.Fatalf("create: %d %q %q", code, out, errs)
	}
	if code, _, errs := call("create", "-name", "boot"); code != 2 || !strings.Contains(errs, "active") {
		t.Fatalf("duplicate: %d %q", code, errs)
	}
	if code, _, _ := call("create", "-name", "x", "-days", "500"); code != 2 {
		t.Fatal("days")
	}
	if code, _, _ := call("create", "-name", "y", "-by", "nobody"); code != 2 {
		t.Fatal("-by must be an enabled admin")
	}
	code, out, _ = call("list")
	if code != 0 || !strings.Contains(out, "boot") || !strings.Contains(out, "argus_pat_"+tok[10:18]) || strings.Contains(out, tok) ||
		!strings.Contains(out, "192.0.2.0/24") || !strings.Contains(out, "active") {
		t.Fatalf("list: %d %q", code, out)
	}
	auth.DB = filepath.Join(vol, "auth", "auth.db")
	auth.Reset()
	if s := auth.LookupAPIToken(tok, "192.0.2.9"); s == nil || s.Role != "admin" {
		t.Fatal("the token works", s)
	}
	if code, out, _ := call("revoke", "-name", "boot"); code != 0 || !strings.Contains(out, "revoked") {
		t.Fatalf("revoke: %d %q", code, out)
	}
	auth.DB = filepath.Join(vol, "auth", "auth.db")
	auth.Reset()
	if auth.LookupAPIToken(tok, "192.0.2.9") != nil {
		t.Fatal("revoked token works")
	}
	if code, _, _ := call("revoke", "-name", "boot"); code != 1 {
		t.Fatal("revoke twice")
	}
	if code, _, _ := call("rotate"); code != 2 {
		t.Fatal("unknown subcommand")
	}
}
