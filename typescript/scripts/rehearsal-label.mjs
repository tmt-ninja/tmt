// What a rehearsal build of the CLI prints after its version (#8127). The Go side owns the text
// (`release.VersionLabel`); a proof that runs a rehearsal build of the candidate says so once, with
// `--rehearsal`, and compares only the candidate's own `--version` output through `candidateVersion`.
// Published releases and every other product never carry the label.

export const REHEARSAL_LABEL = ' (rehearsal build)';

let rehearsal = false;

/** Called once by a verifier started with `--rehearsal`. */
export function expectRehearsalCandidate(on) {
  rehearsal = Boolean(on);
}

/** The exact `--version` output of the candidate CLI at `version`. */
export function candidateVersion(version) {
  return `${version}${rehearsal ? REHEARSAL_LABEL : ''}`;
}
