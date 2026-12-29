# Critical QA cases

The scenarios that must work before a version reaches people, for Core, the board, the commands,
restore, the built-in host and the background jobs. The tmt-qa squad owns them. The Pages case list is still
[cases.md](../../extensions/tmt-page/qa/cases.md) and moves here later; IDs never repeat in both.

```sh
python3 scripts/qa/qa.py list                           # every case with its last result
python3 scripts/qa/qa.py list --area board --stale 7    # filters combine; --json for a page
python3 scripts/qa/qa.py run QA-102 --bin DIR --old DIR # against the build in DIR
python3 scripts/qa/qa.py run --severity high --bin DIR --old DIR
```

`DIR` holds `tmt`, `tmt-ops` and `tmt-digest`: an unpacked release, or a build with the tag
`nativecompat`. Version and commit of a result come from those
files; when they are from different commits, each one is named. It needs Python 3.9, `go`,
`git` and `tmux`, and no other package.

## When

- **High:** on each alpha before it is installed on a working computer, and every night on the newest.
- **Others:** at least once a week.
- A failure is filed at once and holds the upgrade.
- A severe bug is finished only when its case is here, fails without the fix and passes with it.

## A case

One JSON file per case in `cases/`, with its script beside it; `qa.py check` validates them.

| Field | Meaning |
| --- | --- |
| `id`, `title`, `area`, `severity`, `origin` | `origin` lists the issues. An ID is never used again |
| `start` | The state it needs: hosts, members, ended or renamed ones, an older version |
| `steps` | What a person does |
| `expect` | The exact pass criteria |
| `symptom` | How the failure looks to a person |
| `control` | What must work first; if it does not, the result is "not tested" |
| `proof` | A build on which it fails and one on which it passes. An empty list is a gap |
| `needs`, `limit_seconds` | Platform and tools; the time after which a run is "not tested" |
| `run`, `variants` | The script, and each situation with the number of runs that a pass needs |
| `open` in a variant | The issues for which it is expected to fail today. Remove it with the fix |
| `automated_by` | The test in CI that covers it, or why none does |

A case without a script is written down as soon as it is known. It counts as not tested.

## Results

Each run is one JSON line in `~/.local/state/tmt-qa/results.jsonl`, or `$TMT_QA_RESULTS`, with its
output beside it. They stay on the computer that ran them. A variant passes only when all its runs
pass in one batch. "Not tested" is never a pass.

A failure of a variant with `open` issues is still a failure, but the run lists it as known. `run`
ends with 0 when all pass, 1 on a new failure, 2 when something was not tested, and 3 when only
known failures are left. A known failure still holds the upgrade.

## A script

`main` in `support/world.py` gives every script a private world: its own HOME, store, tmux server and
fake providers. Exit status 0 is a pass, 1 a failure of the product, 2 "not tested". Where no broken
build is known, `--fault` lets the fake agent make a mistake that the case has to catch.

- `main` ends every program of the world and removes it, also one whose tmux socket is gone. A run that was
  killed cannot do that: the next run finds its world by the `owner` file and does it. `--keep` keeps a world.
- A case plays a person. `main` therefore leaves the process tree of whoever started it, because TMT
  treats a board below an agent as the agent's.
- Compare with what the fake agent recorded (`turns`, `deliveries`, `received`, `agents`), not with
  the screen. Use the screen only for what a person must see.
- Wait for a condition with `until`. A fixed pause is right only where the pause is what is tested.
- Raise `NotTested` when the setup fails, and `Failed` or `check` for the product.
- Typed text includes wide letters (Chinese, Japanese, Korean) on purpose: they are the input that
  terminals cut or misplace.
- Never start a real provider, and never reach the person's tmux server, store or clipboard. tmux
  commands go through `scripts/private-tmux.sh`, and TMT's test guard refuses the rest. Only the
  restore proof uses its own socket, because it needs a server with the default name; it asserts
  first that the directory is not the host's.

QA-112, QA-192, QA-198 and the `comes-back` variants of QA-109 run the public installer, so their scripts refuse
every computer except a hosted runner. Start them with the workflow `qa-first-start.yml`.
QA-116 `live` and `away`, QA-185 `usage` and the agy cells of QA-199 run `tmt setup`, which writes
settings of a provider, so they refuse in the same way.

Cases for a fresh cloud machine, where a real agent has only the words of a new user, are in
[cloud/](cloud/README.md). `qa.py` never runs them.
