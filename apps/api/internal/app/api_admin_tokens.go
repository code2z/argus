package app

// Settings → API tokens (admins): GET /api/v1/admin/tokens lists the read-only API tokens (never a hash or a token),
// POST /api/v1/admin/tokens makes one (the token is in that answer only) and POST /api/v1/admin/tokens/revoke ends one.
// Both writes are sensitive (recent 2FA), CSRF-checked and refused in the demo like every other write; a bearer token
// never reaches them (api tokens are read-only). The rules are in internal/auth/apitokens.go.

import (
	"errors"
	"strconv"
	"strings"

	"github.com/sinaneysi/argus/internal/auth"
	"github.com/sinaneysi/argus/internal/py"
)

type apiTokenRow struct {
	auth.APIToken
	State string `json:"state"`
}

func apiAdminTokensJSON(_ py.QS, sess *Session) (any, *apiErr) {
	if e := apiAdminOnly(sess); e != nil {
		return nil, e
	}
	now := NowInt()
	rows := []apiTokenRow{}
	active := 0
	for _, t := range auth.APITokens() {
		st := t.State(now)
		if st == "active" {
			active++
		}
		rows = append(rows, apiTokenRow{t, st})
	}
	return map[string]any{"rows": rows, "active": active, "defaultDays": auth.APITokenDefaultDays, "maxDays": auth.APITokenMaxDays,
		"prefix": auth.APITokenPrefix}, nil
}

// tokensPost answers both writes. A refusal is a 400 with the reason; a made token comes back once, in "token".
func (h *reqCtx) tokensPost(path string, body map[string]any, sess *Session) (any, *apiErr) {
	if e := apiAdminOnly(sess); e != nil {
		return nil, e
	}
	name := strings.TrimSpace(bodyStr(body, "name"))
	if path == "/api/v1/admin/tokens/revoke" {
		switch err := auth.RevokeAPIToken(name, sess.Username, h.ip(), methodOf(sess)); {
		case errors.Is(err, auth.ErrNoRow):
			return nil, &apiErr{404, "No active token of that name."}
		case err != nil:
			panic(err)
		}
		logf("api token revoked: %s by %s", py.Repr(name), sess.Username)
		return map[string]any{"ok": true, "message": "Token " + name + " revoked. It stops working at once."}, nil
	}
	days := 0
	if d := strings.TrimSpace(bodyStr(body, "days")); d != "" {
		n, err := strconv.Atoi(d)
		if err != nil || n < 1 {
			return nil, &apiErr{400, "The lifetime is a number of days."}
		}
		days = n
	}
	tok, err := auth.CreateAPIToken(name, py.OrS(bodyStr(body, "role"), "viewer"), sess.Username, days, bodyStr(body, "cidrs"), h.ip(), methodOf(sess))
	var refused auth.ErrAPIToken
	switch {
	case errors.As(err, &refused):
		return nil, &apiErr{400, refused.Msg}
	case err != nil:
		panic(err)
	}
	logf("api token created: %s by %s", py.Repr(name), sess.Username)
	return map[string]any{"ok": true, "name": name, "token": tok,
		"message": "Token " + name + " made. Copy it now: it is shown only once."}, nil
}
