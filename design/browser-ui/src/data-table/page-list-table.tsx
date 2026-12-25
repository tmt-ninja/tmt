import type { ReactNode } from 'react';
import { Eye, FileText, Lock, Pin, Users } from 'lucide-react';
import { PageListProjectChip, PageListStageChip } from './page-list.js';
import { DataTable, type DataTableColumn, type DataTableProps } from './data-table.js';

// Build expensive cells only when the table draws them. Inspecting a row (for example
// React's development prop comparison) must not construct offscreen elements.
type PageListCell = ReactNode | (() => ReactNode);

function renderCell(cell: PageListCell) {
  return typeof cell === 'function' ? cell() : cell;
}

/** Presentation data only. The host owns page state, links, selection and actions. */
export interface PageListRow {
  id: string;
  name: string;
  title: PageListCell;
  projects: readonly string[];
  projectPicker?: PageListCell;
  onProjectFilter?: (name: string) => void;
  activeProjects?: readonly string[];
  stage?: { id: string; label: string };
  /** The Progress cell, such as the page's to-do bar; without it the cell shows a dash. */
  progress?: PageListCell;
  /** A second line under the title, such as work fields, that never moves the other cells. */
  details?: PageListCell;
  /** How many of the page's questions wait on the reader; none shows a dash. */
  waiting?: number;
  subpages?: { done: number; total: number };
  updated: string;
  updatedDateTime?: string;
  updatedTitle?: string;
  author: string;
  access: string;
  private?: boolean;
  readOnly?: boolean;
  pinned?: boolean;
  unread?: boolean;
  needsYou?: boolean;
}

/** A cell with nothing to report: a dash people see, and a word a screen reader says. */
function NoValue({ label }: { label: string }) {
  return (
    <span className="tmt-page-list-none">
      <span aria-hidden="true">—</span>
      <span className="tmt-data-table-hidden">{label}</span>
    </span>
  );
}

// The title takes every width the other columns' content leaves (#6665): each of them is `fit`.
// Page, Project, Progress, Needs you and Updated are compared down the list; Stage, Author and
// Access are looked up for one page, so they are facts in its row menu (#7113).
const columns: DataTableColumn<PageListRow>[] = [
  {
    id: 'title',
    header: 'Page',
    role: 'primary',
    min: 140,
    // The work number and about 24 characters of the title before another column grows (#6646).
    ideal: 320,
    sortable: true,
    text: (page) => page.name,
    cell: (page) => renderCell(page.title),
    lead: (page) => (page.pinned ? <Pin aria-label="Pinned" /> : <FileText aria-hidden="true" />),
    sub: (page) => renderCell(page.details),
  },
  {
    id: 'project',
    header: 'Project',
    role: 'chips',
    min: 96,
    max: 200,
    fit: true,
    maxChips: 1,
    phone: 'meta',
    cell: (page) => renderCell(page.projectPicker),
    chips: (page) =>
      page.projects.map((name) => ({
        key: name,
        label: name,
        node: page.onProjectFilter ? (
          <button
            type="button"
            className="tmt-page-list-project-filter"
            aria-pressed={page.activeProjects?.includes(name) ?? false}
            onClick={(event) => {
              if (event.nativeEvent.isTrusted) page.onProjectFilter?.(name);
            }}
          >
            <PageListProjectChip name={name} />
          </button>
        ) : (
          <PageListProjectChip name={name} />
        ),
      })),
  },
  {
    id: 'progress',
    header: 'Progress',
    role: 'text',
    min: 88,
    // A bar and its count with the kind, "12/20 sub-pages", whole at desktop widths (#7113).
    max: 184,
    fit: true,
    phone: 'meta',
    cell: (page) => renderCell(page.progress) ?? <NoValue label="No to-dos" />,
  },
  {
    id: 'waiting',
    header: 'Needs you',
    role: 'status',
    min: 64,
    max: 96,
    fit: true,
    phone: 'meta',
    cell: (page) =>
      page.waiting ? (
        <span className="tmt-page-list-waiting" aria-label={`${page.waiting} waiting on you`}>
          {page.waiting}
        </span>
      ) : (
        <NoValue label="Nothing waiting on you" />
      ),
  },
  {
    id: 'updated',
    header: 'Updated',
    role: 'time',
    min: 88,
    // Wide enough for its longest value on one line, "16 minutes ago" or "Update time unknown".
    max: 160,
    fit: true,
    phone: 'meta',
    sortable: true,
    text: (page) => page.updated,
    cell: (page) =>
      page.updatedDateTime ? (
        <time dateTime={page.updatedDateTime} title={page.updatedTitle}>
          {page.updated}
        </time>
      ) : (
        page.updated
      ),
  },
  {
    id: 'stage',
    header: 'Stage',
    role: 'status',
    menuOnly: true,
    cell: (page) =>
      page.stage ? <PageListStageChip stage={page.stage.id} label={page.stage.label} /> : '—',
  },
  {
    id: 'author',
    header: 'Author',
    role: 'person',
    menuOnly: true,
    text: (page) => page.author || '—',
  },
  {
    id: 'access',
    header: 'Access',
    role: 'access',
    menuOnly: true,
    text: (page) => page.access,
    cell: (page) => (
      <>
        {page.readOnly ? (
          <Eye aria-hidden="true" />
        ) : page.private ? (
          <Lock aria-hidden="true" />
        ) : (
          <Users aria-hidden="true" />
        )}
        <span className="tmt-data-table-text">{page.access}</span>
      </>
    ),
  },
];

const pageViewColumns: DataTableColumn<PageListRow>[] = [
  {
    ...columns[0]!,
    // The sub-pages view keeps its own widths; the ideal title width is the page list's (#6646).
    ideal: undefined,
    header: 'Page',
    sub: (page) => (
      <>
        {page.projects.map((project) => (
          <PageListProjectChip key={project} name={project} />
        ))}
      </>
    ),
  },
  {
    id: 'state',
    header: 'State',
    role: 'status',
    min: 112,
    max: 112,
    phone: 'meta',
    cell: (page) =>
      page.stage ? (
        <span className="tmt-page-view-state">
          <span aria-hidden="true" data-attention={page.needsYou || undefined}>
            {page.needsYou ? '◆' : '●'}
          </span>{' '}
          {page.stage.label}
        </span>
      ) : null,
  },
  {
    id: 'progress',
    header: 'Sub-pages',
    role: 'text',
    min: 120,
    max: 120,
    align: 'end',
    phone: 'menu',
    cell: (page) =>
      page.subpages && page.subpages.total > 0 ? (
        <span
          role="meter"
          aria-label="Sub-page progress"
          aria-valuemin={0}
          aria-valuemax={page.subpages.total}
          aria-valuenow={page.subpages.done}
        >
          {page.subpages.done} / {page.subpages.total}
        </span>
      ) : null,
  },
  {
    id: 'owner',
    header: 'Owner',
    role: 'person',
    min: 120,
    max: 120,
    phone: 'menu',
    text: (page) => page.author,
  },
  { ...columns.find((column) => column.id === 'updated')!, align: 'end', min: 96, max: 96 },
];

export function PageListTable({
  rows,
  actions,
  visibleColumns,
  pageView,
  ...props
}: Omit<
  DataTableProps<PageListRow>,
  'label' | 'rows' | 'rowKey' | 'rowLabel' | 'columns' | 'canSelect'
> & {
  rows: readonly PageListRow[];
  /** Optional column selection. The title is always present. */
  visibleColumns?: readonly string[];
  /** The structured-page view's status, sub-page and owner columns. */
  pageView?: boolean;
}) {
  const activeColumns = pageView ? pageViewColumns : columns;
  return (
    <DataTable
      label="Pages"
      rows={rows}
      rowKey={(page) => page.id}
      rowLabel={(page) => page.name}
      columns={
        visibleColumns
          ? activeColumns.filter(
              (column) => column.id === 'title' || visibleColumns.includes(column.id),
            )
          : activeColumns
      }
      selectAllLabel="Select all matching pages"
      includeActionsInMenu={false}
      canSelect={(page) => !page.readOnly}
      actions={actions ? (page) => (page.readOnly ? [] : actions(page)) : undefined}
      rowData={(page) => ({ 'page-id': page.id, unread: page.unread ? '' : undefined })}
      {...props}
      className={[!pageView && 'tmt-page-list-table', props.className].filter(Boolean).join(' ')}
    />
  );
}
