/** Whether Colab answers at `mount`. It opens no session, so a tab may ask again and again while
 * Colab is stopped. A refusal that names the device still says that Colab is there. */
export async function mountAnswers(mount: URL, signal?: AbortSignal): Promise<boolean> {
  try {
    const response = await fetch(new URL('api/session', mount), {
      cache: 'no-store',
      redirect: 'error',
      signal: AbortSignal.any([...(signal ? [signal] : []), AbortSignal.timeout(2_000)]),
    });
    await response.body?.cancel();
    return response.ok || response.status === 401 || response.status === 403;
  } catch {
    // A connection failure or bounded timeout is another unavailable probe.
    return false;
  }
}
