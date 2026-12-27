import { expect, it, vi } from 'vite-plus/test';
import type { AttachmentService, StoredAttachment } from '../src/attachment-service.js';
import type { BlockOp } from '../src/block-model.js';
import { LiveDocumentFiles } from '../src/document-files.js';
import type { OwnRecord } from '../src/fold-protocol.js';

const stored = (id: string) =>
  ({ original: { descriptor: { attachmentId: id } } }) as unknown as StoredAttachment;
const proof = [{ root: 'intents', key: 'k', value: {} }] as unknown as OwnRecord[];

function fixture(failPublish = false) {
  const order: string[] = [];
  const service = {
    publication: vi.fn(async () => {
      order.push('publication');
      return proof;
    }),
  } as unknown as AttachmentService;
  const edit = vi.fn(async () => {
    order.push('edit');
  });
  const files = new LiveDocumentFiles({
    service,
    epoch: () => '1',
    source: () => 'source',
    publish: async () => {
      order.push('publish');
      if (failPublish) throw new Error('refused');
    },
    edit,
  });
  return { files, order, edit, service };
}

it('proves the files first, then writes their descriptors against the same source', async () => {
  const { files, order, edit, service } = fixture();
  await files.add([stored('a'), stored('b')]);
  expect(order).toEqual(['publication', 'publish', 'edit']);
  expect(service.publication).toHaveBeenCalledWith([stored('a'), stored('b')], 'source');
  expect(edit).toHaveBeenCalledWith('source', 'source', {
    set: [{ attachmentId: 'a' }, { attachmentId: 'b' }],
  });
});

it('never writes the page when the proof is not published', async () => {
  const { files, edit } = fixture(true);
  await expect(files.add([stored('a')])).rejects.toThrow('refused');
  expect(edit).not.toHaveBeenCalled();
});

it('removes by identifier with a typed change and does nothing for an empty list', async () => {
  const { files, edit } = fixture();
  await files.remove([]);
  await files.add([]);
  expect(edit).not.toHaveBeenCalled();
  await files.remove(['a']);
  expect(edit).toHaveBeenCalledWith('source', 'source', { remove: ['a'] });
  expect(files.target()).toEqual({ kind: 'document', source: 'source' });
});

it('changes the list of files with the blocks as far as the page still needs it (#9447)', async () => {
  const [a, b, c] = ['a', 'b', 'c'].map(
    (digit) => `${digit.repeat(8)}-1111-4111-8111-${digit.repeat(12)}`,
  ) as [string, string, string];
  const reference = (id: string) => `colab-attachment:${id}`;
  const card = (id: string) => ({ type: 'image', props: { files: [{ href: reference(id) }] } });
  const page = {
    attachments: [{ attachmentId: a }, { attachmentId: b }],
    blocks: {
      card: card(a),
      other: card(b),
      again: { type: 'mockup', props: { markup: `<img src="${reference(b)}">` } },
      old: { ...card(a), deleted: 1 },
    },
  };
  const blocks = vi.fn(async () => ({ droppedHunks: [], seq: 7 }));
  const files = new LiveDocumentFiles({
    service: {} as AttachmentService,
    epoch: () => '1',
    source: () => 'source',
    publish: vi.fn(async () => {}),
    edit: vi.fn(async () => {}),
    blocks,
    page: () => page as never,
  });
  const listed = (id: string) => stored(id).original.descriptor;
  const gone = (id: string) => ({ op: 'delete', id }) as BlockOp;

  // A file already on the list is not listed again, and one that nothing shows any more goes.
  await files.changeWithBlocks([gone('card')], { set: [listed(b), listed(c)], remove: [a] });
  expect(blocks).toHaveBeenLastCalledWith([gone('card')], { set: [listed(c)], remove: [a] });

  // Another block shows the file, so only the block goes.
  await files.changeWithBlocks([gone('other')], { remove: [b] });
  expect(blocks).toHaveBeenLastCalledWith([gone('other')], undefined);

  // Nothing is left to do: no batch is sent.
  blocks.mockClear();
  await files.changeWithBlocks([], { remove: [c] });
  expect(blocks).not.toHaveBeenCalled();
});
