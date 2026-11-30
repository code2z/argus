import { HelpQ } from "@/components/HelpQ";
import type { Metadata } from "next";
import { AdminsOnly } from "@/components/Agent";
import { Banners } from "@/components/Section";
import { SettingsTabs } from "@/components/Settings";
import { TokensBody } from "@/components/TokensBody";
import { apiGet, csrfToken, readFlash } from "@/lib/server";
import type { AdminTokens } from "@/lib/types";

export const metadata: Metadata = { title: "API tokens" };

export default async function TokensPage() {
  const [r, csrf, flash] = await Promise.all([apiGet<AdminTokens>("/api/v1/admin/tokens"), csrfToken(), readFlash()]);
  if (r.status === 403) return <><header className="phead"><div><h1>API tokens</h1><HelpQ p="/admin/tokens" /></div></header><AdminsOnly /></>;
  if (r.status !== 200) throw new Error(`/api/v1/admin/tokens answered ${r.status}`);
  return (
    <>
      <header className="phead"><div><h1>API tokens</h1><HelpQ p="/admin/tokens" /><p className="psub">Read-only access to the JSON API for scripts and agents · {r.data.active} active</p></div></header>
      <SettingsTabs cur="/admin/tokens" />
      <div className="stack"><Banners flash={flash} /><TokensBody d={r.data} csrf={csrf} /></div>
    </>
  );
}
