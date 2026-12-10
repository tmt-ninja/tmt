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

Upgrades:

- `tmt-go upgrade` installs the newest published `go-v<version>-alpha.<n>`
  prerelease when it is newer than the running one, and says the running
  one is current otherwise; it never downgrades on its own.
  `tmt-go upgrade --to <go-v tag or version>` installs that exact
  prerelease, older ones included, with a warning. `--json` reports either.
- It updates only an install this installer made, under the prefix the
  running `tmt-go` was installed in (`TMT_GO_PREFIX`, when set, must name
  that same prefix). It downloads this platform's archive over HTTPS, checks
  its size and SHA-256 against the release's published checksum before
  writing anything, then places `<prefix>/lib/tmt-go/<version>/` and
  switches the `bin/tmt-go` link exactly as the installer does. A failure
  leaves the earlier link as it was.
- `--channel`, `--unpin` and `--allow-schema-ahead` are native options and
  are refused. GH_TOKEN or GITHUB_TOKEN, when set, is sent to
  api.github.com only.
- The data root is not touched by the upgrade; the new version opens it as
  usual and only migrates it forward.
- Older version directories under `<prefix>/lib/tmt-go/` stay in place for
  rollback (`tmt-go upgrade --to` an older one); neither the installer nor
  the upgrade prunes them.

Limits of this channel:

- No Herdr driver is bundled. Approve a driver executable explicitly with
  `tmt-go driver install <path>`; tmux is the default host.
