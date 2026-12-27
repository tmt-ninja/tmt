/**
 * The height above a page frame at scroll 0: the toolbar, the phone's second bar row that hangs from
 * it (`--colab-bar-subrow`, #6997), plus the row the TMT web shell stacks above its main area on a
 * phone (`--tmt-ui-shell-lead`, 0 elsewhere and outside the shell).
 */
export function toolbarInset(toolbar: HTMLElement | null): number {
  if (!toolbar) return 0;
  const style = getComputedStyle(toolbar);
  const lead = Number.parseFloat(style.getPropertyValue('--tmt-ui-shell-lead'));
  const subrow = Number.parseFloat(style.getPropertyValue('--colab-bar-subrow'));
  return (
    toolbar.offsetHeight +
    toolbar.getBoundingClientRect().top +
    (lead > 0 ? lead : 0) +
    (subrow > 0 ? subrow : 0)
  );
}
