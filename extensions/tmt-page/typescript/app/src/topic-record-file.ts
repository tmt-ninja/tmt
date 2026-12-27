import type { attachment } from '@tmt/colab-client';
import type { BlockEntry } from './blocks.js';
import { showsFile } from './blocks-attachments.js';

/** The file with the comments that an archived topic had, on the topic's own page; the same rule as the
 * serve's `TopicRecordOf`. A file that a block shows is somebody's own, whatever its name. */
export function topicRecordFile({
  attachments = [],
  blocks = {},
}: {
  attachments?: readonly attachment.AttachmentDescriptor[];
  blocks?: Readonly<Record<string, BlockEntry>>;
}): attachment.AttachmentDescriptor | undefined {
  return attachments.find(
    ({ filename, attachmentId }) =>
      filename === 'conversations.json' &&
      !Object.values(blocks).some((block) => !block.deleted && showsFile(block, attachmentId)),
  );
}
