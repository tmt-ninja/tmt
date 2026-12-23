export function retryReleaseRead<T>(
  read: () => T,
  options: {
    label: string;
    attempts?: number;
    maxDelay?: number;
    retryIf?: (failure: unknown, delay: number) => boolean;
    sleep?: (milliseconds: number) => void;
  }
): T;

export class UnreadableReleaseResponse extends Error {}
export class InvalidReleaseResponse extends UnreadableReleaseResponse {}
export function unreadableAnswer(failure: unknown): boolean;
export function parseReleaseJson(body: string, call: string, successful?: boolean): unknown;
