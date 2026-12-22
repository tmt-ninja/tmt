// The workshop: three crows, smoke and Core at the pigeonholes.
import coreFilm from "./data/core.json";
import elder from "./data/elder.json";
import scout from "./data/scout.json";
import smoke from "./data/smoke.json";
import thief from "./data/thief.json";
import { resume } from "./pause.js";
import { animate, isPaused } from "./tmt-animate.js";

const all = (query, within = document) => [...within.querySelectorAll(query)];
const birds = { scout, thief, elder };
const crows = [];
for (const bird of Object.values(birds)) {
  const [from, to] = bird.clips.fly;
  Object.assign(bird.clips, { off: [from, from + 35], back: [from + 37, to] });
}
for (const part of birds.thief.parts) part.fixed = part.f === "#f23b24";
// Flight carries on past the drawing, up over the top of the page, and home from the other side.
const beyond = (clip, u) => {
  if (clip === "off") return [0, -420 * u ** 2.6];
  if (clip === "back") return [0, -420 * Math.max(0, 1 - u * 1.7) ** 2.2];
  return [0, 0];
};
const fly = (crow) =>
  crow.play("off", () => setTimeout(() => crow.start("back", 0), 1500 + Math.random() * 3500));
for (const view of ["wide", "phone"]) {
  const chimney = document.getElementById(`${view}-smoke`);
  if (chimney) animate(chimney, smoke, { origin: [35, 70] });
  for (const name in birds) {
    const host = document.getElementById(`${view}-${name}`);
    if (!host) continue;
    const crow = animate(host, birds[name], { origin: [100, 130], move: beyond });
    crow.host = host;
    host.classList.add("crow");
    host.addEventListener("click", () => {
      resume();
      if (crow.clip !== "back") fly(crow);
    });
    crows.push(crow);
  }
}
const awake = () => crows.filter((crow) => crow.host.getClientRects().length);

// One bird at a time, and never on a beat.
let before;
(function next() {
  setTimeout(
    () => {
      const free = awake().filter((crow) => crow !== before);
      if (!isPaused() && awake().every((crow) => crow.clip === "rest") && free.length) {
        before = free[Math.floor(Math.random() * free.length)];
        if (Math.random() < 0.3) fly(before);
        else before.play("action");
      }
      next();
    },
    2600 + Math.random() * 4200,
  );
})();

const room = document.querySelector(".room.n1");
const picture = document.createElementNS("http://www.w3.org/2000/svg", "g");
const scene = room.querySelector("svg");
scene.append(picture);
const core = animate(picture, coreFilm, { every: 9, delay: 4 });
for (const child of Array.from(scene.children))
  if (child !== picture && child.tagName !== "title") child.remove();
room.classList.add("live");
room.addEventListener("click", () => {
  resume();
  if (core.clip === "rest") core.play("action");
  else core.kick("pressed", 9);
});

// Heads follow the pointer. A crow looks down into the room you are in.
addEventListener("pointermove", (event) => {
  const box = scene.getBoundingClientRect();
  const x = (event.clientX - box.left) / box.width - 0.5;
  const y = (event.clientY - box.top) / box.height - 0.4;
  const near = Math.hypot(x, y) < 2.2;
  core.pose("lookLeft", near ? Math.min(1, Math.max(0, -x * 1.6)) : 0);
  core.pose("lookRight", near ? Math.min(1, Math.max(0, x * 1.6)) : 0);
  core.pose("lookUp", near ? Math.min(1, Math.max(0, -y * 1.2)) : 0);
});
for (const place of all(".room")) {
  const look = (amount) => {
    const middle = place.getBoundingClientRect();
    const at = middle.left + middle.width / 2;
    const [crow] = awake().sort((a, b) => away(a, at) - away(b, at));
    for (const other of awake()) other.pose("lookDown", other === crow ? amount : 0);
  };
  place.addEventListener("pointerenter", () => look(1));
  place.addEventListener("pointerleave", () => look(0));
  place.addEventListener("focusin", () => look(1));
  place.addEventListener("focusout", () => look(0));
}
function away(crow, x) {
  const box = crow.host.getBoundingClientRect();
  return Math.abs(box.left + box.width / 2 - x);
}
