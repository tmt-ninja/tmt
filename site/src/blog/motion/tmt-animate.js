// tmt-animate: plays paper-cut characters made of morphing paths.
// One clock for the page, nothing runs off screen. A drawn pose (look here, be startled)
// can be added to whatever is playing through a spring, and so can one short action.

const running = new Set();
const still = matchMedia("(prefers-reduced-motion: reduce)");
let paused = still.matches;
let last = 0;
let request = 0;

function tick(now) {
  const dt = Math.min(0.05, (now - last) / 1000);
  last = now;
  request = 0;
  for (const actor of running) actor.step(dt);
  wake();
}

function wake() {
  if (request || paused || document.hidden || !running.size) return;
  last = performance.now();
  request = requestAnimationFrame(tick);
}

document.addEventListener("visibilitychange", wake);

export const isPaused = () => paused;
export function setPaused(value) {
  paused = value;
  if (paused && request) request = cancelAnimationFrame(request) || 0;
  wake();
}

// A picture may hold several actors. They run while any of it is on screen.
const casts = new Map();
const seen = new IntersectionObserver((entries) => {
  for (const { target, isIntersecting } of entries)
    for (const actor of casts.get(target) || [])
      if (isIntersecting) running.add(actor);
      else running.delete(actor);
  wake();
});

// Rows are stored as differences from the row before, in tenths of a unit.
function decode(part) {
  const size = part.k[0].length;
  const rows = [];
  part.k.forEach((row, i) =>
    rows.push(Float32Array.from(row, (n, j) => (i ? rows[i - 1][j] + n / 10 : n / 10))),
  );
  const at = part.t || [0];
  const slopes = rows.map((_, i) => {
    const a = Math.max(0, i - 1);
    const b = Math.min(rows.length - 1, i + 1);
    const span = at[b] - at[a] || 1;
    return Float32Array.from({ length: size }, (_, j) => (rows[b][j] - rows[a][j]) / span);
  });
  return { ...part, at, rows, slopes, size, key: 0, now: rows[0].slice(), from: null };
}

function sample(part, frame) {
  const { at, rows, slopes, now, size } = part;
  if (rows.length === 1) return;
  let i = part.key;
  if (at[i] > frame) i = 0;
  while (i < at.length - 2 && at[i + 1] <= frame) i++;
  part.key = i;
  const span = at[i + 1] - at[i];
  const u = Math.min(1, Math.max(0, (frame - at[i]) / span));
  const v = 1 - u;
  const a = v * v * (1 + 2 * u);
  const b = u * u * (3 - 2 * u);
  const c = u * v * v * span;
  const d = -u * u * v * span;
  const [p, q, m, n] = [rows[i], rows[i + 1], slopes[i], slopes[i + 1]];
  for (let j = 0; j < size; j++) now[j] = a * p[j] + b * q[j] + c * m[j] + d * n[j];
}

const arity = { M: 2, L: 2, C: 6, Z: 0 };
function outline(ops, n) {
  let d = "";
  let i = 0;
  for (const op of ops) {
    d += op;
    for (let k = arity[op]; k--;) d += `${Math.round(n[i++] * 100) / 100} `;
  }
  return d;
}

const NS = "http://www.w3.org/2000/svg";

class Actor {
  constructor(host, data, { origin = [0, 0] } = {}) {
    this.data = data;
    this.picture = host.ownerSVGElement || host;
    this.poses = {};
    for (const name of data.poses || []) this.poses[name] = { value: 0, speed: 0, goal: 0 };
    this.parts = data.parts.map((raw) => {
      const part = decode(raw);
      part.node = document.createElementNS(NS, "path");
      part.node.setAttribute("fill", raw.f || "none");
      if (raw.s) {
        part.node.setAttribute("stroke", raw.s);
        part.node.setAttribute("stroke-width", raw.w);
      }
      part.out = new Float32Array(part.size);
      return part;
    });
    const stage = document.createElementNS(NS, "g");
    if (origin[0] || origin[1])
      stage.setAttribute("transform", `translate(${-origin[0]} ${-origin[1]})`);
    stage.append(...this.parts.map((part) => part.node));
    host.replaceChildren(stage);
    this.start("rest", 0);
    this.draw(true);
    if (!casts.has(this.picture)) casts.set(this.picture, new Set());
    casts.get(this.picture).add(this);
    seen.unobserve(this.picture);
    seen.observe(this.picture);
  }

  // Start a clip now. The pose on screen melts into it, so any moment is a good moment.
  start(name, melt) {
    this.clip = name;
    this.time = 0;
    this.melt = this.meltFor = melt;
    if (melt) for (const part of this.parts) part.from = part.now.slice();
  }

  // Add the action on top of the work in hand, once. The work itself goes on.
  react() {
    this.reaction ??= 0;
    return this;
  }

  // Lean towards an extra pose, 0 to 1. kick() gives it a push that swings back.
  pose(name, amount) {
    if (this.poses[name]) this.poses[name].goal = amount;
    return this;
  }
  kick(name, speed = 12) {
    if (this.poses[name]) this.poses[name].speed += speed;
    return this;
  }

  step(dt) {
    const [from, to] = this.data.clips[this.clip];
    const length = (to - from) / this.data.fps;
    this.time += dt;
    this.melt = Math.max(0, this.melt - dt);
    if (this.time >= length) {
      // Only idle states loop. Story actions and Journal pulls play once.
      if (this.clip === "rest" || this.clip === "after") this.time %= length;
      else this.start(this.data.clips.after ? "after" : "rest", 0);
    }
    if (this.reaction != null) {
      const [first, end] = this.data.clips.action;
      this.reaction += dt * this.data.fps;
      if (this.reaction >= end - first) this.reaction = null;
    }
    for (const spring of Object.values(this.poses)) {
      spring.speed += ((spring.goal - spring.value) * 170 - spring.speed * 20) * dt;
      spring.value += spring.speed * dt;
    }
    this.draw(false);
  }

  draw(all) {
    const { clips, fps, len } = this.data;
    const frame = (clips[this.clip][0] + this.time * fps) % len;
    const old = this.meltFor ? this.melt / this.meltFor : 0;
    const keep = old * old * (3 - 2 * old);
    for (const part of this.parts) {
      if (part.r) {
        const shown = frame >= part.r[0] && frame < part.r[1];
        if (shown !== part.shown) part.node.style.display = shown ? "" : "none";
        part.shown = shown;
        if (!shown && !all) continue;
      }
      if (!all && part.rows.length === 1 && !part.p) continue;
      sample(part, frame);
      const { now, from, out, size } = part;
      if (keep && from) for (let j = 0; j < size; j++) now[j] += (from[j] - now[j]) * keep;
      if (this.reaction != null && part.rows.length > 1) {
        const extra = (part.extra ||= { ...part, now: new Float32Array(size) });
        sample(extra, clips.action[0] + this.reaction);
        for (let j = 0; j < size; j++) now[j] += extra.now[j] - part.rows[0][j];
      }
      let shape = now;
      if (part.p) {
        out.set(now);
        for (const name in part.p) {
          const amount = this.poses[name].value;
          const extra = part.p[name];
          if (Math.abs(amount) > 0.001)
            for (let j = 0; j < size; j++) out[j] += (extra[j] / 10) * amount;
        }
        shape = out;
      }
      const d = outline(part.o, shape);
      if (d !== part.d) part.node.setAttribute("d", (part.d = d));
    }
  }

  remove() {
    casts.get(this.picture)?.delete(this);
    running.delete(this);
  }
}

export const animate = (host, data, options) => new Actor(host, data, options);
