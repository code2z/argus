-- Read-only API tokens (Settings -> API tokens, argus tokens): a script or agent calls the GET routes of the JSON API
-- with "Authorization: Bearer argus_pat_...". Only the SHA-256 of a token is stored; prefix is the first 8 characters
-- after "argus_pat_", shown to name the token. allow_cidrs is a comma list (empty: any address).
CREATE TABLE IF NOT EXISTS api_tokens (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE,
  token_hash TEXT NOT NULL UNIQUE, prefix TEXT NOT NULL, role TEXT NOT NULL, created_by TEXT NOT NULL,
  created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL, last_used_at INTEGER, last_ip TEXT, revoked_at INTEGER,
  allow_cidrs TEXT NOT NULL DEFAULT '');
