# Adding a story to the Journal home

The build places everything: the newest post rides the cart, older ones stand on the belts,
six to a shelf, and the archive lists them all. You add one drawing and check two labels.

1. Draw the story's object: `site/src/blog/workshop/objects/<slug>.svg`. The view box is
   `0 -H W H`, the object stands on y = 0, and W and H include the number tag. Keep H at or
   below 200 and W at or below 190; the shelf scales it down, never up.
2. Give it one measured feature from the story, to scale from zero, and one
   `<g class="tag" transform="translate(x y) rotate(0)">` copied from a neighbour. The build
   writes the number, so its text there does not matter.
3. Cut flat shapes from the palette in [drawing.md](drawing.md). No ids: drawings repeat on
   the page.
4. The cart prints the post's `keyNumber`. A label up to 28 characters stays at full size and
   one over 45 is left off; shorten it in `editorial.json`. For a drawn label, add
   `workshop/cart/<slug>.svg`, a group placed on the parcel front (from 68,305, 220 by 80).
5. Draw the link card with the opening picture and title: `src/blog/share/<slug>.png`,
   1200 x 630. Record it in `src/blog/PROVENANCE.md`.
6. Mention the object under "How to read the objects" in `journal.mjs` only if its measure
   needs a sentence.
7. Build, then look at the home at 1240 and 390: turn the shelf both ways, follow the object,
   and check that no tag covers a measurement.

A post without an object stands as a closed crate, so a missing drawing never blocks a story.
