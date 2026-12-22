// One button stops every picture on the page.
import { isPaused, setPaused } from "./tmt-animate.js";

const pause = document.getElementById("pause");
const label = () => (pause.textContent = isPaused() ? "Play the pictures" : "Pause the pictures");
export function resume() {
  if (isPaused() && !matchMedia("(prefers-reduced-motion: reduce)").matches) setPaused(false);
  label();
}
pause.hidden = false;
pause.addEventListener("click", () => {
  setPaused(!isPaused());
  label();
});
label();
