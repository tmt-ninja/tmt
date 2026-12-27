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
For the kept timeline the runner matches the first completed user message to the open turn.
On success it submits the explicit final answer through the same capture path as Stop.
Commentary, tool output and interrupted turns never supply a final answer.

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
- By default a move waits for the end of the turn, as with `--when-idle`. A question that waits for a person
  keeps the turn open. The runner itself is asked, and takes no message from then to the stop: a
  sender is told that nothing was sent. A runner that does not say that it is idle is not stopped, and
  the move is `failed` with the command that ends the member all the same.
- A person at a terminal can use `tmt restart --host pty --now -- NAME`. Before accepting,
  TMT asks for confirmation that the running step ends and an open question will not be asked
  again. The runner interrupts on shutdown. Only then can the same conversation resume.
- On a screen, `moveNow` first asks the person the same question. “Move this member to a
  terminal now? The running step will end. An open question will not be asked again.”
  On confirmation run `tmt restart --host pty -- ID` first, which waits for the end of the turn.
  When Core refuses it, as with `START_OPTIONS_MISSING`, nothing is interrupted: show the refusal,
  and go on without the options only after the person's own yes. When Core takes it, call
  `member.interrupt` once with the same `identityId`. When that fails, take the restart back with
  `tmt restart --cancel -- ID`. The old question closes with
  `questionGone` and state `over`. No answer is sent. Follow the returned operation in
  `board.members` until `done` or `failed`. If a queued message starts another turn between
  calls, show `waiting` and let that turn finish. Never interrupt it on the earlier consent.
  If the runner does not answer, show the person `tmt restart --host pty --now -- ID`
  in a terminal (`error.fix` on `MEMBER_UNAVAILABLE` from `member.interrupt`). This asks
  again and can move without an idle acknowledgement. The screen cannot confirm for the person.
- To headless it is `done` only when the runner's agent has the same conversation. Codex in a terminal
  says nothing before its next turn, so there `done` means that it was started with the conversation
  and stayed.
- When the start fails, the member tries to return to its previous host and the operation is
  `failed`. Its `reason` names the new window and pane on tmux, Rex or Herdr. It says "is back"
  only when the agent has confirmed the conversation and "was started again" when the agent
  is running but confirmation needs another turn.
- Before a return in a retained built-in terminal, its verified supervisor must report that the
  previous program exited. If the terminal cannot confirm that in time, no return is submitted.
  The member's reason and the restart failure give one command to recover the member on its
  previous host.
- A start takes the move on record before it launches an agent, and only one can. One that comes late,
  or after the member began to go back, starts nothing.
- When a start that has taken the move does not answer and may still come, the operation is `failed` and the member is not
  started a second time, for two agents must not share a conversation. `reason` names the command.
- The record of the operation holds each step before it is taken. When its worker ends halfway, the
  next turn end of any member starts another one, which goes on or back from there.
- A built-in terminal from before the upgrade cannot refuse input. It never gets a headless agent: the
  member gets a new terminal, and the old one is closed.

## What a start says

Both `thread/start` and `thread/resume` name the folder, sandbox, approval policy and reviewer.
A member's own `approvals_reviewer` wins. Otherwise use the highest enabled user, system, MDM
or enterprise-managed layer of `config/read` that names one, then `user`. Ignore project files
and session flags. Pass through `user`, `auto_review` or `guardian_subagent` as reported.
A successful `member.headlessCheck` and `member.stream` expose `approvalsReviewer`.
TMT checks that Codex took the reviewer it was given. The two automatic names are equivalent.
On return to a terminal, the launcher passes the reviewer as a Codex option for that process.
An inherited value stays out of the member's saved options. If Codex cannot confirm that value,
TMT warns once and resumes in the terminal without adding a reviewer option.
Codex decides automatic reviews. Requests referred to a person follow the usual form path.
TMT changes no provider file. A folder without trust
is a question for the person: TMT asks the provider with a read, records nothing and refuses. Only
trust in the provider's own user or administrator settings counts. An option of the start or a file of
the project proves none, and one contrary record, in whatever place Codex reads, is enough to refuse.

## Messages

`tmt talk`, Digest, a wake and the board deliver to the runner. A message starts a turn, joins the
running one, or waits for its end. The member's terminal shows the conversation as text and takes no
input. Its supervisor reports a distinct state during inspection so that a clock without message
support stops before paste. An explicit refusal of the whole paste means nothing was sent.
A lost reply after submitting text leaves delivery uncertain.

## Reading along

`member.stream` `{identityId, after?, waitMs?}` answers `{identityId, run, conversation, working,
cursor, missed, events, questions, wait?}`. `after` is the last cursor that the reader has, and `waitMs` (at
most 20000) waits for something newer. `run` names this runner; another one begins its cursors anew.
`missed` says that events before the first one here are gone: at most 4096 events and 4 MiB are kept,
in memory only. The conversation itself is in the provider's own files. An event whose JSON is larger
than 1 MiB is cut, and its `work` then says `cut: true`.

The optional `wait` on a headless member in `ls --json`, `board.members` and `member.stream`
comes from the same runner snapshot as its activity and open questions.
It has `kind`, `line` (one plain line), `sinceMs` (Unix milliseconds)
and `actions` (strings). Omission means no current reason is known. A form takes precedence.
A failed MCP startup emits one notice per outage. Once work proceeds or another
turn starts, the notice stays in the conversation and no longer covers the work.
A completed reply or a plan remains visible above an earlier MCP startup failure or sign-in notice.
The server notice remains available on the next turn until that server recovers.
Automatic review appears as `review`. A refusal, timeout or cancellation produces a stream notice
and `reviewStopped` until work continues. The notice has an ID beginning with `review/`,
a plain `text` line and a `state` of `denied`, `timedOut` or `aborted`. A warning is a notice.
Kinds include `input` (waiting without an open form), `question`, `approval`,
`message` (read the final reply, including ordinary questions),
`plan`, `command`, `network`, `retrying`, `mcpSignIn`, `mcpFailed`, `signedOut`, `usageLimit`,
`contextFull`, `updated`, `unknownRequest`, `notice` and `failed`. A command's time is its start.
After five minutes a command can suggest a terminal if it needs a key. Only Codex can supply
a reset time for a usage limit. Actions are `answer` (open the form), `reply` (send text),
`interrupt`, and `moveNow` (either confirmed path above). Show the line even for unfamiliar kinds.
Folder trust is checked before a member starts. A refusal gives the person the terminal step there.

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

Stop interrupts the turn. A command can outlive that turn. When a process first seen during
the interrupted turn remains, the member reports it in `wait` and the stream until it exits.
A command already known before the turn does not count as a new one.

A provider may give each command a process group of its own, so a command can outlive its agent.
While the agent lives, the runner notes each such process by its number and exact start. When the
agent ends, the runner ends those and what they began since; when the runner itself was killed, its
launcher does, and else the next start in that terminal. It never signals a process whose start
differs. What cannot be ended is named on the member's terminal, and a `notice` says when the runner
cannot keep track. A message of the provider that cannot be read ends the agent, with the reason, for
it could have been the end of a turn. An end that can be read but does not name the running turn
changes nothing, and a `notice` tells of one that names none. A command that begins between two
looks (half a second) and leaves its agent's tree within that time can be missed.
