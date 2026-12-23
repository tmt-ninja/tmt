# Drawing

The Journal looks like a small workshop made of cut paper, run by seven black cats. The drawings are the charts: a stack is as tall as the
number, a tape is as long as the time.

Open the [drawing kit](../assets/preview.html) locally. Move the three sliders and inspect the source for working scale examples.
Copy the SVG parts with their viewBox. Choose the cat whose work the drawing measures.

## Material

| Part                                  | Value                     |
| ------------------------------------- | ------------------------- |
| Stock (ground)                        | `#c2c8c8`                 |
| Paper (second ground, labels)         | `#f4f4ee`                 |
| Bright paper                          | `#fffef8`                 |
| Machine casing                        | `#505556`                 |
| Ink                                   | `#16191b`                 |
| Red, for what changed or what matters | `#f23b24`, fold `#a92119` |
| Grey, for the before or the rest      | `#969b9b`                 |

Flat shapes with an occasional rough edge where the paper was cut, 2 to 3 unit strokes, real overlaps. No gradients, blur, shadows, rounded cards, pills or icon sets.
Sections change ground with one uneven cut edge.

Headings are a geometric sans (Futura), text a humanist sans (Gill Sans). Both exist only on Apple devices; the font stacks in
`shell.css` own the fallback.

## From number to object

1. Name the quantity in everyday words: rereading, waiting, being interrupted.
2. Find the workshop thing that already has that dimension. Do not invent a metaphor that needs explaining.
3. Draw it to scale from zero, before and after on one scale. Two quantities with different units get two scales, and the page says so.
4. Print the value on or beside the object.

| Quantity                 | Object                           |
| ------------------------ | -------------------------------- |
| Text reread, input size  | Stack of paper, by height        |
| Work finished            | Parcels, by height or count      |
| Messages and deliveries  | Envelopes on a tray, by length   |
| Wake-ups in an hour      | Cuts in a strip, by count        |
| Time taken               | Tape measure, by length          |
| Many single measurements | Punched tape, one hole each      |
| Share removed            | Strip cut by scissors, by length |
| Money paid               | Till receipt, one mark per $100  |

Two to four scenes carry a post. Everything else is a plain list or table: a page where everything is drawn is as tiring as one where
nothing is. If a picture only repeats a bar chart with a paper texture, find a better object or use a sentence.

## Build the measurement

Use the unrounded numbers from [evidence](evidence.md). Keep the same SVG scale across a comparison.
For a positive maximum M, draw `available × value / M`. Label zero without a fill. If every value is zero,
leave the tray empty. Distinguish missing measurements from zero.

- **Stack** — Align the base with the cart deck at y = 0. For 12 of 20 pages in 100 units, build up 60 units.
  Offset sheets sideways only. The cart adds no height to the measure.
- **Cut strip** — Hang `height × (before − after) / before` below the bench. A drop from 50 to 20 fills 60%.
  Label it “share removed”. A zero baseline has no percentage. Show regressions separately.
- **Tape measure** — Move the housing to the exposed length. At six units per minute, 12 minutes ends at x = 72.
  Keep tick spacing constant and exclude the housing from the length.
- **Punched tape** — The blank frame takes a plot from x = 114 to 1027 and y = 348 up to 78.
  Give days equal width. Spread runs within their day. Use elapsed time for height and one hole per valid run.
  Compute medians before any display cap. Label the thread at the change and endpoint.
  State sample size, edge count and exclusions beside the tape. The December example shows 6,341 of 6,343 runs.
  The two negative durations appear only in the caption. Keep labels upright when turning the axes on phones.

## The seven cats

Pick the worker by the task. Marketing sleeps through the quiet stretch of its one-wake strip. QA waits between parcels in the December queue. Core cuts the thirty strips. Desk spills over the newest story on the cart. Two or three appearances are enough for a post. Keep every label, value and measured edge clear.

| Cat         | Silhouette                                             | Red cloth                                                   |
| ----------- | ------------------------------------------------------ | ----------------------------------------------------------- |
| Desk        | Largest, broad shoulders, nicked ear and white bib     | Wide band with short ends                                   |
| Core        | Longest back, deep chest and fast paws                 | Long streaming headband ties                                |
| Terminal UI | Short, square, bobtail, usually seen from behind       | Large scarf knot on the back                                |
| Web         | Small underneath a long coat and plume tail            | Narrow neckerchief                                          |
| Infra       | Compact sprinter with a thick neck and powerful thighs | Forehead strip and front leg wraps                          |
| Marketing   | Nearly round, folded ears, pleased with the count      | Sash with a pencil tucked below the chin                    |
| QA          | Smallest, all ears and young legs, white tail tip      | Oversized band sagging over the far eye with a visible fold |

Keep one white `>_` per cat on the red cloth. Turn the head toward the task. Show a profile, the back of the head or a tucked chin. Keep the eyes calm and stubborn.

### Draw a new pose

1. Start from the matching [cast drawing](../assets/preview.html). Study the weight on the paws and the curve of the spine. Explore six to eight gestures on one sheet with an image tool when available. Use original studies and real cat anatomy.
2. Pick the gesture that reads fastest. Redraw by hand with a few Bézier points where direction changes. Overlay the study at half opacity to check the gesture. Avoid automatic tracing.
3. Cut one flowing outline from nose to tail. Keep a full chest and thighs. Taper the limbs into small flat paws. Hide overlaps inside the shoulder and hip. No visible joints, pinched tail root or round elbow ends. Put far limbs in `#2d3336`. Use a single thin cut to separate black shapes.
4. Remove the cloth and details. Fill all seven silhouettes black at one scale with the tallest 60 px high. If two could trade places, change the build. Inspect again at page size and twice that size.
5. Let one observed detail identify each prop. Keep a third of a room clear. Tilt something only when its weight or support explains the angle. Vary the wrapping and fastening of parcels without changing measured dimensions.

## Home page

Follow [adding-a-story.md](adding-a-story.md). Numbers, places, titles and the paid total come from
the build; never type them into a drawing.

## Movement

Our player, `site/src/blog/motion/tmt-animate.js`, plays outline shapes that change form.

- In the house every cat keeps working, each at its own pace. Give neighbours different lengths and
  start them apart: things that move in step look like a machine. In a story the opening breathes, acts
  once when it comes into view and again when it is selected.
- Draw whole outlines at each key moment. Turning cut-out limbs on pins shows the joints.
- Every action starts and ends in the resting pose, and the resting pose must be a real one: weight on
  the floor, no limb in the air.
- Lead with the head, let the body follow, and let cloth, ears and tail arrive last.
- Keep the point count of a shape the same through its whole film. Export Lottie, then
  `node compile.mjs animation.json out.json rest=a-b action=c-d poses.json`. Add `tol=0.32` for a long
  loop: it keeps fewer frames, and the difference does not show at page size.
- A story's film is `motion/data/stories/<slug>.json`. The build puts it in that page and adds the pause
  control. The still drawing must equal the film's first frame, or the picture jumps on load.
  Several films in one story: name each drawing with a class `part-<name>` and store `{ "<name>": film }`.
  A film whose action changes the scene for good has a third clip, `after`, that loops from its last frame.
  A page also shows what lies outside a drawing's viewBox. Clip a film whose parts leave the picture.
- Write one sentence per film that says what the cat does and why. If a stranger cannot tell it from
  the pictures, change the action. Nothing undoes itself: printed paper does not go back into the machine.
- Count the limbs in every picture: a sitting cat with one paw up shows at most three more. Look at
  single frames at three times the size: start, contact, furthest point, settle. Search for gaps between
  parts, steps in an outline, lines that leave the body and paws that miss what they hold. The person who
  drew it and a second person each check on their own; they find different faults.
- A page stays readable, and every
  control still works, with the pictures paused, with reduced motion and without scripts.

## Access and phones

- Every chart has text with the quantity, unit, before and after. Exact values are also available as a list or table.
- Red is never the only signal; add the value, a label or a position.
- On a phone, redraw the scene for the width: turn a wide tape upright, hang number tags below the shelf. Do not only shrink it.
- Give meaningful inline SVGs an accessible name. Use alt text for external images. Hide duplicate decoration.
  Remove old values from titles as well as artwork.
- Inspect at 1240 and 390 px. Check zero, the largest value and the longest label. Compare rendered lengths
  with data ratios. Test focus and 44 × 44 CSS pixel tap areas, including shelf tags.
