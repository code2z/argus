#!/usr/bin/env python3
"""Static snapshot of a running demo for GitHub Pages (or any static host). Development and CI tool, stdlib only.

Signs in as the demo admin through the sign-in form (the same server action a browser without JavaScript uses),
follows every same-site link (GET only), and writes a folder a static host can serve:

  - every page as <path>/index.html; a query variant gets its own stable folder (/incidents?tab=open ->
    /incidents/tab-open/index.html) and every link to it is rewritten. A static host ignores query strings, so a
    variant that was not crawled (a filter form, a typed URL) shows the base page.
  - no script: the app works without JavaScript, so every script is removed and a <meta> CSP replaces the per-request
    nonce header (script-src 'none'; sha256 hashes for any <style> element left).
  - forms that POST stay visible but are inert: they lead to a note page ("changes are disabled"), and so do the
    sign-in, sign-out and account links. GET forms keep working against the base page.
  - a strip on top of every page: "Static demo snapshot · data generated <date>" (the demo strip's own style).
  - 404.html, the stylesheets, fonts and icons the pages use, snapshot.json (page count, for the next run's floor),
    and CNAME when PAGES_CNAME is set. Every URL carries the base path PAGES_BASE (default /argus; "" or "/" for a
    custom domain at the root).

  python3 -I demo/snapshot.py http://127.0.0.1:3000 --out _site [--base /argus] [--cname demo.example.org]
                              [--min-pages 200] [--previous prev.json] [--max-mb 500]

Exit 1 when a page or asset fails (5xx), when fewer pages than the floor were written (--min-pages, and 80% of the
count in --previous, a snapshot.json of the last run), when the folder is larger than --max-mb, or when a written page
links to an internal address the snapshot lacks. SNAPSHOT_LIST=<file> writes the crawled URLs there.
"""
import argparse
import base64
import hashlib
import html
import http.client
import json
import os
import re
import shutil
import sys
import time
import urllib.parse
import uuid

# the default button (components/ui/button.tsx buttonVariants()), for the note and not-found pages
BUTTON = ("ui-btn border-primary bg-primary font-semibold text-primary-foreground hover:border-primary-hover "
          "hover:bg-primary-hover h-(--control) gap-1.5 px-[18px]")
PER_PATH = 60  # at most this many query variants of one path
NOTE = "/snapshot-note"  # the page every inert form and account link leads to
NOTE_TEXT = "This is a static snapshot of the demo; changes are disabled."
START = ["/", "/today", "/review", "/operations", "/incidents", "/problems", "/alerts", "/rca", "/board", "/qa", "/cicd",
         "/inventory", "/vulns", "/runs", "/knowledge", "/help", "/admin", "/admin/users", "/admin/board", "/admin/fix"]
# not pages of the snapshot: links to these lead to the note (sign-in, sign-out, account security)
TO_NOTE = re.compile(r"^/(login|logout|account)(/|$)|^/auth/")
# never fetched as pages: the API, health checks, build assets (assets are fetched from the pages that use them)
NOT_PAGE = re.compile(r"^/(api|_next|static|healthz)(/|$)|^/(favicon\.ico|apple-touch-icon\.png)$")
ASSET = re.compile(r"^/(_next/static|static)/|^/(favicon\.ico|apple-touch-icon\.png)$")
TAG = re.compile(r"<!--.*?-->|<(/?)([a-zA-Z][a-zA-Z0-9-]*)((?:\s+[^\s=/>]+(?:\s*=\s*(?:\"[^\"]*\"|'[^']*'|[^\s>]+))?)*)\s*(/?)>", re.S)
ATTR = re.compile(r"([^\s=/>]+)(?:\s*=\s*(?:\"([^\"]*)\"|'([^']*)'|([^\s>]+)))?")
CSP = ("default-src 'none'; script-src 'none'; style-src 'self'{styles}; img-src 'self'; font-src 'self'; "
       "manifest-src 'self'; base-uri 'none'; form-action 'self'")


class Site:
    """A signed-in HTTP client (cookie jar by hand: the session cookie is Secure, the crawl may be plain http)."""

    def __init__(self, base):
        self.base = base.rstrip("/")
        self.u = urllib.parse.urlsplit(self.base)
        self.jar = {}

    def req(self, method, path, body=None, headers=None):
        h = dict(headers or {})
        if self.jar:
            h["Cookie"] = "; ".join(f"{k}={v}" for k, v in self.jar.items())
        cls = http.client.HTTPSConnection if self.u.scheme == "https" else http.client.HTTPConnection
        for attempt in range(3):
            try:
                conn = cls(self.u.netloc, timeout=60)
                conn.request(method, path, body=body, headers=h)
                r = conn.getresponse()
                data = r.read()
                break
            except (OSError, http.client.HTTPException):
                if attempt == 2:
                    raise
                time.sleep(2)
        for k, v in r.getheaders():
            if k.lower() == "set-cookie":
                name, val = v.split(";")[0].split("=", 1)
                if "max-age=0" in v.lower() or val == "":
                    self.jar.pop(name, None)
                else:
                    self.jar[name] = val
        return r.status, {k.lower(): v for k, v in r.getheaders()}, data

    def login(self, user):
        s, _h, body = self.req("GET", "/login?next=/today")
        if s != 200:
            raise SystemExit(f"/login answered {s}")
        for m in re.finditer(r"<form([^>]*)>(.*?)</form>", body.decode("utf-8", "replace"), re.S):
            inner = m.group(2)
            fields = {k: html.unescape(v) for k, v in re.findall(r'<input[^>]*?name="([^"]+)"[^>]*?value="([^"]*)"', inner)}
            for n in re.findall(r'<input[^>]*?name="([^"]+)"', inner):
                fields.setdefault(n, "")  # the server action's id has no value
            if fields.get("username") != user:
                continue
            b = "----snapshot" + uuid.uuid4().hex
            data = "".join(f'--{b}\r\nContent-Disposition: form-data; name="{k}"\r\n\r\n{v}\r\n' for k, v in fields.items())
            s, h, _ = self.req("POST", "/login", (data + f"--{b}--\r\n").encode(),
                               {"Content-Type": f"multipart/form-data; boundary={b}", "Origin": self.base})
            if s != 303 or "opsr_session" not in self.jar:
                raise SystemExit(f"sign-in as {user} failed ({s} {h.get('location')})")
            return
        raise SystemExit(f"no sign-in form for {user} on /login")


def split(url):
    """An app URL -> (path, sorted query pairs without blanks)."""
    u = urllib.parse.urlsplit(url)
    path = u.path.rstrip("/") or "/"
    q = tuple(sorted((k, v) for k, v in urllib.parse.parse_qsl(u.query, keep_blank_values=True) if v != ""))
    return path, q


def key(url):
    path, q = split(url)
    return path + ("?" + urllib.parse.urlencode(q) if q else "")


def slug(q):
    s = "_".join(re.sub(r"[^A-Za-z0-9.-]+", "-", f"{k}-{v}").strip("-.") for k, v in q) or "q"
    if len(s) > 80:
        s = s[:60].rstrip("-_.") + "-" + hashlib.sha256(s.encode()).hexdigest()[:10]
    return s


class Snapshot:
    def __init__(self, site, out, base, stamp, limit):
        self.site, self.out, self.base, self.stamp, self.limit = site, out, base, stamp, limit
        self.pages = {}      # key -> (status, content type, body bytes) of every 200 page or download
        self.redirects = {}  # key -> target key
        self.errors = []     # (key, status)
        self.skipped = {}    # key -> status (4xx)
        self.assets = set()
        self.files = {}      # key -> path inside the output folder (relative, no leading slash)
        self.variants = {}   # path -> query variants queued
        self.capped = set()  # paths that reached PER_PATH

    # ---- crawl --------------------------------------------------------------------------------------------------
    def crawl(self):
        queue, seen = [key(p) for p in START], set()
        queued = set(queue)
        while queue and len(self.pages) < self.limit:
            k = queue.pop(0)
            if k in seen:
                continue
            seen.add(k)
            s, h, body = self.site.req("GET", k)
            if s >= 500:
                self.errors.append((k, s))
                continue
            if s in (301, 302, 303, 307, 308):
                loc = urllib.parse.urlsplit(urllib.parse.urljoin(self.site.base + k, h.get("location", "")))
                if loc.netloc == self.site.u.netloc and not TO_NOTE.match(loc.path):
                    t = key(loc.path + ("?" + loc.query if loc.query else ""))
                    self.redirects[k] = t
                    if t not in queued:
                        queued.add(t)
                        queue.append(t)
                continue
            if s != 200:
                self.skipped[k] = s
                continue
            ctype = h.get("content-type", "")
            self.pages[k] = (s, ctype, body)
            if "html" not in ctype:
                continue
            for link in self.links(body.decode("utf-8", "replace"), k):
                if link not in queued and self.follow(k, link):
                    queued.add(link)
                    queue.append(link)
        if queue and len(self.pages) >= self.limit:
            print(f"stopped at the limit of {self.limit} pages; {len(queue)} links not followed", file=sys.stderr)

    def follow(self, src, dst):
        """Bound the filter combinations: a variant of the page itself is followed from its base page, or when it sets
        one parameter the page does not have (a tab or a selected row); combinations of filters are not, and each
        path keeps at most PER_PATH variants. A link not followed leads to the base page in the snapshot."""
        (sp, sq), (dp, dq) = split(src), split(dst)
        if dq and dp == sp and sq and not (len(dq) == 1 and dq[0][0] not in dict(sq)):
            return False
        if dq:
            n = self.variants.get(dp, 0)
            if n >= PER_PATH:
                self.capped.add(dp)
                return False
            self.variants[dp] = n + 1
        return True

    def links(self, text, cur):
        text = re.sub(r"<script\b.*?</script>", "", text, flags=re.S | re.I)
        out = []
        for m in TAG.finditer(text):
            if m.group(1) or not m.group(2):
                continue
            tag = m.group(2).lower()
            a = attrs(m.group(3))
            if tag in ("a", "area") and a.get("href"):
                u = urllib.parse.urlsplit(urllib.parse.urljoin(self.site.base + cur, html.unescape(a["href"])))
                if u.scheme in ("http", "https") and u.netloc == self.site.u.netloc:
                    p = u.path or "/"
                    if not TO_NOTE.match(p) and not NOT_PAGE.match(p):
                        out.append(key(p + ("?" + u.query if u.query else "")))
        return out

    # ---- where things go ----------------------------------------------------------------------------------------
    def plan(self):
        """Give every crawled page and download a file path, then every redirect a stub."""
        plain = {split(k)[0] for k in list(self.pages) + list(self.redirects) if not split(k)[1]}
        for k in list(self.pages) + list(self.redirects):
            path, q = split(k)
            html_page = k in self.redirects or "html" in self.pages[k][1]
            if html_page:
                d = path.strip("/")
                if q:
                    sub = slug(q)
                    while (path.rstrip("/") + "/" + sub) in plain:
                        sub += "-q"
                    d = (d + "/" if d else "") + sub
                self.files[k] = (d + "/" if d else "") + "index.html"
            else:
                d, name = os.path.split(path.lstrip("/"))
                if q:
                    stem, ext = os.path.splitext(name)
                    name = f"{stem}--{slug(q)}{ext}"
                self.files[k] = os.path.join(d, name)

    def url_for(self, k, frag=""):
        f = self.files[k]
        f = f[: -len("index.html")] if f.endswith("index.html") else f
        return self.base + "/" + f + frag

    def note_url(self):
        return self.base + NOTE + "/"

    def map_link(self, raw, cur, form=False):
        """An href/src/action as the app wrote it -> the snapshot's URL; external and in-page links unchanged."""
        raw_u = html.unescape(raw).strip()
        if not raw_u or raw_u.startswith("#") or re.match(r"^(mailto|tel|data|javascript):", raw_u, re.I):
            return raw
        u = urllib.parse.urlsplit(urllib.parse.urljoin(self.site.base + cur, raw_u))
        if u.scheme not in ("http", "https") or u.netloc != self.site.u.netloc:
            return raw
        path = u.path or "/"
        frag = "#" + u.fragment if u.fragment else ""
        if TO_NOTE.match(path):
            return self.note_url()
        if ASSET.match(path):
            self.assets.add(path)
            return self.base + path
        k = key(path + ("?" + u.query if u.query and not form else ""))
        # an unknown variant falls back to its base page; on a page without one (a detail page) it stays on the page
        for cand in (k, key(path)) + ((cur,) if split(cur)[0] == split(k)[0] else ()):
            if cand in self.files:
                return self.url_for(cand, frag)
        return self.base + (path if path.endswith("/") or "." in path.rsplit("/", 1)[-1] else path + "/") + frag

    # ---- rewrite one page ---------------------------------------------------------------------------------------
    def rewrite(self, text, cur):
        text = re.sub(r"<script\b.*?</script>", "", text, flags=re.S | re.I)
        text = re.sub(r'<meta[^>]*http-equiv="refresh"[^>]*>', "", text, flags=re.I)
        text = re.sub(r"</?noscript>", "", text, flags=re.I)  # no script runs: the no-JS fallbacks are the page
        out, pos, inert = [], 0, False
        for m in TAG.finditer(text):
            out.append(text[pos:m.start()])
            pos = m.end()
            closing, tag = m.group(1), (m.group(2) or "").lower()
            if not tag or closing:
                if closing and tag == "form":
                    inert = False
                out.append(m.group(0))
                continue
            a = attrs(m.group(3))
            a.pop("nonce", None)
            if tag == "link":
                rel = a.get("rel", "").lower()
                if a.get("as", "").lower() == "script" or rel in ("modulepreload", "prefetch") or a.get("href", "").endswith(".js"):
                    continue
            if tag == "form":
                if a.get("method", "get").lower() == "post":
                    inert = True
                    a = {k: v for k, v in a.items() if k not in ("enctype", "method", "action")}
                    a["action"], a["method"] = self.note_url(), "get"
                elif "action" in a:
                    a["action"] = self.map_link(a["action"] or cur, cur, form=True)
                else:
                    a["action"] = self.map_link(cur, cur, form=True)
            elif tag in ("input", "button", "select", "textarea"):
                if "formaction" in a:  # a button with its own server action
                    a.pop("formenctype", None)
                    a["formaction"], a["formmethod"] = self.note_url(), "get"
                if inert:
                    if tag == "input" and a.get("type", "").lower() == "hidden":
                        continue
                    for k in ("name", "required", "minlength", "pattern", "formenctype"):
                        a.pop(k, None)
            for k in ("href", "src"):
                if k in a and a[k] is not None:
                    a[k] = self.map_link(a[k], cur)
            if "srcset" in a and a["srcset"]:
                a["srcset"] = ", ".join(" ".join([self.map_link(p.split()[0], cur)] + p.split()[1:]) for p in a["srcset"].split(","))
            out.append(render(tag, a, m.group(4)))
        out.append(text[pos:])
        text = "".join(out)
        strip = f'<p class="demo-strip" role="note">Static demo snapshot · data generated {self.stamp}</p>'
        text, n = re.subn(r'<p class="demo-strip"[^>]*>.*?</p>', strip, text, count=1, flags=re.S)
        if not n:
            text = re.sub(r"(<body[^>]*>)", lambda m: m.group(1) + strip, text, count=1)
        styles = "".join(f" 'sha256-{base64.b64encode(hashlib.sha256(s.encode()).digest()).decode()}'"
                         for s in re.findall(r"<style[^>]*>(.*?)</style>", text, re.S | re.I))
        meta = f'<meta http-equiv="Content-Security-Policy" content="{CSP.format(styles=styles)}"/>'
        text = re.sub(r"(<head[^>]*>)", lambda m: m.group(1) + meta, text, count=1)
        return text

    def shell_page(self, title, text):
        """A page in the app's shell (sidebar, top bar), built from Today with the classes the app uses (DESIGN.md)."""
        k = key("/today")
        if k not in self.pages:
            raise SystemExit("/today was not crawled: no shell for the not-found and note pages")
        t = self.pages[k][2].decode("utf-8", "replace")
        t = re.sub(r"<title>[^<]*</title>", f"<title>{html.escape(title)} · Argus</title>", t, count=1)
        t = t.replace(' side-link-on" aria-current="page"', '"')
        t = re.sub(r'<li aria-current="page">[^<]*</li>', f'<li aria-current="page">{html.escape(title)}</li>', t, count=1)
        body = (f'<header class="phead"><div><h1>{html.escape(title)}</h1><p class="psub">{html.escape(text)}</p></div></header>'
                f'<section class="plain-card flex flex-wrap gap-2"><a data-slot="button" class="{BUTTON}" href="/today">'
                f"Go to Today</a></section>")
        t, n = re.subn(r"(<main\b[^>]*>).*?(</main>)", lambda m: m.group(1) + body + m.group(2), t, count=1, flags=re.S)
        if not n:
            raise SystemExit("/today has no <main>: no shell for the not-found and note pages")
        return t

    # ---- write --------------------------------------------------------------------------------------------------
    def write(self, rel, data):
        p = os.path.join(self.out, rel)
        os.makedirs(os.path.dirname(p), exist_ok=True)
        with open(p, "wb") as f:
            f.write(data if isinstance(data, bytes) else data.encode())

    def build(self, cname):
        for k, (_s, ctype, body) in self.pages.items():
            if "html" in ctype:
                self.write(self.files[k], self.rewrite(body.decode("utf-8", "replace"), k))
            else:
                self.write(self.files[k], body)
        for k, t in self.redirects.items():
            target = self.url_for(t) if t in self.files else self.base + "/"
            self.write(self.files[k], redirect_page(target))
        # the not-found page and the note page, in the shell of Today (the app's own not-found page is drawn by
        # JavaScript, so a page without it would be empty)
        self.write("404.html", self.rewrite(self.shell_page(
            "Not found", "Nothing is at this address in the snapshot. The record may be newer than the snapshot, or the "
            "link may be wrong."), "/"))
        self.write(NOTE.strip("/") + "/index.html", self.rewrite(self.shell_page(
            "Changes are disabled", NOTE_TEXT + " Sign-in, sign-out and account settings are not part of it either: run "
            "the demo yourself (demo/compose.yml) to try them."), NOTE))
        self.fetch_assets()
        n_html = sum(1 for f in self.files.values() if f.endswith(".html"))
        self.write("snapshot.json", json.dumps({"generated": self.stamp, "pages": len(self.pages), "html": n_html,
                                                "redirects": len(self.redirects)}, indent=1) + "\n")
        if cname:
            self.write("CNAME", cname + "\n")

    def fetch_assets(self):
        done, todo = set(), sorted(self.assets)
        while todo:
            path = todo.pop()
            if path in done:
                continue
            done.add(path)
            s, h, body = self.site.req("GET", path)
            if s != 200:
                self.errors.append((path, s))
                continue
            if "css" in h.get("content-type", "") or path.endswith(".css"):
                css = body.decode("utf-8", "replace")

                def fix(m, path=path):
                    ref = m.group(2)
                    if re.match(r"^(data:|https?:|#)", ref):
                        return m.group(0)
                    absu = urllib.parse.urljoin(path, ref)
                    p = urllib.parse.urlsplit(absu).path
                    todo.append(p)
                    return f"url({m.group(1)}{self.base}{absu}{m.group(1)})"

                body = re.sub(r"url\(\s*(['\"]?)([^'\")]+)\1\s*\)", fix, css).encode()
            self.write(path.lstrip("/"), body)

    # ---- check the result: every internal link has a file --------------------------------------------------------
    def check_links(self):
        broken = {}
        for root, _d, names in os.walk(self.out):
            for n in names:
                if not n.endswith(".html"):
                    continue
                f = os.path.join(root, n)
                text = open(f, encoding="utf-8").read()
                for m in re.finditer(r'\s(?:href|src|action|formaction)="([^"]*)"', text):
                    u = urllib.parse.urlsplit(html.unescape(m.group(1)))
                    if u.scheme or u.netloc or not u.path.startswith("/"):
                        continue
                    if not self.exists(u.path):
                        broken.setdefault(u.path, os.path.relpath(f, self.out))
        return broken

    def exists(self, path):
        if self.base and not (path == self.base or path.startswith(self.base + "/")):
            return False
        rel = path[len(self.base):].lstrip("/")
        p = os.path.join(self.out, rel)
        return os.path.isfile(p) or os.path.isfile(os.path.join(p, "index.html"))


def attrs(s):
    a = {}
    for m in ATTR.finditer(s or ""):
        v = next((g for g in m.group(2, 3, 4) if g is not None), None)
        a.setdefault(m.group(1).lower(), v)
    return a


def render(tag, a, selfclose):
    parts = [tag] + [k if v is None else f'{k}="{v}"' for k, v in a.items()]
    return "<" + " ".join(parts) + ("/>" if selfclose else ">")


def redirect_page(target):
    t = html.escape(target)
    return (f'<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"/><meta http-equiv="Content-Security-Policy" '
            f"content=\"default-src 'none'\"/><meta name=\"robots\" content=\"noindex, nofollow\"/>"
            f'<meta http-equiv="refresh" content="0; url={t}"/><title>Moved</title></head>'
            f'<body><p>This page moved to <a href="{t}">{t}</a>.</p></body></html>\n')


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("site", help="the running demo, e.g. http://127.0.0.1:3000")
    ap.add_argument("--out", required=True)
    ap.add_argument("--base", default=os.environ.get("PAGES_BASE", "/argus"), help="URL base path; '' for a domain root")
    ap.add_argument("--cname", default=os.environ.get("PAGES_CNAME", ""))
    ap.add_argument("--user", default=os.environ.get("DEMO_ADMIN", "demo.admin"))
    ap.add_argument("--max", type=int, default=5000)
    ap.add_argument("--min-pages", type=int, default=int(os.environ.get("PAGES_MIN", "200")))
    ap.add_argument("--max-mb", type=int, default=500, help="fail above this size (GitHub Pages allows 1 GB)")
    ap.add_argument("--previous", default="", help="snapshot.json of the last run: fewer than 80%% of its pages fails")
    a = ap.parse_args()
    base = "/" + a.base.strip().strip("/") if a.base.strip().strip("/") else ""
    if os.path.exists(a.out):
        if os.listdir(a.out) and not os.path.isfile(os.path.join(a.out, "snapshot.json")):
            raise SystemExit(f"{a.out} is not empty and holds no snapshot.json: refusing to replace it")
        shutil.rmtree(a.out)
    os.makedirs(a.out)
    site = Site(a.site)
    site.login(a.user)
    snap = Snapshot(site, a.out, base, time.strftime("%Y-%m-%d %H:%M UTC", time.gmtime()), a.max)
    snap.crawl()
    if os.environ.get("SNAPSHOT_LIST"):
        with open(os.environ["SNAPSHOT_LIST"], "w") as f:
            f.write("\n".join(list(snap.pages) + list(snap.redirects)) + "\n")
    snap.plan()
    snap.build(a.cname.strip())
    broken = snap.check_links()
    size = sum(os.path.getsize(os.path.join(r, n)) for r, _d, ns in os.walk(a.out) for n in ns)
    floor = a.min_pages
    if a.previous and os.path.isfile(a.previous):
        try:
            floor = max(floor, int(0.8 * json.load(open(a.previous))["pages"]))
        except (ValueError, KeyError, TypeError):
            print(f"ignoring {a.previous}: not a snapshot.json", file=sys.stderr)
    if snap.capped:
        print(f"variants capped at {PER_PATH} for: {' '.join(sorted(snap.capped))}")
    print(f"pages {len(snap.pages)} (floor {floor}), redirects {len(snap.redirects)}, assets {len(snap.assets)}, "
          f"skipped {len(snap.skipped)} {dict(sorted(snap.skipped.items())[:10])}, size {size / 1e6:.1f} MB, base '{base}'")
    bad = False
    if snap.errors:
        bad = True
        print("5xx or failed assets:", snap.errors[:20], file=sys.stderr)
    if len(snap.pages) < floor:
        bad = True
        print(f"only {len(snap.pages)} pages, below the floor {floor}", file=sys.stderr)
    if size > a.max_mb * 1e6:
        bad = True
        print(f"the snapshot is {size / 1e6:.0f} MB, above {a.max_mb} MB", file=sys.stderr)
    if broken:
        bad = True
        print(f"{len(broken)} broken internal links:", file=sys.stderr)
        for p, f in sorted(broken.items())[:30]:
            print(f"  {p}  (in {f})", file=sys.stderr)
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main())
