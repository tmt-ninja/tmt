# Recurring jobs

Read when you list, schedule, pause, run or edit a recurring job, on the board or with `tmt ops sq cron`.

Set routine checks to low so Digest can deliver them with other work. Jobs default
to normal. Reserve urgent for time-sensitive work. A low job can override the
recipient's Digest max wait (60 minutes by default). See `tmt ops sq cron add --help` and `edit --help`.

## Cron on the board

The Agents section's Timers control opens all observed rooms without retargeting
selection. `c` or the selected squad's Timers control opens the shared job list, scoped by
room UUID. Member counts show active/total jobs for the current room, and squad
counts include orphan jobs. Counts
remain unknown after a failed read. Clicking a complete count freezes its room
and owner UUIDs; the list filters to that exact scope. Its title names the scope
even when empty; a removed room is not treated as all rooms. A selected member
prefills its owner when creating a job. Common pool does not invent a room; choose a real squad for a new job. Read failures
retain prior jobs and their reason.

The list's last line names the clock: `clock: pid 812 · 2h ago` for a running one, or its
state. `c` opens the details: state, process, last beat, last error and mode, with one
action. Start runs it at once. Stop asks once and names what ends: jobs, idle alerts,
Digest, workspace snapshots and checks. A stop holds until somebody starts the clock
again, and an agent does not start a clock that a person stopped. The header names the
clock only when it needs attention; a click on it opens the same details:

- `○ clock stopped`: a person stopped it.
- `✕ clock failed, none for 5m`: the last start or run ended with an error; the details have it.
- `◆ clock silent for 5m`: a process holds the clock but shows no sign of life. TMT replaces it by
  itself; Start does it now. When TMT cannot, the details have Core's answer and its command.
- `◆ no clock for 5m`: work is scheduled and nothing runs it.

For these three a wide header adds how many jobs wait and, when it can help, `Start`. While no clock
runs, the Timers list and the Activity Jobs page call a job `waiting`, never `ready`. A job that missed
its time runs once when the clock is back.

The focused list owns Enter (open the job's squad), `n` new, `e` expand/collapse, `E` edit, `p`
pause/resume, `x` send now, `o` reassign and `d` delete after confirmation. The delete
confirmation opens over the list on Cancel; Esc or Cancel returns to the same row, and `y`
deletes only through the painted Delete. The
workspace entry follows explicit bindings; the modal owns its scoped keys.
Forms retain exact owner/message/schedule; Esc cancels. Before create, changed
schedule or reassignment applies, Review shows the frozen operation, up to three
next occurrences and scheduled invocations in the next 24h. It opens on Cancel; ←→
move between Cancel and Apply, ↑↓ and the page keys read, and Tab does nothing. A pending
or failed preview cannot apply. Dense schedules say
at least 4096 (preview capped). This is not tokens or dollars, and depends on the
owner and clock. Apply rechecks the original actor, room and revision. Multiline messages use the shared editor; oversized stored messages
remain intact when editing only owner or schedule.

Changes use the same permissions as the CLI. If a job changed after you opened it,
refresh before editing it again.
Failures remain visible with no automatic retry. `x` sends once through the same
manual service as `tmt ops sq cron send`. A missing owner is shown as
`paused · owner missing`. Re-add/reassign never resumes a paused job; only explicit
Resume clears pause.

## Manage recurring jobs

`tmt ops sq cron ls [--squad NAME]` lists jobs across all active squads, including
hidden boards. `show <squad> <id>` shows the exact message, pause attribution and
up to three future slots. All management commands take `--json`.

```sh
tmt ops sq cron add product worker --every 30m "Review the queue"
tmt ops sq cron add product worker --at 09:00 --on weekdays "Review the queue"
tmt ops sq cron add product worker --cron "0 */3 * * *" "Review the queue"
tmt ops sq cron edit product c1 --message "Review pending changes"
tmt ops sq cron pause product c1
tmt ops sq cron resume product c1
tmt ops sq cron reassign product c1 reviewer
tmt ops sq cron rm product c1
```

Members can add, edit, pause, resume and remove their own jobs in their own
squad. Other members’ jobs, reassignment, send now and other squads’ jobs stay
with the recorded user or that squad’s lead; a refusal names them. Ops
notifies the lead of member changes when possible. `--identity`
selects an explicit actor. Otherwise Ops uses the verified caller. Only an
unbound caller identified as human can use the recorded user by default.
Unbound agents and unknown callers must supply `--identity`.
Core enforces these rights; against a `tmt` too old to check them, a change is
refused until `tmt upgrade`.
Add accepts `--paused`; edit accepts the same schedule flags or
`--message`. Reassignment clears no owner but retains its pause; resume separately.
The new owner must be in the job's squad, also with `tmt orch job reassign`.
`tmt ops sq delete` pauses the jobs of the squad, because they lose their owner.
A job has two short IDs: `c1` here and `j1` in `tmt orch job ls`; changes print both.

Messages must be nonempty and are retained exactly, without substitution. Jobs
live in Core's canonical job store, separate from `ops.toml`. IDs are never reused. Fixed local times skip daylight-saving gaps and use the first repeated
time; intervals keep elapsed duration. Schedule edits retain the stored zone.
Change notices are best-effort announcements to the owner and, for a member’s
change, the lead; reassignment notifies
old/new owners, and the actor's own notice is suppressed. A committed change can
report notification warnings. Owner retirement pauses the job as no owner and
notifies the lead; each management invocation handles at most 16 pending hooks.
Core's clock runs in the background (`tmt service status`). A board that opens asks Core
to start it when work needs it, and closing the board does not stop it. With
`service.mode manual` an open board runs the clock itself until it closes, unless a
background clock runs or a person stopped it; so does a board with an older `tmt` that
has no background clock.
Outside a board, `tmt ops sq cron run` forwards to `tmt tick run` in the current pane;
`clock` reads the shared holder's pane, PID and start age. Core's kernel lock keeps one
owner until shutdown. Stop a `run` with Ctrl-C to release it.
A competing board in manual mode keeps its idle-alert worker and reoffers clock ownership on the
next minute after a refusal or joined child exit. Repeated failures back off to at
most one attempt per five minutes; unconfirmed cleanup stops the worker. When an
upgrade changed the store, the board starts the new clock at once.
Startup and restart begin at now; a running clock admits slots since its previous
observation, capped at five minutes. `tick` forwards to one finite `tmt tick` minute,
observing sub-minute slots until the minute ends, with a 60-second initial window.
Absent-clock history and clock rollback are never replayed. Scheduled messages are
anonymous Automation requests; the same room/job/slot operation is accepted once.
Core also composes Digest, workspace capture and the
[idle-alert scan](idle-alerts.md).

`tmt ops sq cron send product c1` sends once now using the user or explicit
user/lead actor. It can send a paused job with a current owner and changes no
schedule. Each explicit send is a separate action. Output confirms acceptance,
not delivery or completion; Squad stores no run results. If acceptance is
uncertain, retain the reported operation ID and recover it with `dispatch.show`
through `tmt api` before deciding on another action. Board cron controls (above) are
separate from the clock lifecycle.

## Check jobs

A check job runs a script, asks an evaluator or both on a schedule, and sends its owner
a message only when there is something to do. Use one in place of a routine message
that usually ends in "nothing to do". `sq cron` neither lists nor changes check jobs;
use `tmt orch job`. Ordinary message jobs stay in `sq cron`.

```sh
tmt orch job add --file check.json --yes
tmt orch job approve j30
tmt orch job send j30 --yes
tmt orch job show j30
```

An agent can prepare the definition. Only the user can approve it, with `approve` in
their own terminal; each change to the script, instruction, evaluator or limits needs a new
approval. The user also sets the daily limits with
`tmt orch job budget --daily-runs N --daily-usd X`. Both are 0 at first, so no evaluator runs;
`unlimited` lifts one of them. A script alone has no daily limit.

The user can let every check run without an approval: `tmt orch job approval off`. A check
that an agent adds or changes then runs on its schedule with the user's rights, and nobody is
asked. `tmt orch job approval` and `tmt orch job ls` show the setting and the checks without an
approval. After `approval on` these stop until the user approves them. Never ask the user to
switch it off only to skip one approval.

- Put the whole script in the job. A script that only calls another file defeats the approval.
- Print one line that is `ok`, or starts with `ok `, and exit 0 when all is well. No output is an error, not ok.
- Print the finding and exit 10 when something needs attention. Every other exit is an error.
- Fail when a tool or a source cannot be read. Do not hide its error.
- The script may keep its own state, but it cannot know if the evaluator or the message worked.
- An evaluator is an installed agent or the user's own command: `tmt evaluator ls` lists them and says what each cannot promise. The script's output goes to it.
- A job that names no evaluator takes the user's default when it is saved. Prefer a script alone when a rule can decide.

The owner gets every alert, the first error and one message when the check works again.
If a process could not be stopped, TMT pauses the job; make sure that the process is gone
before `tmt orch job resume`. The [Core contract](https://github.com/tmt-ninja/tmt/blob/main/contracts/orchestration-v1.md#check-jobs)
has the definition and all rules.

### Example: finished CI of a squad's pull requests

This script-only check tells a squad's lead once for each head commit that its CI failed or is
all green. It needs GitHub Actions and a signed-in `gh`. Save it as `ci-watch.sh`:

```sh
#!/bin/sh
# ci-watch.sh OWNER/REPO BRANCH-PREFIX STATE-FILE
set -eu
repo=$1 prefix=$2 state=$3
most=12 # unreported pull requests in one run, to stay within the time and API limits
tab=$(printf '\t')
nl='
'
fail() {
  echo "ci-watch: $*" >&2
  exit 1
}
read_api() { gh api --paginate "repos/$repo/$1" --jq "$2" || fail "could not read $1"; }
# Rows are: key, number, status, conclusion, name. Keeps the newest row of each key.
newest() { sort -t "$tab" -k1,1 -k2,2nr | awk -F '\t' 'NF && !seen[$1]++'; }
verdict() {
  awk -F '\t' '
    $3 != "completed" { waiting = 1 }
    $4 == "success" { passed = 1 }
    $4 !~ /^(success|neutral|skipped)$/ { if (failed++ < 3) names = names (names == "" ? "" : ", ") $5 }
    END {
      if (waiting || !(failed || passed)) print "waiting"
      else if (failed) print "failed: " names (failed > 3 ? " and " failed - 3 " more" : "")
      else print "all green"
    }'
}

pulls=$(read_api 'pulls?state=open&per_page=100' \
  '.[] | select(.draft | not) | [.number, .head.sha, .head.ref] | @tsv')
reported=
[ ! -e "$state" ] || reported=$(cat "$state")
kept= found= unreported=0
while IFS=$tab read -r pr head branch; do
  case $branch in "$prefix"*) ;; *) continue ;; esac
  if printf '%s\n' "$reported" | grep -Fxq "$pr $head"; then
    kept=$kept$pr' '$head$nl
    continue
  fi
  unreported=$((unreported + 1))
  [ "$unreported" -le "$most" ] || fail "more than $most unreported pull requests; use a longer prefix"
  rows=$(read_api "actions/runs?head_sha=$head&per_page=100" \
    '.workflow_runs[] | ["run \(.workflow_id) \(.event)", .id, .status, (.conclusion // ""), .name[0:60]] | @tsv')
  # Most heads still run: one call is enough to know it.
  [ "$(printf '%s\n' "$rows" | newest | verdict)" != waiting ] || continue
  checks=$(read_api "commits/$head/check-runs?per_page=100" \
    '.check_runs[] | select(.app.slug != "github-actions")
      | ["check \(.app.slug) \(.name)", .id, .status, (.conclusion // ""), .name[0:60]] | @tsv')
  statuses=$(read_api "commits/$head/status?per_page=100" \
    '.statuses[] | ["status \(.context)", .id, (if .state == "pending" then "pending" else "completed" end),
      .state, .context[0:60]] | @tsv')
  result=$(printf '%s\n' "$rows" "$checks" "$statuses" | newest | verdict)
  [ "$result" != waiting ] || continue
  kept=$kept$pr' '$head$nl
  found=$found"#$pr $branch $(printf '%.12s' "$head"): $result"$nl
done <<EOF
$pulls
EOF

mkdir -p "$(dirname "$state")"
{ printf '%s' "$kept" >"$state.new" && mv "$state.new" "$state"; } || fail "could not write $state"
if [ -n "$found" ]; then
  printf '%s' "$found"
  exit 10
fi
echo 'ok nothing new'
```

The definition is `ci-watch.json`. Set the owner, the path of the script, the repository, the start of
the squad's branch names and an absolute path for the state. Each job needs a state file of its own.

```json
{
  "kind": "check",
  "ownerIdentityId": "<UUID of the squad's lead>",
  "title": "CI of the squad's pull requests",
  "message": "Report each pull request head whose CI has finished.",
  "priority": "low",
  "schedule": { "kind": "every", "zone": "UTC", "seconds": 300, "anchorMs": 0 },
  "check": {
    "probe": {
      "lang": "sh",
      "file": "/Users/me/ci-watch.sh",
      "args": ["OWNER/REPO", "squad-", "/Users/me/.local/state/tmt/ci-watch-squad.txt"],
      "timeoutMs": 50000
    }
  }
}
```

- One run makes one REST call for the list, one for each head that still runs and three for a head
  that has finished. A reported head costs nothing more. At this interval 12 heads that still run
  need about 160 calls an hour, of the 5,000 that GitHub allows for one user.
- A head is reported when all of its CI has ended. The state is written before the report, so a rerun
  on the same head is not reported again. To hear about a head again, remove its line from the state file.
- Drafts are left out. When GitHub cannot be read, the run is an error, and nothing is marked as reported.
- Do not use it to wait for one pull request: it wakes the lead, not the author, and up to one interval
  late. That member keeps a one-time wait that ends by itself, as `scripts/ci-wake.sh` in the TMT repository.
