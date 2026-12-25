/** Code of the app did not come: Colab stopped, or an upgrade took the file away. */
export class CodeUnavailableError extends Error {
  constructor(cause: unknown) {
    super('Page code unavailable', { cause });
  }
}
