/** Real Settings view with an explicit test source and the real shared shell. */
import { mountShell, shellRail } from '@tmt/browser-ui/shell';
import { applyStoredTheme } from '@tmt/browser-ui/theme';
import { setRouteTitle, type RemoteShell } from '../src/remote-shell.js';
import { unavailableSettings } from '../src/settings-source.js';
import { tmtSettingsPage } from '../src/tmt-settings-page.js';
import {
  catalogGroups,
  sampleAccess,
  sampleRemote,
  strainedGroups,
} from './settings-general-source.js';

applyStoredTheme();
const controller = new AbortController();
const rail = shellRail(undefined, {
  origin: location.origin,
  href: `${location.origin}/settings/`,
});
const shell = mountShell(document.querySelector('.tmt-ui-shell')!, { rail });
shell.setCommonControls({ openSearch() {}, remote: { kind: 'unconfirmed', href: '/remote/' } });
const oldCore = 'This TMT cannot list its settings yet. Run `tmt upgrade` in a terminal.';
const mode = new URL(location.href).searchParams.get('state') ?? 'injected';
tmtSettingsPage(
  {
    signal: controller.signal,
    setTitle: (title, ancestors, documentTitle, chips, hiddenTitle) =>
      setRouteTitle(
        {
          ...shell,
          setTitle: (text) => {
            document.title = `${text} · TMT`;
          },
        },
        title,
        ancestors,
        documentTitle,
        chips,
        hiddenTitle,
      ),
    setMenu(menu) {
      shell.update({ rail, menu });
    },
    described: (listener) => listener(undefined),
  } as RemoteShell,
  {
    async read() {
      const settings = unavailableSettings('Not read in this harness.');
      if (mode === 'unavailable') settings.general = { rows: [], unavailable: oldCore };
      else
        settings.general = {
          rows: mode.startsWith('strained') ? strainedGroups() : catalogGroups,
          access: sampleAccess(mode),
        };
      return settings;
    },
  },
  sampleRemote(mode),
);
