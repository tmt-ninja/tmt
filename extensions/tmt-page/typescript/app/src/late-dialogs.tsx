import { useEffect, useState, type ComponentProps, type ComponentType } from 'react';
import { BrowserAction, BrowserDialog } from '@tmt/browser-ui/react';
import { text } from './strings.js';
import { whenIdle } from './when-idle.js';

// Only their code is late. Their styles stay in first paint, imported where these modules used to be
// (`home.tsx`, `router.tsx`, `page-projects.tsx`, `templates-page.tsx`): a stylesheet that arrives later
// goes after every other one and wins ties it used to lose.
type Dialogs = typeof import('./dialogs.js');

let loaded: Dialogs | undefined;
let loading: Promise<Dialogs> | undefined;

/** Loads the dialogs' chunk once. After a failure the next caller asks again, but Chromium keeps a failed
 * import until the page reloads, so the person is told to reload. */
export function loadDialogs(): Promise<Dialogs> {
  return (loading ??= import('./dialogs.js').then(
    (dialogs) => (loaded = dialogs),
    (error: unknown) => {
      loading = undefined;
      throw error;
    },
  ));
}

/** Loads the dialogs once the app is idle, so the first click finds them. A person who cannot
 * manage the space does not load them. */
export function useIdleDialogs(wanted: boolean): void {
  useEffect(() => {
    if (!wanted || loaded) return;
    // A failure here is silent: the click that needs the dialog says so.
    return whenIdle(loadDialogs);
  }, [wanted]);
}

/** How long a load may take before the person is told of it. */
const TELL_AFTER_MS = 200;

/** What a click shows while its dialog loads, or when it cannot: after an upgrade an open tab asks
 * for a file that is gone. It never reloads by itself, so what is being written stays. */
function Waiting({ close, ready }: { close(): void; ready(): void }) {
  const [state, setState] = useState<'quiet' | 'loading' | 'failed'>('quiet');
  useEffect(() => {
    let live = true;
    const timer = setTimeout(() => setState('loading'), TELL_AFTER_MS);
    loadDialogs().then(
      () => live && ready(),
      () => {
        clearTimeout(timer);
        if (live) setState('failed');
      },
    );
    return () => {
      live = false;
      clearTimeout(timer);
    };
    // One load per opening; `ready` only draws this again.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  if (state === 'quiet') return null;
  const failed = state === 'failed';
  return (
    <BrowserDialog
      open
      title={failed ? text.lateDialog.failedTitle : text.lateDialog.loadingTitle}
      onDismiss={close}
      actions={
        failed && (
          <BrowserAction
            type="button"
            variant="primary"
            label={text.reload}
            onActivate={() => location.reload()}
          />
        )
      }
    >
      <p role="status">{failed ? text.lateDialog.failed : text.lateDialog.loading}</p>
    </BrowserDialog>
  );
}

/** A dialog drawn from the late chunk. `opened` says whether these props show it and `close` how
 * they put it away; until it is first opened it draws nothing. */
function late<Props extends object>(
  pick: (dialogs: Dialogs) => ComponentType<Props>,
  opened: (props: Props) => boolean,
  close: (props: Props) => void,
) {
  return function LateDialog(props: Props) {
    const [, draw] = useState(false);
    if (loaded) {
      const Dialog = pick(loaded);
      return <Dialog {...props} />;
    }
    return opened(props) ? (
      <Waiting close={() => close(props)} ready={() => draw((value) => !value)} />
    ) : null;
  };
}

export const ManagePage = late(
  (dialogs) => dialogs.ManagePage,
  (props) => props.open,
  (props) => props.close(),
);
export const AddSubpageDialog = late(
  (dialogs) => dialogs.AddSubpageDialog,
  () => true,
  (props) => props.onClose(),
);
export const TemplateDialogs = late(
  (dialogs) => dialogs.TemplateDialogs,
  (props) => props.kind !== null,
  (props) => props.onDismiss(),
);
export const ExportPanel = late(
  (dialogs) => dialogs.ExportPanel,
  (props) => !!props.opened,
  (props) => props.changeOpen?.(false),
);
export const NewPageDialog = late(
  (dialogs) => dialogs.NewPageDialog,
  (props) => props.open,
  (props) => props.onClose(),
);
export const NewProjectDialog = late(
  (dialogs) => dialogs.NewProjectDialog,
  (props) => props.open,
  (props) => props.onClose(),
);
export const ManageProjectsDialog = late(
  (dialogs) => dialogs.ManageProjectsDialog,
  (props) => props.open,
  (props) => props.onClose(),
);
export const QuestionsDialog = late(
  (dialogs) => dialogs.QuestionsDialog,
  () => true,
  (props) => props.onDismiss(),
);
export const TeamWorkDialog = late(
  (dialogs) => dialogs.TeamWorkDialog,
  () => true,
  (props) => props.onDismiss(),
);
export const ShortcutDialog = late(
  (dialogs) => dialogs.ShortcutDialog,
  () => true,
  (props) => props.onClose(),
);
export const PageOperationDialog = late(
  (dialogs) => dialogs.PageOperationDialog,
  (props) => props.operation !== undefined,
  (props) => props.onCancel(),
);
export const StructuredConversionDialog = late(
  (dialogs) => dialogs.StructuredConversionDialog,
  () => true,
  (props) => props.onCancel(),
);
export const StructuredRevertDialog = late(
  (dialogs) => dialogs.StructuredRevertDialog,
  () => true,
  (props) => props.onCancel(),
);
export const TopicArchiving = late(
  (dialogs) => dialogs.TopicArchiving,
  () => true,
  (props) => props.onClose(),
);
export const TopicAgentDialog = late(
  (dialogs) => dialogs.TopicAgentDialog,
  () => true,
  (props) => props.onClose(),
);

/** The list of archived topics. What reads it is in the same chunk, so there is a list only after
 * that has loaded; without it, the read has failed. */
export function ArchivedTopicsList(props: ComponentProps<Dialogs['ArchivedTopicsList']>) {
  return loaded ? (
    <loaded.ArchivedTopicsList {...props} />
  ) : (
    <p role="alert">{text.lateDialog.failed}</p>
  );
}

/** The comments of an archived topic, in the place of the comments panel's threads. */
export function TopicRecordPanel(props: ComponentProps<Dialogs['TopicRecordPanel']>) {
  const [state, setState] = useState(loaded ? 'ready' : 'loading');
  useEffect(() => {
    if (state !== 'loading') return;
    let live = true;
    loadDialogs().then(
      () => live && setState('ready'),
      () => live && setState('failed'),
    );
    return () => {
      live = false;
    };
  }, [state]);
  if (loaded) return <loaded.TopicRecordPanel {...props} />;
  return state === 'failed' ? <p role="alert">{text.lateDialog.failed}</p> : null;
}
