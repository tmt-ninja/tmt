# The whiteboard trial

A page with made-up content on which the whole round of the whiteboard (#9466) can be tried: draw,
give the board to the agent, read it as the agent does, and let the agent draw. Nothing here ships.

```sh
# in this directory's parent, extensions/tmt-colab/typescript/app
BOARD_PORT=5131 node_modules/.bin/vp dev --config board-trial/vite.config.ts
# open http://127.0.0.1:5131/board-trial/
```

`agent.mjs` stands for the command line that an agent will have. It speaks with the server above.

```sh
BOARD_PORT=5131 node board-trial/agent.mjs read              # the board that was sent last
BOARD_PORT=5131 node board-trial/agent.mjs draw board.json   # a structure becomes the board
BOARD_PORT=5131 node board-trial/agent.mjs edit edit.json    # only the named items change
```

A structure is `{"board": 1, "items": [...]}` and an edit `{"put": [], "change": [], "remove": []}`;
`src/board/structure.ts` owns both. Add `"by": "name"` to say who draws. The built app under the
rules of the shipped server comes from `vp build --config board-trial/vite.config.ts` and then
`node board-trial/serve.mjs`.

## In a private Colab

`instance.ts` keeps the acceptance world open for a person: the real tmt, Remote and Colab with a home,
a store and a tmux server of their own, and one stand-in agent. Build the app and the binaries as
`.agents/skills/tmt-colab/references/acceptance.md` says, then:

```sh
BOARD_STATE=/path/to/a/directory BOARD_PAGES=/path/to/pages BOARD_PORT=5133 \
  node_modules/.bin/playwright test --config board-trial/instance.config.ts
```

`BOARD_STATE/ready.json` then has the link that pairs one browser, and the pages. Make the file
`BOARD_STATE/stop` to end it; all in it is deleted.

Give each instance a `TMPDIR` and a `TMT_ACCEPTANCE_BIN_DIR` of its own. The acceptance harness keeps a
list of its worlds in the temporary directory, by checkout, and every run stops those on the list: a
second instance or an acceptance run would end this one while somebody draws in it. A build into the
same directory would change the programs under it.
