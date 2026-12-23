import {
  copy,
  decimal,
  frame,
  generatedId,
  requireValue,
  spaceId,
  text,
  time,
  type Bytes,
} from './bytes.js';
import { digest } from './crypto.js';
const STATEMENT_ONLY = ['member.add', 'member.remove', 'member.role'];
const OPERATIONS = [
  'link.add',
  'link.remove',
  'device.revoke',
  'bridge.add',
  'epoch.advance',
  'page.share',
  'page.history',
  'retention.set',
  'page.archive',
  'page.unarchive',
  'page.delete',
];
export function operation(value: string): void {
  requireValue(OPERATIONS.includes(value) || STATEMENT_ONLY.includes(value));
}
/** Display-only operations change owner-store state without a log statement; only management
 * requests name them (`page.pin` pins or unpins the page it names, #4356). `page.new` (#5076) is
 * the owner device's new top-level page from a template, made at the owner's own head, and
 * `template.default` (#5077) sets the serving machine's default template; neither names a revision
 * nor is ever a statement. The `guest.*` requests (#8764) name the page that is shared. */
const UNREVISIONED_OPERATIONS = [
  'page.projects',
  'project.manage',
  'page.pin',
  'page.kind',
  'page.new',
  'template.default',
  'guest.read',
  'guest.invite',
  'guest.remove',
];
/** The page a space-level request names: the frame binds one page and a project change, a new page
 * or the default template has none. Only those requests may name it. */
export const SPACE_SCOPE_PAGE = '00000000-0000-4000-8000-000000000000';
const SPACE_SCOPED_OPERATIONS = ['project.manage', 'page.new', 'template.default'];
export function managementOperation(value: string): void {
  requireValue(OPERATIONS.includes(value) || UNREVISIONED_OPERATIONS.includes(value));
}
/** A log operation names the membership head it was prepared against; the others have none, so their signed field is empty. */
function managementRevision(operationName: string, value: string): void {
  if (UNREVISIONED_OPERATIONS.includes(operationName)) requireValue(value === '');
  else decimal(value);
}
export interface Management {
  space: string;
  page: string;
  expectedRevision: string;
  operationId: string;
  operation: string;
  payload: Uint8Array;
  senderDevice: string;
  issuedAt: number;
  expiresAt: number;
}
/** Caller validates the operation's user-selected payload schema before building signed bytes. */
export async function managementInput(v: Management): Promise<Bytes> {
  spaceId(v.space);
  for (const id of [v.page, v.operationId, v.senderDevice]) generatedId(id);
  managementOperation(v.operation);
  managementRevision(v.operation, v.expectedRevision);
  requireValue(SPACE_SCOPED_OPERATIONS.includes(v.operation) === (v.page === SPACE_SCOPE_PAGE));
  time(v.issuedAt);
  time(v.expiresAt);
  requireValue(
    v.expiresAt > v.issuedAt && v.expiresAt - v.issuedAt <= 600000 && v.payload.length <= 16384,
  );
  const prefix = [v.space, v.page, v.expectedRevision, v.operationId, v.operation].map(text);
  const suffix = [v.senderDevice, v.issuedAt.toString(), v.expiresAt.toString()].map(text);
  const payload = copy(v.payload);
  return frame(
    text('tmt-colab-management-v1'),
    text('1'),
    ...prefix,
    await digest(payload),
    ...suffix,
  );
}
