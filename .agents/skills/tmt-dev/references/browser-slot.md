# Host slots

One [script](../../../../scripts/browser-slot.py) owns the limits of the shared Mac.

## Heavy jobs

For every seat: Go or vitest suites, builds of the whole tree, installs, tree
copies and eval runs. Tests under about 20 seconds need no place.

```sh
scripts/browser-slot.sh --heavy [--wait-min <n>] -- <command>
scripts/browser-slot.sh --quick [--wait-min <n>] -- <command>
```

Two heavy jobs run at once per host, and more only while the host has room, which
includes more than 60 GiB free on `/`; `--status` says why it does not.
`--quick` has one place of its own for a job that ends within 3 minutes, such as
a focused test or the build of one app or package; a longer one is stopped with exit 76, so
run it with `--heavy`. Waiters are served in order, for up to 3 hours by
default. Exit 75 means no place came in time and the command did not run; it is
not a test result. A call below a command that holds a place passes through. No
new heavy place is given while a browser run waits for the host to calm down; after 10
minutes of that the heavy line gets a turn of up to 10 minutes. A benchmark
(started below a `bb<number>-` directory) gets a place only when no other job waits.

`scripts/browser-slot.sh --two-places <reason>` returns every seat to places 1 and
2 alone, with `--quick` queueing as `--heavy`, until `--all-places` or a restart of
the host. It is tmt-infra-lead's.

## Browser slot

One Playwright or Chromium run per host, for every seat, including headless
renders and crops. Run headless with one worker (`--workers=1`). Never open a
person's live Colab; use a private copy. Start each through the slot instead of asking by message:

```sh
scripts/browser-slot.sh --identity <self> --tests <n> --minutes <m> -- <playwright command>
```

Run it from the worktree under test, as one retained background task, and end the
turn; it waits in line, applies the host-health gate and checks for leftovers. A
run that the gate does not pass within 10 minutes lets others go first; after three
such waits it is refused. It
wakes the seat the same way [CI wake](development.md#waiting-on-ci-and-the-merge-queue) does.
The gate wants load1 below the number of cores. Add `--calm` to a run that
measures time or smoothness, such as typing-busy, side-panel-motion and the
tab-strip specs; the limit is then 8. A failure at a start load above
8 is repeated once before anyone calls it a product bug or a flake, and is
reported with that load; the slot lets that one repeat through.
Ask tmt-gui-lead first for a run over 6 minutes or a repeat of a failed run on
an unchanged tree, and name where the OK was given in `--lead-ok`. A refusal or
leftover report names the processes: their owner stops them. Never bypass the
slot, change its directory or replace the gate. `--status` shows the queue and log;
`--pause <reason>` and `--resume` are tmt-gui-lead's. The script owns options and
exit codes.

A headless screenshot keeps the Mac's display awake. After each run the slot turns
the display off if nobody has used the Mac for its display-sleep time. A Playwright
run started without the slot leaves it on.
