import { exactKeys, generatedId, requireValue } from '@tmt/colab-client';

/** The one person a page is shared with. The serve owns who that is; this only shows it. */
export interface GuestPerson {
  readonly id: string;
  readonly name: string;
  /** `invited` until they open the link, which ends at `expiresAt`. */
  readonly state: 'invited' | 'joined';
  readonly expiresAt?: number;
}
export interface GuestView {
  readonly person: GuestPerson | null;
  /** Someone lost access, and Remote has not confirmed yet that their sign-in is gone. */
  readonly cleaning: boolean;
  /** Why nobody can be invited here. */
  readonly unavailable?: 'not-a-hub' | 'other-page' | 'blocks-only' | 'board';
}
/** Each change answers the state after it, as the serve stored it. */
export interface GuestPort {
  read(page: string, signal?: AbortSignal): Promise<GuestView>;
  /** The link is in this answer and nowhere else. */
  invite(page: string, name: string): Promise<{ view: GuestView; url: string }>;
  /** Ends access, or the invite of someone who has not joined. */
  remove(page: string, person: string): Promise<GuestView>;
}
/** The serve refused, so nothing changed. Any other failure leaves the result open. */
export class GuestRefused extends Error {}

/** The guest in the serve's answer to a `guest.*` request (colab-v1.md, "A guest"). */
export function guestView(value: unknown): GuestView {
  requireValue(value !== null && typeof value === 'object');
  const view = value as Record<string, unknown>;
  exactKeys(view, ['person', 'cleaning', ...('unavailable' in view ? ['unavailable'] : [])]);
  requireValue(
    typeof view.cleaning === 'boolean' &&
      (!('unavailable' in view) ||
        ['not-a-hub', 'other-page', 'blocks-only', 'board'].includes(view.unavailable as string)),
  );
  if (view.person !== null) {
    const person = view.person as Record<string, unknown>;
    const invited = person.state === 'invited';
    exactKeys(person, ['id', 'name', 'state', ...(invited ? ['expiresAt'] : [])]);
    generatedId(person.id as string);
    requireValue(
      typeof person.name === 'string' &&
        (invited ? Number.isSafeInteger(person.expiresAt) : person.state === 'joined'),
    );
  }
  return view as unknown as GuestView;
}
