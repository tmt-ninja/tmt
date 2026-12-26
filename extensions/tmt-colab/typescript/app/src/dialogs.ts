/** The parts of the app a person opens with a click, in one chunk that first paint leaves out.
 * `late-dialogs.tsx` draws them and gives `mounted.ts` what asks the serve for the share dialog and for
 * archived topics; nothing else imports
 * this module. */
export { ManagePage } from './manage-page.js';
export { NewPageDialog } from './new-page-dialog.js';
export { ManageProjectsDialog, NewProjectDialog } from './project-dialogs.js';
export { ShortcutDialog } from './shortcut-dialogs.js';
export { QuestionsDialog, TeamWorkDialog } from './metadata-dialogs.js';
export { ColabSettings } from './colab-settings.js';
export { shareClient } from './share-port.js';
export { PageOperationDialog } from './page-operation-dialog.js';
export {
  StructuredConversionDialog,
  StructuredRevertDialog,
} from './structured-conversion-dialog.js';
export { ArchivedTopicsList } from './archived-topics-list.js';
export { readArchivedTopics, topicArchive } from './topic-archive.js';
export { TopicArchiving } from './topic-archive-dialog.js';
