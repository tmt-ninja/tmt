# Evaluators, version 1

An evaluator judges one automated check: it gets a rule and text that a script
collected, and answers with one JSON result. It is a headless run of an installed
agent's CLI, or any command of the user. TMT owns the result's schema and checks
every answer itself, whoever gave it. TMT stops a run that takes too long or prints
too much.

## Result

```json
{
  "status": "alert",
  "summary": "One seat is idle.",
  "items": [
    { "target": "seat-a", "reason": "idle for 47 minutes", "suggestedAction": "give it work" }
  ],
  "fields": {}
}
```

- `status` is `ok` or `alert`. `ok` has no items; `alert` has 1 to 20.
- `summary` has at most 500 characters, and each text of an item at most 300.
- `fields` holds exactly the names and types that the check declares.
- An unknown member, a wrong type, text around the JSON, or more than 16 KiB makes
  the run an error. TMT does not look for JSON inside prose.

## Built-in evaluators

A driver declares its evaluator in `drivers/<name>/evaluate.go`: the oldest proven
version, the sign-in check, the arguments and how to read the answer. It holds no
process, clock or store. `adapters/check` runs it and names no provider. Each
native driver must state whether it has an evaluator.

TMT stores nothing about a built-in evaluator. Each time, it asks the CLI for its
version and sign-in, without a model call:

| State             | Meaning                                                 |
| ----------------- | ------------------------------------------------------- |
| `ready`           | it can run now                                          |
| `not_installed`   | the program is not in `PATH`                            |
| `version_too_old` | older than the proven version, or `--version` failed    |
| `not_signed_in`   | signed out, or signed in with a method not listed below |
| `unsupported`     | the driver says why it cannot judge                     |

Its `PATH` is the directory in which the CLI was found, then `/usr/bin:/bin`. A CLI
from npm needs that directory to find `node`.

It uses the user's own sign-in, and never a key or token from the environment.
A run cannot write files, reach the network from a tool, send messages, or load the
user's hooks, MCP servers, plugins, skills or memory. What remains is declared:

| Evaluator | Sign-in      | Declared limits                                                                                                                             |
| --------- | ------------ | ------------------------------------------------------------------------------------------------------------------------------------------- |
| `claude`  | claude.ai    | none                                                                                                                                        |
| `codex`   | ChatGPT      | the global `AGENTS.md` is always loaded; `apply_patch` can test whether a file holds a guessed line                                         |
| `agy`     | Google OAuth | saves each run in the user's own agy folder; other local processes can read its input while it runs; its tools are known only after the run |

`tmt evaluator ls` and each approval state these limits in plain words. A newer
version of a CLI can behave in another way; the
[provider proof](../.agents/skills/tmt-e2e/references/native-provider-checks.md#evaluator-proof) shows it for Codex.

## The user's own command

`tmt evaluator add NAME -- PROGRAM [ARG…]` stores a name and arguments, never a
shell string. The program's full path is found, shown and stored at that moment. A
name of an agent or `none` is refused.

- **Input:** stdin is one JSON object:
  `{"version":1,"instruction":"","facts":""|null,"schema":{}}`. `facts` is null when no
  script ran. The working directory is private to the run, lies in the user's
  [private state folder](orchestration-v1.md#background-clock) and also holds
  `instruction.txt`, `facts.txt` (empty without facts) and `schema.json`.
- **Output:** exit 0 and exactly one JSON result on stdout. Another exit status is an
  error that shows the start of stderr.
- **Environment:** an allowlist with the approved `PATH`. No key or token is passed on.
- TMT does not check the command's sign-in, cost or what it can do.

An example for a local model. The working directory holds the input files:

```sh judge-local
#!/bin/sh
exec my-llm run local-model --system "$(cat instruction.txt)" --json-schema schema.json < facts.txt
```

```sh
tmt evaluator add local -- /Users/me/bin/judge-local
```

## Commands

- `tmt evaluator ls [--json]` lists the evaluators, their state and limits, and the
  default. In JSON, a limit that TMT cannot know is null.
- `add NAME -- PROGRAM [ARG…]`, `rm NAME` and
  `default NAME [--model M] [--effort low|medium|high]` need a person in an
  interactive terminal. `add` and `default` also want the name typed. There is no
  API operation. This prevents accidents; it is no boundary against code that
  already runs as the user.
- These three need a person also while the [approval of check jobs](orchestration-v1.md#check-jobs)
  is off. That switch covers what a job runs. An evaluator outlasts it: it stays in the list
  when approval is on again, a default goes into later jobs, and it receives the script output of
  every check that names it and decides whether the user hears about it.
- A built-in default needs a model. `--effort` is `low` when omitted, and is refused
  when the model name already states it. A command of the user takes neither.
- Without a default, TMT never picks an evaluator, and it never uses another one in
  place of one that cannot run. Removing the default command leaves no default.
- `rm` says which check jobs name the removed command. They stay, and each run is an
  error until the job names another evaluator.

Failures: `HUMAN_REQUIRED`, `EVALUATOR_INVALID`, `EVALUATOR_EXISTS`,
`EVALUATOR_NOT_FOUND` and `EVALUATOR_STORAGE_UNAVAILABLE`. After `tmt install` and
`tmt setup`, one line for each installed agent says whether it has an evaluator and
what that needs. These lines read only `PATH` and run no agent, so they do not say
that it is ready: `tmt evaluator ls` checks that.
