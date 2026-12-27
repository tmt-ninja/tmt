/** The words of Work's settings. They open with a click, and their words load with them: in
 * `strings.ts` they would be in first paint. */
export const settingsText = {
  subtitle: 'Review machine settings and choose the default template.',
  machine: 'Machine settings',
  cliManaged: 'CLI managed',
  current: 'Current settings',
  loading: 'Reading Work settings…',
  readFailed: 'Could not read Work settings.',
  retry: 'Try again',
  terminalHelp: 'Run this command on the machine hosting Work.',
  readOnly: 'To change a value, run the corresponding command on the machine hosting Work.',
  commands: 'How to change these settings',
  commandHelp:
    'Add one value to a command before running it. Use 1 to 3,650 days for expiry, off to disable it, or default to restore the original period.',
  agentPages: 'Agent pages',
  agentPagesHelp: 'Create missing Work pages for saved agents automatically.',
  pageStore: 'Page store',
  pageStoreHelp:
    'Stop Colab before switching. Turning it on backs up and verifies all block pages.',
  pageStoreSince: (date: string) => `On since ${date}`,
  storeClosed: 'Closed',
  storeStopped: 'Stopped',
  storePending: 'On after restart',
  storeCannotOpen: 'Colab could not open the page store.',
  storeDiffers: (n: number) =>
    `${n} ${n === 1 ? 'page' : 'pages'} did not match or could not be read.`,
  storeWaiting: (n: number) =>
    `Text on ${n} ${n === 1 ? 'page' : 'pages'} could not be written back yet.`,
  storeCheck: 'Stopped taking new pages. Run tmt colab settings to see why.',
  storeRestart: 'Before changing the page store, run',
  restartThen: 'and after the change run',
  open: 'Open in browser',
  openHelp: 'Open a browser when you start Work or create a page from the terminal.',
  expiry: 'Page expiry',
  expiryHelp: 'Set the inactivity period used to calculate an archive date.',
  on: 'On',
  off: 'Off',
  never: 'Never',
  days: (days: number) => (days === 1 ? '1 day' : `${days} days`),
} as const;
