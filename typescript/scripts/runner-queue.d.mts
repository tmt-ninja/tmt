export const QUEUE_LIMIT: number;
export function waitingJobs(api: (route: string) => any, now: number): number;
export function startCommand(
  workflow: string,
  branch?: string,
  options?: { ignoreQueue?: boolean }
): string;
export function giveWay(
  workflow: string,
  branch: string | undefined,
  api: (route: string) => any,
  now: number
): { busy: boolean; message: string };
