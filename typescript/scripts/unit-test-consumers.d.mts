type Consumer = 'tooling' | 'shell' | 'release';
export const UNIT_CONSUMER_NAMES: Readonly<Record<Consumer, string>>;
export const SHELL_TEST: string;
export default class UnitDeclarationReporter {
  onTestModuleCollected(module: unknown): void;
  onTestRunEnd(): void;
}
export function toolingGroup(file: string): Consumer;
export function readToolingGroups(cwd: string): Record<Consumer, string[]>;
export interface UnitPlan {
  files: Record<Consumer, string[]>;
  tests: string[][];
}
export function createUnitPlan(discovery: unknown, cwd: string): UnitPlan;
export function checkUnitResults(results: Partial<Record<Consumer, string | undefined>>): void;
export function verifyUnitReports(
  plan: UnitPlan,
  consumers: Record<
    string,
    { context: { consumer: string; sha: string; runId: string }; report: unknown }
  >,
  context: { cwd: string; sha: string; runId: string }
): { files: number; passed: number; skipped: number };
