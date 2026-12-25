import { useEffect, useState } from 'react';
import type { ActivityObservation } from './agent-activity.js';
import { ACTIVITY_READ_INTERVAL_MS } from './ask-attempt.js';
import type { CreatorTarget } from './creator-default.js';
import type { AskBinding } from './ask-panel.js';
import type { AgentDestination } from './live-ask.js';

/** The owner's state and the name its agent row gives it. */
export interface OwnerActivity {
  /** Remote's activity state of the owner's row; only `working` holds anything back. */
  state: 'working' | 'idle' | 'unknown' | 'ended';
  name?: string;
}

/** The last read of an owner's state, and when. */
export interface OwnerRead {
  owner: string;
  state: OwnerActivity | undefined;
  at: number;
}

type OwnerRow = Pick<AgentDestination, 'machine' | 'agent' | 'activity'> & { name?: string };

/** The owner's one row, or nothing when no row, or more than one, names it. */
function ownerRow(rows: readonly OwnerRow[], owner: CreatorTarget): OwnerRow | undefined {
  const matches = rows.filter(
    (row) => row.agent === owner.agentId && (!owner.machineId || row.machine === owner.machineId),
  );
  return matches.length === 1 ? matches[0] : undefined;
}

function ownerState(row: OwnerRow | undefined): OwnerActivity | undefined {
  const state = row?.activity?.state;
  return state ? { state, ...(row!.name ? { name: row!.name } : {}) } : undefined;
}

/**
 * The page creator's agent-wide activity (#7157): Remote's agent row `activity.state`, read through
 * the page's Ask binding. The rail's Ask observation already reads it while a request of this page
 * is open; between requests one bounded read runs while the page is visible, at the observation's
 * own floor (`ACTIVITY_READ_INTERVAL_MS`), and again when the page shows after that floor. The
 * value only restricts: `working` holds back an action that would ask the agent again, while
 * unknown, ended, missing or unread telemetry reads as not busy. It never admits or sends anything.
 * `reading` until the first answer for this owner, whatever it says.
 */
export function useOwnerActivity(
  binding: Pick<AskBinding, 'observeDestinations'> | undefined,
  owner: CreatorTarget | undefined,
  observation: ActivityObservation | undefined,
  kept?: { owner?: OwnerRead },
): { activity?: OwnerActivity; reading: boolean } {
  const agentId = owner?.agentId;
  const machineId = owner?.machineId;
  const ownerKey = agentId === undefined ? undefined : `${machineId ?? ''}/${agentId}`;
  // The last read lasts across a new binding (a reconnect), so the gate never opens for a round
  // trip while the agent works; a read of another owner is never this owner's.
  // A page that comes back has the one it was left with, until it has read again.
  const [last, setLast] = useState<OwnerRead>();
  const read = [last, kept?.owner].find((one) => one?.owner === ownerKey);
  useEffect(() => {
    if (!binding?.observeDestinations || agentId === undefined || ownerKey === undefined) return;
    let stopped = false;
    let readAt = -Infinity;
    const target = { agentId, machineId };
    const setRead = (read: OwnerRead) => {
      if (kept) kept.owner = read;
      setLast(read);
    };
    const readNow = () => {
      if (stopped || document.hidden) return;
      readAt = performance.now();
      void binding.observeDestinations!('presentation').then(
        (result) => {
          if (stopped) return;
          setRead({
            owner: ownerKey,
            state:
              result.kind === 'ready'
                ? ownerState(
                    ownerRow(
                      result.destinations.map((row) => ({ ...row, name: row.agentName })),
                      target,
                    ),
                  )
                : undefined,
            at: performance.now(),
          });
        },
        () => {
          if (!stopped) setRead({ owner: ownerKey, state: undefined, at: performance.now() });
        },
      );
    };
    readNow();
    const timer = window.setInterval(readNow, ACTIVITY_READ_INTERVAL_MS);
    const shown = () => {
      if (!document.hidden && performance.now() - readAt >= ACTIVITY_READ_INTERVAL_MS) readNow();
    };
    document.addEventListener('visibilitychange', shown);
    return () => {
      stopped = true;
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', shown);
    };
  }, [binding, agentId, machineId, ownerKey, kept]);
  // The Ask observation's own read of the same rows, when it is the newer one. It lists the
  // request's agents only, so one without the owner's row says nothing about the owner.
  const row =
    owner && observation?.active && observation.agents
      ? ownerRow(
          observation.agents.map((agent) => ({
            machine: agent.machine,
            agent: agent.agent,
            name: agent.name,
            activity: { state: agent.state, sinceMs: null },
          })),
          owner,
        )
      : undefined;
  const observed = row && { state: ownerState(row), at: observation!.receivedAt };
  const latest = observed && (!read || observed.at > read.at) ? observed : read;
  return {
    activity: latest?.state,
    reading: !latest && !!binding?.observeDestinations && ownerKey !== undefined,
  };
}
