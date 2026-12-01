# Configuration details

Read when you set budgets or the user name, or Ops reports a config, cron or checklist storage migration.

## Configuration belongs to the user



An optional `[[board.allowance.budgets]]` entry supplies `name`, a billing
`provider` (`anthropic`, `openai` or `google`), a positive USD `limit`, and
`period = "week"` or `"month"`. A budget groups that vendor's local usage.

The user is Core's: its `user.name` setting (default: your OS login name) names
the identity that is you, and Core marks it with the reserved `user = true`
metadata entry, so Digest never holds your messages or replies. `tmt ops squad
me <name>` (and `init --me`) is `tmt config set user.name <name> --global`. A
`me` or `me_id` an earlier `ops.toml` held is carried into `user.name` once and
removed from the file.

On first config/state use, Squad migrates `squad.toml` to `ops.toml` and its
`<dataRoot>/squad/` state to `<dataRoot>/ops/` under a lock. Config comments and
state bytes are preserved; originals become `.migrated-<timestamp>` backups and
user `.bak-*` files stay untouched. If both names exist, Ops wins and a notice
names the ignored legacy paths. An old clock with a live lease defers the entire
migration: config and jobs stay visible on legacy paths, and the notice names the
holder and how to stop it. Invoke again after stopping the clock to migrate.
Restart boards started before the upgrade before editing settings. A legacy config
that reappears is reported but never read or merged; move wanted settings into
`ops.toml`, then delete the old file yourself. Commands use `tmt ops` and the
binary is `tmt-ops`; disposable observations use the `tmt-ops` cache namespace.
Refresh former generated hotkeys with consent using `tmt ops hotkeys install`.
The former generated file and immutable skill sources remain available.

Cron jobs and checklists are kept in one Ops database (`<dataRoot>/ops/ops.db`). The
first use after an upgrade imports the earlier `cron/jobs.json` and
`checklist/<room-uuid>/items.json`, then renames each to `<name>.migrated-<date>`;
nothing is deleted, and an old file that reappears is archived the same way and never
read. Concurrent commands queue for up to five seconds; a longer wait reports
`SQUAD_CRON_STORE_BUSY` (or a checklist storage error) with nothing saved, and the same
command can simply be run again. Cron's first use after this upgrade converts existing
name-keyed timers using each job's stored room UUID. An unresolved counter with no jobs
is dropped. Conflicting timers are retained in a private export named by a one-time warning;
review that export before recreating them. Unaffected timers remain available, and the
highest counter is kept for each affected room. Older Ops refuses the
new cron document as `SQUAD_CRON_STORE_INVALID`; use the current Ops to read it. A database
written by a newer Ops is refused with an upgrade hint (`tmt extension upgrade ops` or
`tmt upgrade`) and never changed.
