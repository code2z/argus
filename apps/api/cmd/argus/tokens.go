package main

// tokens.go: argus tokens create|list|revoke, the read-only API tokens on the auth database (ARGUS_AUTH_DB in the
// file layout, auth/auth.db in the volume). For the first token of an installation, or for scripts on the host; the
// same tokens are managed on Settings → API tokens. Run it as the user that owns the auth database (in a container:
// docker compose exec api /app/argus tokens ...). The token is printed once, on stdout; nothing else is.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/sinaneysi/argus/internal/auth"
	"github.com/sinaneysi/argus/internal/config"
	"github.com/sinaneysi/argus/internal/migrate"
)

const tokensHelp = `usage: argus tokens <create|list|revoke> [flags]

Read-only API tokens: a script sends "Authorization: Bearer argus_pat_..." to the GET routes of /api/v1. A token
never writes, whatever its role. Only its SHA-256 is stored; create prints the token once.

create  -name N -role viewer|admin -days 90 [-cidr 10.0.0.0/8,192.0.2.7] [-by ADMIN]
        -days 1-365 (default 90). -cidr limits the client addresses. -by names the admin who owns it (the token
        stops when that account is disabled or deleted, and an admin token works as viewer once its owner is no
        longer an admin); without -by the owner is "cli".
list    every token: name, prefix, role, state, expiry, last use (never the token).
revoke  -name N   the token stops working at once.
`

func runTokens(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelp(args[:1]) {
		fmt.Fprint(stdout, tokensHelp)
		if len(args) == 0 {
			return 2
		}
		return 0
	}
	sub := args[0]
	fs := flag.NewFlagSet("tokens "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("file", "", "configuration file (default: ARGUS_CONFIG, else "+config.DefaultFile+")")
	name := fs.String("name", "", "token name: 1-40 characters, a-z 0-9 and dash")
	role, days, cidr, by := new(string), new(int), new(string), new(string)
	if sub == "create" {
		fs.StringVar(role, "role", "viewer", "viewer or admin")
		fs.IntVar(days, "days", auth.APITokenDefaultDays, fmt.Sprintf("lifetime in days, 1-%d", auth.APITokenMaxDays))
		fs.StringVar(cidr, "cidr", "", "allowed client networks, comma separated (empty: any)")
		fs.StringVar(by, "by", "", "the admin who owns the token (default: none, owner \"cli\")")
	}
	switch sub {
	case "create", "list", "revoke":
	default:
		fmt.Fprintf(stderr, "argus tokens: unknown command %q\n%s", sub, tokensHelp)
		return 2
	}
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	c, ok := loadQuiet(*file, stderr)
	if !ok {
		return 1
	}
	if c.AuthDB == "" {
		fmt.Fprintln(stderr, "argus tokens: no auth database in the configuration (ARGUS_AUTH_DB)")
		return 1
	}
	if _, err := migrate.ApplyFile(context.Background(), c.AuthDB, migrate.Auth); err != nil {
		fmt.Fprintln(stderr, "argus tokens: auth database:", err)
		return 1
	}
	auth.DB = c.AuthDB
	defer auth.Reset()
	switch sub {
	case "create":
		owner := auth.APITokenCLI
		if *by != "" {
			owner = *by
		}
		tok, err := auth.CreateAPIToken(*name, *role, owner, *days, *cidr, "", "cli")
		var refused auth.ErrAPIToken
		if errors.As(err, &refused) {
			fmt.Fprintln(stderr, "argus tokens create:", refused.Msg)
			return 2
		}
		if err != nil {
			fmt.Fprintln(stderr, "argus tokens create:", err)
			return 1
		}
		fmt.Fprintln(stderr, "Token "+*name+" made. It is shown once; store it as a secret:")
		fmt.Fprintln(stdout, tok)
	case "list":
		now := time.Now().Unix()
		fmt.Fprintf(stdout, "%-24s %-18s %-7s %-8s %-10s %-16s %s\n", "NAME", "PREFIX", "ROLE", "STATE", "EXPIRES", "LAST USED", "NETWORKS")
		for _, t := range auth.APITokens() {
			last := "-"
			if t.LastUsedAt > 0 {
				last = time.Unix(t.LastUsedAt, 0).UTC().Format("2006-01-02 15:04")
			}
			nets := t.AllowCIDRs
			if nets == "" {
				nets = "any"
			}
			fmt.Fprintf(stdout, "%-24s %-18s %-7s %-8s %-10s %-16s %s\n", t.Name, auth.APITokenPrefix+t.Prefix, t.Role, t.State(now),
				time.Unix(t.ExpiresAt, 0).UTC().Format("2006-01-02"), last, nets)
		}
	case "revoke":
		switch err := auth.RevokeAPIToken(*name, auth.APITokenCLI, "", "cli"); {
		case errors.Is(err, auth.ErrNoRow):
			fmt.Fprintf(stderr, "argus tokens revoke: no active token %q\n", *name)
			return 1
		case err != nil:
			fmt.Fprintln(stderr, "argus tokens revoke:", err)
			return 1
		}
		fmt.Fprintln(stdout, "Token "+*name+" revoked.")
	}
	return 0
}
