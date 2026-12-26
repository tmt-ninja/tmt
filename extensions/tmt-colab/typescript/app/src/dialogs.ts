/** The parts of the app a person opens with a click, in one chunk that first paint leaves out.
 * `late-dialogs.tsx` draws them and gives the share dialog's client to `mounted.ts`; nothing else imports
 * this module. */
export { ManagePage } from './manage-page.js';
export { NewPageDialog } from './new-page-dialog.js';
export { ManageProjectsDialog, NewProjectDialog } from './project-dialogs.js';
export { ShortcutDialog } from './shortcut-dialogs.js';
export { QuestionsDialog, TeamWorkDialog } from './metadata-dialogs.js';
export { ColabSettings } from './colab-settings.js';
export { ShortPageChoice } from './short-page-choice.js';
export { shareClient } from './share-port.js';
