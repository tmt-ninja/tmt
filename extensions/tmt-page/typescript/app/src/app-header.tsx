import { BrowserIconAction } from '@tmt/browser-ui/react';
import { Moon, Sun } from 'lucide-react';
import { useContext, useSyncExternalStore, type ReactNode, type Ref } from 'react';
import { ColabHeader } from './colab-header.js';
import { SharedTopBar } from './shared-top-bar.js';
import { text } from './strings.js';
import { getTheme, setThemeChoice, subscribeTheme } from './theme.js';

/** The header of a Colab route that is not a loaded page: its title in the shared bar's title slot,
 * or the module's own header outside it. */
export function AppHeader({
  title = text.pages,
  titleVisible = true,
  remote,
  headerRef,
  headingSuffix,
  workView,
  page = false,
}: {
  title?: string;
  titleVisible?: boolean;
  remote?: { deviceName?: string };
  headerRef?: Ref<HTMLElement>;
  headingSuffix?: ReactNode;
  workView?: 'home' | 'list';
  /** The title names a page (a shell page), not a Colab section. */
  page?: boolean;
}) {
  const sharedBar = useContext(SharedTopBar);
  return (
    <ColabHeader
      title={
        workView === undefined ? title : text.workHome[workView === 'home' ? 'homeTab' : 'listTab']
      }
      titleVisible={workView !== undefined ? false : titleVisible}
      page={page || workView !== undefined}
      pageRoute={page}
      headerRef={headerRef}
      remote={remote}
      headingSuffix={headingSuffix}
      actions={sharedBar ? undefined : <ThemeButton />}
    />
  );
}
function ThemeButton() {
  const dark = useSyncExternalStore(subscribeTheme, getTheme) === 'dark';
  return (
    <span className="theme">
      <BrowserIconAction
        type="button"
        variant="text"
        label={text.theme}
        icon={dark ? <Moon /> : <Sun />}
        onActivate={() => {
          setThemeChoice(getTheme() === 'dark' ? 'light' : 'dark');
        }}
      />
    </span>
  );
}
