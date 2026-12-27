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
  ports: { api: (route: string) => any; cancel: () => void; now: number }
): { cancelled: boolean; message: string };
