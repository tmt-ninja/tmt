// The Journal shelves: the cat pulls the rope, the belts carry the objects.
import film from "./data/journal.json";
import "./pause.js";
import { animate, isPaused } from "./tmt-animate.js";

const shop = document.querySelector(".shop");
const pages = [...shop.querySelectorAll(".page")];
const newer = document.getElementById("newer");
const older = document.getElementById("older");
const count = document.getElementById("count");
const cat = animate(document.getElementById("journal"), film, { origin: [64, 0] });
const calm = matchMedia("(prefers-reduced-motion: reduce)");
const total = Math.max(...pages.map((page) => Number(page.dataset.page)));
const of = (n) => pages.filter((page) => Number(page.dataset.page) === n);
let now = 1;

function state() {
  newer.setAttribute("aria-disabled", now === 1);
  older.setAttribute("aria-disabled", now === total);
  count.textContent = `Shelf ${now} of ${total}`;
}

// One belt, one speed: the old things and the new things move together and never meet.
const slide = { duration: 780, delay: 330, easing: "cubic-bezier(.45,0,.2,1)", fill: "both" };
function ride(page, out, way, moving) {
  page.getAnimations({ subtree: true }).forEach((one) => one.cancel());
  page.hidden = false;
  page.inert = out;
  if (!moving) return void (page.hidden = out);
  const width = page.getBoundingClientRect().width;
  const here = "translateX(0)";
  const move = page.animate(
    out
      ? [{ transform: here }, { transform: `translateX(${way * width}px)` }]
      : [{ transform: `translateX(${-way * width}px)` }, { transform: here }],
    slide,
  );
  // Everything on the belt leans when it starts and again when it stops.
  for (const [i, thing] of [...page.querySelectorAll(".thing")].entries()) {
    const lean = (n) => ({ transform: `rotate(${n}deg)` });
    thing.animate(
      [lean(0), lean(-way * 2.6), lean(way * 0.6), lean(way * 2.8), lean(-way * 1), lean(0)],
      {
        duration: 1050,
        delay: slide.delay + i * 25,
        easing: "ease-in-out",
      },
    );
    thing.querySelector(".swing").animate(
      [0, -way * 9, way * 4, way * 13, -way * 7, way * 3, 0].map((turn) => ({
        rotate: `${turn}deg`,
      })),
      { duration: 1350, delay: slide.delay + i * 40, easing: "ease-out" },
    );
  }
  if (out)
    move.finished.then(
      () => {
        page.hidden = true;
        move.cancel();
      },
      () => {},
    );
}

function turn(to, moving = !calm.matches && !isPaused()) {
  if (to < 1 || to > total || to === now) {
    if (moving) cat.kick("pressed", 9);
    return;
  }
  const way = to > now ? -1 : 1;
  for (const page of pages) {
    const n = Number(page.dataset.page);
    if (n !== now && n !== to) ride(page, true, way, false);
  }
  of(now).forEach((page) => ride(page, true, way, moving));
  of(to).forEach((page) => ride(page, false, way, moving));
  if (moving) {
    cat.start(way < 0 ? "older" : "newer", 0.08);
    for (const wheel of shop.querySelectorAll(".wheel"))
      wheel.animate([{ rotate: "0deg" }, { rotate: `${way * 400}deg` }], {
        ...slide,
        fill: "none",
      });
    // The handle passes over its own name on the way down.
    for (const name of shop.querySelectorAll(".pull span"))
      name.animate(
        [{ opacity: 1 }, { opacity: 0, offset: 0.2 }, { opacity: 0, offset: 0.75 }, { opacity: 1 }],
        {
          duration: 900,
          delay: 260,
        },
      );
  }
  now = to;
  state();
  const url = new URL(location.href);
  if (now === 1) url.searchParams.delete("page");
  else url.searchParams.set("page", now);
  try {
    history.replaceState(null, "", url);
  } catch {
    // A page opened from a file has no address to change.
  }
}

older.addEventListener("click", () => turn(now + 1));
newer.addEventListener("click", () => turn(now - 1));
let from = null;
shop.addEventListener("pointerdown", (event) => {
  from = event.pointerType === "touch" ? [event.clientX, event.clientY] : null;
});
shop.addEventListener("pointerup", (event) => {
  if (!from) return;
  const [x, y] = [event.clientX - from[0], event.clientY - from[1]];
  from = null;
  if (Math.abs(x) > 48 && Math.abs(x) > Math.abs(y) * 1.5) turn(now + (x < 0 ? 1 : -1));
});
addEventListener("pointermove", (event) => {
  const box = cat.picture.getBoundingClientRect();
  const x = (event.clientX - box.left) / box.width - 0.45;
  const y = (event.clientY - box.top) / box.height - 0.35;
  cat.pose("lookLeft", Math.min(1, Math.max(0, -x * 1.3)));
  cat.pose("lookRight", Math.min(1, Math.max(0, x * 1.3)));
  cat.pose("lookUp", Math.min(1, Math.max(0, -y * 1.6)));
});

const field = document.getElementById("which");
const ref = document.getElementById("ref");
for (const thing of shop.querySelectorAll(".thing, .cart")) {
  const show = () => {
    field.href = thing.getAttribute("href");
    field.textContent = thing.dataset.title;
    ref.textContent = thing.dataset.ref;
  };
  thing.addEventListener("pointerenter", show);
  thing.addEventListener("focus", show);
}
state();
turn(Number(new URLSearchParams(location.search).get("page")) || 1, false);
