# tmt-go prerelease

`tmt-go` is the isolated Go build of TMT, published as a GitHub prerelease
with a `go-v` tag beside the native `tmt` releases. It is an experiment, not
the native alpha channel, and never the latest release.

It keeps its own names and data, apart from native `tmt`:

- command `tmt-go`, installed as `<prefix>/bin/tmt-go`, a link to
  `<prefix>/lib/tmt-go/<version>/tmt-go`; the prefix is `$TMT_GO_PREFIX`,
  else `~/.local`;
- data root `~/.local/share/tmt-go`, or `$TMT_GO_HOME`;
- tmux options under `@tmt-go.`.

The installer never touches `bin/tmt`, `lib/tmt`, `~/.config/tmt`, provider
directories, shell startup files or `PATH`.

Limits of this channel:

- `tmt-go upgrade` does not update this install; run the newer release's
  `tmt-go-install.sh` instead. It refuses with native wording ("This
  executable is not a managed native installation ... brew upgrade
  tmux-team"), which does not apply to tmt-go.
- Older version directories under `<prefix>/lib/tmt-go/` stay in place; the
  installer does not prune them.
- No Herdr driver is bundled. Approve a driver executable explicitly with
  `tmt-go driver install <path>`; tmux is the default host.
