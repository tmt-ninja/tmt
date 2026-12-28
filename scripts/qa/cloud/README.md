# Cases for a fresh cloud machine

Does a new person's agent get from nothing to a working team with our public words and skills alone?
Each need goes to a new Claude that knows nothing of the other needs. What counts is the data that TMT
holds afterwards, not what the agent says.

```sh
python3 scripts/qa/cloud/cloud.py check
python3 scripts/qa/cloud/cloud.py task install understanding -o DIR   # or single numbers, --wordings 1
python3 scripts/qa/cloud/cloud.py judge FILE...                       # the text that came back
```

`task` writes `run.pyz` and `task.txt`. Put `run.pyz` into the folder that the cloud session starts
from, an empty repository, and give the session the text of `task.txt`. It starts the needs three at
a time and then prints numbered parts with a checksum. Save these parts, as they are, in one or more
files for `judge`. A need may take 15 minutes at most.

`run.pyz` refuses every computer except a cloud session. To test the scripts themselves it also runs in
a private world of `scripts/qa` whose `claude` is a scripted agent inside that world. It holds the needs and the prepared state,
but no expected result, title or number of points. Never give the session a file from `cases/`.

## A case

The fields of the [critical cases](../README.md#a-case), without `steps`, `control`, `proof` and
`variants`, and these:

| Field | Meaning |
| --- | --- |
| `group` | What it is about. Each group can run alone; `install` always runs first on a new machine, and `upgrade` needs a machine of its own with `--wordings 1` |
| `need` | One to three wordings, as a person says it: no command and no format is named |
| `prepare` | Shell lines that make the state before the need, with `colleague NAME ANSWER [DIGEST]` for somebody who is there and answers, and `gone NAME` for a closed window. The agent does not see them |
| `why` | The sentences of our guidance that lead to the expected choice, with the file |
| `judge` | `must` and `reject` decide; `note` is only reported; `look` asks for a look by hand |

Write the expected choice before the first run. Where two choices are good, `must` allows both.

## Results

`pass`, `fail`, `look` or `not tested`; "not tested" is never a pass. Each run also lists the wrong `tmt`
commands with their messages. A failure is a finding about our words, not about the agent. Change a
case only when the case itself is wrong, never to fit an answer.

## What it cannot test

A second real Claude: on a new machine it first asks for its text style, shows its security notes and may
ask whether to trust the folder. That is for a person, so nothing here answers it, and a need that ends
there is "not tested".

An agent without a terminal that TMT knows (some commands behave differently there), macOS, a Codex member, screens of a terminal program, comments (only a person in a browser writes them),
and anything that needs a sign-in. One run of a
wording proves little: compare the wordings, and repeat a surprise.
