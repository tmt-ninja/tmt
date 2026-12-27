import { BrowserAction } from '@tmt/browser-ui/react';
import { useEffect } from 'react';
import { usePageStoreStopped, useServeOlder, useStaleBuild } from './app-build.js';
import { text } from './strings.js';
import './update-notice.css';

/**
 * Non-blocking: it explains a stale tab and offers Reload, or a serve older than the installed
 * release and names the commands that restart it (a Reload cannot help), or a page store that
 * stopped by itself (#8101). It never reloads or restarts anything.
 */
export function UpdateNotice() {
  const tabStale = useStaleBuild();
  const serve = useServeOlder();
  const stopped = usePageStoreStopped();
  const shown = tabStale || !!serve || stopped;
  const words = serve?.installed
    ? { ...text.serveOlder, lead: text.serveOlder.lead(serve.installed, serve.running) }
    : stopped && !tabStale
      ? text.pageStoreStopped
      : null;
  const row = words ? 'serve' : '';
  // The stylesheet reserves the row's height so content moves down instead of being covered.
  useEffect(() => {
    if (!shown) return;
    document.documentElement.setAttribute('data-colab-update', row);
    return () => document.documentElement.removeAttribute('data-colab-update');
  }, [shown, row]);
  // Inside the TMT web shell, Colab's notices row places it under the header (shell-notices.tsx).
  if (!shown) return null;
  if (words)
    return (
      <div className="update-notice" role="status" data-update-notice data-serve-older>
        <span>
          {words.lead} {words.restart} <code className="tmt-ui-code">{words.command}</code>
          {'next' in words ? (
            <>
              {words.between} <code className="tmt-ui-code">{words.next}</code>.
            </>
          ) : (
            ` ${words.tail}`
          )}
        </span>
      </div>
    );
  return (
    <div className="update-notice" role="status" data-update-notice>
      <span>{text.updated}</span>
      <BrowserAction
        type="button"
        variant="text"
        label={text.reload}
        onActivate={() => location.reload()}
      />
    </div>
  );
}
