# TMT reference: Run, resume, channels and the built-in host

Part of the tmt skill, printed by `{{binary}} learn --skill {{binary}} run`.
The rules of the skill entry (`{{binary}} learn --skill`) still apply.

### Foreground identity launch

`{{binary}} run <registered-agent> [args...]` starts immediately under a generated
temporary name such as `claude-12ab34cd56ef`, with one naming hint and no prompt.
Inside the agent, `tmt this <name>` (or `name`) renames only a verified auto-named
identity, preserving its UUID, binding, session and any opted-in channel. In a built-in
terminal it renames the terminal's own member, also a saved one, when nobody has the name;
typed by an agent that a person started by hand in that member's shell, it also takes the
agent in. In a terminal of no member, such as an extra terminal, `{{binary}} this <name>` of a stopped
member asks the person once and resumes it; otherwise it names the command that starts one.
Naming does not save: use `tmt this --save <name>` or `{{binary}} run --save <agent>`.
Normal exit keeps the binding; temporary retirement still follows unbind or
conclusive pane loss. A failed spawn retires only the new temporary auto-name.
An existing destination name refuses without merging identities. Ordinary named
panes retain their conflict rules; intentional later renaming uses `{{binary}} mv`, which the refusal names.
If an identity holds the executable name, shorthand refuses: use
`{{binary}} run claude claude` for that identity or `{{binary}} run <new-name> claude`.
TMT options precede the first operand; shorthand provider arguments stay verbatim.
Resume still needs the hook-recorded session; naming preserves it but never guesses
one. Save to keep resume coordinates across pane loss. Naming an enrolled launch
neither restarts its channel nor enables paste fallback.

With `experimental.channel` off (the default), explicit `--channel` refuses; flagless resume
uses paste without changing the remembered channel choice. Re-enabling the setting
restores that choice. `--no-channel` remains accepted and remembers plain delivery.
A still-running channel session must end before another launch for that identity;
dead prior enrollment records need no manual cleanup for paste resume.

With the setting on, fresh launches use the driver's channel default: Codex, Claude and Pi remain opt-in.
An admitted fresh launch remembers its channel/plain choice. Exact resume
reuses it; explicit `--channel`/`--no-channel` on resume updates the remembered
choice after successful admission. Opt in once with `{{binary}} resume --channel <name>`;
failed Required enrollment leaves the choice unchanged. Resume without flags
preserves it. While the setting is on, a remembered channel
requires successful enrollment and never silently falls back to paste.
`--no-channel` chooses and remembers plain paste delivery, while `--channel`
requires enrollment or fails before recording an enabled choice. The flags conflict
and go before the name for both run and exact resume. A fresh default launch uses
the original plain command without channel enrollment. Live or unconfirmed
enrollment evidence remains terminal; never paste or resend into an enrolled
pane after a refused or uncertain channel outcome. Codex owns an extra private
app-server and supervisor per enrolled foreground, cleaned on exit and Ctrl-C.
Folder trust is answered by the user in Codex's TUI; accepted queued input may
wait for attachment. Enrollment never changes global provider config, auth or hooks.

For an interactive Pi 1.6.1 session, use `{{binary}} run --channel <name> pi`.
An idle Pi starts the request immediately. During a running turn, ordinary talks
use Pi's follow-up queue and `{{binary}} talk --urgent` uses steering. The request
stays queued until Pi starts that exact user message. If the deadline passes,
inspect the retained request and wait for its receipt-bound reply. Resending can
duplicate work. Use `{{binary}} run --no-channel <name> pi` for ordinary guarded paste.
See the [Pi channel contract](https://github.com/tmt-ninja/tmt/blob/main/contracts/pi-channel-v1.md).

TMT options, including `-s`/`--save` and `--resume`, go before the name; every
argument after it belongs to the command, without requiring a `--` separator.
The executable itself cannot start with `-`; misplaced TMT flags such as
`{{binary}} run Alice -s` fail before binding. Flags after the executable stay verbatim.
For a known agent, `--model <model>` and `--effort <effort>` before the name choose
its model and reasoning effort; its driver turns them into the provider's own flags,
the way resume applies them. A command no driver claims, or a driver that cannot apply
the value (agy takes no effort), is refused with `RESUME_SETTINGS_INVALID` before
anything starts.

A new identity is temporary unless `-s` is supplied; existing saved identities
never downgrade. Registered runtime drivers remember their harness ID; provider
hooks record the session and observed model. A bounded launch preset separately records the exact
executable, extracted model/effort and only `CLAUDE_AUTOCOMPACT_PCT_OVERRIDE` and
`CLAUDE_MINI_PCT` when present. No full argv or other environment is stored.
An admitted provider session associates a wrapper with that exact launch; a wrapper
name alone never identifies a provider. Generic commands leave the prior harness
preference intact.
Bare `{{binary}} run <name>` launches the remembered registered executable through PATH
with the start options kept for it; without one, supply an explicit command.

Use `{{binary}} run --save --host tmux --session team worker claude` from a script or
any terminal to open a new pane without moving focus. The host must already be
running. Use `--host rex` for an approved Rex driver. The session is created if
missing. The pane starts in the current folder. tmux names the window after
the member and does not accept dots or colons in the session name.
Put `--json` before the member for a script. The reply names the member, host,
session and pane. Exit 1 with `unconfirmed` leaves the pane open. Inspect it
and run `{{binary}} check worker` before trying again. Herdr needs a launch from
inside its own pane. The built-in host has no sessions.

Outside tmux, Herdr and Rex, `{{binary}} run` and named `{{binary}} resume` create a built-in-host
member. They report the actual name, host and pane after managed startup is
confirmed. From an interactive terminal both then attach to the member. When stdin or
stdout is not a terminal or `TERM` is `dumb`, they return after confirmation and leave
it in the background.
Closing this terminal leaves it running; `{{binary}} ls`, `talk`, `reply`, `check`,
`unbind` and `rm` use the same identity and exchange contracts.
`check` reads only the current screen, with no scrollback. Use
`--host tmux|herdr|rex|pty` before the name to choose; an unavailable explicit host
refuses and never falls back. `{{binary}} attach <name-or-UUID>` enters a built-in
member's terminal; plain `{{binary}} focus <name-or-UUID>` does the same. Outside tmux, both also
show a tmux member. `attach` only looks: other clients keep their window, pane and size, and it
asks once before another pane of a split window becomes the active one for everybody. `focus` goes there, as
`tmux attach` does. Inside another tmux server they name the command that works. It requires a
terminal and refuses JSON. Attachment first paints the current screen (no
scrollback), then follows live output. Ctrl-\
detaches and leaves the member running; Ctrl-C goes to the program. `attach -d`
takes sole use and disconnects other viewers. Terminal sizes above 1000 columns
or rows are clamped; another viewer's resize never resizes your physical window.
After a program exits, attachment restores your terminal and offers to resume it there,
start a new conversation or leave. A lost connection does not prove the program ended; inspect `{{binary}} ls --json`
and `{{binary}} check <name>` first. Once a saved member is offline after supervisor loss,
`{{binary}} resume <name>` starts its recorded session in a new terminal; it never resends
old requests. `{{binary}} stop --close <name>` stops the verified agent and waits for its
supervisor to end. `rm` and `unbind` change identity bindings; they are not stop commands.

`{{binary}} terminal ls <name-or-UUID>` lists the member's extra terminals (login shells
opened under it), oldest first, with what runs in each and its reference
`tmt/terminal/<id>`. Use that reference to name a terminal in a message.
`{{binary}} terminal read <tmt/terminal/id>` prints that terminal's current screen as
text, without scrollback. Both only read; they never type into or resize a
terminal. For a member's own screen, use `{{binary}} check <name>`.
`{{binary}} run <name> <agent>` or `{{binary}} resume <name>` typed in an extra terminal, or in the shell
of another member's ended agent, starts the member in a terminal of its own and shows it there.
From an extra terminal the board then puts it in the owner's squad, once for each start: only a
member of no squad, and only when the owner is in exactly one.

`{{binary}} resume` uses this pane's verified bound identity; an unbound pane refuses and
lists saved names other than the person's. `{{binary}} resume <name>` (alias `{{binary}} run --resume <name>`) resumes the exact
hook-recorded session in the current verified host, or a new built-in terminal outside one. It replays the associated executable,
last observed model and launch effort. `--model` and `--effort` before the name
explicitly override those values; present allowed environment keys override stored
ones, even when empty. `--show` displays the preset without launching and
`--forget-launch` clears it while retaining the session. Without an associated preset, resume reports that it uses the registered driver.
Before it
launches, resume checks that a Claude or Codex session still has its transcript.
A session that is gone or expired, or whose file TMT may not read, is refused
with `RESUME_UNAVAILABLE` and `error.reason` `session_missing` or
`session_unreadable`; nothing is marked or forgotten. A resume
that fails before the provider confirms the session keeps the session and marks
it stale; the next `{{binary}} resume <name>` tries it again, without an option.
`--retry` skips the transcript check,
and `--move` skips the check, as does a resume that replays a wrapper (a launch
preset whose executable file name is not the driver's own). A wrapper installed
under the driver's own name, such as `~/bin/claude` that sets `CLAUDE_CONFIG_DIR`,
is still checked; set that variable for the resume too. Only the refusal of a gone
session offers a new conversation, with `{{binary}} resume --new -- <name>`. `--new` keeps the
identity and starts its driver (the remembered one, else the preferred one) with
a fresh session. Bounded notes and open-request metadata are its first message,
as in a driver switch; nothing is stopped or asked of an old agent. It replays
the old session's launch preset. The old session stays remembered until the new
session starts, so a failed start keeps it for `resume`. `--new` cannot be
combined with `--retry`, `--move`, `--show` or `--forget*`. With `--driver` it starts that
driver's new session even when one is remembered.

To restart a member where it is, from anywhere, run `{{binary}} restart <name>`. It returns
within a few seconds; "Restart requested" is no success yet, and `{{binary}} ls --json` shows
the progress as `operation`. A conversation that the tool no longer has refuses before anything
stops and names `--new`; ask the user before you use it. An agent that had no turn yet
gets a new conversation, and the answer says so. The same
tool continues its conversation: TMT stops the old agent with one TERM and its launcher
starts the next one in the same pane, folder and environment. `--model` and `--effort` change the setting and
keep it for later resumes. `--driver codex` changes the tool: it continues that tool's own
remembered conversation, else starts from the notes, after one handoff request to the old
agent. `--new` starts a new conversation from the notes, and combines with `--driver`.
`--when-idle` waits for the current turn to end; `--cancel` withdraws a restart that still
waits. On a built-in terminal a program that the user runs in its shell is named and kept:
only the user can end it, with the same command on their own terminal. Without `--when-idle` a working agent is stopped mid-turn, so ask the user first.
A failed restart keeps every remembered conversation; run the same command again after
fixing the reason it gives. `needs_you` means the new agent waits in its pane, usually for
a login or trust answer, which only the user gives. When no launcher is left in the pane,
a tmux member comes back in a new window and a built-in member in its own terminal; on
Herdr the reason names the command to run in its pane.

To move a member to this pane on the same computer, use `{{binary}} resume <name> --move`.
If that member is in a turn or has unsent text, the move refuses and says what would be lost; ask the user before you add `--now`.
TMT verifies the old agent, sends it one TERM, and waits up to three seconds before
moving the binding and resuming that exact session here. The two panes can be in
different hosts (tmux, Herdr, Rex or built-in). TMT never closes either pane, except
that a built-in terminal ends with the agent it ran; the identity and its notes, role
and requests stay the same. A pane process
or an unverified/shared agent cannot be stopped this way. TMT never stops a
shared Codex channel server. If the old agent does not exit, nothing new starts and the
binding stays put. Exit the old agent in its pane, then rerun the exact command
printed in the error. TMT never force-kills it or falls back to a fresh session.

To end a member's agent without moving it, run `{{binary}} stop <name>`: it lets the agent
quit, then sends TERM and KILL to that proven process only. It also ends a suspended
agent and a plain program that TMT started. The identity, binding and remembered session stay, so
`{{binary}} resume <name>` brings it back. `--close` also closes the pane, only when its host says
TMT opened it; a pane you created, or one whose origin is unknown, stays open and the
command says so. A program that runs in that pane beside the agent would end with it: a person is
asked once, anyone else gets the refusal with the command. `resume`, `mv`, `rm` and `stop` also take the saved identity UUID.

`{{binary}} rm <name>` refuses `AGENT_RUNNING` (exit 5) while the member's recorded agent is
alive, suspended or unobservable, and removes nothing: run `{{binary}} stop <name>` first. A person on
their own terminal is asked once instead: for an agent that runs, whether to stop it and delete the
member, and for a saved member without one, whether to delete it, so a person needs no `--force`.
When the agent cannot be stopped, the question is whether to delete the member anyway, which stops
nothing and says where the agent may still run. The same goes for programs in the shell of its terminal, which
would end with it. An agent or script never gets past the refusal: it hands the printed
command to the user. When the recorded agent provably ended, a host that does not answer no longer
matters. A hand-bound pane with no recorded agent removes when its host answers. `--force` only
confirms removing a saved identity and never overrides this check.

`{{binary}} ls` shows an agent that was suspended with Ctrl-Z as `paused`. In a built-in terminal
`{{binary}} resume <name>` lets it go on. In any other pane its shell has the terminal: go there and
type `fg`. TMT sends that pane no signal and types nothing. An agent that a signal from outside
stopped still has the terminal, so `fg` does not help: use `{{binary}} restart <name>`, which `{{binary}} ls` names.
After Ctrl-Z in such a pane `{{binary}} restart <name>` refuses until `fg` was typed there.

To switch the agent behind the same identity, run
`{{binary}} resume <name> --driver claude --model claude-sonnet-5-5` (or `--driver codex`).
This includes the stop/move path and launches in this command's pane; no extra
`--move` is needed. TMT asks the old agent once to save a handoff in its notes,
waits up to 30 seconds for its reply, then uses the same verified one-TERM stop.
If it has gone or does not answer, bounded notes and open-request metadata supply
the handoff. The new agent receives that context as its first message; it is not
proof that any request was answered. UUID, name, role, board row, notes and open
requests stay. The old driver's exact session is retained, so switching back
resumes it; a driver's first use starts a new session. Provider settings stay
untouched. Unsupported/shared runtimes refuse before stopping anything. If the
selected message channel cannot take initial handoff input, use the error's
`--no-channel` command. Inspect both panes before retrying an uncertain launch.

TMT records the owned command's exit and keeps its remembered session. A foreground
launch returns the command's status, or 128 plus a terminating signal number; a
built-in launch returns startup confirmation, or ends with the attachment that
follows it. Its supervisor ends when the owned launcher exits, so its binding can become offline. A supervisor that is
killed takes its program with it: `{{binary}} ls` shows the member offline, `check` refuses
it as not active, and a new `talk` queues for its inbox instead of pasting anywhere;
other built-in members are unaffected. It reaps only
its direct child; harness-created background processes are the harness's
responsibility. Killing TMT with SIGKILL cannot guarantee child cleanup. A live
child whose launch owner is lost is Unknown and is not a verified input target.
Do not treat successful spawn, runtime presence or an Ended observation as a
durable task reply.

### Clean provider profiles

`{{binary}} run --isolated <name> claude|codex|agy` starts the agent in its own provider
profile, named after the agent. `--profile <profile>` names one yourself, so that
several agents can share it. The two flags conflict. A profile name has 1 to 64
lowercase letters, digits, `.`, `_` or `-`, and starts with a letter or digit; an
agent whose name does not fit needs `--profile`.

The agent starts without the user's own skills, hooks, memory, instruction files,
plugins and MCP servers. The profile holds the `tmt` and `tmt-inbox` skills and TMT's
hooks. Files in the working directory, such as its `AGENTS.md`, still apply, and so do
the provider's built-in skills. TMT does not remove what someone adds to the profile
later; the launch report lists it under `added`. `providers.toml` does not apply, and
`--channel` is refused. Start the agent from a folder inside a Git repository, not from the home
directory, where a provider would read the user's own folders as project folders; TMT
refuses such a launch.

Each launch prints the profile's root, skills, hooks, earlier conversations and
sign-in state. To read this without starting anything, add `--dry-run`, and `--json`
for a document. The launch goes ahead only with the profile's `own` sign-in or, for
agy, the user's normal one (`shared`). It refuses `other`, which may bill another
account, `none` and `unknown`; give the user the printed command to run. Never run it for them, and never copy credentials into a profile. Codex also
asks the user to approve TMT's hooks once in each profile, in `/hooks`.

Agents that share a profile share its sign-in, settings, hook approvals, transcripts
and, for agy, its brain. Resume, `resume --new` and a driver switch stay in the
profile; `resume --show` names it, and `resume --forget-launch` leaves it. `{{binary}} rm` keeps the profile and its sign-in.

### Workspace recovery

Use `{{binary}} workspace ls --socket <original-path> --json` to inspect retained
recovery generations when the original pane is gone, then
`{{binary}} workspace show <generation> --socket <original-path> --json` to preview.
A generation is selected as `g:<sha256>`; manual names still work. Automatic
restore prefers protected recovery that records agents. A smaller choice
needs the user's confirmation, or an explicit selector and matching `--expect`
digest in noninteractive use. Snapshots never prove an agent is live or permit
replacing existing panes; a full restore still resumes agents only through the
normal `{{binary}} run --resume` checks. See the
[workspace contract](https://github.com/tmt-ninja/tmt/blob/main/contracts/workspace-v1.md).
