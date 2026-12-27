/** The parts of the app a person opens with a click, in one chunk that first paint leaves out.
 * `late-dialogs.tsx` draws them; `mounted.ts` takes from it what asks the serve for the share dialog and
 * for archived topics, and `live.ts` what makes a page's copy. Nothing else imports this module. */
export { ManagePage } from './manage-page.js';
export { AddSubpageDialog } from './work-add-dialog.js';
export { ExportPanel } from './export-panel.js';
export { TemplateDialogs } from './template-dialogs.js';
export { NewPageDialog } from './new-page-dialog.js';
export { ManageProjectsDialog, NewProjectDialog } from './project-dialogs.js';
export { ShortcutDialog } from './shortcut-dialogs.js';
export { QuestionsDialog, TeamWorkDialog } from './metadata-dialogs.js';
export { ColabSettings } from './colab-settings.js';
export { ShortPageChoice } from './short-page-choice.js';
export { shareClient } from './share-port.js';
export { PageOperationDialog } from './page-operation-dialog.js';
export {
  StructuredConversionDialog,
  StructuredRevertDialog,
} from './structured-conversion-dialog.js';
export { ArchivedTopicsList } from './archived-topics-list.js';
export { TopicRecordPanel } from './topic-record-panel.js';
export { readArchivedTopics, topicArchive } from './topic-archive.js';
// The export panel says that it prepares a copy while these load.
export { prepareExport } from './export.js';
export { gatherAttachments } from './export-attachments.js';
export { standaloneRequest } from './export-runtime.js';
export { TopicArchiving } from './topic-archive-dialog.js';
export { TopicAgentDialog } from './topic-agent-dialog.js';
