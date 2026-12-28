export function releaseMode(input: { event: string; ref?: string; dryRun?: string }): {
  live: boolean;
  reason: string;
};

type HistoryInput = { repository?: string; token?: string; runId?: string; now?: number };
type Execute = (
  executable: string,
  args: string[],
  options: { cwd: string; env: NodeJS.ProcessEnv; timeoutMs: number }
) => string;

export function mainCadence(
  input: HistoryInput,
  execute?: Execute
): { live: boolean; reason: string };

export function enqueueDeferred(
  input: HistoryInput & { event: string; ref?: string; attempt?: string },
  execute?: Execute,
  delay?: (ms: number) => Promise<unknown>
): Promise<{ id: number; display_title: string }>;

export function resumeDeferred(
  input: HistoryInput & { origin: string; attempt?: string },
  execute?: Execute,
  delay?: (ms: number) => Promise<unknown>
): Promise<{ live: boolean; reason: string; deferred?: { id: number; display_title: string } }>;
