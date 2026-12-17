// Shared behaviour for the project sites. Everything here is an enhancement:
// the page reads and works with JavaScript off.

const reduce = matchMedia("(prefers-reduced-motion: reduce)").matches;
const $ = <T extends Element = HTMLElement>(s: string, r: ParentNode = document) => r.querySelector<T>(s);
const $$ = <T extends Element = HTMLElement>(s: string, r: ParentNode = document) => Array.from(r.querySelectorAll<T>(s));

function onView(el: Element, fn: () => void, threshold = 0.2) {
  const io = new IntersectionObserver((es) => {
    for (const e of es) if (e.isIntersecting) { io.disconnect(); fn(); }
  }, { threshold });
  io.observe(el);
}

/* ---------- nav: blur when scrolled, reading progress, current section ---------- */
function nav() {
  const bar = $(".nav"), prog = $(".progress");
  const links = $$<HTMLAnchorElement>(".nav-links a[href^='#']");
  const secs = links.map((a) => document.getElementById(a.hash.slice(1))).filter(Boolean) as HTMLElement[];
  let tick = false;
  const update = () => {
    tick = false;
    const y = scrollY, h = document.documentElement.scrollHeight - innerHeight;
    bar?.classList.toggle("scrolled", y > 8);
    prog?.style.setProperty("--p", String(h > 0 ? y / h : 0));
    let cur = "";
    for (const s of secs) if (s.getBoundingClientRect().top < innerHeight * 0.35) cur = s.id;
    for (const a of links) a.classList.toggle("on", a.hash === "#" + cur);
  };
  addEventListener("scroll", () => { if (!tick) { tick = true; requestAnimationFrame(update); } }, { passive: true });
  update();
}

/* ---------- reveal on scroll ---------- */
function reveal() {
  const els = $$(".rv");
  if (reduce || !("IntersectionObserver" in window)) { els.forEach((e) => e.classList.add("in")); return; }
  const io = new IntersectionObserver((es) => {
    for (const e of es) if (e.isIntersecting) { e.target.classList.add("in"); io.unobserve(e.target); }
  }, { rootMargin: "0px 0px -8% 0px", threshold: 0.08 });
  els.forEach((e) => io.observe(e));
}

/* ---------- animated counters ---------- */
function counters() {
  for (const el of $$("[data-count]")) {
    const to = parseFloat(el.dataset.count || "0"), dec = parseInt(el.dataset.dec || "0", 10);
    const fmt = (v: number) => v.toLocaleString("en-US", { minimumFractionDigits: dec, maximumFractionDigits: dec });
    if (reduce) { el.textContent = fmt(to); continue; }
    el.textContent = fmt(0);
    onView(el, () => {
      const t0 = performance.now(), dur = 1400 + Math.min(900, to * 2);
      const step = (t: number) => {
        const k = Math.min(1, (t - t0) / dur), e = 1 - Math.pow(1 - k, 4);
        el.textContent = fmt(to * e);
        if (k < 1) requestAnimationFrame(step);
      };
      requestAnimationFrame(step);
    }, 0.6);
  }
}

/* ---------- cursor spotlight on cards ---------- */
function spotlight() {
  for (const c of $$(".card, .status-col, .step")) {
    c.addEventListener("pointermove", (e: PointerEvent) => {
      const r = c.getBoundingClientRect();
      c.style.setProperty("--mx", `${e.clientX - r.left}px`);
      c.style.setProperty("--my", `${e.clientY - r.top}px`);
    });
  }
}

/* ---------- hero device stack follows the pointer ---------- */
function tilt() {
  const st = $("[data-tilt]");
  if (!st || reduce) return;
  const inner = $(".stack-in", st)!;
  const hero = st.closest("section") || document.body;
  hero.addEventListener("pointermove", (e: PointerEvent) => {
    if (e.pointerType !== "mouse") return;
    const x = e.clientX / innerWidth - 0.5, y = e.clientY / innerHeight - 0.5;
    inner.style.setProperty("--ry", `${-12 + x * 14}deg`);
    inner.style.setProperty("--rx", `${6 - y * 10}deg`);
  });
  hero.addEventListener("pointerleave", () => { inner.style.removeProperty("--ry"); inner.style.removeProperty("--rx"); });
  // a little parallax while scrolling
  addEventListener("scroll", () => {
    const y = Math.min(scrollY, 800);
    st.style.transform = `translateY(${y * -0.06}px)`;
  }, { passive: true });
}

/* ---------- segmented controls slide a pill under the pressed button ---------- */
function pill(seg: HTMLElement) {
  let p = $(".seg-pill", seg);
  if (!p) { p = document.createElement("span"); p.className = "seg-pill"; seg.prepend(p); }
  const on = $("button[aria-pressed=true]", seg);
  if (on) { p.style.left = on.offsetLeft + "px"; p.style.width = on.offsetWidth + "px"; }
}

/* ---------- lightbox ---------- */
type Shot = { src: string; alt: string };
function lightbox(list: () => Shot[], start: number) {
  let i = start;
  const shots = list();
  const lb = document.createElement("div");
  lb.className = "lb";
  lb.setAttribute("role", "dialog");
  lb.setAttribute("aria-modal", "true");
  lb.innerHTML = `<img alt=""><p></p>
    <button class="lb-x" aria-label="Close">✕</button>
    <button class="lb-p" aria-label="Previous">‹</button>
    <button class="lb-n" aria-label="Next">›</button>`;
  const img = $<HTMLImageElement>("img", lb)!, cap = $("p", lb)!;
  const show = () => { const s = shots[i]; img.src = s.src; img.alt = s.alt; cap.textContent = `${s.alt}  ·  ${i + 1} / ${shots.length}`; };
  const prev = document.activeElement as HTMLElement | null;
  const close = () => { lb.classList.remove("open"); removeEventListener("keydown", key); setTimeout(() => lb.remove(), 250); document.body.style.overflow = ""; prev?.focus(); };
  const go = (d: number) => { i = (i + d + shots.length) % shots.length; show(); };
  const key = (e: KeyboardEvent) => {
    if (e.key === "Escape") close();
    else if (e.key === "ArrowRight") go(1);
    else if (e.key === "ArrowLeft") go(-1);
    else if (e.key === "Tab") { e.preventDefault(); $<HTMLButtonElement>(".lb-x", lb)!.focus(); }
  };
  lb.addEventListener("click", (e) => {
    const t = e.target as HTMLElement;
    if (t.closest(".lb-p")) go(-1); else if (t.closest(".lb-n")) go(1); else if (t !== img) close();
  });
  addEventListener("keydown", key);
  if (shots.length < 2) { $(".lb-p", lb)!.hidden = true; $(".lb-n", lb)!.hidden = true; }
  show();
  document.body.append(lb);
  document.body.style.overflow = "hidden";
  requestAnimationFrame(() => lb.classList.add("open"));
  $<HTMLButtonElement>(".lb-x", lb)!.focus();
}

/* ---------- screenshot gallery ---------- */
function gallery(g: HTMLElement) {
  const slides = $$<HTMLElement>(".g-slide", g), thumbs = $$<HTMLButtonElement>(".g-thumbs button", g);
  const view = $(".g-view", g)!, timer = $(".g-timer", g)!;
  const title = $("[data-g-title]", g)!, text = $("[data-g-text]", g)!, url = $("[data-g-url]", g);
  const base = url?.textContent || "";
  let cur = 0, auto = !reduce, inView = false, t0 = 0, raf = 0;
  const DUR = 6000;

  const visible = () => slides.map((s, i) => i).filter((i) => slides[i].dataset.form === g.dataset.form);
  const theme = () => g.dataset.theme || "dark";
  const pick = (s: HTMLElement) => $<HTMLButtonElement>(theme() === "dark" ? ".v-dark" : ".v-light", s) || $<HTMLButtonElement>("button", s)!;

  // only one of light/dark shows at a time
  const applyTheme = () => {
    for (const el of $$<HTMLElement>(".g-slide", g)) {
      const hasDark = !!$(".v-dark", el);
      $$<HTMLElement>(".v-light", el).forEach((b) => (b.hidden = hasDark && theme() === "dark"));
      $$<HTMLElement>(".v-dark", el).forEach((b) => (b.hidden = theme() !== "dark"));
    }
    for (const th of thumbs) {
      const hasDark = !!$(".v-dark", th);
      $$<HTMLElement>(".v-light", th).forEach((b) => (b.hidden = hasDark && theme() === "dark"));
      $$<HTMLElement>(".v-dark", th).forEach((b) => (b.hidden = theme() !== "dark"));
    }
  };

  const show = (i: number, user = false) => {
    cur = i;
    slides.forEach((s, j) => s.classList.toggle("on", j === i));
    thumbs.forEach((t, j) => { t.classList.toggle("on", j === i); t.setAttribute("aria-current", j === i ? "true" : "false"); });
    const s = slides[i];
    title.textContent = s.dataset.title || "";
    text.textContent = s.dataset.text || "";
    if (url) url.textContent = base + (s.dataset.path || "");
    const th = thumbs[i];
    if (th && user) th.scrollIntoView({ block: "nearest", inline: "nearest", behavior: reduce ? "auto" : "smooth" });
    if (user) auto = false;
    t0 = performance.now();
  };

  const step = (d: number, user = false) => {
    const v = visible(); let k = v.indexOf(cur); if (k < 0) k = 0;
    show(v[(k + d + v.length) % v.length], user);
  };

  const setForm = (f: string) => {
    g.dataset.form = f;
    view.classList.toggle("is-phone", f === "phone");
    thumbs.forEach((t) => (t.hidden = t.dataset.form !== f));
    slides.forEach((s) => (s.hidden = s.dataset.form !== f));
    $$<HTMLButtonElement>("[data-set-form]", g).forEach((b) => b.setAttribute("aria-pressed", String(b.dataset.setForm === f)));
    $$(".seg", g).forEach(pill);
    show(visible()[0]);
  };
  const setTheme = (t: string) => {
    g.dataset.theme = t;
    $$<HTMLButtonElement>("[data-set-theme]", g).forEach((b) => b.setAttribute("aria-pressed", String(b.dataset.setTheme === t)));
    $$(".seg", g).forEach(pill);
    applyTheme();
  };

  g.addEventListener("click", (e) => {
    const t = e.target as HTMLElement;
    const f = t.closest<HTMLElement>("[data-set-form]"); if (f) { auto = false; return setForm(f.dataset.setForm!); }
    const th = t.closest<HTMLElement>("[data-set-theme]"); if (th) { auto = false; return setTheme(th.dataset.setTheme!); }
    if (t.closest("[data-g-prev]")) return step(-1, true);
    if (t.closest("[data-g-next]")) return step(1, true);
    const tb = t.closest<HTMLElement>(".g-thumbs button"); if (tb) return show(+tb.dataset.i!, true);
    const sb = t.closest<HTMLElement>(".g-slide button");
    if (sb) {
      auto = false;
      const v = visible();
      lightbox(() => v.map((i) => { const b = pick(slides[i]); return { src: b.dataset.full!, alt: slides[i].dataset.title || "" }; }), Math.max(0, v.indexOf(cur)));
    }
  });
  g.addEventListener("keydown", (e) => {
    if ((e.target as HTMLElement).closest("input,textarea")) return;
    if (e.key === "ArrowRight") { e.preventDefault(); step(1, true); }
    if (e.key === "ArrowLeft") { e.preventDefault(); step(-1, true); }
  });
  // swipe
  let sx = 0, sy = 0;
  view.addEventListener("touchstart", (e) => { sx = e.touches[0].clientX; sy = e.touches[0].clientY; }, { passive: true });
  view.addEventListener("touchend", (e) => {
    const dx = e.changedTouches[0].clientX - sx, dy = e.changedTouches[0].clientY - sy;
    if (Math.abs(dx) > 40 && Math.abs(dx) > Math.abs(dy)) step(dx < 0 ? 1 : -1, true);
  });
  // pause autoplay while the pointer or focus is inside
  let hold = false;
  g.addEventListener("pointerenter", () => (hold = true));
  g.addEventListener("pointerleave", () => { hold = false; t0 = performance.now(); });
  g.addEventListener("focusin", () => (hold = true));
  g.addEventListener("focusout", () => (hold = false));
  new IntersectionObserver((es) => { inView = es[0].isIntersecting; t0 = performance.now(); }, { threshold: 0.35 }).observe(g);

  const loop = (t: number) => {
    raf = requestAnimationFrame(loop);
    if (!auto || !inView || hold || document.hidden) { timer.style.transform = "scaleX(0)"; if (hold || !inView) t0 = t - 0; return; }
    const k = (t - t0) / DUR;
    timer.style.transform = `scaleX(${Math.min(1, k)})`;
    if (k >= 1) step(1);
  };
  raf = requestAnimationFrame(loop);
  void raf;

  addEventListener("resize", () => $$(".seg", g).forEach(pill));
  setTheme(g.dataset.theme || "dark");
  setForm("desktop");
}

/* ---------- typing terminal ---------- */
function terminal(t: HTMLElement) {
  const btn = $<HTMLButtonElement>(".term-copy", t);
  btn?.addEventListener("click", async () => {
    try {
      await navigator.clipboard.writeText(btn.dataset.copy || "");
      btn.classList.add("done"); $("span", btn)!.textContent = "Copied";
      setTimeout(() => { btn.classList.remove("done"); $("span", btn)!.textContent = "Copy"; }, 1600);
    } catch { /* clipboard refused: leave the text selectable */ }
  });
  if (reduce) return;
  const pre = $("pre", t)!;
  pre.style.setProperty("--term-h", pre.offsetHeight + "px");
  const lines = $$<HTMLElement>(".ln", pre);
  const full = lines.map((l) => l.innerHTML);
  lines.forEach((l) => (l.style.visibility = "hidden"));
  const caret = document.createElement("span"); caret.className = "caret";
  const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));
  onView(t, async () => {
    for (let i = 0; i < lines.length; i++) {
      const l = lines[i];
      l.style.visibility = "visible";
      if (l.dataset.k === "cmd") {
        const p = $(".p", l)!.outerHTML, txt = l.textContent!.replace(/^\$ /, "");
        for (let j = 0; j <= txt.length; j++) {
          l.innerHTML = p; l.append(txt.slice(0, j), caret);
          await sleep(14 + Math.random() * 38);
        }
        await sleep(260);
        l.innerHTML = full[i];
      } else {
        l.innerHTML = full[i];
        await sleep(l.dataset.k === "cmt" ? 120 : 70);
      }
    }
    const last = lines[lines.length - 1];
    last?.after(caret);
  }, 0.4);
}

nav();
reveal();
counters();
spotlight();
tilt();
$$("[data-gallery]").forEach(gallery);
$$("[data-term]").forEach(terminal);
