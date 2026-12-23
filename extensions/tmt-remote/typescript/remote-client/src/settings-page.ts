import { remoteItem } from './remote-routes.js';
import { managementRole } from './remote-state.js';
import { sessionLimitError, settingsChoice, syncDeviceName } from './settings-controls.js';
import { remoteRegistryPage, type RemoteRegistryPage } from './remote-registry-page.js';
import type { RemoteShell } from './remote-shell.js';
import { management, members, reopenSession, RefusalError } from 'remote-browser-sdk';
import type { Session } from './device.js';
import { accessRefused, ManagementPage, type PageIntent } from './management-page.js';
import { MembersPage, mountMembersPage } from './members-page.js';
import { browserUiClasses, createActionMark } from '@tmt/browser-ui/static';
import { createBusyMarkGate } from '@tmt/browser-ui/busy-mark';

/** The Remote management tabs (People, My devices and Settings): run once per mount of
 * their markup. This bundle is loaded apart from the SDK, so the app hands it its part of the
 * shell and the route's one remotes controller. */
export async function settingsPage(
  shell?: RemoteShell,
  registry?: RemoteRegistryPage,
  initial?: Session,
): Promise<(session: Session) => void> {
  const signal = shell?.signal;
  if (signal?.aborted) return () => {};
  function element<T extends HTMLElement>(id: string): T {
    const found = document.getElementById(id);
    if (!found) throw new Error(`Settings page lacks #${id}.`);
    return found as T;
  }
  const root = element('management');
  const opening = element<HTMLButtonElement>('opening');
  const mode = element<HTMLButtonElement>('limit-mode');
  const custom = element<HTMLInputElement>('limit-custom');
  const format = element('limit-format');
  const limitHint = format.textContent;
  const devices = element<HTMLDivElement>('devices');
  const refresh = element<HTMLButtonElement>('refresh');
  const removeOthers = element<HTMLButtonElement>('remove-others');
  const more = element<HTMLButtonElement>('more');
  const first = element<HTMLButtonElement>('first');
  const rows = new Map<string, HTMLElement>();
  type Values = NonNullable<ManagementPage['settings']>['settings'];
  let previous: { value: Values; outcome: ManagementPage['outcome'] } | undefined;
  let choices: (() => void)[] | undefined;
  type Device = NonNullable<ManagementPage['devices']>['devices'][number];
  let confirmation: { button: HTMLButtonElement; clientId: string; signature: string } | undefined;
  function targetSignature(target: Device): string {
    return JSON.stringify([target.name, target.revoked, target.talkEnabled, target.thisBrowser]);
  }
  function cancelConfirmation(refocus = false): void {
    if (!confirmation) return;
    const { button, clientId } = confirmation;
    const panel = rows.get(clientId)?.querySelector<HTMLElement>('[data-confirmation]');
    if (panel) panel.hidden = true;
    button.removeAttribute('aria-describedby');
    button.setAttribute('aria-expanded', 'false');
    confirmation = undefined;
    if (refocus && button.isConnected && !button.disabled) button.focus({ preventScroll: true });
  }
  /** A second deliberate press confirms only the same currently admitted presentation. */
  function confirmDevice(
    button: HTMLButtonElement,
    target: Device,
    kind: 'talk' | 'revoke',
  ): boolean {
    page.removalPreview = undefined;
    const signature = targetSignature(target);
    if (confirmation?.button === button && confirmation.signature === signature) {
      cancelConfirmation();
      return true;
    }
    cancelConfirmation();
    const panel = rows.get(target.clientId)!.querySelector<HTMLElement>('[data-confirmation]')!;
    const consequence = panel.querySelector('p')!;
    consequence.textContent =
      kind === 'talk'
        ? `${target.name} will be able to send to its permitted agents. Press Enable sending again to confirm. You can disable sending later.`
        : target.thisBrowser
          ? `This ends Remote access for this browser (${target.name}). Press Remove again to confirm.`
          : `This ends Remote access for ${target.name}. Press Remove again to confirm.`;
    panel.hidden = false;
    button.setAttribute('aria-describedby', consequence.id);
    button.setAttribute('aria-expanded', 'true');
    confirmation = { button, clientId: target.clientId, signature };
    return false;
  }
  let page: ManagementPage;
  let people: MembersPage | undefined;
  let peopleView: ReturnType<typeof mountMembersPage> | undefined;
  const registryState = registry ?? remoteRegistryPage(undefined, shell);
  const otherHold = (): string =>
    people?.busy
      ? 'A People request is in progress.'
      : people?.outcome?.state === 'unknown'
        ? 'A People change is unconfirmed. Check its original outcome first.'
        : '';
  const draftNotice = 'Save or restore the unsent device name before changing pages.';
  function unsentName(): HTMLInputElement | undefined {
    for (const device of page.devices?.devices ?? []) {
      const name = rows.get(device.clientId)?.querySelector<HTMLInputElement>('input');
      if (name && name.value !== device.name) return name;
    }
    return undefined;
  }
  registryState.blockedBy(() => {
    if (!page) return '';
    if (page.busy) return 'A request is in progress. Wait for its outcome.';
    if (page.outcome?.state === 'unknown')
      return 'Another change is still unconfirmed. Check the saved value first.';
    const peopleReason = peopleView?.heldBy();
    return peopleReason || (unsentName() ? draftNotice : '');
  });

  /** Format fixed CLI hints as literal text, never interpret notice content as HTML. */
  function commandNotice(target: HTMLElement, text: string): void {
    target.replaceChildren();
    for (const part of text.split(/(tmt remote (?:pair|devices|settings))/g)) {
      if (/^tmt remote (?:pair|devices|settings)$/.test(part)) {
        const code = document.createElement('code');
        code.className = 'tmt-ui-code';
        code.textContent = part;
        target.append(code);
      } else target.append(document.createTextNode(part));
    }
  }

  function capacityCopy(refusal?: InstanceType<typeof RefusalError>): string | undefined {
    return refusal?.code === 'REMOTE_SESSION_LIMIT'
      ? "This browser has reached your machine's connection limit. Close another tab, or change the limit on your machine. Your pairing is unchanged."
      : undefined;
  }

  function openingChanged(value = page.settings?.settings): boolean {
    return !!value && (opening.value === 'on') !== value.open;
  }
  function savedMode(value: Values): string {
    if (value.sessionsPerDeviceSource === 'default') return 'default';
    return value.sessionsPerDevice === null ? 'off' : 'custom';
  }
  function limitChanged(value = page.settings?.settings): boolean {
    return (
      !!value &&
      (mode.value !== savedMode(value) ||
        (mode.value === 'custom' && custom.value !== value.sessionsPerDevice))
    );
  }
  function restoreLimit(value: Values): void {
    mode.value = savedMode(value);
    custom.value = value.sessionsPerDevice ?? '';
  }
  /** Busy is not disabled: only an unavailable control is disabled. A busy one keeps its look and
   * focus and is fenced by aria-disabled; every activation handler already refuses while busy. */
  function fence(button: HTMLButtonElement, unavailable: boolean): void {
    button.disabled = unavailable || !!otherHold();
    if (page.busy && !unavailable) button.setAttribute('aria-disabled', 'true');
    else button.removeAttribute('aria-disabled');
  }
  /** The action that carries the busy mark: the one the current write started from. */
  let markOwner: HTMLElement | undefined;
  function markSlot(button: HTMLElement): HTMLElement {
    let slot = button.querySelector<HTMLElement>(':scope > .tmt-ui-action-mark');
    if (!slot) {
      slot = createActionMark();
      button.prepend(slot);
    }
    return slot;
  }
  /** The shared delay and hold: nothing shows for the first 400 ms, then the mark stays 400 ms. */
  const busyMark = createBusyMarkGate((shown) => {
    if (markOwner) markSlot(markOwner).dataset.busy = String(shown);
  });
  function syncBusyMark(): void {
    for (const button of document.querySelectorAll<HTMLElement>('button.tmt-ui-action'))
      if (
        !button.closest(
          '#remotes, #remote-head, #remote-switcher, #remote-context, #remote-local-name, #people',
        )
      )
        markSlot(button);
    busyMark.set(page.busy);
  }
  function saveState(form: string, hint: string, changed: boolean, valid: boolean): void {
    const button =
      element<HTMLFormElement>(form).querySelector<HTMLButtonElement>('button[type=submit]')!;
    fence(button, !page.writableWhenIdle || !changed || !valid);
    element(hint).hidden = !page.writable || changed;
    const described = button.getAttribute('aria-describedby');
    if (!element(hint).hidden)
      button.setAttribute('aria-describedby', [described, hint].filter(Boolean).join(' '));
  }
  function recoverOriginal(event: Event): void {
    // A fenced (busy) action is refused here; a click must not start a second read mid-write.
    if (page.busy) return;
    void run(async () => {
      await page.recover();
      if (page.access === 'live') await refreshView();
    }, event.currentTarget as HTMLElement);
  }
  /** Mount an empty live region before a device can originate a change. Never move it. */
  function deviceFeedback(clientId: string): HTMLElement {
    const feedback = document.createElement('div');
    feedback.className = 'change-feedback';
    feedback.dataset.feedback = clientId;
    const status = document.createElement('p');
    status.dataset.outcomeSlot = '';
    status.setAttribute('role', 'status');
    status.setAttribute('aria-live', 'polite');
    status.setAttribute('aria-atomic', 'true');
    const original = document.createElement('p');
    original.dataset.original = '';
    original.hidden = true;
    const recover = document.createElement('button');
    recover.type = 'button';
    recover.className = 'tmt-ui-action';
    recover.dataset.recover = '';
    recover.hidden = true;
    const label = document.createElement('span');
    label.className = 'tmt-ui-action-label';
    label.textContent = 'Check the saved value';
    recover.append(label);
    recover.addEventListener('click', recoverOriginal);
    feedback.append(status, original, recover);
    return feedback;
  }
  function renderOutcome(message = page.notice): void {
    const origin =
      page.intent?.kind === 'setting'
        ? page.intent.input.setting
        : page.intent?.kind === 'remove-others'
          ? undefined
          : page.intent?.input.clientId;
    const target =
      origin &&
      [...document.querySelectorAll<HTMLElement>('[data-feedback]')].find(
        (slot) => slot.dataset.feedback === origin,
      );
    const active = target || document.querySelector<HTMLElement>('[data-feedback="shared"]')!;
    // Clear the former projection before publishing into another pre-existing slot.
    for (const slot of document.querySelectorAll<HTMLElement>('[data-feedback]')) {
      if (slot !== active) {
        const status = slot.querySelector<HTMLElement>('[data-outcome-slot]')!;
        if (status.textContent) commandNotice(status, '');
      }
    }
    // IDs select the single active projection for existing observers; the role/status
    // elements themselves were mounted empty and stay attached to their original forms.
    for (const slot of document.querySelectorAll<HTMLElement>('[data-feedback]')) {
      const status = slot.querySelector<HTMLElement>('[data-outcome-slot]')!;
      const original = slot.querySelector<HTMLElement>('[data-original]')!;
      const recover = slot.querySelector<HTMLButtonElement>('[data-recover]')!;
      const selected = slot === active;
      status.id = selected ? 'outcome' : '';
      original.id = selected ? 'original' : '';
      recover.id = selected ? 'recover' : '';
      // Avoid clearing/rewriting the populated slot on unrelated renders: no repeat announcement.
      const text = selected ? message : '';
      if (status.textContent !== text) commandNotice(status, text);
      status.dataset.state = selected ? (page.outcome?.state ?? 'pending') : '';
      slot.dataset.tone = page.busy
        ? 'waiting'
        : page.outcome?.state === 'committed'
          ? 'working'
          : 'blocked';
      original.textContent =
        selected &&
        page.intent &&
        (page.outcome?.state === 'unknown' || page.outcome?.state === 'refused')
          ? `Original change ${page.intent.input.operationId}`
          : '';
      original.hidden = !original.textContent;
      recover.hidden = !selected || !page.canRecover;
      fence(recover, false);
      recover.setAttribute('aria-busy', String(page.busy));
    }
  }

  function render(): void {
    if (signal?.aborted) return;
    if (people && page.access === 'lost' && people.access !== 'lost') people.invalidateAccess(true);
    else if (
      people &&
      page.access === 'unconfirmed' &&
      ['checking', 'live'].includes(people.access)
    )
      people.invalidateAccess();
    peopleView?.render();
    registryState(
      page.access === 'live'
        ? 'Connected'
        : page.access === 'lost'
          ? 'Access ended'
          : page.access === 'checking'
            ? 'Checking'
            : 'Unconfirmed',
      undefined,
      managementRole(page.access, page.settings?.capabilities.settingsWrite) ?? null,
    );
    if (confirmation) {
      const target = page.devices?.devices.find(
        (device) => device.clientId === confirmation!.clientId,
      );
      if (!page.writable || !target || targetSignature(target) !== confirmation.signature)
        cancelConfirmation();
    }
    root.dataset.access = page.access;
    const capacity = capacityCopy(page.accessRefusal);
    const access =
      capacity ??
      {
        checking: 'Checking current access…',
        live: 'Current browser access confirmed.',
        lost: 'Current browser access refused.',
        unconfirmed: 'Current browser access unconfirmed.',
      }[page.access];
    if (element('access').textContent !== access) element('access').textContent = access;
    const announcement =
      capacity ??
      {
        checking: '',
        live: 'Browser access confirmed',
        lost: 'Access ended',
        unconfirmed: 'Access unconfirmed',
      }[page.access];
    if (announcement && element('access-announcement').textContent !== announcement)
      element('access-announcement').textContent = announcement;
    const editable = page.access === 'live' && page.settings?.capabilities.settingsWrite === true;
    element('read-only').hidden = editable || page.access !== 'live';
    const designation = element('designation-command');
    designation.hidden = editable || page.access !== 'live';
    if (!designation.hidden)
      element('designation-code').textContent = `tmt remote members designate ${page.clientId}`;
    element('access-notice').dataset.tone =
      page.access === 'live'
        ? editable
          ? 'working'
          : 'review'
        : page.access === 'checking'
          ? 'waiting'
          : 'blocked';
    const reason =
      capacity ??
      (otherHold() ||
        (!editable
          ? page.access === 'live'
            ? ''
            : 'Current browser access could not be confirmed.'
          : page.outcome?.state === 'unknown'
            ? 'Another change is still unconfirmed. Check the saved value first.'
            : page.outcome?.state === 'refused' &&
                page.outcome.reason === 'REMOTE_MANAGEMENT_CAPACITY'
              ? 'Browser change limit reached. Use the local CLI; do not retry or reset storage.'
              : ''));
    element('controls-reason').textContent = reason;
    element('controls-reason').hidden = !reason;
    for (const button of document.querySelectorAll<HTMLButtonElement>('button')) {
      if (
        button.closest(
          '#remotes, #remote-head, #remote-switcher, #remote-context, #remote-local-name, #remote-locked, #owner-invitation, #people',
        )
      )
        continue;
      if (reason) button.setAttribute('aria-describedby', 'controls-reason');
      else button.removeAttribute('aria-describedby');
      button.setAttribute('aria-busy', String(page.busy));
    }

    const openingForm = element<HTMLFormElement>('opening-form');
    if (editable) openingForm.removeAttribute('aria-describedby');
    else openingForm.setAttribute('aria-describedby', 'read-only');
    element('limit-form').setAttribute(
      'aria-describedby',
      editable ? 'limit-help' : 'limit-help read-only',
    );
    let renamed: { clientId: string; name: string } | undefined;
    if (page.settings) {
      const value = page.settings.settings;
      element('opening-value').textContent = `${value.open ? 'On' : 'Off'} · ${value.source}`;
      element('limit-value').textContent =
        `${value.sessionsPerDevice ?? 'Off (unlimited)'} · ${value.sessionsPerDeviceSource}`;
      const warning = element('warning');
      warning.textContent = value.warning ?? '';
      warning.hidden = value.warning === null;
      if (previous?.value !== value) {
        // On the first read after a save, compare that field with the committed value.
        // A user can already have changed it back to the earlier value while waiting.
        const { outcome } = page;
        if (
          outcome !== previous?.outcome &&
          outcome?.state === 'committed' &&
          page.intent?.kind === 'rename'
        )
          renamed = page.intent.input;
        const saved = outcome !== previous?.outcome ? page.committedSetting : undefined;
        const openingBase = saved?.field === 'open' ? saved.value : previous?.value;
        const limitBase = saved?.field === 'sessions-per-device' ? saved.value : previous?.value;
        if (!openingBase || !openingChanged(openingBase)) opening.value = value.open ? 'on' : 'off';
        if (!limitBase || !limitChanged(limitBase)) restoreLimit(value);
        previous = { value, outcome };
      }
    }
    custom.required = mode.value === 'custom';
    element('limit-custom-field').hidden = !custom.required;
    if (custom.required) {
      // The required field handles an empty draft. Explain malformed or oversized input in place.
      const error = custom.value ? sessionLimitError(custom.value) : '';
      custom.setCustomValidity(error);
      custom.setAttribute('aria-invalid', String(!!error));
      format.className = error ? browserUiClasses.fieldError : browserUiClasses.fieldDescription;
      const message = error || limitHint;
      if (format.textContent !== message) format.textContent = message;
    }
    for (const field of [opening, mode, custom])
      field.disabled = !editable || (field === custom && mode.value !== 'custom');
    for (const button of document.querySelectorAll<HTMLButtonElement>(
      'form button:not(.tmt-ui-menu-trigger):not([role="option"])',
    ))
      fence(button, !page.writableWhenIdle);
    if (page.settings) {
      choices ??= [
        settingsChoice(opening, element('opening-options'), signal),
        settingsChoice(mode, element('limit-mode-options'), signal),
      ];
      for (const update of choices) update();
    }
    element('opening-discard').hidden = !page.writableWhenIdle || !openingChanged();
    element('limit-discard').hidden = !page.writableWhenIdle || !limitChanged();
    saveState('opening-form', 'opening-unchanged', openingChanged(), opening.checkValidity());
    saveState(
      'limit-form',
      'limit-unchanged',
      limitChanged(),
      mode.value !== 'custom' || custom.checkValidity(),
    );
    removeOthers.hidden =
      page.removalPreview?.count === 0 ||
      (page.onFirstPage &&
        page.devices?.nextCursor === null &&
        page.devices.devices.every((device) => device.clientId === page.clientId));
    fence(removeOthers, !page.writableWhenIdle || page.removalPreview?.count === 0);
    const preview = page.removalPreview;
    const panel = element('remove-others-confirmation');
    panel.hidden = !preview || preview.count === 0 || !page.writable;
    removeOthers.setAttribute('aria-expanded', String(!panel.hidden));
    if (!panel.hidden && preview) {
      element('remove-others-consequence').textContent =
        `This ends Remote access for ${preview.count} other ${preview.count === 1 ? 'device' : 'devices'}. This browser stays connected. Press Remove the others again to confirm.`;
      removeOthers.setAttribute('aria-describedby', 'remove-others-consequence');
    }
    fence(refresh, false);
    more.hidden = !page.devices?.nextCursor;
    fence(more, false);
    first.hidden = page.onFirstPage;
    fence(first, false);
    if (page.devices) {
      const current = new Set(page.devices.devices.map((device) => device.clientId));
      for (const [id, row] of rows)
        if (!current.has(id)) {
          row.remove();
          rows.delete(id);
        }
      for (const device of page.devices.devices) {
        let row = rows.get(device.clientId);
        if (!row) {
          row = document.createElement('div');
          row.className = 'device tmt-ui-list-row';
          const summary = document.createElement('p');
          summary.className = 'device-summary';
          const form = document.createElement('form');
          const label = document.createElement('label');
          const name = document.createElement('input');
          name.id = `name-${device.clientId}`;
          name.className = 'tmt-ui-field-control';
          label.id = `${name.id}-label`;
          label.className = 'tmt-ui-field-label';
          name.setAttribute('aria-labelledby', label.id);
          name.defaultValue = device.name;
          name.required = true;
          name.maxLength = 64;
          label.htmlFor = name.id;
          label.textContent = 'Device name';
          const save = document.createElement('button');
          save.type = 'submit';
          save.className = 'tmt-ui-action';
          const saveLabel = document.createElement('span');
          saveLabel.className = 'tmt-ui-action-label';
          saveLabel.textContent = 'Rename';
          save.append(saveLabel);
          const restore = document.createElement('button');
          restore.type = 'button';
          restore.className = 'tmt-ui-action';
          restore.dataset.restoreName = '';
          const restoreLabel = document.createElement('span');
          restoreLabel.className = 'tmt-ui-action-label';
          restoreLabel.textContent = 'Restore name';
          restore.append(restoreLabel);
          name.addEventListener('input', () => {
            restore.hidden = !page.writableWhenIdle || name.value === name.defaultValue;
            if (restore.hidden) renderOutcome();
          });
          restore.addEventListener('click', () => {
            if (!page.writable || otherHold() || name.disabled) return;
            name.value = name.defaultValue;
            restore.hidden = true;
            renderOutcome();
            name.focus({ preventScroll: true });
          });
          const revoke = document.createElement('button');
          revoke.type = 'button';
          revoke.dataset.action = 'revoke';
          revoke.className = 'tmt-ui-action';
          revoke.dataset.variant = 'destructive';
          const revokeLabel = document.createElement('span');
          revokeLabel.className = 'tmt-ui-action-label';
          revokeLabel.textContent = 'Remove';
          revoke.append(revokeLabel);
          revoke.addEventListener('click', (event) => {
            if (event.detail > 1 || !page.writable) return;
            // Confirmation is local presentation, never server authority.
            const target = page.devices?.devices.find((item) => item.clientId === device.clientId);
            if (!target || target.revoked) return;
            if (!confirmDevice(revoke, target, 'revoke')) return;
            void change(
              {
                kind: 'revoke',
                input: { operationId: crypto.randomUUID(), clientId: device.clientId },
              },
              revoke,
            );
          });
          form.addEventListener('submit', (event) => {
            event.preventDefault();
            if (!page.writable) return;
            void change(
              {
                kind: 'rename',
                input: {
                  operationId: crypto.randomUUID(),
                  clientId: device.clientId,
                  name: name.value,
                },
              },
              save,
            );
          });
          const field = document.createElement('div');
          field.className = 'tmt-ui-field';
          field.append(label, name);
          const talk = document.createElement('button');
          talk.type = 'button';
          talk.className = 'tmt-ui-action';
          talk.dataset.action = 'talk';
          const talkLabel = document.createElement('span');
          talkLabel.className = 'tmt-ui-action-label';
          talk.append(talkLabel);
          talk.addEventListener('click', (event) => {
            if (event.detail > 1 || !page.writable) return;
            const target = page.devices?.devices.find((item) => item.clientId === device.clientId);
            if (!target || target.revoked) return;
            if (!target.talkEnabled && !confirmDevice(talk, target, 'talk')) return;
            void change(
              {
                kind: 'talk',
                input: {
                  operationId: crypto.randomUUID(),
                  clientId: target.clientId,
                  enabled: !target.talkEnabled,
                },
              },
              talk,
            );
          });
          form.append(field, save, restore, talk, revoke);
          const panel = document.createElement('div');
          panel.className = browserUiClasses.notice;
          panel.dataset.confirmation = '';
          panel.id = `confirm-${device.clientId}`;
          panel.hidden = true;
          const consequence = document.createElement('p');
          consequence.id = `${panel.id}-consequence`;
          consequence.className = browserUiClasses.noticeBody;
          consequence.setAttribute('role', 'status');
          const cancel = document.createElement('button');
          cancel.type = 'button';
          cancel.className = 'tmt-ui-action';
          const cancelLabel = document.createElement('span');
          cancelLabel.className = 'tmt-ui-action-label';
          cancelLabel.textContent = 'Cancel';
          cancel.append(cancelLabel);
          cancel.addEventListener('click', () => cancelConfirmation(true));
          const actions = document.createElement('div');
          actions.className = browserUiClasses.noticeActions;
          actions.append(cancel);
          panel.append(consequence, actions);
          for (const button of [talk, revoke]) {
            button.setAttribute('aria-controls', panel.id);
            button.setAttribute('aria-expanded', 'false');
            button.addEventListener('keydown', (event) => {
              if ((event.repeat || event.isComposing) && ['Enter', ' '].includes(event.key))
                event.preventDefault();
            });
          }
          row.addEventListener('keydown', (event) => {
            if (event.key === 'Escape' && confirmation?.clientId === device.clientId) {
              event.preventDefault();
              cancelConfirmation(true);
            }
          });
          const disabledReason = document.createElement('p');
          disabledReason.id = `device-reason-${device.clientId}`;
          disabledReason.className = 'tmt-ui-field-description';
          row.append(summary, form, panel, deviceFeedback(device.clientId), disabledReason);
          rows.set(device.clientId, row);
          devices.append(row);
        }
        row.querySelector('.device-summary')!.textContent =
          `${device.name}${device.thisBrowser ? ' · This device' : ''} · ${device.kind} · ${device.revoked ? 'Revoked' : `Paired · Sending ${device.talkEnabled ? 'on' : 'off'}`} · ${device.liveSessionCount} live ${device.liveSessionCount === 1 ? 'session' : 'sessions'} · Last used ${device.lastUsedAtMs === null ? 'Not recorded' : new Date(device.lastUsedAtMs).toLocaleString()}`;
        row.querySelector('[data-action="talk"] .tmt-ui-action-label')!.textContent =
          device.talkEnabled ? 'Disable sending' : 'Enable sending';
        const form = row.querySelector('form')!;
        form.setAttribute('aria-label', `Device ${device.name}`);
        const name = row.querySelector<HTMLInputElement>('input')!;
        syncDeviceName(
          name,
          device.name,
          renamed?.clientId === device.clientId ? renamed.name : undefined,
        );
        const restore = form.querySelector<HTMLButtonElement>('[data-restore-name]')!;
        restore.hidden = !page.writableWhenIdle || device.revoked || name.value === device.name;
        restore.setAttribute('aria-label', `Restore name for ${device.name}`);
        name.removeAttribute('aria-labelledby');
        name.setAttribute('aria-label', `Device name for ${device.name}`);
        // The target name comes from the admitted summary, never its unsent draft.
        row
          .querySelector('button[type=submit]')!
          .setAttribute(
            'aria-label',
            device.thisBrowser ? `Rename this device (${device.name})` : `Rename ${device.name}`,
          );
        row
          .querySelector('[data-action="talk"]')!
          .setAttribute(
            'aria-label',
            `${device.talkEnabled ? 'Disable' : 'Enable'} sending for ${device.name}`,
          );
        row
          .querySelector('button[data-action="revoke"]')!
          .setAttribute('aria-label', `Remove ${device.name}`);
        name.disabled = !editable || device.revoked;
        if (editable) name.removeAttribute('aria-describedby');
        else name.setAttribute('aria-describedby', 'read-only');
        const disabledReason = element(`device-reason-${device.clientId}`);
        disabledReason.textContent =
          page.outcome?.state === 'unknown' &&
          page.intent?.kind !== 'setting' &&
          page.intent?.kind !== 'remove-others' &&
          page.intent?.input.clientId === device.clientId
            ? ''
            : device.revoked
              ? 'This device is revoked.'
              : reason;
        disabledReason.hidden = !disabledReason.textContent;
        for (const button of row.querySelectorAll<HTMLButtonElement>('form button')) {
          fence(button, !page.writableWhenIdle || device.revoked);
          if (disabledReason.textContent)
            button.setAttribute('aria-describedby', disabledReason.id);
          else if (confirmation?.button === button)
            button.setAttribute('aria-describedby', `confirm-${device.clientId}-consequence`);
          else button.removeAttribute('aria-describedby');
          button.setAttribute('aria-busy', String(page.busy));
        }
      }
    }
    const currentView = shell ? remoteItem(location.pathname)?.id : undefined;
    const ownName = document.getElementById('current-browser-name');
    for (const device of page.devices?.devices ?? []) {
      const row = rows.get(device.clientId);
      if (!row) continue;
      const destination =
        currentView === 'settings' && device.thisBrowser && ownName ? ownName : devices;
      if (row.parentElement !== destination) destination.append(row);
      row.hidden = currentView === 'settings' && !device.thisBrowser;
      for (const action of row.querySelectorAll<HTMLElement>('[data-action]'))
        action.hidden = currentView === 'settings';
    }
    const ownMissing = document.getElementById('current-browser-name-missing');
    if (ownMissing)
      ownMissing.hidden = !!page.devices?.devices.some((device) => device.thisBrowser);
    renderOutcome();
    syncBusyMark();
  }
  async function run(action: () => Promise<void>, owner: HTMLElement = refresh): Promise<void> {
    if (signal?.aborted || otherHold()) return;
    cancelConfirmation();
    // A mark already showing stays on its action until it hides.
    if (!busyMark.shown()) markOwner = owner;
    const pending = action();
    render();
    try {
      await pending;
    } catch (error) {
      page.notice = error instanceof Error ? error.message : 'Action unavailable.';
    }
    render();
  }
  /** Paint management first; only the optional section changes when its read completes. */
  async function refreshView(cursor?: string | null): Promise<void> {
    await page.refresh(cursor);
    render();
  }
  async function change(intent: PageIntent, owner: HTMLElement): Promise<void> {
    if (otherHold()) return;
    await run(() => page.submit(intent), owner);
    if (page.outcome?.state === 'committed' && !page.outcome.sessionEnded)
      await run(() => refreshView(), owner);
  }
  function submitButton(form: HTMLFormElement): HTMLButtonElement {
    return form.querySelector<HTMLButtonElement>('button[type=submit]')!;
  }
  // Discard restores the latest read, including an unset limit. It never sends a change.
  element('opening-discard').addEventListener('click', () => {
    if (!page.writable || !page.settings || otherHold()) return;
    opening.value = page.settings.settings.open ? 'on' : 'off';
    render();
    opening.focus();
  });
  element('limit-discard').addEventListener('click', () => {
    if (!page.writable || !page.settings || otherHold()) return;
    restoreLimit(page.settings.settings);
    render();
    mode.focus();
  });
  element<HTMLFormElement>('opening-form').addEventListener('submit', (event) => {
    event.preventDefault();
    if (!page.writable) return;
    if (!openingChanged()) {
      render();
      return;
    }
    void change(
      {
        kind: 'setting',
        input: { operationId: crypto.randomUUID(), setting: 'open', value: opening.value === 'on' },
      },
      submitButton(element<HTMLFormElement>('opening-form')),
    );
  });
  element<HTMLFormElement>('limit-form').addEventListener('submit', (event) => {
    event.preventDefault();
    if (!page.writable) return;
    // Keep the no-op/provenance guard before generating an ID or contacting the door.
    if (mode.value === 'default' || !limitChanged()) {
      render();
      return;
    }
    if (mode.value === 'custom' && !custom.checkValidity()) return;
    const value = mode.value === 'off' ? null : custom.value;
    void change(
      {
        kind: 'setting',
        input: { operationId: crypto.randomUUID(), setting: 'sessions-per-device', value },
      },
      submitButton(element<HTMLFormElement>('limit-form')),
    );
  });
  for (const field of [opening, mode, custom]) {
    field.addEventListener('input', render);
    field.addEventListener('change', render);
  }
  refresh.addEventListener('click', () => {
    if (page.busy) return;
    const ownedFocus = document.activeElement === refresh;
    let moved = false;
    const trackFocus = (event: Event) => {
      if (event.target !== refresh && event.target !== document.body) moved = true;
    };
    const trackPointer = (event: Event) => {
      if (!refresh.contains(event.target as Node)) moved = true;
    };
    document.addEventListener('focusin', trackFocus, { signal });
    document.addEventListener('pointerdown', trackPointer, { signal });
    void run(() => refreshView()).finally(() => {
      document.removeEventListener('focusin', trackFocus);
      document.removeEventListener('pointerdown', trackPointer);
      if (
        ownedFocus &&
        !moved &&
        refresh.isConnected &&
        !refresh.disabled &&
        (document.activeElement === document.body || document.activeElement === refresh)
      )
        refresh.focus({ preventScroll: true });
    });
  });
  // Navigation never discards an unsent name. Keep only this bounded page's forms,
  // rather than accumulating drafts or cursor history across the whole inventory.
  function deviceDraftBlocks(): boolean {
    const name = unsentName();
    if (!name) return false;
    renderOutcome(draftNotice);
    name.focus();
    return true;
  }
  function navigate(cursor: string | null, owner: HTMLElement): void {
    if (page.busy || deviceDraftBlocks()) return;
    void run(() => refreshView(cursor), owner);
  }
  element('copy-designation').addEventListener('click', () => {
    if (page.access !== 'live') return;
    void navigator.clipboard.writeText(`tmt remote members designate ${page.clientId}`).then(
      () => {
        element('designation-copy-feedback').textContent = 'Copied.';
      },
      () => {
        element('designation-copy-feedback').textContent =
          'Copy failed. Select the command and copy it manually.';
      },
    );
  });
  element('remove-others').addEventListener('click', (event) => {
    if ((event as MouseEvent).detail > 1 || !page.writable) return;
    if (deviceDraftBlocks()) return;
    if (page.removalPreview && page.removalPreview.count > 0) {
      const fingerprint = page.removalPreview.fingerprint;
      page.removalPreview = undefined;
      void change(
        {
          kind: 'remove-others',
          input: { operationId: crypto.randomUUID(), fingerprint },
        },
        removeOthers,
      );
    } else {
      cancelConfirmation();
      void run(() => page.previewRemoval(), removeOthers);
    }
  });
  element('cancel-remove-others').addEventListener('click', () => {
    page.removalPreview = undefined;
    render();
    element('remove-others').focus();
  });
  element('remove-others').addEventListener('keydown', (event) => {
    const key = event as KeyboardEvent;
    if ((key.repeat || key.isComposing) && ['Enter', ' '].includes(key.key)) event.preventDefault();
    if (key.key === 'Escape') {
      page.removalPreview = undefined;
      render();
    }
  });
  more.addEventListener('click', () => navigate(page.devices?.nextCursor ?? null, more));
  first.addEventListener('click', () => navigate(null, first));
  for (const button of document.querySelectorAll<HTMLButtonElement>('[data-recover]'))
    button.addEventListener('click', recoverOriginal);

  if (shell)
    window.addEventListener(
      'popstate',
      () => {
        if (!page) return;
        render();
        if (
          remoteItem(location.pathname)?.id === 'members' &&
          page.access === 'live' &&
          peopleView &&
          !people?.roster &&
          !people?.busy
        )
          void peopleView.refresh();
      },
      { signal },
    );
  async function initialize(session: Session): Promise<void> {
    if (page) return;
    shell?.observedSession?.(session);
    const reopen = async (): Promise<Session> => {
      signal?.throwIfAborted();
      const next = await reopenSession(session, { retry: 'bounded' });
      signal?.throwIfAborted();
      if (management(next).clientId !== page.clientId)
        throw new Error('The paired browser changed.');
      session = next;
      shell?.observedSession?.(session);
      return session;
    };
    page = new ManagementPage(management(session), async () => management(await reopen()));
    const peopleRoot = shell && document.getElementById('people-content');
    if (shell && peopleRoot) {
      people = new MembersPage(
        members(session),
        async () => members(await reopen()),
        (error) =>
          error instanceof RefusalError &&
          ['REMOTE_GRANT_CHANGED', 'REMOTE_SESSION_ENDED', 'REMOTE_SESSION_EVICTED'].includes(
            error.code,
          ),
        accessRefused,
      );
      peopleView = mountMembersPage(
        peopleRoot,
        people,
        shell.signal,
        () => page.access !== 'live' || page.busy || page.outcome?.state === 'unknown',
        () => {
          if (page) render();
        },
      );
    }
    await run(() => refreshView());
    if (!signal?.aborted && page.access === 'live') {
      if (remoteItem(location.pathname)?.id === 'members') await peopleView?.refresh();
    }
  }
  function unavailable(error: unknown, report = true): void {
    if (signal?.aborted) return;
    const capacity = capacityCopy(error instanceof RefusalError ? error : undefined);
    const ended =
      error instanceof RefusalError &&
      [
        'REMOTE_DEVICE_REVOKED',
        'REMOTE_GRANT_EXPIRED',
        'REMOTE_SESSION_ENDED',
        'REMOTE_SESSION_EVICTED',
      ].includes(error.code);
    commandNotice(
      element('access'),
      capacity ??
        (ended
          ? 'Current browser access refused. Use the local CLI.'
          : "Remote may have stopped, or its reply couldn't be verified. Your pairing is unchanged."),
    );
    element('access-announcement').textContent =
      capacity ?? (ended ? 'Access ended' : 'Access unconfirmed');
    const verifiedEnded =
      error instanceof RefusalError &&
      ['REMOTE_DEVICE_REVOKED', 'REMOTE_GRANT_EXPIRED'].includes(error.code);
    if (report) registryState(verifiedEnded ? 'Access ended' : 'Unconfirmed');
    refresh.disabled = true;
    root.dataset.access = 'unconfirmed';
    element('access-notice').dataset.tone = 'blocked';
    element('controls-reason').textContent =
      capacity ?? 'Current access is unavailable. Use the local CLI.';
  }
  try {
    if (shell && !initial) unavailable(undefined, false);
    else await initialize(initial ?? (await reopenSession()));
  } catch (error) {
    unavailable(error);
  }
  return (session: Session): void => {
    if (signal?.aborted) return;
    // Never retarget retained drafts or original outcomes to another paired client.
    if (page && management(session).clientId !== page.clientId) {
      registryState('Unconfirmed', undefined, null);
      return;
    }
    // A landing recheck must not trigger a second management admission. Its retained port
    // recovers through the existing identity-checked path when management is read again.
    if (!page) void initialize(session).catch(unavailable);
    else if (page.access === 'live') render();
  };
}
