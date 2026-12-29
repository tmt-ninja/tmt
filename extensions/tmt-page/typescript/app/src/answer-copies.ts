import { copiedMessage, type PendingMessageStore } from './draft-store.js';
import type { DiscussionRef, ThreadAnchor } from './thread-records.js';

/** One answer about to be sent, and where its comment goes. */
export interface SentAnswer {
  question: string;
  body: string;
  destination: DiscussionRef | ThreadAnchor;
  /** The ID that the answer's files go up under. */
  message?: string;
}

/**
 * The stored copies of one group's answers that no write has confirmed yet (#8921). While the page
 * is open its card holds the answer, so the copy stays out of the unconfirmed messages; a page that
 * closes or reloads first leaves the copy for them. The browser asks before it leaves until the
 * answer is confirmed or back in its card, when it has no stored copy, and until the agents were
 * asked, when it goes to any (#9353): a copy keeps the words, it does not ask an agent.
 */
export class AnswerCopies {
  #kept = new Map<string, { key: string; body: string }>();
  /** Answers that the page shows although their Send did not confirm them. */
  #arrived = new Map<string, { id: string; body: string }>();
  #open = true;
  /** One per group: the end of one group's Send never takes another's warning away. */
  readonly #warn = (event: BeforeUnloadEvent) => {
    event.preventDefault();
    event.returnValue = true;
  };

  /** Before the write: every answer is stored and goes to no agent, or leaving the page asks first. */
  async keep(
    store: PendingMessageStore | undefined,
    answers: readonly SentAnswer[],
    asksAgents = false,
  ) {
    window.addEventListener('beforeunload', this.#warn);
    let stored = store !== undefined;
    for (const { question, body, destination, message: own } of store ? answers : []) {
      // The same words again are the same answer, which the page may have: it keeps its ID.
      const arrived = this.#arrived.get(question);
      if (arrived?.body !== body) this.#arrived.delete(question);
      const message = own ?? this.#arrived.get(question)?.id;
      const earlier = this.#kept.get(question);
      if (earlier?.body === body && (!message || copiedMessage(earlier.key) === message)) continue;
      const key = await store!
        .retain('comment', { value: body, edited: true }, destination, undefined, message)
        .catch(() => undefined);
      if (key === undefined) {
        stored = false;
        continue;
      }
      this.#kept.set(question, { key, body });
      if (earlier && earlier.key !== key) this.#clear(store!, earlier.key);
      await store!.replaces(key).catch(() => {});
    }
    if (stored && !asksAgents) window.removeEventListener('beforeunload', this.#warn);
  }

  /** The ID that the answer's comment is written under: its copy names it (#9419). */
  message(question: string) {
    const kept = this.#kept.get(question);
    return kept ? copiedMessage(kept.key) : this.#arrived.get(question)?.id;
  }

  /** The ID of these very words, which the page shows although no Send confirmed them. */
  unconfirmed(question: string, body: string | undefined) {
    const arrived = this.#arrived.get(question);
    return arrived?.body === body ? arrived?.id : undefined;
  }

  /** The page shows the answer: its copy goes. Its Send may still fail, and a retry of it is the same
   * answer, so the ID stays until a Send confirms it (#9798). */
  arrived(store: PendingMessageStore | undefined, question: string, body: string) {
    const kept = this.#kept.get(question);
    if (!store || kept?.body !== body) return;
    this.#kept.delete(question);
    this.#arrived.set(question, { id: copiedMessage(kept.key), body });
    this.#clear(store, kept.key);
  }

  /** A Send confirmed the answer: its copy goes. */
  confirmed(store: PendingMessageStore | undefined, question: string) {
    this.#arrived.delete(question);
    const kept = this.#kept.get(question);
    if (!store || !kept) return;
    this.#kept.delete(question);
    this.#clear(store, kept.key);
  }

  /** The Send ended. What it did not confirm is in its card again, or nowhere once that is gone. */
  ended(store: PendingMessageStore | undefined) {
    window.removeEventListener('beforeunload', this.#warn);
    if (!this.#open) this.#release(store);
  }

  /** The card is on the page. */
  opened() {
    this.#open = true;
  }

  /** The card left the page: a copy no Send still works on is an unconfirmed message now. */
  closed(store: PendingMessageStore | undefined, sending: boolean) {
    this.#open = false;
    if (!sending) this.#release(store);
  }

  #release(store: PendingMessageStore | undefined) {
    for (const { key } of this.#kept.values()) store?.settle(key);
    this.#kept.clear();
  }

  #clear(store: PendingMessageStore, key: string) {
    void store.clear(key).catch(() => {});
  }
}
