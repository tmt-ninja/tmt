// The workshop: seven cats and three crows, each always at work.
import core from "./data/core.json";
import desk from "./data/desk.json";
import elder from "./data/elder.json";
import infra from "./data/infra.json";
import marketing from "./data/marketing.json";
import qa from "./data/qa.json";
import scout from "./data/scout.json";
import smoke from "./data/smoke.json";
import terminal from "./data/terminal.json";
import thief from "./data/thief.json";
import web from "./data/web.json";
import { resume } from "./pause.js";
import { animate, isPaused } from "./tmt-animate.js";

// All start at the drawing in the page. The films differ in length, so that nobody moves in step.
const team = [desk, core, terminal, web, infra, marketing, qa];
const birds = { scout, thief, elder };
const between = (n) => Math.min(1, Math.max(0, n));

// A mouse that comes in gets a glance. A click or a tap starts paused pictures again.
function answer(place, actor) {
  place.addEventListener("pointerenter", (event) => {
    if (event.pointerType !== "touch" && !isPaused()) actor.react();
  });
  place.addEventListener("click", () => {
    resume();
    if (!isPaused()) actor.react();
  });
}

const cats = [...document.querySelectorAll(".room")].map((room, i) => {
  const scene = room.querySelector("svg");
  const actor = animate(scene, team[i]);
  room.classList.add("live");
  answer(room, actor);
  return { actor, room, scene };
});

const crows = [];
for (const view of ["wide", "phone"]) {
  const chimney = document.getElementById(`${view}-smoke`);
  if (chimney) animate(chimney, smoke, { origin: [35, 70] });
  for (const [name, film] of Object.entries(birds)) {
    const host = document.getElementById(`${view}-${name}`);
    if (!host) continue;
    const actor = animate(host, film, { origin: [100, 130] });
    host.classList.add("crow");
    answer(host, actor);
    crows.push({ actor, host });
  }
}

// Heads follow a pointer that is near. The closest crow looks down into the room you are in.
addEventListener("pointermove", (event) => {
  if (event.pointerType === "touch") return;
  for (const { actor, scene } of cats) {
    const box = scene.getBoundingClientRect();
    const x = (event.clientX - box.left) / box.width - 0.45;
    const y = (event.clientY - box.top) / box.height - 0.35;
    const near = Math.hypot(x, y) < 1.2 ? 1 : 0;
    actor.pose("lookLeft", near * between(-x * 1.6));
    actor.pose("lookRight", near * between(x * 1.6));
    actor.pose("lookUp", near * between(-y * 1.6));
  }
});
const middle = (node) => {
  const box = node.getBoundingClientRect();
  return box.left + box.width / 2;
};
for (const { room } of cats) {
  room.addEventListener("pointerenter", () => {
    const away = ({ host }) => Math.abs(middle(host) - middle(room));
    const [closest] = crows
      .filter(({ host }) => host.getClientRects().length)
      .sort((a, b) => away(a) - away(b));
    closest?.actor.pose("lookDown", 1);
  });
  room.addEventListener("pointerleave", () => {
    for (const { actor } of crows) actor.pose("lookDown", 0);
  });
}
