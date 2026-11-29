import { useId, useState, useSyncExternalStore, type ReactNode } from 'react';
import { SmilePlus } from 'lucide-react';
import { BrowserAction } from '@tmt/browser-ui/react';
import { Popover, PopoverContent, PopoverTrigger, UiTheme } from '@tmt/browser-ui/ui';
import { validPageIcon } from './page-icon.js';
import { getTheme, subscribeTheme } from './theme.js';
import { text } from './strings.js';
import './page-icon-picker.css';

/** The picker's first choices: marks a work page often wants. Any other emoji can be pasted. */
export const PAGE_ICON_CHOICES = [
  '🚀',
  '✅',
  '📌',
  '📝',
  '📋',
  '🧭',
  '🎯',
  '🔥',
  '💡',
  '🛠️',
  '🐛',
  '📦',
  '🎨',
  '📊',
  '🔒',
  '🌐',
  '📱',
  '💬',
  '📅',
  '⭐',
  '🧪',
  '📚',
  '🔧',
  '⚙️',
  '🏁',
  '🚧',
  '❓',
  '🧩',
  '🌱',
  '💰',
  '🗂️',
  '🤝',
] as const;

/** Saves the page's icon, or clears it with null; resolves to the reason it was not saved. */
export type PageIconChange = (icon: string | null) => Promise<string | undefined>;

/**
 * The page's icon (#6997) before its title: a 64px tile with the emoji. On the owner's device the
 * tile opens the picker; a page without an icon offers "Add icon" there instead.
 */
export function PageIconTile({ icon, onChange }: { icon?: string; onChange?: PageIconChange }) {
  if (!onChange)
    return icon ? (
      <span className="page-icon-tile" role="img" aria-label={text.pageIcon.label(icon)}>
        {icon}
      </span>
    ) : null;
  return (
    <PageIconPicker icon={icon} onChange={onChange}>
      {icon ? (
        <button
          type="button"
          className="page-icon-tile"
          aria-label={text.pageIcon.change(icon)}
          title={text.pageIcon.changeHint}
        >
          {icon}
        </button>
      ) : (
        <button type="button" className="page-icon-add" title={text.pageIcon.add}>
          <SmilePlus aria-hidden="true" />
          <span>{text.pageIcon.add}</span>
        </button>
      )}
    </PageIconPicker>
  );
}

function PageIconPicker({
  icon,
  onChange,
  children,
}: {
  icon?: string;
  onChange: PageIconChange;
  children: ReactNode;
}) {
  const theme = useSyncExternalStore(subscribeTheme, getTheme, () => 'light' as const);
  const [open, setOpen] = useState(false);
  const [custom, setCustom] = useState('');
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);
  const errorId = useId();
  const save = async (next: string | null) => {
    if (busy) return;
    if (next !== null && !validPageIcon(next)) {
      setError(text.pageIcon.invalid);
      return;
    }
    if (next === (icon ?? null)) {
      setOpen(false);
      return;
    }
    setBusy(true);
    const reason = await onChange(next);
    setBusy(false);
    if (reason === undefined) {
      setOpen(false);
      setCustom('');
      setError(undefined);
    } else setError(reason);
  };
  return (
    <UiTheme theme={theme}>
      <Popover
        open={open}
        onOpenChange={(next) => {
          setOpen(next);
          if (!next) {
            setCustom('');
            setError(undefined);
          }
        }}
      >
        <PopoverTrigger asChild>{children}</PopoverTrigger>
        <PopoverContent className="page-icon-picker" align="start" aria-label={text.pageIcon.title}>
          <div className="page-icon-choices" role="group" aria-label={text.pageIcon.choices}>
            {PAGE_ICON_CHOICES.map((choice) => (
              <button
                key={choice}
                type="button"
                className="page-icon-choice"
                aria-pressed={choice === icon}
                disabled={busy}
                onClick={() => void save(choice)}
              >
                {choice}
              </button>
            ))}
          </div>
          <form
            className="page-icon-custom"
            onSubmit={(event) => {
              event.preventDefault();
              void save(custom.trim());
            }}
          >
            <input
              aria-label={text.pageIcon.custom}
              placeholder={text.pageIcon.custom}
              value={custom}
              readOnly={busy}
              aria-invalid={error !== undefined}
              aria-describedby={error === undefined ? undefined : errorId}
              onChange={(event) => {
                setCustom(event.target.value);
                setError(undefined);
              }}
            />
            <BrowserAction
              type="submit"
              variant="secondary"
              presentation="compact"
              label={text.pageIcon.use}
              disabled={busy || custom.trim() === ''}
              // The form's submit saves it.
              onActivate={() => undefined}
            />
          </form>
          {error !== undefined && (
            <p className="page-icon-error" id={errorId} role="alert">
              {error}
            </p>
          )}
          {icon && (
            <BrowserAction
              type="button"
              variant="text"
              presentation="compact"
              label={text.pageIcon.remove}
              disabled={busy}
              onActivate={() => void save(null)}
            />
          )}
        </PopoverContent>
      </Popover>
    </UiTheme>
  );
}
