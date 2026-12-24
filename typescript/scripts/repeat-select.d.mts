export interface GoSelection {
  dir: string;
  tests: string[];
}
export interface TsTest {
  line: number;
  pattern: string;
}
export interface Selection {
  go: GoSelection[];
  ts: { file: string; tests: TsTest[] }[];
  untraced: string[];
  skipped: string[];
}
export const HELPER_TESTS: number;
export const GO_HELPER_PATHS: string[];
export function changedLines(diff: string): Map<string, Set<number>>;
export function selectTsTests(
  source: string,
  lines: Set<number>
): { tests: TsTest[]; untraced: string[]; wide: string[] };
export function selectGoTests(
  files: { path: string; source: string }[],
  changed: Map<string, Set<number>>
): { tests: string[]; untraced: string[]; wide: string[] };
export function startsPrograms(path: string, read: (path: string) => string | undefined): boolean;
export function selectRepeats(
  diff: string,
  ports: { read: (path: string) => string | undefined; list: (dir: string) => string[] }
): Selection;
