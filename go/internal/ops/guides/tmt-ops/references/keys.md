# Keys and settings

Read when you need the terminal's return key, scrolling back in a member's terminal, the tmux wheel, or the board’s Help and Settings.

## Inspect board settings

`,` opens Settings on the last row used in this session. `?` shows the keys.
Tab or Shift-Tab switches between the two. Use ↑↓ to move and Enter or a click
to open a choice. Esc backs out one layer. In Help, PgUp/PgDn scroll and ↓ past
the end opens Settings. ↑ on the first row returns to Help.

- **TMT settings** lists what `tmt config` sets for every folder: your name, pane names,
  message timing, agent instructions, the saved workspace and the background clock. `/`
  finds a setting by what it does. Space turns a switch on or off; Enter lists the values,
  with the default marked, and **Other…** takes your own number. A choice is saved at
  once; Delete goes back to the default. A click on a name only selects it; a click on the
  value or on the selected row changes it. The lines below the list say what the setting
  does and when a change takes effect. A setting that only the terminal can change shows
  its command; Enter copies it.
- **Layout** offers Auto, Side and Stack. **Range** sets the [live board range](activity.md#live-board).
  Choose with ↑↓ and Enter, or press Esc to leave the value unchanged.
- Space or Enter toggles **Motion** and **Live board**. **Panels** previews
  visibility on the current dashboard. **Theme** previews a shared or squad look.
- **Hosts** shows each host Core reports, its version and driver approval.
  Select a row for the next step. Enter expands **Not installed**. A failed
  check shows **Not known**. Press `r` to check again. The board never starts
  a host or approves a driver during this check.
- **Terminal keys** appears when the host reports its shortcuts. **Bindings**
  includes the `z` presets. **Launch templates** edits the command for new members.
- **Actions** uses the current selection. Select a squad or its member for
  **Squad settings**. Press `/` to find a setting by name or description,
  then Enter to jump to it. Check the destination before editing. An asterisk
  marks read-only values. Select the grid row to see the command for its
  full column definitions. Space toggles a switch, Enter edits a value and
  `r` resets an override. Esc keeps a changed draft while the sheet stays open.

Layout, pins and hidden squads are shared per-user Ops preferences. Interactive
sort belongs to the current view. Saves check the opening values and file bytes
and preserve comments and unrelated keys. If the file changes, reopen Settings
to read the new values.

Choose **Live board** with ↑↓ and press Enter to toggle the usage panel, Flow and Reminders.
The global option defaults to on. To keep the live layout without animation,
turn **Motion** off instead. To restore the classic board, set this in `ops.toml`:

```toml
[board]
live_board = false
```

You can also run `tmt ops sq config set board.live_board false` without a squad.
Set it to `true` to bring back the live layout.

`tmt ops sq config show` inspects board defaults. Use `--squad product` for one
squad or `--tab all` (also `leads` or a configured tab name) for an aggregate
view, and `--json` for full values and source paths. These scope flags are
exclusive. Inspection changes no configuration or member state. JSON marks the
settings supported by `config set`; the board uses the same validation and writer.

Use `tmt ops sq config set KEY VALUE [--squad NAME]` for validated edits. Squad scope
is required for `layout`, `board.panes`, `board.direction`, `board.sizes`,
`board.hidden_columns`, `notes.render`, `states.STATE.color`, `reminders.enabled`,
`reminders.stale_after`, `idle_alert.enabled` and `idle_alert.after`. `board.refresh`, `board.ask_lead`, `board.view` and `board.token_rate.window`
use the squad layer with `--squad`, otherwise the global Squad board layer.
The obsolete `board.home_replies` and `board.checklist_enter` keys are ignored with a
one-line deprecation notice; authored TOML stays unchanged. They are no longer editable. `tabs.order` and `tabs.hide`
always edit global Squad tab policy. Arrays use JSON;
other values are unquoted scalar arguments. Examples:

```sh
tmt ops sq config set notes.render plain --squad product
tmt ops sq config set board.refresh 10s --squad product
tmt ops sq config set board.hidden_columns '["model"]' --squad product
tmt ops sq config set tabs.hide '["leads"]'
```

Legacy geometry, factory view and tab policy remain authored CLI configuration;
the workspace reports migration notices instead of applying those arrangements.
The validated writer preserves unrelated keys and comments and refuses a file
changed since reading. Provider/run commands and Core/provider configuration
remain read-only to settings inspection and are never executed by inspection.

For the selected squad, set `reminders.enabled` to `true` or `false`, and
`reminders.stale_after` to whole s/m/h units from 1m to 24h (for example `30m`).
`config show --squad <name>` reports effective defaults and their sources.
After saving, ordinary reload uses the new policy; unknown observed ages remain
unknown. Disabled reminders produce no
stale marks or reminder work. These edits install no provider hook and grant no
extension consent.

## Terminal keys

The chip next to the online count names the terminal and the key that returns
to Ops. Click it to inspect or change the keys. The first launch offers setup
when the terminal has no settings. Esc defers setup until the next launch.

On tmux, prefix `G` goes to an open Ops board. It prefers a board for the
calling agent's squad, then the most recently used board on that server. With
none open, it opens a popup. Prefix `S` opens a popup and prefix `B` opens a
split. Herdr uses a zoomed split for Popup, and focusing a pane moves all
clients attached to that Herdr server. In a hosted board, `z` opens the
agent's terminal and Ctrl-G returns by default.

The `[tmux]`, `[herdr]`, and `[hosted]` tables in `ops.toml` name the `popup`,
`pane`, `back`, and `lead` keys. For each key, add `_prefix` to choose whether
it needs the host prefix, and `_action` to select `go-to-board`, `back` (return
to the pane before `z`), `popup`, `split`, `lead`, or `command`. A `command`
action takes an argument array in the corresponding `_command` setting.
For example, `back = "M-g"` with `back_prefix = false` chooses a direct
chord. `back = ""` leaves the return key out on tmux and Herdr. Hosted keys
are direct. `z` stays in `[bind.<host>]`.

The menu checks tmux's prefix and direct-key tables and reads Herdr's
configuration. If a user binding takes a chord, choose another one. Ops
generates its own tmux file and displays the instructions for loading it or
for adding the Herdr configuration block. The Herdr binding runs the configured
return action from a temporary command pane, which closes after the action.

```sh
tmt ops hotkeys install --print   # see the generated bindings and source line
tmt ops hotkeys install           # asks before writing ops.tmux.conf
tmt ops hotkeys show              # installed keys and any left out
tmt ops hotkeys rm                # clears the generated file and unbinds Ops keys
```

Install prints the `source-file` line to add to your tmux configuration for future
sessions. If you remove the keys, you can remove that line yourself. Install and
remove operate on the generated file and Ops bindings on the running server.

## Scrolling back in a terminal

A member's terminal on the board keeps the lines that scroll off its top,
counted from when the board attached; the earlier screen comes with it, its
history does not. The wheel moves through them when the program does not take
the mouse itself, and with the terminal focused Shift+Page Up, Shift+Page Down,
Shift+Home and Shift+End move by a page, to the oldest line and back to the
live screen. A full-screen program keeps those keys and the wheel. While
scrolled back, the top-right corner shows how many lines back you are; new
output keeps your place, and typing or a paste returns to the live screen first.

`[terminal] scrollback` in `ops.toml` sets how many lines a terminal keeps:
10000 by default, 0 for none, at most 100000. It applies to terminals opened
after the change and shows read-only in Settings.

`tmt run` and `tmt attach` in your own terminal show the member on the normal
screen, so your terminal or tmux scrolls back through what it printed since you
attached. Your earlier shell lines stay above it.

## Selecting, copying and pasting

In a member's terminal and in the Talk composer, drag to select, double-click
for the word and triple-click for the line. The release copies. A program that
takes the mouse gets these itself; hold Alt, or Shift where your terminal passes
it on, to select on the board instead. A selection never stops the output, and
its highlight goes away when you type or when its text changes.

| Key | In a text field | In a member's terminal |
| --- | --- | --- |
| Ctrl-C | copies the selection; without one, quits the board | copies the selection and clears it; without one, interrupts the program |
| Cmd+C | copies the selection | copies the selection |
| Ctrl-X, Cmd+X | cuts the selection | Ctrl-X goes to the program; Cmd+X copies |
| Ctrl-V, Cmd+V | pastes | Ctrl-V goes to the program; Cmd+V pastes |
| Ctrl-A | goes to the line start | goes to the program |
| Cmd+A | selects all | selects the visible screen |

Cmd works where your terminal sends it to the board. Outside tmux that needs the
kitty keyboard protocol, which the board turns on by itself. Many terminals take
Cmd+C and Cmd+V for themselves first; their own paste reaches the board as text.
Inside tmux a Cmd chord reaches the board only if your terminal sends one: tmux
does not ask it for that protocol, so most terminals send nothing. No tmux
setting changes this. Use Ctrl there, and drag, triple-click or Shift+Home and
Shift+End instead of Cmd+A. A board that itself runs on the built-in host also
gets no Cmd chords.

A configured `clipboard` program handles copies first. Inside tmux, if the server
cannot forward a copy to an attached terminal, the board saves it in a tmux
buffer first. It then tries `pbcopy`, `wl-copy`, `xclip` or `xsel` on the machine
running the board. Over SSH that clipboard may be remote. Even when the board
reports a clipboard copy, you can paste the buffer in tmux with prefix then `]`.

A paste key that reaches the board reads the clipboard with `pbpaste`,
`wl-paste`, `xclip` or `xsel`, and in tmux without one of them, the newest tmux
buffer.

## tmux wheel

If wheel-up over the board scrolls tmux's own scrollback while wheel-down still
scrolls the board, a root `WheelUpPane` binding in your tmux.conf sends the wheel to
copy-mode without asking whether the pane wants it. Inside tmux the board reads that
binding once at start (`tmux list-keys -T root WheelUpPane`, read only) and shows
`Wheel-up may scroll tmux, not the board` when it tests neither `#{alternate_on}`
nor `#{mouse_any_flag}`. Keep your own conditions and add those two, as tmux's
default binding does, for example:

```
bind-key -T root WheelUpPane if-shell -F "#{||:#{alternate_on},#{pane_in_mode},#{mouse_any_flag}}" { send-keys -M } { copy-mode -e }
```

A binding that passes the wheel only to some programs keeps its name matches:

```
bind-key -T root WheelUpPane if-shell -F "#{||:#{||:#{alternate_on},#{mouse_any_flag}},#{||:#{m:*nvim*,#{pane_current_command}},#{m:*lazygit*,#{pane_current_command}}}}" { send-keys -M } { copy-mode -e }
```

Then run `tmux source-file ~/.tmux.conf`. This is your edit; Ops never changes
tmux configuration or options.
