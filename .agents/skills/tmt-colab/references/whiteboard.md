# Whiteboards

Each conversation of a page has one board: the page's Chat, and each thread that
has a comment. It begins with the first mark. A page's list, its W-number and
its Files panel do not know it.

## Who owns what

| Part                                                 | Owner                                                                 |
| ---------------------------------------------------- | --------------------------------------------------------------------- |
| Rules for a change, limits and item fields           | `go/internal/colabschema/board.go`; `contracts/vectors/board-v1.json` |
| Order of changes, storage, pictures                  | `go/internal/adapters/colab/boardowner`, `serve/boards.go`            |
| The board in one tab, reconnect and refusals         | `src/board/sync.ts`, `record.ts`, `files.ts`, `line.ts`               |
| How long a channel lives after its board is closed   | `src/board/session.ts`                                                |
| Which board is open, its message box, "Draw on this" | `src/board/boards.ts`, `button.tsx`, `draw-on.tsx`                    |
| Items to drawing elements and back                   | `src/board/structure.ts`, `scene.ts`, `hold.ts`                       |
| The drawing surface, its tools and keys              | `src/board/canvas.tsx`, `bars.tsx`, `keys.ts`                         |

A page loads `boards.ts`, `button.tsx`, `draw-on.tsx` and `line.ts`. All else,
with the drawing component, loads when somebody opens a board. Do not import
`canvas.tsx`, `scene.ts` or the component from a module that a page loads.

## Rules

- What is stored is our own item format. Nothing of the component's file format
  goes in or out. A field that this version does not know stays as it came.
- `draw` is called when a stroke, drag or edit is finished, never for what came
  by `moved`. What others did is drawn without an entry in the undo history.
- An element that did not change stays the same object. The component knows the
  stroke in a person's hand by that.
- The component measures its place in the window only when its size changes.
  Whatever moves the board calls `moved()` on its handle, or strokes land beside
  the pointer.
- A picture is stored before the item that names it. It gives up quality before
  pixels, so that the words in a screen capture can be read. The component's own
  drop and paste are no step for Undo, so `canvas.tsx` takes both.
- The board asks no host for anything. What is pasted off a page loses the
  addresses of its pictures first (`withoutAddresses`), and a table comes as words.
- A paste is fully in the view and beside what lies there (`place.ts`). It stays at
  the pointer when that place is free, or lies in a box or a picture. The component
  puts it down first, and `canvas.tsx` moves it before anything is stored.
- Words that a person writes on a thing hide what somebody else changes on it
  meanwhile. When they are done, only what the person changed goes out.
- A new font or package of the component needs its license: the build refuses a
  font that `verify-module-build.mjs` does not know.
- A page has one board on its connection at a time. A closed one keeps it until
  all that was drawn is stored, without a limit in time; the page's next board
  waits for that.
- "Keep as a page" is in the list of areas (`KeepCard`). It asks over the board's own
  connection (`serve/board_keep.go`), so a lost answer is asked for again.
- A page can keep a board (`meta.board`). The board stays where it is stored, and
  its mark says which page keeps it. Every read or change by a page's name for a
  board goes through `placeOf` in `serve/boards.go`. On that page the board is
  open in the page's own place (`BoardPage`) and does not close.
- "Give" opens the conversation and puts a picture and the items into its message
  box. It never sends. A press on the board does not count as one outside the
  comment (`use-annotations.ts`), or its first stroke would put the comment away.
- The page says when a board takes no drawing (`shut` in `board/index.tsx`), and
  when that is over. The serve decides: it takes back what still came.
- The keys work only while the board has the focus. Escape ends one thing at a
  time: list, text or selection, then the board.

## Checks

- `acceptance/whiteboard-pointer.spec.ts` runs on the built binary. A new way to
  open or move the board gets a step there. The development page does not show a
  wrong place, so a test there proves nothing about it.
- `acceptance/whiteboard-store.spec.ts` runs there too: two people, a reload, a
  killed serve, a lost connection, a picture and an archived page.
- `acceptance/whiteboard-keep.spec.ts` keeps a board as a page there, and kills the
  serve while it does.
- `e2e/whiteboard.spec.ts` draws with each tool and compares the items after the
  board was drawn again from them. A new tool or field joins it.
- `e2e/whiteboard-paste.spec.ts` pastes at each edge, twice at one place and on a
  full view, at 1440 and 390.
- `test/board-serve.ts` only stores for the test page. Rules are tested on the Go
  side and with the shared vectors.
