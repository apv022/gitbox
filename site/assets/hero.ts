// Ritbox: a commit graph that grows across the hero, and the "who can do
// what" explorer built from the default rules in the README.

const reduce = matchMedia("(prefers-reduced-motion: reduce)").matches;

/* ---------- commit graph ---------- */
type Col = { lanes: (number | null)[]; dots: number[]; links: [number, number][]; tag?: string };
function graph(cv: HTMLCanvasElement) {
  const ctx = cv.getContext("2d")!;
  const COLORS = ["#6cb6ff", "#3fb950", "#d2a8ff", "#ff8c00", "#f778ba", "#79c0ff"];
  const NL = 7, GAP = 46;
  let w = 0, h = 0, dpr = 1, run = true;
  let seed = 9;
  const rnd = () => ((seed = (seed * 16807) % 2147483647) / 2147483647);
  // each lane holds a colour index while a branch lives on it
  let lanes: (number | null)[] = [0, null, null, 1, null, null, null];
  const cols: Col[] = [];
  let made = 0, nextColor = 2, tagN = 1;
  const make = (): Col => {
    const links: [number, number][] = [];
    const dots: number[] = [];
    const prev = lanes.slice();
    const live = lanes.map((c, i) => (c === null ? -1 : i)).filter((i) => i >= 0);
    const r = rnd();
    if (r < 0.22 && live.length < 5) { // branch off
      const from = live[Math.floor(rnd() * live.length)];
      const free = lanes.map((c, i) => (c === null ? i : -1)).filter((i) => i >= 0);
      const to = free[Math.floor(rnd() * free.length)];
      lanes[to] = nextColor++ % COLORS.length;
      links.push([from, to]); dots.push(to);
    } else if (r < 0.42 && live.length > 2) { // merge back into main-ish lane
      const from = live.filter((i) => i !== 0)[Math.floor(rnd() * (live.length - 1))];
      const to = live[0] === from ? live[1] : live[0];
      links.push([from, to]); dots.push(to);
      lanes[from] = null;
    }
    for (const i of live) if (lanes[i] !== null && rnd() < 0.45) dots.push(i);
    const col: Col = { lanes: prev.map((c, i) => (c !== null && lanes[i] !== null ? c : c !== null && links.some(([f]) => f === i) ? c : null)), dots, links };
    if (dots.includes(0) && rnd() < 0.08) col.tag = `v0.${tagN++}.0`;
    col.lanes = prev;
    made++;
    return col;
  };
  const size = () => {
    dpr = Math.min(2, devicePixelRatio || 1);
    w = cv.clientWidth; h = cv.clientHeight;
    cv.width = w * dpr; cv.height = h * dpr; ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  };
  size(); addEventListener("resize", size);
  new IntersectionObserver((es) => (run = es[0].isIntersecting)).observe(cv);
  let off = 0, last = 0;
  // keep the graph quiet behind the headline and text on the left
  const calm = (x: number) => {
    if (w < 900) return 0.4;
    const a = Math.min(1, Math.max(0, (x - w * 0.4) / (w * 0.18)));
    return 0.14 + 0.86 * a * a * (3 - 2 * a);
  };
  const laneY = (i: number) => h * 0.12 + i * Math.min(70, (h * 0.7) / NL);
  const draw = (t: number) => {
    if (!reduce) requestAnimationFrame(draw);
    if (!run && !reduce) return;
    const dt = last ? Math.min(50, t - last) : 16; last = t;
    off += dt * 0.028;
    const need = Math.ceil((w + off) / GAP) + 2;
    while (cols.length < need) cols.push(make());
    // drop columns that scrolled off the left
    while (off > GAP * 2) { cols.shift(); off -= GAP; }
    ctx.clearRect(0, 0, w, h);
    ctx.lineWidth = 2.2; ctx.lineCap = "round";
    // draw left to right: column k at x = k*GAP - off
    for (let k = 0; k < cols.length - 1; k++) {
      const a = cols[k], b = cols[k + 1];
      const xa = k * GAP - off, xb = xa + GAP;
      const fade = calm(xa);
      ctx.globalAlpha = Math.max(0, 0.55 * fade);
      for (let i = 0; i < NL; i++) {
        const ca = a.lanes[i], cb = b.lanes[i];
        if (ca !== null && cb !== null) {
          ctx.strokeStyle = COLORS[ca % COLORS.length];
          ctx.beginPath(); ctx.moveTo(xa, laneY(i)); ctx.lineTo(xb, laneY(i)); ctx.stroke();
        }
      }
      for (const [f, to] of b.links) {
        const cf = a.lanes[f] ?? b.lanes[to] ?? 0;
        ctx.strokeStyle = COLORS[(b.lanes[to] ?? cf) % COLORS.length];
        const y0 = laneY(f), y1 = laneY(to);
        ctx.beginPath(); ctx.moveTo(xa, y0); ctx.bezierCurveTo(xa + GAP * 0.6, y0, xb - GAP * 0.6, y1, xb, y1); ctx.stroke();
      }
    }
    for (let k = 0; k < cols.length; k++) {
      const col = cols[k], x = k * GAP - off;
      const fade = calm(x);
      ctx.globalAlpha = Math.max(0, 0.85 * fade);
      for (const i of col.dots) {
        const c = COLORS[(col.lanes[i] ?? cols[k + 1]?.lanes[i] ?? 0) % COLORS.length];
        ctx.fillStyle = "#0a0d12"; ctx.strokeStyle = c; ctx.lineWidth = 2.4;
        ctx.shadowColor = c; ctx.shadowBlur = 14;
        ctx.beginPath(); ctx.arc(x, laneY(i), 5.2, 0, Math.PI * 2); ctx.fill(); ctx.stroke();
        ctx.shadowBlur = 0;
      }
      if (col.tag) {
        const y = laneY(0) - 20;
        ctx.font = "600 11px ui-monospace, monospace";
        const tw = ctx.measureText(col.tag).width + 14;
        ctx.fillStyle = "rgba(63,185,80,.16)"; ctx.strokeStyle = "rgba(63,185,80,.6)"; ctx.lineWidth = 1;
        ctx.beginPath(); ctx.roundRect(x - tw / 2, y - 10, tw, 18, 9); ctx.fill(); ctx.stroke();
        ctx.fillStyle = "#3fb950"; ctx.textAlign = "center"; ctx.textBaseline = "middle"; ctx.fillText(col.tag, x, y);
      }
    }
    ctx.globalAlpha = 1;
  };
  requestAnimationFrame(draw);
  void made;
}

/* ---------- who can do what ---------- */
type Role = "anon" | "reader" | "writer" | "admin";
const ROLES: Record<Role, string> = {
  anon: "Someone with no account and no token, from an ordinary browser or Git client.",
  reader: "A member invited as a reader. They can see and clone, never push.",
  writer: "A member invited as a writer. They push branches and open pull requests.",
  admin: "An admin of this repository. The owner is admin everywhere.",
};
const ACTS: { t: string; cmd: string; ok: Role[]; why: (r: Role, ok: boolean) => string }[] = [
  { t: "Browse and clone a public repository", cmd: "git clone https://git.example.com/lantern.git", ok: ["anon", "reader", "writer", "admin"],
    why: () => "Anyone can read a public repository: browse, search, archives, clone and fetch." },
  { t: "Clone a private repository", cmd: "git clone …/field-notes.git", ok: ["reader", "writer", "admin"],
    why: (r) => r === "anon" ? "Refused, and the answer is the same as for a repository that doesn't exist, so the name doesn't leak." : "Members can read private repositories." },
  { t: "Push a topic branch", cmd: "git push origin gzip", ok: ["writer", "admin"],
    why: (r) => r === "anon" ? "Nobody pushes anonymously." : r === "reader" ? "Readers can't push." : "Writers push branches. Every object is checked with fsck." },
  { t: "Push straight to main", cmd: "git push origin main", ok: ["admin"],
    why: (r) => r === "admin" ? "Admins may push to the protected main branch." : r === "writer" ? "main is protected. Open a pull request; it needs one approval." : r === "anon" ? "Nobody pushes anonymously." : "Readers can't push." },
  { t: "Create a tag", cmd: "git push origin v0.2.0", ok: ["writer", "admin"],
    why: (r, ok) => ok ? "Tags can be created." : r === "anon" ? "Nobody pushes anonymously." : "Readers can't push." },
  { t: "Move or delete a tag", cmd: "git push -f origin v0.1.0", ok: [],
    why: () => "Tags are never moved or deleted, so a release always points where it did." },
  { t: "Force-push or delete a branch", cmd: "git push --force origin main", ok: [],
    why: () => "No ref is force-updated or deleted unless a rule allows it, and none does by default." },
  { t: "Approve your own pull request", cmd: "Review → Approve", ok: [],
    why: () => "The author of a pull request can't approve it. Someone else has to." },
];
function perms(root: HTMLElement) {
  const list = root.querySelector<HTMLElement>("[data-perm-list]")!, desc = root.querySelector<HTMLElement>("[data-perm-desc]")!;
  const items = ACTS.map((a) => {
    const el = document.createElement("div");
    el.className = "perm-item";
    el.innerHTML = `<span class="perm-badge" aria-hidden="true"></span><b></b><code></code><p></p>`;
    el.querySelector("b")!.textContent = a.t;
    el.querySelector("code")!.textContent = a.cmd;
    list.append(el);
    return el;
  });
  const set = (r: Role, animate: boolean) => {
    root.querySelectorAll<HTMLButtonElement>("[data-role]").forEach((b) => b.setAttribute("aria-pressed", String(b.dataset.role === r)));
    desc.textContent = ROLES[r];
    ACTS.forEach((a, i) => {
      const ok = a.ok.includes(r), el = items[i];
      const apply = () => {
        el.dataset.ok = ok ? "yes" : "no";
        el.querySelector(".perm-badge")!.textContent = ok ? "✓" : "✕";
        el.querySelector("p")!.textContent = a.why(r, ok);
        el.setAttribute("aria-label", `${a.t}: ${ok ? "allowed" : "refused"}`);
        el.classList.remove("flip");
      };
      if (animate && !reduce && el.dataset.ok !== (ok ? "yes" : "no")) { setTimeout(() => el.classList.add("flip"), i * 40); setTimeout(apply, 180 + i * 40); }
      else apply();
    });
  };
  root.addEventListener("click", (e) => { const b = (e.target as HTMLElement).closest<HTMLElement>("[data-role]"); if (b) set(b.dataset.role as Role, true); });
  set("writer", false);
}

const cv = document.querySelector<HTMLCanvasElement>("[data-hero]");
if (cv) graph(cv);
const p = document.querySelector<HTMLElement>("[data-perm]");
if (p) perms(p);
