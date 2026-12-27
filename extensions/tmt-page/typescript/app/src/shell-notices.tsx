import { BrowserShellNotice } from '@tmt/browser-ui/react';
import { createContext, useContext, type ReactNode } from 'react';
import './shell-notices.css';

const Update = createContext<ReactNode>(null);

/** The app root's update notice for Colab's shells. The root owns it, so the app build it compares
 * (app-build.ts) stays in the root's chunk, which carries the build stamp (verify-module-build). */
export const ShellUpdateNotice = Update.Provider;

/**
 * Each Colab shell draws the app's update notice in the shell's notices row, where a page's own
 * notices (a refused pin) follow it; outside a shell it draws in place.
 */
export function ShellNotices({ children }: { children: ReactNode }) {
  const update = useContext(Update);
  return (
    <>
      {update !== null && <BrowserShellNotice>{update}</BrowserShellNotice>}
      {children}
    </>
  );
}
