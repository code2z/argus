// Settings → API tokens: the list (never a token or hash), Revoke behind its own confirm step, the form that makes one,
// and the write action: the new token comes back in the action's answer only (never the flash), refusals keep the entries.
import { prerenderToNodeStream } from "react-dom/static";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { noInlineStyle } from "./no-inline-style";

const answers: Record<string, { status: number; data: unknown }> = {};
const posted: { path: string; body: Record<string, unknown> }[] = [];
const flashes: string[] = [];
let answer: { status: number; data: unknown } = { status: 200, data: { ok: true, message: "Saved." } };

vi.mock("@/lib/server", () => ({
  back: async (to: string) => { throw new Error("REDIRECT " + to); },
  apiGet: vi.fn(async (path: string) => ({ ...(answers[path.split("?")[0]!] ?? { status: 404, data: {} }), setCookies: [] })),
  apiPost: vi.fn(async (path: string, body: Record<string, unknown>) => { posted.push({ path, body }); return { ...answer, setCookies: [] }; }),
  csrfToken: vi.fn(async () => "csrf-token-0123456789"),
  readFlash: vi.fn(async () => null),
  field: (fd: FormData, k: string) => String(fd.get(k) ?? "").slice(0, 2000),
  formCsrf: (fd: FormData) => String(fd.get("csrf") ?? ""),
  setFlash: vi.fn(async (m: string) => { flashes.push(m); }),
}));
vi.mock("next/navigation", () => ({ useRouter: () => ({ refresh() {}, replace() {} }), usePathname: () => null, redirect: (to: string) => { throw new Error("REDIRECT " + to); }, notFound: () => { throw new Error("NOT FOUND"); } }));
vi.mock("next/cache", () => ({ revalidatePath: vi.fn() }));

const API = "/api/v1/admin/tokens";
const now = 1_800_000_000;
const base = {
  active: 1, defaultDays: 90, maxDays: 365, prefix: "argus_pat_",
  rows: [
    { name: "metrics-export", prefix: "Ab3dE6gH", role: "viewer", createdBy: "admin", createdAt: now - 86400, expiresAt: now + 80 * 86400, lastUsedAt: now - 300, lastIp: "192.0.2.7", revokedAt: 0, allowCidrs: "192.0.2.0/24", state: "active" },
    { name: "old-script", prefix: "Zz9yX8wV", role: "admin", createdBy: "cli", createdAt: now - 90 * 86400, expiresAt: now - 86400, lastUsedAt: 0, lastIp: "", revokedAt: now - 3600, allowCidrs: "", state: "revoked" },
  ],
};

beforeEach(() => {
  for (const k of Object.keys(answers)) delete answers[k];
  posted.length = 0; flashes.length = 0;
  answer = { status: 200, data: { ok: true, message: "Saved." } };
});

async function html(el: React.ReactNode): Promise<string> {
  const { prelude } = await prerenderToNodeStream(el);
  const parts: Buffer[] = [];
  for await (const c of prelude) parts.push(Buffer.from(c as Uint8Array));
  return noInlineStyle(Buffer.concat(parts).toString("utf8").replace(/<!-- -->/g, ""));
}
const render = async (d: unknown, status = 200) => {
  answers[API] = { status, data: d };
  const { default: Page } = await import("@/app/(app)/admin/tokens/page");
  return html(await Page());
};
const form = (o: Record<string, string>) => {
  const fd = new FormData();
  fd.set("csrf", "csrf-token-0123456789");
  for (const [k, v] of Object.entries(o)) fd.set(k, v);
  return fd;
};

describe("API tokens", () => {
  it("lists the tokens with prefix, role, state, expiry, last use and networks, and the tab", async () => {
    const out = await render(base);
    for (const w of ["<h1>API tokens</h1>", 'aria-current="page"', "1 active", "metrics-export", "argus_pat_Ab3dE6gH…", "192.0.2.0/24", "192.0.2.7",
      ">active<", ">revoked<", "by cli", "Make a token", 'name="cidrs"', 'name="days"', 'max="365"', 'value="90"', 'value="create"'])
      expect(out).toContain(w);
    expect(out).not.toMatch(/ style="/);
  });
  it("puts Revoke behind its own confirm step, and none on a revoked token", async () => {
    const out = await render(base);
    expect(out).toMatch(/popovertarget="tok-revoke-metrics-export"/i);
    expect(out).toContain('id="tok-revoke-metrics-export"');
    expect(out).not.toContain('id="tok-revoke-old-script"');
    const step = out.slice(out.indexOf('id="tok-revoke-metrics-export"'), out.indexOf('id="tok-revoke-metrics-export"') + 2000);
    for (const w of ['value="revoke"', 'name="name" value="metrics-export"', "cannot be undone", 'popovertargetaction="hide"']) expect(step.toLowerCase()).toContain(w.toLowerCase());
  });
  it("says so when there is no token yet", async () => {
    const out = await render({ ...base, rows: [], active: 0 });
    expect(out).toContain("No API tokens yet");
  });
  it("is for admins", async () => {
    const out = await render({ error: "Admins only" }, 403);
    expect(out).toContain("Admins only");
    expect(out).not.toContain("<form");
  });
  it("returns a new token in the action's answer only, never in the flash", async () => {
    const { tokenAct } = await import("@/app/(app)/admin/actions");
    const made = ["argus", "pat", "x".repeat(43)].join("_"); // well-formed, made up
    answer = { status: 200, data: { ok: true, name: "ci-read", token: made, message: "Token ci-read made. Copy it now: it is shown only once." } };
    const st = await tokenAct(null, form({ action: "create", name: "ci-read", role: "viewer", days: "30", cidrs: "" }));
    expect(st).toMatchObject({ kind: "ok", name: "ci-read", token: made });
    expect(flashes).toEqual([]);
    expect(posted[0]).toEqual({ path: "/api/v1/admin/tokens", body: { name: "ci-read", role: "viewer", days: "30", cidrs: "" } });
  });
  it("revokes through its own route, and shows refusals, the step-up and the demo", async () => {
    const { tokenAct } = await import("@/app/(app)/admin/actions");
    await tokenAct(null, form({ action: "revoke", name: "ci-read" }));
    expect(posted[0]).toEqual({ path: "/api/v1/admin/tokens/revoke", body: { name: "ci-read" } });
    answer = { status: 400, data: { error: "The lifetime is 1-365 days." } };
    expect(await tokenAct(null, form({ action: "create", name: "x", days: "999" }))).toMatchObject({ kind: "fail", text: "The lifetime is 1-365 days.", values: { name: "x", days: "999" } });
    answer = { status: 403, data: { error: "two-factor authentication required", mfa: "stepup", sensitive: true } };
    await expect(tokenAct(null, form({ action: "create", name: "x" }))).rejects.toThrow("REDIRECT /account/confirm?next=%2Fadmin%2Ftokens&sensitive=1");
    answer = { status: 403, data: { error: "Disabled in the demo" } };
    expect(await tokenAct(null, form({ action: "create", name: "x" }))).toMatchObject({ kind: "info", text: "Disabled in the demo: nothing was sent and nothing changed." });
  });
});
