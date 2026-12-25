// A story's opening breathes, and does its one thing when it comes into view or is clicked.
import { resume } from "./pause.js";
import { animate, isPaused } from "./tmt-animate.js";

const film = JSON.parse(document.getElementById("film").content.textContent);
const find = (selector) => [...document.querySelectorAll(`#blog-article ${selector}`)];
// The wake-up story moves only the clock and its cat; the chart around them is the evidence.
const alarms = find(".part-alarm");
// One film belongs to the opening. A story with several names the drawing of each.
const cast = film.parts
  ? (alarms.length ? alarms : find("svg").slice(0, 1)).map((host) => [host, film])
  : Object.entries(film).flatMap(([name, own]) => find(`.part-${name}`).map((host) => [host, own]));

for (const [host, own] of cast) {
  const actor = animate(host, own);
  const act = () => {
    if (!isPaused() && actor.clip !== "action") actor.start("action", 0.14);
  };
  host.classList.add("live");
  host.addEventListener("click", () => {
    resume();
    act();
  });
  const entry = new IntersectionObserver(
    ([{ isIntersecting }]) => {
      if (!isIntersecting) return;
      entry.disconnect();
      setTimeout(act, 500);
    },
    { threshold: 0.6 },
  );
  entry.observe(actor.picture);
}

// Data drawings: wait below the fold, play once in view, play again on a click.
if (!matchMedia("(prefers-reduced-motion: reduce)").matches)
  for (const svg of document.querySelectorAll("article svg:has(.mv)")) {
    svg.classList.add("wait");
    const play = () => {
      svg.classList.remove("wait", "go");
      svg.getBoundingClientRect();
      svg.classList.add("go");
    };
    const seen = new IntersectionObserver(
      ([e]) => {
        if (e.isIntersecting) {
          seen.disconnect();
          play();
        }
      },
      { threshold: 0.3 },
    );
    seen.observe(svg);
    svg.addEventListener("click", play);
  }
