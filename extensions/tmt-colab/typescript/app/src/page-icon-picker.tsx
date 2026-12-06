import { useRef, useState, useSyncExternalStore } from 'react';
import { SmilePlus } from 'lucide-react';
import { BrowserEmojiPicker } from '@tmt/browser-ui/emoji-picker';
import { loadEmojiCatalogue } from '@tmt/browser-ui/emoji-picker/catalogue';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
  Sheet,
  SheetContent,
  SheetTitle,
  SheetTrigger,
  UiTheme,
} from '@tmt/browser-ui/ui';
import { validPageIcon } from './page-icon.js';
import { getTheme, subscribeTheme } from './theme.js';
import { text } from './strings.js';
import './page-icon-picker.css';

/** Suggested marks for a work page. */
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

/** Readers see the page's saved emoji. Owners keep a tile even before choosing one. */
export function PageIconTile({ icon, onChange }: { icon?: string; onChange?: PageIconChange }) {
  if (onChange) return <PageIconButton icon={icon} onChange={onChange} placement="tile" />;
  return icon ? (
    <span className="page-icon-tile" role="img" aria-label={text.pageIcon.label(icon)}>
      {icon}
    </span>
  ) : null;
}

const PHONE = '(max-width: 640px)';
function subscribePhone(listener: () => void) {
  const media = matchMedia(PHONE);
  media.addEventListener('change', listener);
  return () => media.removeEventListener('change', listener);
}
const isPhone = () => matchMedia(PHONE).matches;

export function PageIconButton({
  icon,
  onChange,
  placement,
}: {
  icon?: string;
  onChange: PageIconChange;
  placement: 'tile' | 'bar';
}) {
  const label = icon ? text.pageIcon.change : text.pageIcon.add;
  const trigger = useRef<HTMLButtonElement>(null);
  const theme = useSyncExternalStore(subscribeTheme, getTheme, () => 'light' as const);
  const [open, setOpen] = useState(false);
  const search = useRef<HTMLInputElement>(null);
  const phone = useSyncExternalStore(subscribePhone, isPhone, () => false);
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);
  const changeOpen = (next: boolean) => {
    setOpen(next);
    if (!next) setError(undefined);
  };
  const save = async (next: string | null) => {
    if (busy || (next !== null && !validPageIcon(next))) return false;
    if (next === (icon ?? null)) {
      changeOpen(false);
      return true;
    }
    setBusy(true);
    try {
      const reason = await onChange(next);
      if (reason === undefined) {
        changeOpen(false);
        return true;
      }
      setError(reason);
      return false;
    } finally {
      setBusy(false);
    }
  };
  const opener = (
    <button
      ref={trigger}
      type="button"
      className={placement === 'tile' ? 'page-icon-tile' : 'page-icon-bar'}
      data-placeholder={icon ? undefined : ''}
      aria-label={label}
      title={label}
    >
      {icon ?? <SmilePlus aria-hidden="true" />}
    </button>
  );
  const picker = (
    <BrowserEmojiPicker
      loadCatalogue={loadEmojiCatalogue}
      value={icon}
      suggested={PAGE_ICON_CHOICES}
      accepts={validPageIcon}
      busy={busy}
      error={error}
      searchRef={search}
      removeLabel={text.pageIcon.remove}
      onSelect={save}
      onRemove={() => void save(null)}
    />
  );
  const focus = { initialFocus: () => search.current, returnFocus: () => trigger.current };
  return (
    <UiTheme theme={theme}>
      {phone ? (
        <Sheet open={open} onOpenChange={changeOpen}>
          <SheetTrigger asChild>{opener}</SheetTrigger>
          <SheetContent
            side="bottom"
            className="page-icon-sheet"
            aria-describedby={undefined}
            {...focus}
          >
            <SheetTitle>{text.pageIcon.title}</SheetTitle>
            {picker}
          </SheetContent>
        </Sheet>
      ) : (
        <Popover open={open} onOpenChange={changeOpen}>
          <PopoverTrigger asChild>{opener}</PopoverTrigger>
          <PopoverContent
            className="page-icon-picker"
            align="start"
            aria-label={text.pageIcon.title}
            {...focus}
          >
            {picker}
          </PopoverContent>
        </Popover>
      )}
    </UiTheme>
  );
}
