/** Deterministic management presentation; no credentials, storage or network effects. */
import 'virtual:tokens.css';
import '@tmt/browser-ui/static.css';
import '../src/style.css';
import { createRoot } from 'react-dom/client';
import { ShareDialog } from '../src/share-dialog.js';
import { GuestRefused, type GuestPort, type GuestView } from '../src/guest-port.js';
import type { ManagementPort, ManagementView } from '../src/management.js';

const params = new URLSearchParams(location.search);
const shareCopy = params.has('share-copy');
// With `unconfirmed`, the first verification fails and a second one succeeds.
const unconfirmed = params.has('unconfirmed');
// A deliberately different artifact role proves results do not use the role picker.
const artifactRole = params.get('artifact-role');
let verifications = 0;
const pageId = '11111111-1111-4111-8111-111111111111';
const view: ManagementView = {
  page: {
    pageId,
    sharing: 'link',
    history: params.get('history') === 'current' ? 'current' : 'shared',
    archived: false,
    epoch: '1',
    retentionDays: 30,
    deleted: false,
    lastUpdateAtMs: null,
  },
  root: 'A'.repeat(43),
  revision: '1',
  ownerMember: 'owner',
  members: shareCopy ? [{ id: 'reviewer', role: 'viewer', pages: [pageId] }] : [],
  links: shareCopy
    ? [{ id: '22222222-2222-4222-8222-222222222222', role: 'viewer', pages: [pageId] }]
    : [],
};
let cleaned = false;
const storage = params.has('storage')
  ? {
      read: async () => {
        if (cleaned && params.has('storage-refresh-fail')) throw new Error('fixture read failed');
        return {
          pageId,
          title: 'Review notes',
          contentBytes: 118000,
          historyBytes: cleaned ? 300000 : 4200000,
          commentsBytes: 84000,
          attachmentsBytes: params.has('storage-known') ? 6100000 : null,
          unusedAttachmentBytes: params.has('storage-unused') ? 1200000 : null,
          unusedAttachmentsRemoveAtMs: params.has('storage-unused')
            ? Date.UTC(2026, 10, 30, 12)
            : null,
          totalBytes: null,
          freeable: { history: cleaned || params.has('storage-skipped') ? 0 : 3900000, files: 0 },
          lastCleanedAutomaticallyAtMs: params.has('storage-time') ? Date.now() - 7200000 : null,
          skipped: params.has('storage-skipped') ? 'no-tail' : null,
        };
      },
      reclaim: async () => {
        if (params.has('storage-error'))
          return {
            version: 1 as const,
            page: pageId,
            dryRun: false,
            freeable: { history: 3900000, files: 0 },
            freed: { history: params.has('storage-unknown') ? null : 250000, files: 0 },
            kept: ['comments', 'threads', 'archive'],
            skipped: null,
            error: { code: 'COLAB_UNAVAILABLE', message: 'Cleanup failed' },
          };
        cleaned = true;
        return {
          version: 1 as const,
          page: pageId,
          dryRun: false,
          freeable: { history: 3900000, files: 0 },
          freed: { history: 3900000, files: 0 },
          kept: ['comments', 'threads', 'archive'],
          skipped: null,
        };
      },
    }
  : undefined;
const port: ManagementPort = {
  storage,
  read: async () => view,
  prepare: async (_, selection) => {
    const link =
      selection.operation === 'link.add'
        ? selection.value
        : selection.operation === 'link.remove'
          ? selection.value.replacement
          : null;
    return {
      body: 'fixture-only',
      id: 'operation',
      page: pageId,
      context: view.page,
      operation: selection.operation,
      expiresAt: Date.now() + 60000,
      expectedRevision: '1',
      // New and replacement links carry the captured role and a one-time secret.
      artifact: link
        ? {
            linkId: '22222222-2222-4222-8222-222222222222',
            seed: 'A'.repeat(43),
            space: 'a'.repeat(32),
            root: 'A'.repeat(43),
            role:
              artifactRole === 'viewer' || artifactRole === 'commenter' || artifactRole === 'editor'
                ? artifactRole
                : link.role,
          }
        : undefined,
    };
  },
  send: async () => ({
    operationId: 'operation',
    membershipHead: { revision: '2', statementHash: 'A'.repeat(43) },
  }),
  verify: async () => {
    if (unconfirmed && verifications++ === 0) throw new Error('The signed log is not readable yet');
    return view;
  },
  manageProject: async () => {},
  setPinned: async () => {},
  newPage: async () => {
    throw new Error('not in this fixture');
  },
  setDefaultTemplate: async () => 'starter',
  readTemplates: async () => ({ default: 'starter', templates: [] }),
  setProjects: async () => {},
};
/** The person the page is shared with (#8764), by the state the serve would answer. */
const guest = params.get('guest');
const person = (state: 'invited' | 'joined', name = 'Sam') => ({
  id: '33333333-3333-4333-8333-333333333333',
  name,
  state,
  ...(state === 'invited' && { expiresAt: Date.now() + 86_400_000 }),
});
let guests: GuestView = {
  person: guest === 'invited' || guest === 'joined' ? person(guest) : null,
  cleaning: guest === 'cleaning',
  ...(guest === 'other-page' || guest === 'blocks-only' ? { unavailable: guest } : {}),
};
const guestCalls: string[] = [];
Object.assign(window, {
  guestCalls,
  guestJoins: () => (guests = { ...guests, person: person('joined', guests.person?.name) }),
});
const guestPort: GuestPort = {
  read: async () => {
    if (guest === 'unread') throw new Error('fixture read failed');
    return guests;
  },
  invite: async (_page, name) => {
    guestCalls.push(`invite ${name}`);
    if (guest === 'refused') throw new GuestRefused();
    guests = { person: person('invited', name), cleaning: false };
    // The invite was made, and its answer was lost on the way.
    if (guest === 'lost') throw new Error('fixture answer lost');
    return { view: guests, url: `https://hub.example/r/fixture/join#${'k'.repeat(43)}` };
  },
  remove: async () => {
    guestCalls.push('remove');
    guests = { person: null, cleaning: guests.person?.state === 'joined' };
    return guests;
  },
};
const root = createRoot(document.getElementById('root')!);
root.render(
  <ShareDialog
    port={guest === null ? port : { ...port, guests: guestPort }}
    pageId={pageId}
    title="Review notes"
    close={() => {}}
    committed={() => {}}
  />,
);

import { BrowserCommand } from '@tmt/browser-ui/react';
import { useState } from 'react';
export const longCommand = `tmt result "<café>"\n# ${'x'.repeat(256)}`;
function LongCommand() {
  const [feedback, setFeedback] = useState('');
  return (
    <BrowserCommand
      text={longCommand}
      feedback={feedback}
      action={
        <button
          type="button"
          className="tmt-ui-command-copy"
          onClick={async () => {
            await navigator.clipboard.writeText(longCommand);
            setFeedback('Copied.');
          }}
        >
          Copy
        </button>
      }
    />
  );
}
export function mountLong() {
  for (const dialog of document.querySelectorAll('dialog[open]'))
    (dialog as HTMLDialogElement).close();
  document.getElementById('root')!.hidden = true;
  const host = document.createElement('div');
  document.body.append(host);
  createRoot(host).render(<LongCommand />);
}
