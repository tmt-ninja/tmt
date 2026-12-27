# TMT reference: Installation, updates and completion

Part of the tmt skill, printed by `{{binary}} learn --skill {{binary}} install`.
The rules of the skill entry (`{{binary}} learn --skill`) still apply.

### Shell completion

`{{binary}} completion` (see `{{binary}} completion --help` for the startup files and zsh
placement) warns about duplicate lines and is textual configured-state evidence.
`--json` reports the shell, installed state, file and line. Public `completion`
always guides or checks, even when piped, and never edits startup files.
Top-level terminal help offers a tip when the detected shell is not configured;
piped help and inspection errors suppress the tip.
Completion offers saved-first identity candidates and command-owned completion
after `run`'s name. Discovery does not probe tmux or create storage. Provider
completion scripts still require separate installation.

### Skill installation

Install the same native skill with `{{binary}} install` (auto-detects supported agents).
Claude uses `<CLAUDE_CONFIG_DIR>/skills` (otherwise `~/.claude/skills`); Codex, Gemini, OpenCode and Muse share
`~/.agents/skills`. Antigravity CLI (`agy`) uses
`~/.gemini/config/skills`; Pi uses `~/.pi/agent/skills`
(or `<PI_CODING_AGENT_DIR>/skills` when configured). Each selected root receives
sibling `tmt` and `tmt-inbox` skills.
All targets link the same bundled content. No plugin or separate command wrapper is needed.
Installation is non-interactive; `--json` is supported. With no detected provider,
the shared target is installed and its result omits `agent`. This does not install
an agent application. An existing `.agents` directory alone is not provider evidence.
Claude's native skill can be invoked as `/tmt`. Core bundled
publication replaces any existing entry at a catalog skill name in the selected roots, without a prompt, flag,
backup or content check. Verified official release publication replaces it without a prompt or flag too, but keeps
a real folder of that name and an edited skill, and reports where. Other names and symlink destinations are untouched.
Plugin settings are never modified.
Native `{{binary}} upgrade` refreshes recorded managed skills. For a manual binary
replacement, run `{{binary}} install` again. Reload or restart the agent afterwards.
For an existing conversation, run `{{binary}} learn --skill` and read its complete output
before using remembered commands. Pi exposes `/tmt`, `/tmt-inbox`, and lifecycle
hooks (`{{binary}} __hook pi`) via `{{binary}} run` or via the optional user extension at
`<agent-dir>/extensions/tmt/index.js` (offered by `{{binary}} install pi` with preview
and explicit consent; `--yes` alone never authorizes a new provider extension
scope, while `--extension --yes` opts in non-interactively, and `settings.json`
is never edited). Pi can also load `/skill:tmt` and `/skill:tmt-inbox` from
installed skills; OpenCode uses its `skill` tool. When the Pi extension is
installed, `{{binary}} upgrade` refreshes it and `{{binary}} uninstall` removes it cleanly
(foreign directories are preserved). Pi's `startupReady` capability is fixed at
install or refresh time, so upgrading Pi takes effect after the next
`{{binary}} upgrade` or `{{binary}} install pi`; when both the user extension and
`{{binary}} run --extension` are active, TMT registers hooks and commands only once.
Installation does not bypass provider permissions or guarantee that a running
conversation has refreshed its instructions.

### Herdr back key

`{{binary}} install herdr` offers one TMT-marked `[[keys.command]]` block for Herdr's
configuration (`HERDR_CONFIG_PATH`, else `$XDG_CONFIG_HOME/herdr/config.toml`, else
`~/.config/herdr/config.toml`): `prefix+G` runs `{{binary}} ops squad back`, returning to
the board after a jump. Herdr moves every client attached to a server, so all of
them return, not only the one that pressed the key. The command previews the block
and asks; `--yes` agrees non-interactively. Without consent, when the configuration
already binds `prefix+G`, or when `herdr config check` rejects the result, it prints
the block to add instead and changes nothing. A written block is checked by
`herdr config check` before it replaces the file; run `herdr server reload-config`
to load it. A symlinked configuration is written at the file it links to. `{{binary}} upgrade`
refreshes the block only while it exists, replacing whatever is between its markers
(keep your own keys outside them); a block whose markers were edited is never
overwritten, and `{{binary}} uninstall` removes exactly the block.

### View and install the bundled skill

`{{binary}} learn --skill` prints the exact bundled universal skill; plain `{{binary}} learn`
shows the guide. Both are text-only. Install default integrations with
`{{binary}} install [AGENT]`, or choose a skills root explicitly:

```bash
{{binary}} install --dir ./my-skills
```

This links sibling `./my-skills/tmt` and `./my-skills/tmt-inbox`; do not
also specify a provider. Choose a
folder your provider actually discovers and reload its skills if needed.
Managed links follow bundled updates at the same package path. Re-run the same
install command to refresh the target after relocation; existing entries at the
published skill names are replaced.
Automatic drift reminders inspect known default paths, not custom folders.
They do not reload an active agent, update provider-managed plugins, or track
alpha release channels. Package upgrades and skill installation are separate
from provider discovery.

### Native installation and updates

Native release installers use a versioned `tmt-installer.sh` URL supplied by the
release. Use the repository README or an actual published release; never invent a URL or
use npm `upgrade` as a native migration. The shell bootstrap defaults to
`~/.local/bin/tmt`, supports `--prefix`, `--pin` and `--no-skill`, and otherwise
runs the new absolute command's skill installer. Verify `command -v tmt` and
the new absolute `{{binary}} --help`; never share native state with the retired
TypeScript runtime. Default Core data moves once as one directory; explicit
`{{homeEnv}}` stays exact. No package-manager installation is uninstalled.
If the selected installation is uncertain, check `{{binary}} --help`; never fall back
to TypeScript against native state or delete data as a migration workaround.
A skill publication problem after a successful binary upgrade is a warning;
the binary stays active. Inspect the reported path and cause before retrying.
Read this skill again through the new executable before using remembered syntax.

The installer does not edit shell profiles or change the parent shell's PATH.
If `{{binary}}` is missing, use the installed absolute path and complete one-time shell
PATH setup; do not repeatedly append exports on every upgrade. If another
installation is selected, inspect its owner before changing or removing it.

The selected released `tmt` executable embeds this exact skill plus the focused
`tmt-inbox` skill; viewing and installation
work after moving the binary, without Node or a checkout. Native installs link
an immutable digest-addressed source under TMT's global directory
(`skill-assets/<sha256>/{tmt,tmt-inbox}`). Re-run the intended `install` command after
replacing a manual binary to refresh valid managed links. An edited current
bundled source blocks installation even with force; inspect it before repair.
Replacing links to older sources never changes the source content. Old source
directories remain available for recovery, not automatic cache deletion.

Publication across providers is not all-or-nothing; a warning retains completed
skill targets. Custom target intents are recorded in `skill-installations.json`
for future refresh at those published names. Refresh alone creates no new provider scope.
Native passive reminders cover known defaults only during interactive human
commands; JSON and piped automation do not perform that scan.

For a managed native installation, `{{binary}} upgrade` (alias `{{binary}} update`) retains the
receipt's channel (`--channel`, `--to` and `--unpin` are in `{{binary}} upgrade --help`);
do not combine `--to` and `--unpin`. Downgrades are rejected. Pinned products stay
pinned while upgrade can offer other components. Package-manager or unmanaged binaries refuse native updates;
use their original manager, not an overwrite workaround.

Upgrade also offers missing ops, digest, remote and page with their bundled skills,
using setup's inventory and the upgrading CLI's prefix. Pages visibly needs Remote.
A human terminal can select missing items and approve the complete plan once;
decline/EOF changes nothing, and deselections are not remembered. User-authorized
`--yes` installs missing official extensions and bundled skills even with JSON or
no terminal. Without it, machine runs report missing items and exact commands.
New extensions use the displayed alpha release without a pin; installed channels
and pins are retained. Damaged or unmanaged entries require their recovery command.

Completed items stay installed after an independent failure. Rerunning retries
unfinished work. Ctrl-C reaches the apply child, which stops at checkpoints,
keeps completed outcomes and returns 130. A second Ctrl-C shortens the wait;
forced cleanup or a deadline leaves an unconfirmed outcome. Inspect before retrying.
JSON adds
`providerSetup` outcomes (`changed`, `consentRequired`, `needsApproval`, `skipped`
or `failed`) beside existing `integrations` and per-product results. A target
that cannot apply the new plan reports its exact follow-up; no apply is replayed.

Successful native updates use the new executable to refresh existing recorded
skill targets, replacing entries at the published names. With `--json`, inspect
`changed`, `version`, `pinnedVersion`, each product's activation result and
`skills.status`; skill problems use `skills.warning` with the path and cause,
while partial publication remains in the skill report. They do not fail an
otherwise successful binary update. Fix the cause and repeat the original update
selection (including `--to <version>` when pinned); an ordinary pinned invocation
will not retry skill work. Check `pathWarning` before assuming the
shell selects the updated binary. Reload/restart the agent, or read the complete
`{{binary}} learn --skill` output in an existing conversation.

`{{binary}} storage` (or `--json`) shows what each local store occupies: the data root,
`tmt.db` with its free pages and auto-vacuum mode, notes, and Pages `space.db`
with its backups. It changes nothing. When it reports the one-time `tmt.db`
compaction as pending, `{{binary}} upgrade` finishes it; the upgrade reports the
outcome as `databaseCompaction` and never fails because of it.

### Installing a missing official extension

A person in an interactive terminal can accept a single installation question.
The verified installer includes bundled agent skills and shows download,
verification and activation progress. Metadata preview failure shows an unknown
version and size and still allows the question. Declining changes nothing.
After successful installation, TMT prints the original command to run again;
it never runs that command. Root help shows which official extensions are
missing; completion continues to list only installed commands.

Office is no longer shipped.
