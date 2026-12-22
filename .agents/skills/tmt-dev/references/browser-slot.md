# Browser slot

One Playwright or Chromium run per host, for every seat, including headless
renders and crops. Run headless with one worker (`--workers=1`). Never open a
person's live Colab; use a private copy. Start each through the slot instead of asking by message:

```sh
scripts/browser-slot.sh --identity <self> --tests <n> --minutes <m> -- <playwright command>
```

Run it from the worktree under test, as one retained background task, and end the
turn; it waits in line, applies the host-health gate (keeping the place for up to 10
minutes while the host is busy) and checks for leftovers. It
wakes the seat the same way [CI wake](development.md#waiting-on-ci-and-the-merge-queue) does.
Ask tmt-gui-lead first for a run over 6 minutes or a repeat of a failed run on
an unchanged tree, and name where the OK was given in `--lead-ok`. A refusal or
leftover report names the processes: their owner stops them. Never bypass the
slot, change its directory or replace the gate. `--status` shows the queue and log;
`--pause <reason>` and `--resume` are tmt-gui-lead's. The
[script](../../../../scripts/browser-slot.py) owns options and exit codes.

A headless screenshot keeps the Mac's display awake. After each run the slot turns
the display off if nobody has used the Mac for its display-sleep time. A Playwright
run started without the slot leaves it on.
