# Native release skill bytes

The guides go.yml's native TypeScript parity arm installs and prints. That arm runs the tmt
release `go/test/parity/native-release.pins` names (v5.0.0-alpha.771). The release embeds the
skills tree of its source commit, b19c19b59a, which main has since changed (#6938, phase 2).
The Go arm keeps comparing with the repository's `skills/`.

Recorded with:

    git show b19c19b59a:skills/tmt/SKILL.md > skills/tmt/SKILL.md
    git show b19c19b59a:skills/tmt-inbox/SKILL.md > skills/tmt-inbox/SKILL.md

Move this together with the pins: a new release needs its own source commit's bytes here.
