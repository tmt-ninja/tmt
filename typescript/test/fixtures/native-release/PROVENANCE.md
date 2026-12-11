# Native release skill bytes

The guides go.yml's native TypeScript parity arm installs and prints. That arm runs the tmt
release `go/test/parity/native-release.pins` names. The release embeds the skills tree of its
source commit, which main has since changed (#6938, phase 2). The Go arm keeps comparing with the
repository's `skills/`.

`source.json` names the release, its source commit and each file's Git blob id, which
`git rev-parse <commit>:<path>` reproduces. `test/tooling/workspace-version.test.ts` checks that
the release is the pinned one and that every file here hashes to its recorded blob. Recorded with:

    git show <commit>:skills/tmt/SKILL.md > skills/tmt/SKILL.md
    git show <commit>:skills/tmt-inbox/SKILL.md > skills/tmt-inbox/SKILL.md

Delete this directory and `shippedSkill` together with the native parity arm.
