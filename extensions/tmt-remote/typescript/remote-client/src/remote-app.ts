import type { Session } from './device.js';
import { members, type MemberSummary } from './members.js';
/** One mounted Remote model and persistent tab panels; paths are declared in remote-routes. */
import { remoteRegistryPage, type RemoteRegistryPage } from './remote-registry-page.js';
import { REMOTE_ITEMS, remoteItem, type RemoteItem } from './remote-routes.js';
import type { RemoteRegistryView } from './remote-registry.js';
import type { RemoteShell } from './remote-shell.js';
import { createPageSubheader } from '@tmt/browser-ui/list-table';

export interface RemotePages {
  landing(
    lifetime: AbortSignal,
    registry: RemoteRegistryPage,
    connected: (session: Session) => void,
  ): Promise<void>;
  settings(
    shell: RemoteShell,
    registry: RemoteRegistryPage,
    initial?: Session,
  ): Promise<(session: Session) => void>;
}
export async function remoteApp(
  shell: RemoteShell,
  main: HTMLElement,
  bar: HTMLElement,
  settingsStyles: () => Promise<void>,
  pages: () => Promise<RemotePages>,
): Promise<void> {
  if (shell.signal.aborted) return;
  const styled = settingsStyles();
  const models = [...main.querySelectorAll<HTMLElement>(':scope > [data-page]')];
  const registry = remoteRegistryPage(undefined, shell);
  const listActions = main.querySelector<HTMLElement>('.remote-head-actions');
  const started = new Map<RemoteItem['page'], Promise<void>>();
  let shown: RemoteItem | undefined;
  let observed: RemoteRegistryView | undefined;
  let memberSummary: MemberSummary | undefined;
  let admitted: Session | undefined;
  let summarySession: Session | undefined;
  let summaryGeneration = 0;
  let observeSession: ((session: Session) => void) | undefined;
  const sections = REMOTE_ITEMS.filter((item) => item.id !== 'remotes');
  const frame = document.createElement('div');
  frame.id = 'remote-context';
  frame.className = `tmt-page remote-context`;
  frame.dataset.shellContentColumn = 'padded';
  const overviewHead = document.createElement('div');
  overviewHead.id = 'remote-overview-head';
  overviewHead.className = 'remote-overview-head';
  // The overview's head is the shell's pill row (#7113): the shell sets where it starts.
  overviewHead.setAttribute('data-shell-head-row', '');
  const overviewTitle = document.createElement('h2');
  overviewTitle.id = 'remote-overview-title';
  overviewTitle.className = 'tmt-ui-page-title';
  overviewTitle.textContent = 'Remote';
  const overviewSubtitle = document.createElement('p');
  overviewSubtitle.id = 'remote-overview-subtitle';
  overviewSubtitle.className = 'tmt-ui-page-subtitle';
  overviewHead.append(overviewTitle, overviewSubtitle);
  const contextIdentity = document.createElement('p');
  contextIdentity.id = 'remote-section-identity';
  contextIdentity.className = 'tmt-ui-page-subtitle';
  const needsYou = document.createElement('p');
  needsYou.id = 'remote-needs-you';
  needsYou.hidden = true;
  let reportedNeeds: number | undefined;
  const designation = document.createElement('p');
  designation.id = 'remote-designation';
  const panels = new Map<string, HTMLElement>();
  const globalPanel = document.createElement('div');
  const subheaders = new Map<RemoteItem['id'], HTMLElement>();
  for (const item of REMOTE_ITEMS) {
    if (!['members', 'my-devices', 'settings'].includes(item.id)) continue;
    const subheader = createPageSubheader({
      title: item.title,
      ...(item.id === 'members' ? { subtitle: 'Sending is off until an admin enables it.' } : {}),
    });
    // A section's title is its head row, the shell's pill row (#7305); who this machine is and
    // what this browser may do follow it, as on every other page.
    subheader.setAttribute('data-shell-head-row', '');
    subheaders.set(item.id, subheader);
  }
  for (const item of sections) {
    const panel = document.createElement('section');
    panel.id = `remote-panel-${item.id}`;
    panel.className = 'remote-tab-content';
    panel.setAttribute('aria-label', item.title);
    panel.hidden = true;
    panels.set(item.id, panel);
  }
  frame.append(overviewHead, ...subheaders.values(), contextIdentity, designation, needsYou);
  main.prepend(frame, globalPanel, ...panels.values());
  shell.signal.addEventListener(
    'abort',
    () => {
      delete main.dataset.remoteView;
      delete main.dataset.remoteStyled;
    },
    { once: true },
  );

  function layout(): void {
    if (!shown) return;
    main.dataset.remoteView = shown.id;
    if (listActions) listActions.hidden = shown.id !== 'remotes';
    const localName = document.getElementById('remote-local-name-value');
    if (localName) localName.textContent = observed?.current.name ?? 'This machine';
    const renameLabel = document.querySelector('#remote-local-rename .tmt-ui-action-label');
    if (renameLabel)
      renameLabel.textContent = observed?.current.reference
        ? 'Rename in this browser'
        : 'Remember this Remote';
    const role = observed?.current.role;
    needsYou.hidden = shown.id !== 'overview' || reportedNeeds === undefined;
    needsYou.textContent =
      reportedNeeds === undefined
        ? ''
        : reportedNeeds === 0
          ? 'Nothing needs you.'
          : `${reportedNeeds} ${reportedNeeds === 1 ? 'item needs' : 'items need'} your attention.`;
    const global = shown.id === 'remotes';
    frame.hidden = global;
    overviewHead.hidden = shown.id !== 'overview';
    overviewSubtitle.textContent = `${observed?.current.name ?? 'This machine'} · ${observed?.current.roleLabel ?? 'Role unknown'}`;
    contextIdentity.hidden = global || shown.id === 'overview';
    contextIdentity.textContent = overviewSubtitle.textContent;
    shell.setTitle('', [], shown.title);
    designation.textContent =
      role === 'owner'
        ? 'This browser manages this Remote.'
        : role === 'user'
          ? 'Read-only in this browser. Ask the admin to make changes.'
          : 'Access is not confirmed. Check again before making changes.';
    for (const [id, section] of panels) section.hidden = id !== shown.id;
    globalPanel.hidden = !global;
    const panel = global ? globalPanel : panels.get(shown.id)!;
    const peopleSubtitle = subheaders.get('members')?.querySelector('p');
    if (peopleSubtitle) {
      const total = memberSummary?.memberCount;
      peopleSubtitle.textContent = `${total == null ? '' : `${total} ${total === 1 ? 'person' : 'people'} · `}Sending is off until an admin enables it.`;
    }
    for (const [id, value] of subheaders) value.hidden = id !== shown.id;
    // Move the same retained models, never clone/restart their forms or original outcomes.
    for (const model of models) {
      if (model.parentElement !== panel) panel.append(model);
      model.hidden = model.dataset.page !== shown.page;
    }
    for (const part of main.querySelectorAll<HTMLElement>('[data-view]'))
      part.hidden = !part.dataset.view!.split(' ').includes(shown.id);
  }
  // The shown route's head row draws now, before the settings sheet has loaded: without it the
  // landing's notice would start in the pill's row with nothing clearing the pill (#7343).
  shown = remoteItem(location.pathname);
  layout();
  await styled;
  if (shell.signal.aborted) return;
  // The settings views draw once their sheet has loaded or failed (pages.css).
  main.dataset.remoteStyled = '';
  const localRename = document.getElementById('remote-local-rename');
  localRename?.addEventListener('click', () => registry.renameCurrent(localRename), {
    signal: shell.signal,
  });
  shell.described((answer) => {
    if (shell.signal.aborted) return;
    reportedNeeds = answer?.modules.find(
      (module) => module.extension === 'remote' && !('module' in module),
    )?.needsYou;
    layout();
  });
  function observeSummary(): void {
    const session = admitted;
    if (
      !session ||
      observed?.current.role !== 'owner' ||
      observed.current.connection.text !== 'Connected'
    ) {
      if (summarySession) {
        summarySession = undefined;
        summaryGeneration++;
      }
      return;
    }
    if (summarySession === session) return;
    summarySession = session;
    const generation = ++summaryGeneration;
    void members(session)
      .summary()
      .then((summary) => {
        if (admitted === session && summaryGeneration === generation && !shell.signal.aborted)
          registry.setSummary(summary);
      })
      .catch(() => {
        if (admitted === session && summaryGeneration === generation)
          registry.setSummary(undefined);
      });
  }
  const unsubscribe = registry.watch((view) => {
    observed = view;
    observeSummary();
    layout();
  });
  shell.signal.addEventListener('abort', unsubscribe, { once: true });
  const stopSummary = registry.watchSummary((value) => {
    memberSummary = value;
    layout();
  });
  shell.signal.addEventListener('abort', stopSummary, { once: true });
  function start(page: RemoteItem['page']): Promise<void> {
    let run = started.get(page);
    if (!run) {
      run = (async () => {
        const code = await pages();
        if (shell.signal.aborted) return;
        if (page === 'landing')
          await code.landing(shell.signal, registry, (session) => {
            admitted = session;
            summarySession = undefined;
            summaryGeneration++;
            registry.setSummary(undefined);
            observeSummary();
            shell.observedSession?.(session);
            if (observeSession) observeSession(session);
            else void start('settings');
          });
        else observeSession = await code.settings(shell, registry, admitted);
      })();
      started.set(page, run);
    }
    return run;
  }
  async function show(): Promise<void> {
    const item = remoteItem(location.pathname);
    if (!item) return;
    const changed = shown !== item;
    const first = !shown;
    shown = item;
    document.documentElement.dataset.tmtPage = item.page;
    layout();
    if (changed && !first) window.scrollTo({ top: 0 });
    // The same bounded management observation supplies role on every current-door tab.
    await start('landing');
    if (!shell.signal.aborted) await start('settings');
  }
  window.addEventListener('popstate', () => void show().catch(() => {}), { signal: shell.signal });
  await show();
}
