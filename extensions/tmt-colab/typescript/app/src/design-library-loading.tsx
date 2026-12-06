/** The Design docs while their code loads. It has no head row of its own, so it says so and keeps
 * the bar's offset (#7305). */
export function DesignLibraryLoading() {
  return (
    <p role="status" data-shell-head-none>
      Loading design library…
    </p>
  );
}
