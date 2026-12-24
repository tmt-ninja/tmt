import { createContext, useContext, useState, type ReactNode } from 'react';

import type { Projection } from './fold-protocol.js';

/** Metadata supplies a creator reference and display label before discovery. Only a current
 * admitted directory destination can supply routing authority. Legacy preferences pin a machine. */
export interface CreatorTarget {
  agentId: string;
  machineId?: string;
  label?: string;
}
export function creatorTarget(
  view: Pick<Projection, 'creator' | 'creationRecipient'>,
): CreatorTarget | undefined {
  return view.creator
    ? {
        agentId: view.creator.agent.id,
        label: view.creator.agent.name,
        ...(view.creator.machineId ? { machineId: view.creator.machineId } : {}),
      }
    : view.creationRecipient;
}

type Preference = { enabled: boolean; revision: number; toggle(): void };
const CreatorDefault = createContext<Preference | undefined>(undefined);
const prefix = 'tmt-colab-creator-default-v1:';

/** Convenience only: a refused storage access never grants or blocks a recipient. */
export function readCreatorDefault(scope: string): boolean {
  try {
    return localStorage.getItem(prefix + scope) !== 'off';
  } catch {
    return true;
  }
}
export function writeCreatorDefault(scope: string, enabled: boolean): void {
  try {
    localStorage.setItem(prefix + scope, enabled ? 'on' : 'off');
  } catch {
    /* The mounted page retains its preference even without device storage. */
  }
}

/** One preference for every composer on this page and viewer device.  */
export function CreatorDefaultProvider({
  scope,
  children,
}: {
  scope: string;
  children: ReactNode;
}) {
  const read = () => ({ scope, enabled: readCreatorDefault(scope), revision: 0 });
  const [held, setState] = useState(read);
  // Another page's preference: read here, so the page around the composers stays mounted (#9038).
  const state = held.scope === scope ? held : read();
  if (state !== held) setState(state);
  const preference = {
    ...state,
    toggle() {
      const enabled = !state.enabled;
      writeCreatorDefault(scope, enabled);
      setState({ scope, enabled, revision: state.revision + 1 });
    },
  };
  return <CreatorDefault value={preference}>{children}</CreatorDefault>;
}
export function useCreatorDefault(): Preference {
  const shared = useContext(CreatorDefault);
  // Standalone composers retain the same behavior without inventing a page/storage scope.
  const [local, setLocal] = useState({ enabled: true, revision: 0 });
  return (
    shared ?? {
      ...local,
      toggle: () => setLocal({ enabled: !local.enabled, revision: local.revision + 1 }),
    }
  );
}
