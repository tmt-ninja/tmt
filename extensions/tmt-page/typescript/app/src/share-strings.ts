/** When a day ends, on the reader's own clock. The weekday stays true past their midnight,
 * and no line breaks inside. */
const local = new Intl.DateTimeFormat('en-US', {
  weekday: 'short',
  hour: 'numeric',
  minute: '2-digit',
});
const clock = (at: number) =>
  local.format(Math.round(at / 60_000) * 60_000).replaceAll(/\s/g, '\u00a0');
/** A share service counts its days in UTC. */
const DAY_MS = 86_400_000;
export const nextShareDay = (now = Date.now()) => now - (now % DAY_MS) + DAY_MS;

/** The words of the share dialog and of a visitor's page. Both load late, and so do their words: in
 * `strings.ts` they would be in first paint. */
export const shareText = {
  heading: 'Share with a link',
  about:
    'Makes a copy of this page that others open by link, in a browser or with an agent. They can edit its text and blocks and comment, or only read. This page is read-only until you stop sharing.',
  where: 'Workspace',
  choose: 'Choose a workspace',
  noWorkspace: 'There is no workspace to share in. Add one with: tmt page share workspace add',
  blocksOnly: 'Only a page of blocks can be shared.',
  board: 'This page is a whiteboard, and a whiteboard cannot be shared yet.',
  goes: (pictures: number, files: number, size: string, text = '') =>
    `Goes out: 1 page${pictures ? `, ${pictures} ${pictures === 1 ? 'picture' : 'pictures'}` : ''}${files ? `, ${files} ${files === 1 ? 'file' : 'files'}` : ''}, ${size}${text}. Comments, chat and history stay here.`,
  missing: (names: readonly string[]) =>
    `The page cannot be shared: ${names.join(', ')} ${names.length === 1 ? 'is' : 'are'} not on this computer. Remove the block or add the file again.`,
  ofText: (text: string, most: string) => `, ${text} of at most ${most} of text`,
  tooLargeFor: (workspace: string, text: string, most: string) =>
    `The page is ${text}, and ${workspace} takes at most ${most}. Nothing was sent. Move a part of it to another page, or share it in a workspace on this computer.`,
  start: 'Share page',
  sharing: 'Sharing…',
  sharedIn: (workspace: string) =>
    `Shared in ${workspace}. Whoever has a link can open the shared page, so give it only to people you trust.`,
  unreachable: (workspace: string) =>
    `${workspace} does not answer. More links may be open than are shown here. Links cannot be opened, made or ended until it runs again. If it is gone for good, tmt page share stop PAGE --keep-local opens this page without the shared text.`,
  closed: (workspace: string) =>
    `No link is open. The shared page is still in ${workspace}. Stop sharing to take it home, or make a new link.`,
  links: 'Links',
  kinds: {
    'browser edit': 'Link to edit',
    'browser view': 'Link to view',
    'mcp edit': 'Agent (MCP), can edit',
    'mcp view': 'Agent (MCP), can view',
    'person edit': 'Only you, signed in',
  },
  copy: 'Copy',
  copied: 'Copied',
  copiedStatus: 'The address is on the clipboard.',
  copyOne: (kind: string, name = '') => `Copy: ${kind} ${name}`.trim(),
  byHand: 'The clipboard is not available. Select and copy the address.',
  end: 'End…',
  endOne: (kind: string, name = '') => `End: ${kind} ${name}`.trim(),
  endTitle: 'End this link?',
  endBody: 'Whoever uses it loses the page at once. The other links go on.',
  endConfirm: 'End link',
  newLink: 'New link',
  agentName: 'Name of the agent',
  add: 'Make link',
  stopAsk: 'Stop sharing…',
  stopTitle: 'Stop sharing this page?',
  stopBody:
    'Every link ends. The shared text comes back into this page, with the comments as a list at its end.',
  stop: 'Stop sharing',
  stopping: 'Stopping…',
  stopped: 'Sharing has stopped. The shared text is in this page again.',
  earlierOpen:
    'An earlier link of this page may still open. When its service runs, end it with tmt page share stop PAGE.',
  undeleted:
    'The online copy is not deleted yet. Nobody can open it any more. To delete it, run tmt page share stop PAGE.',
  stoppedNew:
    'Sharing has stopped. The shared text could not go into this page, so it is in a new one.',
  openSaved: 'Open that page',
  commentsNew: 'The comments did not fit beside the text, so they are in new pages:',
  openComments: (number: number, of: number) =>
    of > 1 ? `Open comments ${number}` : 'Open comments',
  tooLarge:
    'This page is too large to share, and nothing was changed. Move a part of it to another page and share that.',
  long: 'This page has a lot to copy, so it takes a while. You can close this dialog; it goes on.',
  unfinished:
    'This takes much longer than usual. Nothing is lost. Look here again later, and stop or share again if it did not end.',
  lost: 'The service at this address does not have the page, or is another service. Nothing was changed. If the right one is gone for good, tmt page share stop PAGE --keep-local opens this page without the shared text.',
  serviceOld:
    'This page has topics, and the program on the computer that shares pages is too old to read them. Nothing was shared. Update that program, then share the page again.',
  shutDown:
    'The share service is shut down, so nothing new was shared. You can still stop sharing, which brings the shared text back.',
  replaced:
    'Nothing changed: the hosted service does not take this Mac. Another Mac took its place, or a change of the service was cut off here. In a terminal, tmt page share hosted deploy finishes such a change, or asks whether this Mac takes the service back.',
  noPerson:
    'This workspace does not know yet who may sign in. Nothing was shared. Run `tmt page share hosted access WORKSPACE` in a terminal on this computer.',
  unfinishedWorkspace:
    'This workspace was not finished, and nothing was changed. Run its tmt page share hosted deploy command again.',
  daily: (until: number) =>
    `The share service has reached its limit for today, so this was not done. Try again after ${clock(until)}. You can still stop sharing.`,
  disk: 'The disk of the computer that shares pages is full or read-only, so this was not finished. Free some space there, then try again.',
  noRoom:
    'The files of the shared page do not fit into Colab on this computer. Delete pages with files, then stop sharing again. Until then the text and the files stay in the workspace.',
  keep: 'Keep',
  again: 'Try again',
  unread: 'Whether this page is shared could not be read.',
  refused: 'That was refused, and nothing was changed.',
  endUnknown:
    'The service did not confirm that this link has ended, so it may still open. End it again when the service answers.',
  stopUnknown:
    'The service did not confirm that sharing has stopped, so links may still open. This page stays read-only. Stop sharing again when the service answers.',
  unknown: 'No clear answer came back. What is shown here is how it is now.',
};

/** One person on one shared page (#8764): the share dialog's section and the guest's own view. */
export const guestText = {
  product: 'tmt',
  heading: 'People',
  name: 'Name',
  role: 'Can edit',
  invite: 'Create invite link',
  inviting: 'Creating…',
  sees: 'They see this page and its comments. They cannot talk to your agents.',
  linkOnce:
    'Send this link to them. It works once, for 24 hours, and is shown only here and only now.',
  linkFor: (name: string) => `Invite link for ${name}`,
  invited: (when: string) => `Not opened yet. The link ends ${when}.`,
  expired: 'The link ended before it was opened.',
  joined: 'Can edit and comment',
  cancel: 'Cancel invite',
  remove: 'Remove…',
  removeTitle: (name: string) => `Remove ${name}?`,
  removeBody:
    'They lose this page at once, on every device. What they wrote stays. What they already read or copied cannot be taken back.',
  removeConfirm: 'Remove',
  keep: 'Keep',
  cleaning: 'Access has ended. The clean-up of their sign-in is still running.',
  otherPage: 'One person can be a guest at a time, and someone already is on another page.',
  blocksOnly: 'Only a page made of blocks can be shared with a person.',
  failed: 'That did not work, and nothing changed. Try again.',
  unknown: 'The answer did not arrive. Check who is listed before you try again.',
  unread: 'The people on this page could not be loaded.',
  again: 'Try again',
  opening: 'Opening shared page…',
  openingBody: 'Checking your link and loading the page.',
  tab: 'Shared page · tmt',
  viewing: 'View only',
  disk: 'Not saved: the computer that has this page is full. Your text is kept here and sent again. If this stays, tell the person who shared it.',
  frozen:
    'Not saved: this page is being taken back by the person who shared it. Copy anything you want to keep.',
  yourName: 'Your name, shown with your comments',
  commentAs: (name: string) => `Commenting as ${name}`,
  changeName: 'Change',
  reconnecting: 'Reconnecting…',
  daily: 'Daily sharing limit reached',
  dailyBody: (until: number) => `Sharing resumes on ${clock(until)}. This tab will try again then.`,
  dailyHeld: (until: number) =>
    `Daily limit reached. Keep this tab open for unsent text. Retrying on ${clock(until)}.`,
  signedOut: 'Sign in again',
  signedOutBody:
    'Your sign-in has ended. Sign in, then come back to this tab: it opens the page by itself.',
  signedOutHeld: 'Your sign-in has ended. Unsent text is kept in this tab.',
  signIn: 'Sign in again',
  home: 'Shared pages',
  homeSearch: 'Search by title',
  homeNone: 'No page is shared here now, or none answered.',
  homeNoMatch: 'No title has these words.',
  homeLocked: 'Read only: it is being taken back',
  homeBy: (name: string, when: string) => `Shared by ${name}, ${when}`,
  homeAgain: 'Load again',
  close: 'Close everything…',
  closeTitle: 'Close every page here?',
  closeBody:
    'Nobody can open a page here any more, and you cannot either. Nothing is deleted. Only the Mac that shares them opens them again.',
  closeNow: 'Close everything',
  closeKeep: 'Keep open',
  closed: 'Everything here is closed',
  closedBody:
    'No page can be opened. The pages are kept. To open them again, run tmt page share hosted open NAME on the Mac that shares them.',
  closing: (count: number) =>
    count === 1
      ? 'One page did not confirm that it is closed, and may still be open. Ask it again.'
      : `${count} pages did not confirm that they are closed, and may still be open. Ask them again.`,
  closeAgain: 'Ask again',
  closeFailed: 'It is not known whether everything is closed. Try again.',
  ended: 'This link has ended',
  endedBody:
    'Nothing more can be read or changed with it. Ask the person who shared the page for a new link.',
  noAddress: 'Open the page with its link',
  noAddressBody: 'A part of the link is missing here. Open the link that you were sent, in full.',
  unsent: 'Not sent. Copy anything you want to keep:',
  openFailed: 'The page could not be opened',
  openFailedBody: 'Check your connection, then try again.',
  openFullBody:
    'The computer that has this page is full, so it cannot be opened to edit now. Try again later. If this stays, tell the person who shared it.',
  comments: (count: number) => (count ? `Comments (${count})` : 'Comments'),
  commentSend: 'Send comment',
  fileViewOnly: 'This link is only for reading, so the file was not added.',
  fileDisk:
    'The computer that has this page has no room for the file. Try again later, or tell the person who shared it.',
};
