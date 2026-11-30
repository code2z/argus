package auth

// apitokens.go: read-only API tokens. A script or agent sends "Authorization: Bearer argus_pat_<43 chars>" and gets a
// synthetic session (user "token:<name>", the token's role, source and 2FA method "token") on the GET routes of the
// JSON API only; the app refuses a bearer token on every write. Only the SHA-256 of a token is stored; the token is
// shown once, when it is made.
//
// A token stops working when it expires (required, at most 365 days), when it is revoked, when the client address is
// outside its allow list, or when the admin who made it is disabled or deleted. An admin token made by someone who is
// no longer an admin works as a viewer token. Tokens made with the CLI (created_by "cli") have no such owner.

import (
	"database/sql"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
	"sync"
)

const (
	// APITokenPrefix starts every API token.
	APITokenPrefix = "argus_pat_"
	// APITokenMaxDays and APITokenDefaultDays bound a token's lifetime.
	APITokenMaxDays     = 365
	APITokenDefaultDays = 90
	// APITokenCLI is created_by of a token made with `argus tokens create` without -by.
	APITokenCLI = "cli"
	// apiTokenTouch: last_used_at and last_ip are written at most this often (seconds).
	apiTokenTouch = 60
	// apiTokenRefusalLog: a refused known token is written to the audit log at most this often (seconds).
	apiTokenRefusalLog = 300
	apiTokenMaxCIDRs   = 20
)

// API_TOKENS_SCHEMA is migrations/auth/0002_api_tokens.sql (the table is made on first use too, like the 2FA tables).
const API_TOKENS_SCHEMA = `
CREATE TABLE IF NOT EXISTS api_tokens (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE,
  token_hash TEXT NOT NULL UNIQUE, prefix TEXT NOT NULL, role TEXT NOT NULL, created_by TEXT NOT NULL,
  created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL, last_used_at INTEGER, last_ip TEXT, revoked_at INTEGER,
  allow_cidrs TEXT NOT NULL DEFAULT '');
`

var reAPITokenName = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)

// reAPIToken is the whole token: the prefix and 32 random bytes in base64url (43 characters).
var reAPIToken = regexp.MustCompile(`^argus_pat_[A-Za-z0-9_-]{43}$`)

// APIToken is a row of api_tokens (never the hash).
type APIToken struct {
	ID         int64  `json:"-"`
	Name       string `json:"name"`
	Prefix     string `json:"prefix"`
	Role       string `json:"role"`
	CreatedBy  string `json:"createdBy"`
	CreatedAt  int64  `json:"createdAt"`
	ExpiresAt  int64  `json:"expiresAt"`
	LastUsedAt int64  `json:"lastUsedAt"`
	LastIP     string `json:"lastIp"`
	RevokedAt  int64  `json:"revokedAt"`
	AllowCIDRs string `json:"allowCidrs"`
}

// State is active, expired or revoked.
func (t APIToken) State(now int64) string {
	switch {
	case t.RevokedAt > 0:
		return "revoked"
	case now >= t.ExpiresAt:
		return "expired"
	}
	return "active"
}

// IsAPIToken: the session is a bearer token, not a person's sign-in.
func (s *Session) IsAPIToken() bool { return s != nil && s.Source == "token" }

var (
	apiTokensMu  sync.Mutex
	apiTokensFor string // the DB path where the table is known to exist
)

func ensureAPITokens() error {
	apiTokensMu.Lock()
	defer apiTokensMu.Unlock()
	if apiTokensFor == DB {
		return nil
	}
	if _, err := Con().Exec(strings.TrimSpace(API_TOKENS_SCHEMA)); err != nil {
		return err
	}
	apiTokensFor = DB
	return nil
}

func forgetAPITokens() {
	apiTokensMu.Lock()
	apiTokensFor = ""
	apiTokensMu.Unlock()
	refusedMu.Lock()
	refusedLog = map[int64]int64{}
	refusedMu.Unlock()
}

// ParseCIDRs checks an allow list (comma or space separated; a bare address is one host) and returns it normalised.
func ParseCIDRs(s string) (string, error) {
	var out []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' }) {
		if !strings.Contains(f, "/") {
			ip := net.ParseIP(f)
			if ip == nil {
				return "", fmt.Errorf("%q is not an address or CIDR", clip(f, 50))
			}
			if ip.To4() != nil {
				f += "/32"
			} else {
				f += "/128"
			}
		}
		_, n, err := net.ParseCIDR(f)
		if err != nil {
			return "", fmt.Errorf("%q is not an address or CIDR", clip(f, 50))
		}
		out = append(out, n.String())
	}
	if len(out) > apiTokenMaxCIDRs {
		return "", fmt.Errorf("at most %d networks", apiTokenMaxCIDRs)
	}
	return strings.Join(out, ","), nil
}

// cidrAllows: an empty list allows any address; otherwise ip must be inside one network.
func cidrAllows(list, ip string) bool {
	if strings.TrimSpace(list) == "" {
		return true
	}
	addr := net.ParseIP(strings.TrimSpace(ip))
	if addr == nil {
		return false
	}
	for _, c := range strings.Split(list, ",") {
		if _, n, err := net.ParseCIDR(strings.TrimSpace(c)); err == nil && n.Contains(addr) {
			return true
		}
	}
	return false
}

// ErrAPIToken is a refused create or revoke; its text is safe to show.
type ErrAPIToken struct{ Msg string }

func (e ErrAPIToken) Error() string { return e.Msg }

// CreateAPIToken makes a token and returns it in plain text (the only time it exists outside the caller's hands).
// by is the admin who makes it (an enabled admin), or APITokenCLI. days 0 is the default; a name that belongs to a
// revoked or expired token is reused (that row is replaced), an active one is refused. method is how by proved it
// (for the audit log: totp, idp, cli...).
func CreateAPIToken(name, role, by string, days int, cidrs, ip, method string) (string, error) {
	if err := ensureAPITokens(); err != nil {
		return "", err
	}
	name = strings.TrimSpace(name)
	if !reAPITokenName.MatchString(name) {
		return "", ErrAPIToken{"The name is 1-40 characters: a-z, 0-9 and dash."}
	}
	if role != "viewer" && role != "admin" {
		return "", ErrAPIToken{"The role is viewer or admin."}
	}
	if days == 0 {
		days = APITokenDefaultDays
	}
	if days < 1 || days > APITokenMaxDays {
		return "", ErrAPIToken{fmt.Sprintf("The lifetime is 1-%d days.", APITokenMaxDays)}
	}
	list, err := ParseCIDRs(cidrs)
	if err != nil {
		return "", ErrAPIToken{"Allowed networks: " + err.Error() + "."}
	}
	if by != APITokenCLI {
		var r string
		var dis int64
		if Con().QueryRow("SELECT role, disabled FROM users WHERE username=?", by).Scan(&r, &dis) != nil || dis != 0 || r != "admin" {
			return "", ErrAPIToken{"Only an enabled admin can make a token."}
		}
	}
	secret := TokenURLSafe(32)
	token, now := APITokenPrefix+secret, nowInt()
	err = tx(func(t *sql.Tx) error {
		var revoked sql.NullInt64
		var exp int64
		switch err := t.QueryRow("SELECT revoked_at, expires_at FROM api_tokens WHERE name=?", name).Scan(&revoked, &exp); {
		case err == nil && !revoked.Valid && exp > now:
			return ErrAPIToken{"A token with this name is active. Revoke it first, or choose another name."}
		case err == nil:
			if _, err := t.Exec("DELETE FROM api_tokens WHERE name=?", name); err != nil {
				return err
			}
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		_, err := t.Exec(`INSERT INTO api_tokens (name, token_hash, prefix, role, created_by, created_at, expires_at, allow_cidrs)
		                  VALUES (?,?,?,?,?,?,?,?)`, name, tokenHash(token), secret[:8], role, by, now, now+int64(days)*86400, list)
		return err
	})
	if err != nil {
		return "", err
	}
	Log(Event{Actor: by, Action: "apitoken.create", Target: name, IP: ip, Method: method,
		Detail: fmt.Sprintf("role %s, %d days%s", role, days, map[bool]string{true: ", networks " + list, false: ""}[list != ""])})
	return token, nil
}

// APITokens is every token, newest first.
func APITokens() []APIToken {
	if ensureAPITokens() != nil {
		return nil
	}
	rows, err := Con().Query(`SELECT id, name, prefix, role, created_by, created_at, expires_at, COALESCE(last_used_at, 0),
	                          COALESCE(last_ip, ''), COALESCE(revoked_at, 0), allow_cidrs FROM api_tokens ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := []APIToken{}
	for rows.Next() {
		var t APIToken
		if rows.Scan(&t.ID, &t.Name, &t.Prefix, &t.Role, &t.CreatedBy, &t.CreatedAt, &t.ExpiresAt, &t.LastUsedAt, &t.LastIP, &t.RevokedAt, &t.AllowCIDRs) == nil {
			out = append(out, t)
		}
	}
	return out
}

// RevokeAPIToken ends a token at once. ErrNoRow: no token of that name that is not revoked yet.
func RevokeAPIToken(name, by, ip, method string) error {
	if err := ensureAPITokens(); err != nil {
		return err
	}
	res, err := Con().Exec("UPDATE api_tokens SET revoked_at=? WHERE name=? AND revoked_at IS NULL", nowInt(), strings.TrimSpace(name))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoRow
	}
	Log(Event{Actor: by, Action: "apitoken.revoke", Target: name, IP: ip, Method: method})
	return nil
}

var (
	refusedMu  sync.Mutex
	refusedLog = map[int64]int64{} // token id -> last audit row of a refusal
)

// LookupAPIToken is the session of a bearer token from client address ip, or nil. A refusal of a known token
// (expired, revoked, address, owner) goes to the audit log (at most once per token per 5 minutes); the caller
// answers every refusal the same way, so a client cannot tell why.
func LookupAPIToken(token, ip string) *Session {
	if !reAPIToken.MatchString(token) || ensureAPITokens() != nil {
		return nil
	}
	now := nowInt()
	var t APIToken
	var last, revoked sql.NullInt64
	var ownerRole sql.NullString
	var ownerDisabled sql.NullInt64
	err := Con().QueryRow(`SELECT a.id, a.name, a.role, a.created_by, a.created_at, a.expires_at, a.last_used_at, a.revoked_at, a.allow_cidrs,
	                       u.role, u.disabled FROM api_tokens a LEFT JOIN users u ON u.username=a.created_by WHERE a.token_hash=?`, tokenHash(token)).
		Scan(&t.ID, &t.Name, &t.Role, &t.CreatedBy, &t.CreatedAt, &t.ExpiresAt, &last, &revoked, &t.AllowCIDRs, &ownerRole, &ownerDisabled)
	if err != nil {
		return nil
	}
	why := ""
	switch {
	case revoked.Valid:
		why = "revoked"
	case now >= t.ExpiresAt:
		why = "expired"
	case !cidrAllows(t.AllowCIDRs, ip):
		why = "address not allowed"
	case t.CreatedBy != APITokenCLI && (!ownerRole.Valid || ownerDisabled.Int64 != 0):
		why = "owner disabled or deleted"
	}
	if why != "" {
		refusedMu.Lock()
		due := now-refusedLog[t.ID] >= apiTokenRefusalLog
		if due {
			refusedLog[t.ID] = now
		}
		refusedMu.Unlock()
		if due {
			Log(Event{Actor: "token:" + t.Name, Action: "apitoken.use", Target: t.Name, Detail: why, IP: ip, Method: "token", Outcome: "denied"})
		}
		return nil
	}
	role := t.Role
	if t.CreatedBy != APITokenCLI && ownerRole.String != "admin" {
		role = "viewer" // never more than its owner has now
	}
	if !last.Valid || now-last.Int64 >= apiTokenTouch {
		Con().Exec("UPDATE api_tokens SET last_used_at=?, last_ip=? WHERE id=?", now, clip(ip, 64), t.ID)
	}
	return &Session{Username: "token:" + t.Name, Role: role, Source: "token", MFAVia: "token", Created: t.CreatedAt, AuthAt: t.CreatedAt}
}
