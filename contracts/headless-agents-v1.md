# Headless agents v1

A headless member's agent has no screen. TMT's runner talks to it over pipes, and the board shows
what it does, sends it messages and answers what it asks (#9458). It is an experiment: global
`experimental.headless` defaults to false, and Codex is the only provider so far.

## Where it lives

`--host headless` is a place for a member, beside tmux, Herdr, Rex and the built-in terminal, on
`tmt run`, `tmt resume` and `tmt restart`. Inside, it is the [built-in host](terminal-stream-v1.md)
with the runner `tmt __headless` in place of the agent's screen: the binding's host is `pty`, and
status, stop, removal and restart are those of a built-in member. The runner is the member's agent
process. Once Codex has saved the conversation, the runner reports its ID through the same
admission path as a provider hook. The pane, live launch owner and admitted process must still
match. A later hook may confirm that conversation but cannot replace it with a different ID.
A live runner reports working, waiting for an answer or idle to the list and board. Its report
wins over late hooks, including when an interrupted turn ends without a Stop hook.

The identity metadata key `member.headless` says where the member lived last. Each start writes or
clears it, so a plain `restart` or `resume` and a relaunch return the
member to the same place. `tmt ls --json` and `board.members` show it as `headless: true`.

A [workspace restore](workspace-v1.md#built-in-host-snapshots) without a destination preserves the
saved mode. An explicit `--host pty` gives the member a built-in terminal, just as on restart.
Choosing tmux, Rex or Herdr gives it a terminal there. The list explains this before the question.

While a question waits, the runner records `member.headless-question` as `waiting` in identity
metadata. It removes the mark when the last question closes. If a start finds it still waiting,
the old form is gone. The mark becomes `lost`, and `tmt ls` and `board.members` report
`questionLost: true` so the person can ask the member to repeat the question. A new question or
another start clears that warning. The mark contains no question or answer and cannot reopen a form.

`tmt restart --host headless` and `--host pty` move a member there and back:

- Everything that is known to fail refuses first, and stops nothing: the experiment is off
  (`HEADLESS_DISABLED`), another provider or an option that has no meaning without a screen
  (`HEADLESS_UNSUPPORTED`), a folder that the provider does not trust (`FOLDER_NOT_TRUSTED`), or a
  provider that does not start or is older than the version this was tried with (`HEADLESS_FAILED`).
  `member.headlessCheck` answers the same without a restart, and the move asks again right before it
  stops anything.
- A move keeps the agent, its conversation and its settings, so it takes none of `--driver`, `--new`,
  `--model` and `--effort`: do that in a restart of its own.
- The way back is the built-in terminal (`--host pty`, `operation.host` `pty`), also for a member that
  came from tmux, Herdr or Rex. To take it into a pane of such a host, stop it and run
  `tmt resume --move -- NAME` in that pane.
- A move waits for the end of the turn, as with `--when-idle`. A question that waits for a person
  keeps the turn open. The runner itself is asked, and takes no message from then to the stop: a
  sender is told that nothing was sent. A runner that does not say that it is idle is not stopped, and
  the move is `failed` with the command that ends the member all the same.
- To headless it is `done` only when the runner's agent has the same conversation. Codex in a terminal
  says nothing before its next turn, so there `done` means that it was started with the conversation
  and stayed.
- When the start fails, the member tries to return to its previous host and the operation is
  `failed`. Its `reason` names the new window and pane on tmux, Rex or Herdr. It says "is back"
  only when the agent has confirmed the conversation and "was started again" when the agent
  is running but confirmation needs another turn.
- A start takes the move on record before it launches an agent, and only one can. One that comes late,
  or after the member began to go back, starts nothing.
- When a start that has taken the move does not answer and may still come, the operation is `failed` and the member is not
  started a second time, for two agents must not share a conversation. `reason` names the command.
- The record of the operation holds each step before it is taken. When its worker ends halfway, the
  next turn end of any member starts another one, which goes on or back from there.
- A built-in terminal from before the upgrade cannot refuse input. It never gets a headless agent: the
  member gets a new terminal, and the old one is closed.

## What a start says

A start names the folder, the sandbox, the approval policy and that a person reviews approvals. It
never relies on a provider's default, and it changes no file of the provider. A folder without trust
is a question for the person: TMT asks the provider with a read, records nothing and refuses. Only
trust in the provider's own user or administrator settings counts. An option of the start or a file of
the project proves none, and one contrary record, in whatever place Codex reads, is enough to refuse.

## Messages

`tmt talk`, Digest, a wake and the board deliver to the runner. A message starts a turn, joins the
running one, or waits for its end. The member's terminal shows the conversation as text and takes no
input: its supervisor refuses every paste and key, also from an older client. A runner that does not
answer means that nothing was sent.

## Member settings

`tmt settings NAME [--model MODEL] [--effort EFFORT] [--fast on|off] [--json]` uses
`member.settings`, the same operation a client calls through `tmt api`. Omit
`set` to read. A write supplies only the keys to change. JSON `null` restores inheritance.
The reply always has the same five fields. For example, a request and its result:

```json
{
  "version": 1,
  "operation": "member.settings",
  "input": {
    "identityId": "11111111-1111-4111-8111-111111111111",
    "set": { "effort": "medium", "fast": true }
  }
}
```

```json
{
  "identityId": "11111111-1111-4111-8111-111111111111",
  "driver": "codex",
  "applies": "nextTurn",
  "model": { "value": "gpt-6-luna", "source": "inherited", "supported": true },
  "effort": { "value": "medium", "source": "own", "supported": true },
  "fast": { "value": true, "source": "own", "supported": true },
  "permission": {
    "value": null,
    "source": "inherited",
    "supported": false,
    "reason": "Live permission changes are unavailable."
  },
  "mcp": {
    "value": null,
    "source": "inherited",
    "supported": false,
    "reason": "Switching servers for one member is unavailable."
  }
}
```

Model and effort are tool identifiers, fast is a boolean, permission is the tool's named mode
and MCP maps server names to booleans. A null result value means unknown. Unsupported settings
always give a reason. Reject an invalid or unsupported patch as a whole. A person alone may
relax permissions or enable an MCP server, including by clearing an override. Use the same
check as for answers. Permission and MCP changes are not yet available.

The tool supplies `choices` (an array of names) for model, effort and permission when known.
Efforts belong to the chosen model. A model incompatible with the current effort or fast mode
requires a compatible change in the same patch. A refusal names the choices. A field carries
`running` only when the running turn uses a different value. Last write wins per key. One
`settings` event on `member.stream` tells every reader to read again after a successful change.
Closing a reader never stops a member. `restart --model` and `--effort` update this same record.

Keep overrides in the member's existing [start options](identity-status-v1.md#start-options)
for its driver. An absent override inherits. Never write provider defaults or store credentials.
Restart, workspace restore and return to a terminal read this same record. A running turn,
its questions and messages steering it keep their settings. The next turn uses the latest
committed values. A terminal that cannot change live reports that limit.

## Reading along

`member.stream` `{identityId, after?, waitMs?}` answers `{identityId, run, conversation, working,
cursor, missed, events, questions}`. `after` is the last cursor that the reader has, and `waitMs` (at
most 20000) waits for something newer. `run` names this runner; another one begins its cursors anew.
`missed` says that events before the first one here are gone: at most 4096 events and 4 MiB are kept,
in memory only. The conversation itself is in the provider's own files. An event whose JSON is larger
than 1 MiB is cut, and its `work` then says `cut: true`.

Each event has `cursor`, `atMs` and `kind`, and `id` where several belong together:

- `turnStarted`, and `turnEnded` with `state` `done`, `failed` or `interrupted`;
- `message`: what was said to the agent;
- `textPart`: a piece of a text still being written, and `text`: the whole, which replaces its pieces;
- `work` (`kind` `command`, `files`, `tool` or `plan`) with `state` `running`, `done`, `failed` or
  `refused`;
- `questionOpened` with the form, and `questionGone` with `state` `answered` and the `answer` in the
  shape of `forms.answer`, or `over` when its turn or its agent ended first;
- `notice`: a line for the person.

`member.interrupt` `{identityId}` ends the running turn. A member with a terminal refuses both with
`MEMBER_NOT_HEADLESS`, and a runner that does not answer with `MEMBER_UNAVAILABLE`.

## Questions

An open question of a headless member is a form in
[`forms.list`](extension-api.md#provider-forms), with `answerIn: "client"`. Its `formId` never comes
back for another question, and its content never changes. Beside the fields there:

- a `permission` has `tool.command` and `tool.folder`, or `tool.files` (`path`, `change`, `diff`, and
  `to` for a file that is moved), whole, and `tool.reason` when the agent gave one or asks for more than
  the command itself, such as the network;
- a `fields` form is an MCP server's own: `message` and `fields` (`name`, `title`, `description?`,
  `type` `text`, `number`, `integer`, `boolean` or `choice`, `options?`, `required`).

What cannot be shown whole or answered, the runner refuses to the provider and says so in a `notice`: a
question for a secret, a permission with a part missing, one larger than 1 MiB or beyond 4 MiB of open
questions, a question of a helper with a conversation of its own, or one under the provider's ID of a question that is still open, which ends as well. A form with `truncated: true` has
`answerable: false`, and to allow it is `FORM_ANSWER_INVALID`.

Open questions are read from sixteen runners at a time, for at most two seconds in all. With sixteen
or more silent runners at once, the questions of others can be missing from that list.

`forms.answer` takes `{decision: "allow"|"deny", reason?}` for a permission or a plan, choices for a
question as in a terminal, and `{values: {name: value}}` or `{decision: "deny"}` for fields. A reason
goes with a refusal only, and reaches the agent as a message in the same turn. When that turn is over
meanwhile, the reason begins no other one, and a `notice` says that it may be lost. An allowed permission
counts for this one time.

An answer is at most 512 KiB as JSON, and counts once. A second one is `FORM_CLOSED`, or `FORM_NOT_FOUND` when the question has left
the list. `FORM_ANSWER_INVALID` sent nothing. `FORM_DELIVERY_UNCERTAIN` means that the provider did
not confirm: read the stream, and do not resend. `MEMBER_UNAVAILABLE` means that a runner did not say
what it asks, so the form may still be there.

Only a person answers. The runner looks at the processes above whoever answers, and refuses with
`HUMAN_REQUIRED` when one of them is an agent or when it cannot look; `answerable` is false in a list
that an agent's process reads. Agents are known by their program's name, or by the script that an
interpreter runs. This stops an accident and not intent: a program that leaves its agent's process
tree, or an agent under another name, is not recognized. Nothing may be built on it as proof of a person. A message is
never an answer.

## When the agent ends

A provider may give each command a process group of its own, so a command can outlive its agent.
While the agent lives, the runner notes each such process by its number and exact start. When the
agent ends, the runner ends those and what they began since; when the runner itself was killed, its
launcher does, and else the next start in that terminal. It never signals a process whose start
differs. What cannot be ended is named on the member's terminal, and a `notice` says when the runner
cannot keep track. A message of the provider that cannot be read ends the agent, with the reason, for
it could have been the end of a turn. An end that can be read but does not name the running turn
changes nothing, and a `notice` tells of one that names none. A command that begins between two
looks (half a second) and leaves its agent's tree within that time can be missed.
