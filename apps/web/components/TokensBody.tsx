"use client";

import { useActionState, useEffect, useRef } from "react";
import { Banner } from "./Banner";
import { Pill } from "./Pills";
import { tokenAct, type TokensState } from "@/app/(app)/admin/actions";
import type { AdminTokens, ApiToken } from "@/lib/types";
import { Button } from "@/components/ui/button";
import { PlainCard } from "@/components/ui/card";

const NAME = "[a-z0-9-]{1,40}";
const when = (t: number) => (t ? new Date(t * 1000).toISOString().slice(0, 16).replace("T", " ") : "-");
const day = (t: number) => (t ? new Date(t * 1000).toISOString().slice(0, 10) : "-");
const TONE: Record<ApiToken["state"], "ok" | "warn" | "neutral"> = { active: "ok", expired: "warn", revoked: "neutral" };

const Hid = ({ csrf, name }: { csrf: string; name?: string }) => <><input type="hidden" name="csrf" value={csrf} />{name ? <input type="hidden" name="name" value={name} /> : null}</>;

/** The new token, once: a read-only field to copy from, and how a script sends it. */
function Once({ name, token, prefix }: { name: string; token: string; prefix: string }) {
  return (
    <PlainCard as="section" aria-labelledby="tok-once-h">
      <div className="card-h"><h2 id="tok-once-h">Copy the token now</h2><Pill tone="warn">Shown once</Pill></div>
      <p className="set-note">Argus keeps only a hash of <span className="mono">{name}</span>. Store the token in your secret store now: this page does not show it again. Lost it? Revoke it and make a new one.</p>
      <label className="field"><span>Token</span><input id="tok-value" className="mono" readOnly value={token} spellCheck={false} autoComplete="off" onFocus={(e) => e.currentTarget.select()} /></label>
      <p className="muted small">A script sends it on GET requests to <span className="mono">/api/v1/…</span>: <span className="mono">Authorization: Bearer {prefix}…</span>. Every write, the account pages and the web pages refuse it.</p>
    </PlainCard>
  );
}

function Revoke({ c, t }: { c: { action: (fd: FormData) => void; csrf: string; busy: boolean }; t: ApiToken }) {
  const id = `tok-revoke-${t.name}`;
  return (
    <div className="u-acts">
      <Button type="button" popoverTarget={id} variant="destructive-ghost" size="sm" aria-label={`Revoke ${t.name}`}>Revoke…</Button>
      <div popover="auto" id={id} className="u-pop u-ask" role="dialog" aria-labelledby={`${id}-h`}>
        <form action={c.action} className="u-ask-f"><Hid csrf={c.csrf} name={t.name} />
          <h2 id={`${id}-h`}>Revoke <span className="mono">{t.name}</span>?</h2>
          <ul className="u-facts"><li>Scripts that use it get 401 from the next request.</li><li>This cannot be undone: make a new token to give access again.</li></ul>
          <div className="u-ask-b">
            <Button type="button" popoverTarget={id} popoverTargetAction="hide" variant="outline" size="sm">Cancel</Button>
            <Button name="action" value="revoke" disabled={c.busy} variant="destructive" size="sm">{c.busy ? "Working…" : "Revoke token"}</Button>
          </div>
        </form>
      </div>
    </div>
  );
}

/** The token list and the form that makes one. Both post through one action, so a new token stays out of cookies and
 * the URL. Without JavaScript the forms still post and the answer renders in the response. */
export function TokensBody({ d, csrf }: { d: AdminTokens; csrf: string }) {
  const [st, action, busy] = useActionState<TokensState | null, FormData>(tokenAct, null, "/admin/tokens");
  const c = { action, csrf, busy };
  const answer = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!st) return;
    document.querySelectorAll<HTMLElement>(".u-pop:popover-open").forEach((p) => p.hidePopover());
    answer.current?.scrollIntoView({ block: "center" });
  }, [st]);
  const v = st?.values ?? {};
  return (
    <>
      <div ref={answer}>{st ? <Banner b={{ text: st.text, kind: st.kind }} /> : null}</div>
      {st?.token && st.name ? <Once name={st.name} token={st.token} prefix={d.prefix} /> : null}
      <PlainCard as="section" className="l-card" aria-label="API tokens">
        {d.rows.length ? <div className="tablewrap" role="region" aria-label="API tokens" tabIndex={0}><table className="l-table">
          <thead><tr><th>Name</th><th>Prefix</th><th>Role</th><th>State</th><th>Expires</th><th>Last used</th><th>Networks</th><th><span className="sr">Actions</span></th></tr></thead>
          <tbody>{d.rows.map((t) => (
            <tr key={t.name}><td className="mono">{t.name}<br /><span className="muted small">by {t.createdBy}</span></td>
              <td className="mono small" data-label="Prefix">{d.prefix}{t.prefix}…</td>
              <td data-label="Role"><span className="pill neutral">{t.role}</span></td>
              <td data-label="State"><Pill tone={TONE[t.state]}>{t.state}</Pill></td>
              <td className="small" data-label="Expires"><span className="nw">{day(t.expiresAt)}</span></td>
              <td className="muted small" data-label="Last used">{t.lastUsedAt ? <><span className="nw">{when(t.lastUsedAt)}</span><br /><span className="mono">{t.lastIp}</span></> : "never"}</td>
              <td className="mono small" data-label="Networks">{t.allowCidrs ? t.allowCidrs.split(",").join(", ") : <span className="muted">any</span>}</td>
              <td>{t.state === "revoked" ? null : <Revoke c={c} t={t} />}</td></tr>
          ))}</tbody></table></div> : <p className="set-note">No API tokens yet. Make one below; it can only read.</p>}
      </PlainCard>
      <PlainCard as="section" aria-labelledby="tok-new">
        <div className="card-h"><h2 id="tok-new">Make a token</h2></div>
        <p className="set-note">A token reads the JSON API with the role you choose, without single sign-on or 2FA. It never writes, whatever its role. It stops when it expires, when you revoke it, or when your account is disabled.</p>
        <form action={action} className="u-add"><Hid csrf={csrf} /><input type="hidden" name="action" value="create" />
          <label className="field"><span>Name</span><input name="name" required pattern={NAME} maxLength={40} defaultValue={v.name ?? ""} aria-describedby="tok-hint" autoComplete="off" spellCheck={false} /></label>
          <label className="field"><span>Role</span><select name="role" defaultValue={v.role ?? "viewer"}><option>viewer</option><option>admin</option></select></label>
          <label className="field"><span>Days</span><input name="days" type="number" required min={1} max={d.maxDays} defaultValue={v.days ?? String(d.defaultDays)} /></label>
          <label className="field"><span>Allowed networks</span><input name="cidrs" maxLength={1000} defaultValue={v.cidrs ?? ""} placeholder="any (or 10.0.0.0/8, 192.0.2.7)" autoComplete="off" spellCheck={false} /></label>
          <Button disabled={busy}>Make token</Button></form>
        <p className="muted small" id="tok-hint">Name: 1–40 characters, a–z, 0–9 and dash. Days: 1–{d.maxDays}. Networks: addresses or CIDRs, comma separated; empty allows any address.</p>
      </PlainCard>
    </>
  );
}
