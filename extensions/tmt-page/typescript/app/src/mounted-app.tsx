import { BrowserAction, BrowserCommand } from '@tmt/browser-ui/react';
import { useEffect, useState, useSyncExternalStore } from 'react';
import { RouterProvider } from '@tanstack/react-router';
import { AppHeader } from './app-header.js';
import { inShell } from './entry.js';
import type { DeviceKeyError } from './keyring.js';
import { startMounted, type MountedRuntime } from './mounted-runtime.js';
import { text } from './strings.js';
import { NoticeCard, RecoveryBody } from './notice-card.js';
import { SessionLimitError } from './session-limit-error.js';
import { SessionLimitBody } from './session-limit.js';
import { UpdateNotice } from './update-notice.js';
import { ShellUpdateNotice } from './shell-notices.js';

/** A standalone tab (outside the TMT web app) owns its paired Colab until this unmounts. */
export function MountedApp() {
  const [runtime, setRuntime] = useState<MountedRuntime | null>(null);
  useEffect(() => {
    const started = startMounted();
    setRuntime(started);
    return () => started.close();
  }, []);
  return runtime ? <MountedView runtime={runtime} /> : <MountedNotice state="loading" />;
}

/** The paired Colab a runtime holds: its notice while it opens or fails, then its pages. */
export function MountedView({ runtime }: { runtime: MountedRuntime }) {
  const snapshot = useSyncExternalStore(runtime.subscribe, runtime.snapshot);
  return (
    <>
      {snapshot.state === 'ready' ? (
        // The shell's routes place the update notice in Colab's notices row (shell-notices.tsx).
        <ShellUpdateNotice value={<UpdateNotice />}>
          <RouterProvider router={snapshot.router} />
        </ShellUpdateNotice>
      ) : (
        <>
          <MountedNotice
            state={snapshot.state}
            retrying={snapshot.state === 'failed' && snapshot.retrying}
            waiting={snapshot.state === 'failed' && snapshot.waiting}
            stays={snapshot.state === 'failed' && snapshot.stays}
            limit={snapshot.state === 'failed' ? snapshot.limit : undefined}
            keys={snapshot.state === 'failed' ? snapshot.keys : undefined}
            clock={snapshot.state === 'failed' ? snapshot.clock : undefined}
          />
          <UpdateNotice />
        </>
      )}
    </>
  );
}

/** Presentation shared by the mounted lifecycle and the screen layout fixture. */
export function MountedNotice({
  state,
  limit,
  keys,
  clock,
  retrying,
  waiting = false,
  stays = false,
}: {
  state: 'loading' | 'failed' | 'ready';
  /** Why a failed open was refused, when the device is at its Remote session limit. */
  limit?: SessionLimitError;
  /** This browser does not have the device's keys; a reload cannot help. */
  keys?: DeviceKeyError;
  /** How far this device's clock is ahead of the machine's, when that is why it was refused. */
  clock?: number;
  retrying?: boolean;
  /** Colab does not answer; the tab opens by itself once it does. */
  waiting?: boolean;
  /** Colab answers, and the tab failed alike each time it was tried. */
  stays?: boolean;
}) {
  const title =
    state !== 'failed'
      ? text.registering
      : limit
        ? text.sessionLimitTitle
        : clock !== undefined
          ? text.clockTitle
          : text.error;
  // Inside the TMT web app the shell's bar already names Colab while it opens, and a quick open
  // shows no card at all: the card appears only after 400 ms (#5954).
  const shell = inShell();
  const [late, setLate] = useState(!shell);
  useEffect(() => {
    if (late || state !== 'loading') return;
    const timer = setTimeout(() => setLate(true), 400);
    return () => clearTimeout(timer);
  }, [late, state]);
  if (state === 'loading' && !late) return null;
  return (
    <>
      {(state === 'failed' || !shell) && (
        <AppHeader title={state === 'failed' ? title : 'Opening space'} />
      )}
      <main>
        <NoticeCard
          view
          state={state === 'failed' ? 'blocked' : 'opening'}
          eyebrow="Paired space"
          title={title}
          actions={
            state === 'failed' && !keys ? (
              <BrowserAction
                type="button"
                variant="text"
                label={text.reload}
                onActivate={() => location.reload()}
              />
            ) : undefined
          }
        >
          {state === 'failed' &&
            (limit ? (
              <SessionLimitBody refused limit={limit.limit} settingsUrl={limit.settingsUrl} />
            ) : keys ? (
              <DeviceKeyBody error={keys} />
            ) : clock !== undefined ? (
              <p>{text.clockBody(clock)}</p>
            ) : (
              <RecoveryBody
                trying={waiting}
                fallback={
                  stays
                    ? text.mountRecoveryStays
                    : retrying
                      ? text.registrationRetry
                      : text.registrationFailed
                }
              />
            ))}
        </NoticeCard>
      </main>
    </>
  );
}

function DeviceKeyBody({ error }: { error: DeviceKeyError }) {
  if (error.reason === 'unkept') return <p>{text.deviceKeysUnkept}</p>;
  return (
    <>
      <p>{text.deviceKeysLost}</p>
      <p>{text.deviceKeysRemove}</p>
      <BrowserCommand text={`tmt remote members remove-machine ${error.deviceId}`} />
      <p>{text.deviceKeysPairAgain}</p>
      <BrowserCommand text={text.pairCommand} />
    </>
  );
}
