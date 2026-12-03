// The two homepage demos. Everything here is illustrative; the real scheduler is not involved.
const T = 120; // abstract time
// row, name, desired start, duration
export const JOBS = [[0, "build", 6, 18], [1, "tests", 10, 20], [2, "tsc", 14, 14], [3, "lint", 18, 12], [0, "pack", 50, 14], [1, "e2e", 56, 16], [2, "cargo", 60, 12]];

export const loadAt = (sch, t) => sch.filter(o => o.s <= t && t < o.e).length;

export function schedule(mode, limit) {
  const out = [], aEnd = [0, 0, 0, 0]; let first = 0;
  JOBS.map((j, i) => ({ i, d: j[2], len: j[3], a: j[0] })).sort((p, q) => p.d - q.d || p.i - q.i).forEach(j => {
    const r = Math.max(j.d, aEnd[j.a]); // an agent asks for its next job only after its previous one ended
    let t = mode === "turns" ? Math.max(r, first) : r;
    if (mode === "turns") for (;;) { // the whole span must fit under the limit, and jobs start in order
      const done = out.filter(Boolean), pts = [t, ...done.filter(o => o.s > t && o.s < t + j.len).map(o => o.s)];
      if (pts.every(p => loadAt(done, p) < limit)) break;
      t = Math.min(...done.filter(o => o.e > t).map(o => o.e));
    }
    first = t; aEnd[j.a] = t + j.len;
    out[j.i] = { s: t, e: t + j.len, d: r };
  });
  return out;
}

function start() {
  const $ = id => document.getElementById(id);
  const NS = $("tl").namespaceURI;
  const reduce = matchMedia("(prefers-reduced-motion: reduce)");
  const S = { limit: 2, mode: "all", paused: false };
  const OVER = 2; // fixed illustrative line: about 2 heavy jobs at once, not tied to the parallel limit
  const live = t => { $("live").textContent = ""; setTimeout(() => { $("live").textContent = t; }, 30); };
  const svgEl = (n, a, p) => { const e = document.createElementNS(NS, n); for (const k in a) e.setAttribute(k, a[k]); if (p) p.appendChild(e); return e; };

  /* ---------- timeline ---------- */
  const COL = ["#f1a7b6", "#8fb08a", "#e9b53c", "#e5503a"], BL = ["pink", "sage", "gold", "tom"];
  const host = $("tlhost"), svg = $("tl");
  let G, blk = [], ghosts = [], ridge, ridgeEls = [], fadeT, lastW = 0;


  function build() {
    const W = Math.floor(host.clientWidth); if (!W) return;
    lastW = W;
    const k = parseFloat(getComputedStyle(document.documentElement).fontSize) / 16; // room for labels follows the text size
    const mob = W < 640 * k, H = mob ? 24 : 30 * k, P = mob ? 36 + 26 * k : 54 * k, X0 = mob ? 48 : 52 + 98 * k, X1 = W - 14, u = (mob ? 16 : 20) + 6 * k;
    const row0 = mob ? 10 + 26 * k : 28 * k, rowsEnd = row0 + 3 * P + H / 2 + 14, loadTop = rowsEnd + 14 * k, BASE = loadTop + 4 * u + 16, Ht = BASE + 10 + 14 * k;
    G = { mob, H, P, X0, X1, u, row0, BASE, sx: t => X0 + (X1 - X0) * t / T };
    svg.setAttribute("viewBox", `0 0 ${W} ${Ht}`); svg.style.height = Ht + "px";
    [...svg.querySelectorAll(":scope > :not(desc)")].forEach(n => n.remove());
    const defs = svgEl("defs", {}, svg);
    const cp = svgEl("clipPath", { id: "hot" }, defs);
    svgEl("rect", { x: 0, y: 0, width: W, height: BASE - (OVER + .3) * u }, cp);
    for (let i = 0; i < 4; i++) {
      const y = row0 + i * P;
      svgEl("line", { x1: X0, x2: X1, y1: y, y2: y, stroke: "#1e0a0e", "stroke-width": 2 }, svg);
      const g = svgEl("g", { transform: `translate(${mob ? 4 : 8} ${y - (mob ? 15 : 18)}) scale(${mob ? .47 : .56})` }, svg);
      svgEl("g", { class: "bob", style: `--at:${-i * .4}s` }, g).innerHTML = `<use href="#b-${BL[i]}"/>`;
      if (!mob) svgEl("text", { x: 52, y: y + 5, class: "tl-t" }, svg).textContent = "Agent " + (i + 1);
    }
    const lab = (txt, y, cls) => { svgEl("text", { x: X1, y, "text-anchor": "end", class: cls }, svg).textContent = txt; };
    const oy = BASE - (OVER + .3) * u;
    svgEl("line", { x1: X0, x2: X1, y1: oy, y2: oy, stroke: "#a3281b", "stroke-width": 2.5, "stroke-dasharray": "7 5" }, svg);
    ridge = svgEl("g", { class: "ridge" }, svg);
    const area = svgEl("path", { fill: "#1e0a0e", "fill-opacity": .1 }, ridge);
    const hotA = svgEl("path", { fill: "#e5503a", "fill-opacity": .5, "clip-path": "url(#hot)" }, ridge);
    const out = svgEl("path", { fill: "none", stroke: "#1e0a0e", "stroke-width": 11, "stroke-linejoin": "round" }, ridge);
    const core = svgEl("path", { fill: "none", stroke: "#f5ead2", "stroke-width": 5, "stroke-linejoin": "round" }, ridge);
    const hotC = svgEl("path", { fill: "none", stroke: "#e5503a", "stroke-width": 5, "stroke-linejoin": "round", "clip-path": "url(#hot)" }, ridge);
    ridgeEls = { area, hotA, out, core, hotC };
    lab(mob ? "Mac load" : "Mac load (illustrative)", loadTop + 4, "tl-t");
    if (W > 200 * k) lab(mob ? "Overloaded" : "Overloaded above this line", oy - 7, "tl-o"); // large text on a phone would cover the graph; the legend names the line
    lab("time →", BASE + 6 + 14 * k, "tl-t");
    ghosts = JOBS.map(j => { const w = G.sx(j[2] + j[3]) - G.sx(j[2]); return svgEl("rect", { class: "ghost", x: G.sx(j[2]), y: row0 + j[0] * P - H / 2, width: w, height: H, rx: 6, style: "opacity:0" }, svg); });
    blk = JOBS.map(j => {
      const w = G.sx(j[2] + j[3]) - G.sx(j[2]);
      const g = svgEl("g", { class: "blk" }, svg);
      svgEl("rect", { x: 3, y: 3, width: w, height: H, rx: 6, fill: "#1e0a0e" }, g);
      svgEl("rect", { x: 0, y: 0, width: w, height: H, rx: 6, fill: COL[j[0]], stroke: "#1e0a0e", "stroke-width": 3 }, g);
      const t = svgEl("text", mob ? { x: 0, y: -6, class: "tl-b" } : { x: 10, y: H / 2 + 5 * k, class: "tl-b" }, g); t.textContent = j[1];
      g.style.transition = "none"; return g;
    });
    update(false);
    requestAnimationFrame(() => blk.forEach(g => { g.style.transition = ""; }));
  }

  function update(animate) {
    if (!G) return;
    const sch = schedule(S.mode, S.limit);
    sch.forEach((o, k) => {
      blk[k].style.transform = `translate(${G.sx(o.s)}px,${G.row0 + JOBS[k][0] * G.P - G.H / 2}px)`;
      const t = blk[k].lastChild, x = G.sx(o.s);
      if (G.mob) t.setAttribute("x", Math.min(0, G.X1 - x - t.getComputedTextLength())); // a late job's name must end inside the chart
      ghosts[k].style.opacity = o.s > JOBS[k][2] ? 1 : 0;
    });
    const br = [...new Set([0, T, ...sch.flatMap(o => [o.s, o.e])])].filter(v => v <= T).sort((a, b) => a - b);
    let d = `M${G.X0},${G.BASE}`, peak = 0;
    br.slice(0, -1).forEach((t0, i) => {
      const c = loadAt(sch, t0), y = G.BASE - c * G.u; peak = Math.max(peak, c);
      d += `L${G.sx(t0)},${y}L${G.sx(br[i + 1])},${y}`;
    });
    d += `L${G.X1},${G.BASE}`;
    const paint = () => { const e = ridgeEls; e.out.setAttribute("d", d); e.core.setAttribute("d", d); e.hotC.setAttribute("d", d); e.area.setAttribute("d", d + "Z"); e.hotA.setAttribute("d", d + "Z"); ridge.style.opacity = 1; };
    clearTimeout(fadeT);
    if (animate && !reduce.matches && !S.paused) { ridge.style.opacity = 0; fadeT = setTimeout(paint, 330); } else paint();
    const waited = sch.filter(o => o.s > o.d).length;
    $("status").textContent = S.mode === "turns"
      ? `Taking turns, parallel limit ${S.limit}: at most ${peak} heavy job${peak === 1 ? " runs" : "s run"} at once, ${waited} of 7 waited, and every job still ran.` + (peak > OVER ? " At this limit the load can still cross the overloaded line." : " The ridge stays under the overloaded line.")
      : `Everyone at once: up to ${peak} heavy jobs overlap and the load ridge climbs into the red.`;
  }

  function setMode(m, user) {
    S.mode = m; $("sw").dataset.m = m;
    $("m-all").setAttribute("aria-pressed", m === "all"); $("m-turn").setAttribute("aria-pressed", m === "turns");
    $("hs").hidden = m !== "turns";
    update(true);
    if (user) live($("status").textContent);
  }
  $("m-all").addEventListener("click", () => S.mode !== "all" && setMode("all", true));
  $("m-turn").addEventListener("click", () => S.mode !== "turns" && setMode("turns", true));

  /* ---------- shared parallel limit ---------- */
  function setLimit(n, user) {
    S.limit = Math.min(4, Math.max(1, n));
    document.querySelectorAll(".limval").forEach(e => { e.textContent = S.limit; });
    document.querySelectorAll(".dn").forEach(b => b.setAttribute("aria-disabled", S.limit <= 1));
    document.querySelectorAll(".up").forEach(b => b.setAttribute("aria-disabled", S.limit >= 4));
    if (S.mode === "turns") update(true);
    pump(); render();
    if (user) live(`Parallel limit ${S.limit}.` + (S.mode === "turns" ? " " + $("status").textContent : ""));
  }
  document.querySelectorAll(".dn").forEach(b => b.addEventListener("click", () => { if (b.getAttribute("aria-disabled") !== "true") setLimit(S.limit - 1, true); }));
  document.querySelectorAll(".up").forEach(b => b.addEventListener("click", () => { if (b.getAttribute("aria-disabled") !== "true") setLimit(S.limit + 1, true); }));

  document.querySelectorAll(".pausebtn").forEach(b => b.addEventListener("click", () => {
    S.paused = !S.paused; document.documentElement.classList.toggle("paused", S.paused); $("nowN").classList.remove("pop"); // resuming must not replay it
    document.querySelectorAll(".pausebtn").forEach(x => x.setAttribute("aria-pressed", S.paused));
  }));

  /* ---------- queue board ---------- */
  const CMDS = ["npm run build", "go test ./...", "npm run typecheck", "cargo build", "pnpm test", "xcodebuild test", "pytest -q", "tsc --noEmit"];
  const AG = ["reading the repo", "reasoning", "editing files", "planning a change", "reviewing a diff", "writing a test"];
  const B = { next: 41, called: null, cn: [null, null, null, null], wait: [], tick: 0 };
  const put = (el, v) => { if (el.textContent !== v) el.textContent = v; };
  const tks = new Map(), emptyLi = document.createElement("li");
  emptyLi.className = "empty"; emptyLi.textContent = "Nobody waiting";
  const rnd = (a, b) => a + Math.floor(Math.random() * (b - a + 1));
  const cns = [0, 1, 2, 3].map(() => {
    const li = document.createElement("li"); li.className = "cn";
    li.innerHTML = '<small></small><div class="num"></div><div class="what"></div><div class="prog" aria-hidden="true"><i></i></div>';
    $("cns").appendChild(li); return li;
  });
  function make(mine) { const t = { n: B.next++, cmd: CMDS[rnd(0, CMDS.length - 1)], dur: rnd(5, 10), left: 0, mine }; t.left = t.dur; B.wait.push(t); return t; }
  function dispatch() {
    let running = B.cn.filter(Boolean).length; // never admits past the limit; lowering the limit only holds later jobs
    for (let i = 0; i < 4 && running < S.limit && B.wait.length; i++) {
      if (B.cn[i] || i >= S.limit) continue;
      const t = B.wait.shift(); B.cn[i] = t; B.called = t.n; running++;
      const n = $("nowN"); n.classList.remove("pop"); void n.offsetWidth; if (!reduce.matches && !S.paused) n.classList.add("pop");
    }
  }
  function pump() { // keep 2 jobs waiting after counters fill; bounded, only tops up when short
    const free = Math.max(0, S.limit - B.cn.filter(Boolean).length);
    while (B.wait.length < free + 2) make(false);
    dispatch();
  }
  function render() {
    const running = B.cn.filter(Boolean).length;
    put($("nowN"), B.called == null ? "--" : String(B.called));
    cns.forEach((li, i) => {
      const t = B.cn[i], closed = i >= S.limit, held = !t && !closed && B.wait.length > 0 && running >= S.limit;
      const cls = "cn" + (t ? " live" + (t.mine ? " me" : "") : "") + (closed && !t ? " off" : "");
      if (li.className !== cls) li.className = cls;
      put(li.children[0], "Counter " + (i + 1) + (closed ? (t ? ", closing after this job" : ", closed") : ""));
      put(li.children[1], t ? String(t.n) : (closed ? "closed" : (held ? "held" : "open")));
      put(li.children[2], t ? t.cmd + (t.mine ? " (yours)" : "") : (held ? "Held: limit reached" : " "));
      li.children[3].firstChild.style.transform = `scaleX(${t ? (t.dur - t.left) / t.dur : 0})`;
    });
    const ln = $("line"), want = B.wait.map(t => t.n);
    [...tks.keys()].forEach(n => { if (!want.includes(n)) { tks.get(n).remove(); tks.delete(n); } });
    if (!want.length) { if (emptyLi.parentNode !== ln) ln.appendChild(emptyLi); return; }
    emptyLi.remove();
    B.wait.forEach((t, i) => { // keyed by ticket number: existing nodes stay, only missing ones are created or moved
      let li = tks.get(t.n);
      if (!li) {
        li = document.createElement("li"); li.className = "tk" + (t.mine ? " me" : "");
        li.innerHTML = "<b></b><span></span>"; li.children[0].textContent = t.n; li.children[1].textContent = t.cmd + (t.mine ? " (yours)" : "");
        tks.set(t.n, li);
      }
      if (ln.children[i] !== li) ln.insertBefore(li, ln.children[i] || null);
    });
  }
  function step() {
    if (S.paused) return;
    B.tick++;
    B.cn.forEach((t, i) => { if (t && --t.left <= 0) B.cn[i] = null; });
    if (B.tick % 5 === 0 && B.wait.length < 3) make(false);
    pump(); render();
    if (B.tick % 3 === 0) for (let i = 0; i < 3; i++) $("ag" + i).textContent = AG[(B.tick + i * 2) % AG.length];
  }
  $("take").addEventListener("click", () => {
    if (B.wait.length >= 8) { live("The line is full for this demo. Wait for a counter to free up."); return; }
    const t = make(true); pump(); render();
    const ahead = B.wait.indexOf(t);
    live(`Ticket ${t.n} taken. ` + (ahead < 0 ? "Called straight to a counter." : `${ahead} job${ahead === 1 ? "" : "s"} ahead of you.`));
  });

  /* ---------- static strips for modes ---------- */
  const STRIPS = { // row, start, length, ghost start (delayed block), halo
    fixed: [[0, 4, 80, 0], [1, 14, 80, 0], [2, 84, 80, 30]],
    learn: [[0, 4, 80, 0, 1], [1, 14, 80, 0, 1], [2, 84, 80, 30, 1]],
    adaptive: [[0, 4, 80, 0, 1], [1, 14, 80, 0, 1], [2, 150, 80, 30, 1]]
  };
  document.querySelectorAll("[data-strip]").forEach(s => STRIPS[s.dataset.strip].forEach(([r, x, w, gx, halo]) => {
    const y = 8 + r * 25;
    if (gx) svgEl("rect", { x: gx, y, width: w, height: 18, rx: 4, fill: "none", stroke: "#1e0a0e", "stroke-width": 1.5, "stroke-dasharray": "4 3" }, s);
    if (halo) svgEl("rect", { x: x - 4, y: y - 4, width: w + 8, height: 26, rx: 7, fill: "none", stroke: "#1e0a0e", "stroke-width": 1, "stroke-dasharray": "2 3" }, s);
    svgEl("line", { x1: 0, x2: 240, y1: y + 9, y2: y + 9, stroke: "#1e0a0e", "stroke-width": 1 }, s).setAttribute("opacity", .35);
    svgEl("rect", { x, y, width: w, height: 18, rx: 4, fill: COL[r], stroke: "#1e0a0e", "stroke-width": 2.5 }, s);
  }));

  /* ---------- go ---------- */
  const show = on => document.querySelectorAll("[data-demo]").forEach(e => e.toggleAttribute("hidden", !on));
  const target = document.querySelector(":target"), was = target?.getClientRects()[0]?.top;
  show(true); // build() needs a visible box to measure
  try {
    for (let k = 0; k < 4; k++) make(false);
    setLimit(2, false); build();
    new ResizeObserver(() => { if (Math.abs(host.clientWidth - lastW) > 2) build(); }).observe(host);
  } catch (error) {
    show(false);
    throw error;
  }
  setInterval(step, 1000);
  // the demos just moved the linked section: keep the reader where they were, or go to a section that was hidden
  if (was !== undefined) scrollBy({ top: target.getBoundingClientRect().top - was, behavior: "instant" });
  else if (target && scrollY === 0) target.scrollIntoView({ behavior: "instant" });
  document.documentElement.classList.add("smooth"); // only now, so the jump to a linked section on load is instant
}

if (typeof document !== "undefined") start();
