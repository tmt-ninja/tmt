#!/usr/bin/env node
// Turn the Lottie subset we draw in into tmt-animate data.
// usage: compile.mjs core.json out.json rest=282-432 action=42-282 [tol=0.32] [poses.json]
// Paths are placed on the page, sampled at every frame, and kept only at the frames
// that a smooth curve cannot guess to within `tol` units, 0.12 unless given, and at every
// frame where a clip starts or ends.
import { readFileSync, writeFileSync } from "node:fs";

const TOL = Number(process.argv.find((word) => word.startsWith("tol="))?.slice(4) ?? 0.12);
const read = (file) => JSON.parse(readFileSync(file, "utf8"));
const first = (v) => (Array.isArray(v) ? v[0] : v);
const worstOf = (a, b) => a.reduce((most, n, j) => Math.max(most, Math.abs(n - b[j])), 0);
const tenth = (n) => Math.round(n * 10) / 10;

function ease(a, b, u) {
  const f = (t, p, q) => 3 * (1 - t) ** 2 * t * p + 3 * (1 - t) * t * t * q + t ** 3;
  let [lo, hi] = [0, 1];
  for (let n = 0; n < 40; n++) {
    const t = (lo + hi) / 2;
    if (f(t, first(a.x), first(b.x)) < u) lo = t;
    else hi = t;
  }
  return f(lo, first(a.y), first(b.y));
}

function flat({ v, i, o, c }) {
  const out = [...v[0]];
  for (let a = 0; a < (c ? v.length : v.length - 1); a++) {
    const b = (a + 1) % v.length;
    out.push(v[a][0] + o[a][0], v[a][1] + o[a][1], v[b][0] + i[b][0], v[b][1] + i[b][1], ...v[b]);
  }
  return out;
}

function frames(ks, total) {
  if (!ks.a) return Array(total + 1).fill(flat(ks.k));
  const shapes = ks.k.filter((k) => k.s).map((k) => flat(k.s[0]));
  return Array.from({ length: total + 1 }, (_, f) => {
    const i = Math.min(
      Math.max(
        0,
        ks.k.findLastIndex((k) => k.t <= f),
      ),
      shapes.length - 1,
    );
    if (i === shapes.length - 1 || ks.k[i].h) return shapes[i];
    const [a, b] = [ks.k[i], ks.k[i + 1]];
    const e = ease(a.o, a.i, Math.max(0, (f - a.t) / (b.t - a.t)));
    return shapes[i].map((n, j) => n + (shapes[i + 1][j] - n) * e);
  });
}

// The same interpolation as the player, so the error measured here is the error on screen.
function guess(at, rows, i, f) {
  const slope = (n) => {
    const [a, b] = [Math.max(0, n - 1), Math.min(at.length - 1, n + 1)];
    return (j) => (rows[at[b]][j] - rows[at[a]][j]) / (at[b] - at[a]);
  };
  const s = at[i + 1] - at[i];
  const u = (f - at[i]) / s;
  const v = 1 - u;
  const [m, n] = [slope(i), slope(i + 1)];
  return rows[f].map(
    (_, j) =>
      v * v * (1 + 2 * u) * rows[at[i]][j] +
      u * u * (3 - 2 * u) * rows[at[i + 1]][j] +
      u * v * v * s * m(j) -
      u * u * v * s * n(j),
  );
}

let miss = 0;
function keep(exact) {
  const rows = exact.map((row) => row.map(tenth));
  if (exact.every((row) => worstOf(row, exact[0]) < 0.05)) return [0];
  let at = [...new Set(Object.values(clips).flat())].sort((a, b) => a - b);
  for (;;) {
    const add = [];
    let most = 0;
    for (let i = 0; i < at.length - 1; i++) {
      let [bad, where] = [TOL, 0];
      for (let f = at[i] + 1; f < at[i + 1]; f++) {
        const off = worstOf(guess(at, rows, i, f), exact[f]);
        most = Math.max(most, off);
        if (off > bad) [bad, where] = [off, f];
      }
      if (where) add.push(where);
    }
    if (!add.length) {
      miss = Math.max(miss, most);
      return at;
    }
    at = [...at, ...add].sort((a, b) => a - b);
  }
}

const hex = ({ k }) =>
  "#" +
  k
    .slice(0, 3)
    .map((v) =>
      Math.round(v * 255)
        .toString(16)
        .padStart(2, "0"),
    )
    .join("");

const [src, dst, ...rest] = process.argv.slice(2);
const clips = Object.fromEntries(
  rest
    .filter((a) => a.includes("=") && !a.startsWith("tol="))
    .map((a) => [a.split("=")[0], a.split("=")[1].split("-").map(Number)]),
);
const poses = rest.filter((a) => a.endsWith(".json")).map(read)[0] || {};
const film = read(src);
const total = film.op;
const parts = [];
for (const layer of film.layers.toReversed()) {
  const { ks } = layer;
  if (Object.values(ks).some((v) => v.a))
    throw new Error(`${layer.nm}: a moving layer is outside the subset`);
  const scale = ks.s.k[0] / 100;
  const place = (row) => row.map((n, j) => (n - ks.a.k[j % 2]) * scale + ks.p.k[j % 2]);
  for (const group of layer.shapes.toReversed()) {
    const own = group.it.find((x) => x.ty === "tr");
    if (own && (own.p.a || own.r.k || own.s.k[0] !== 100 || own.p.k[0] || own.p.k[1]))
      throw new Error(`${group.nm}: a moved group is outside the subset`);
    let ops = "";
    const rows = Array.from({ length: total + 1 }, () => []);
    const extra = {};
    group.it
      .filter((x) => x.ty === "sh")
      .forEach((sh, index) => {
        const raw = frames(sh.ks, total).map(place);
        const shape = sh.ks.a ? sh.ks.k[0].s[0] : sh.ks.k;
        const used = [0, 1];
        ops += "M";
        const segments = (raw[0].length - 2) / 6;
        for (let g = 0; g < segments; g++) {
          const c = 2 + 6 * g;
          const line = raw.every((r) =>
            [0, 1].every(
              (j) =>
                Math.abs(r[c + j] - r[c + j - 2]) < 0.01 &&
                Math.abs(r[c + j + 2] - r[c + j + 4]) < 0.01,
            ),
          );
          if (line && shape.c && g === segments - 1) continue;
          ops += line ? "L" : "C";
          used.push(...(line ? [c + 4, c + 5] : [0, 1, 2, 3, 4, 5].map((j) => c + j)));
        }
        if (shape.c) ops += "Z";
        raw.forEach((row, f) => rows[f].push(...used.map((j) => row[j])));
        for (const [name, groups] of Object.entries(poses)) {
          const pose = groups[group.nm] && [groups[group.nm]].flat()[index];
          if (!pose) continue;
          const base = raw[0];
          const drawn = place(flat(pose));
          (extra[name] ||= []).push(...used.map((j) => Math.round((drawn[j] - base[j]) * 10)));
        }
      });
    const at = keep(rows);
    const ints = at.map((f) => rows[f].map((n) => Math.round(n * 10)));
    const part = {
      n: group.nm,
      o: ops,
      k: ints.map((row, i) => (i ? row.map((n, j) => n - ints[i - 1][j]) : row)),
    };
    if (at.length > 1) part.t = at;
    const paint = group.it.find((x) => x.ty === "fl" || x.ty === "st");
    if (paint.ty === "fl") part.f = hex(paint.c);
    else Object.assign(part, { s: hex(paint.c), w: +(paint.w.k * scale).toFixed(2) });
    if (layer.ip > 0 || layer.op < total) part.r = [layer.ip, layer.op];
    if (Object.keys(extra).length) part.p = extra;
    parts.push(part);
  }
}
writeFileSync(
  dst,
  JSON.stringify({
    w: film.w,
    h: film.h,
    fps: film.fr,
    len: total,
    clips,
    poses: Object.keys(poses),
    parts,
  }),
);
console.log(
  `${parts.length} parts, ${parts.reduce((n, p) => n + p.k.length, 0)} keys, largest miss ${miss.toFixed(3)} units`,
);
