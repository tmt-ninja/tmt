// A story's opening breathes, and does its one thing when it comes into view or is clicked.
import { resume } from "./pause.js";
import { animate, isPaused } from "./tmt-animate.js";

const film = JSON.parse(document.getElementById("film").content.textContent);
// The wake-up story moves only the clock and its cat; the chart around them is the evidence.
const alarms = document.querySelectorAll("#blog-article .part-alarm");
const hosts = alarms.length ? alarms : [document.querySelector("#blog-article svg")];

for (const host of hosts) {
  const actor = animate(host, film);
  const act = () => {
    if (!isPaused() && actor.clip === "rest") actor.start("action", 0.14);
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
