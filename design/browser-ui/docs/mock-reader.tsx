import { useId, useRef, useState, type ReactNode } from 'react';
import {
  ArrowUp,
  AtSign,
  Check,
  CheckCheck,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  FileText,
  GripVertical,
  ListTree,
  MessageCircle,
  MessageSquarePlus,
  MessagesSquare,
  MousePointer2,
  MoreHorizontal,
  Paperclip,
  Pin,
  Plus,
  RotateCcw,
} from 'lucide-react';
import { BrowserIconAction, BrowserTopBar, useTopBarReady } from '../src/react.js';
import {
  BrowserSidePanel,
  BrowserSideRail,
  type BrowserSidePanelRegion,
} from '../src/side-rail/index.js';
import {
  Alert,
  AlertDescription,
  Badge,
  Button,
  Card,
  CardContent,
  CardHeader,
  CardTitle,
  Command,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
  Separator,
  Surface,
  Textarea,
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '../src/ui/index.js';
import { RichInput, emptyRichInputValue, type RichInputValue } from '../src/rich-input/index.js';
import { setQuery, useQuery } from './router.js';

/*
 * The Colab reader, reconstructed (#5821, GUI lead note 9): today's reader on main (router.tsx's
 * floating actions, the floating discussion windows of panel-layout.css, annotation markers and the
 * selection composer, the question group card) plus Night's planned changes on Colab 36b98efb: the
 * #5506 sub nav, the #5820 page work band, the #5813 Chat dot and the #5817 window height. Every piece
 * is a design-system part; the ones that are not yet are listed under Missing parts.
 */

type Status = 'To do' | 'In progress' | 'Done';
interface SubPage {
  id: string;
  title: string;
  status: Status;
  progress?: string;
  children?: SubPage[];
}
const subPages: SubPage[] = [
  {
    id: 'remote-v2',
    title: 'Remote pages v2',
    status: 'In progress',
    progress: '2 of 4',
    children: [
      { id: 'invites', title: 'Invites tab', status: 'Done', progress: '1 of 1' },
      { id: 'machines', title: 'Machines list', status: 'In progress', progress: '1 of 3' },
    ],
  },
  { id: 'notes', title: 'Release notes draft', status: 'Done' },
  { id: 'host-log', title: 'Host upgrade log', status: 'To do' },
  { id: 'rollout', title: 'Rollout checklist', status: 'In progress', progress: '0 of 2' },
  { id: 'pairing', title: 'Pairing walkthrough', status: 'Done' },
];
const siblings: [string, Status][] = [
  ['Release plan', 'In progress'],
  ['Theme B review', 'In progress'],
  ['Release notes draft', 'Done'],
];

const tone: Record<Status, string> = { 'To do': 'todo', 'In progress': 'working', Done: 'done' };
function StatusChip({ status, onPick }: { status: Status; onPick?: () => void }) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          className="reader-status"
          data-tone={tone[status]}
          onClick={(event) => {
            event.stopPropagation();
            onPick?.();
          }}
        >
          {status}
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        {(['To do', 'In progress', 'Done'] as Status[]).map((option) => (
          <DropdownMenuItem key={option}>
            {option === status && <Check aria-hidden="true" />}
            {option}
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/** The #5506 sub nav in the shared top bar: parent and its progress chip, › title, sub-pages. */
function SubNav({ parent, subs }: { parent: boolean; subs: boolean }) {
  return useTopBarReady() ? (
    <BrowserTopBar
      title={
        <div className="reader-subnav">
          {parent && (
            <>
              <ListTree className="reader-subnav-icon" aria-hidden="true" />
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <button type="button" className="reader-parent">
                    <span className="reader-parent-name">Release plan</span>
                    <Badge variant="secondary">2/3</Badge>
                  </button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="start" className="reader-menu">
                  <DropdownMenuItem>← Back to Release plan</DropdownMenuItem>
                  <DropdownMenuSeparator />
                  <DropdownMenuLabel>Release plan · 3 sub-pages</DropdownMenuLabel>
                  {siblings.map(([title, status]) => (
                    <DropdownMenuItem key={title}>
                      <span className="reader-menu-title" data-current={title === 'Theme B review'}>
                        {title}
                        {title === 'Theme B review' && ' (this page)'}
                      </span>
                      <span className="reader-status" data-tone={tone[status]}>
                        {status}
                      </span>
                    </DropdownMenuItem>
                  ))}
                </DropdownMenuContent>
              </DropdownMenu>
              <span className="reader-subnav-sep" aria-hidden="true">
                ›
              </span>
            </>
          )}
          <h1 className="reader-title">Theme B review</h1>
          {subs && (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button type="button" variant="outline" size="xs" className="reader-subs">
                  <span className="reader-subs-long">5 sub-pages</span>
                  <span className="reader-subs-short">5</span>
                  <ChevronDown aria-hidden="true" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="start" className="reader-menu">
                {subPages.map((page) => (
                  <DropdownMenuItem key={page.id}>
                    <span className="reader-menu-title">{page.title}</span>
                    <span className="reader-status" data-tone={tone[page.status]}>
                      {page.status}
                    </span>
                  </DropdownMenuItem>
                ))}
              </DropdownMenuContent>
            </DropdownMenu>
          )}
          <Badge variant="outline" className="reader-project">
            spec
          </Badge>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="reader-wide"
            aria-label="Add project"
          >
            <Plus aria-hidden="true" />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="reader-wide"
            aria-label="Pin page"
          >
            <Pin aria-hidden="true" />
          </Button>
        </div>
      }
      status={<span className="reader-quiet reader-wide">Live</span>}
    />
  ) : null;
}

function TreeRows({ pages, depth }: { pages: SubPage[]; depth: number }) {
  const [open, setOpen] = useState<ReadonlySet<string>>(() => new Set(['remote-v2']));
  return (
    <>
      {pages.map((page) => (
        <div key={page.id}>
          <div
            className="reader-row"
            style={{
              paddingLeft: `calc(var(--tmt-ui-ref-space-2) + ${depth} * var(--tmt-ui-ref-space-5))`,
            }}
          >
            <GripVertical className="reader-grip" aria-hidden="true" />
            {page.children ? (
              <button
                type="button"
                className="reader-twisty"
                aria-expanded={open.has(page.id)}
                aria-label={`${open.has(page.id) ? 'Collapse' : 'Expand'} ${page.title}`}
                onClick={() =>
                  setOpen((now) => {
                    const next = new Set(now);
                    if (next.has(page.id)) next.delete(page.id);
                    else next.add(page.id);
                    return next;
                  })
                }
              >
                {open.has(page.id) ? <ChevronDown /> : <ChevronRight />}
              </button>
            ) : (
              <span className="reader-twisty" />
            )}
            <FileText className="reader-row-icon" aria-hidden="true" />
            <a className="reader-row-title" href="#page">
              {page.title}
            </a>
            <span className="reader-row-progress">{page.progress ?? '—'}</span>
            <StatusChip status={page.status} />
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon"
                  className="reader-row-more"
                  aria-label={`More for ${page.title}`}
                >
                  <MoreHorizontal aria-hidden="true" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem>Open</DropdownMenuItem>
                <DropdownMenuItem>Detach</DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
          {page.children && open.has(page.id) && (
            <TreeRows pages={page.children} depth={depth + 1} />
          )}
        </div>
      ))}
    </>
  );
}

/** The #5820 page work band, sticky under the nav: the whole bar toggles; its chip is its own menu. */
function WorkBand({ mode }: { mode: 'collapsed' | 'expanded' | 'empty' }) {
  const toggle = () => setQuery({ panel: mode === 'expanded' ? 'collapsed' : 'expanded' });
  if (mode === 'empty')
    return (
      <div className="reader-band" data-mode="empty">
        <div
          className="reader-band-bar"
          role="button"
          tabIndex={0}
          onClick={() => setQuery({ add: '1' })}
        >
          <StatusChip status="To do" />
          <span className="reader-quiet">No sub-pages yet</span>
          <Button
            type="button"
            variant="ghost"
            size="xs"
            onClick={(event) => {
              event.stopPropagation();
              setQuery({ add: '1' });
            }}
          >
            <Plus aria-hidden="true" /> Add
          </Button>
        </div>
      </div>
    );
  return (
    <div className="reader-band" data-mode={mode}>
      <div
        className="reader-band-bar"
        role="button"
        tabIndex={0}
        aria-expanded={mode === 'expanded'}
        onClick={toggle}
        onKeyDown={(event) => {
          if (event.key === 'Enter' || event.key === ' ') {
            event.preventDefault();
            toggle();
          }
        }}
      >
        <StatusChip status="In progress" />
        <span className="reader-progress" aria-hidden="true">
          <span style={{ width: '60%' }} />
        </span>
        <span className="reader-band-count">
          <span className="reader-subs-long">3 of 5 done</span>
          <span className="reader-subs-short">3/5</span>
        </span>
        <ChevronDown
          className="reader-band-chevron"
          data-open={mode === 'expanded'}
          aria-hidden="true"
        />
      </div>
      {mode === 'expanded' && (
        <div className="reader-tree">
          <TreeRows pages={subPages} depth={0} />
          <Separator />
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="reader-add"
            onClick={() => setQuery({ add: '1' })}
          >
            <Plus aria-hidden="true" /> Add
          </Button>
        </div>
      )}
    </div>
  );
}

/** The one Add dialog (#5820 Mock 5): search, a Create row, attachable pages, refused ones with why. */
function AddDialog() {
  const [query, setText] = useState('remote rollout');
  return (
    <Dialog open onOpenChange={(open) => !open && setQuery({ add: null })}>
      <DialogContent className="reader-add-dialog">
        <DialogHeader>
          <DialogTitle>Add a sub-page to “Theme B review”</DialogTitle>
          <DialogDescription>
            Search a page to attach, or create one with this name.
          </DialogDescription>
        </DialogHeader>
        <Command shouldFilter={false}>
          <CommandInput value={query} onValueChange={setText} placeholder="Search pages" />
          <CommandList>
            {query && (
              <CommandGroup>
                <CommandItem>
                  <Plus aria-hidden="true" /> Create “{query}” as a new sub-page
                </CommandItem>
              </CommandGroup>
            )}
            <CommandGroup heading="Pages">
              <CommandItem>
                Remote admin prototype <Badge variant="outline">spec</Badge>
              </CommandItem>
              <CommandItem>Remote data plan design</CommandItem>
              <CommandItem disabled>
                Remote pages v2 <span className="reader-why">Already under Release plan</span>
              </CommandItem>
              <CommandItem disabled>
                Release plan <span className="reader-why">Would loop: it is above this page</span>
              </CommandItem>
            </CommandGroup>
          </CommandList>
        </Command>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={() => setQuery({ add: null })}>
            Cancel
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** A numbered annotation marker after its range. Missing part: Marker. */
function Marker({
  n,
  selected,
  resolved,
  inert,
}: {
  n: number | string;
  selected?: boolean;
  resolved?: boolean;
  /** Inside another control (a list row, a dialog list) the marker only shows its number. */
  inert?: boolean;
}) {
  if (inert)
    return (
      <span className="reader-marker" data-resolved={resolved || undefined} aria-hidden="true">
        {n}
      </span>
    );
  return (
    <button
      type="button"
      className="reader-marker"
      data-selected={selected || undefined}
      data-resolved={resolved || undefined}
      aria-label={`Comment ${n}`}
      onClick={() => setQuery({ dock: 'comments', ann: 'selected' })}
    >
      {n}
    </button>
  );
}

function Annotated({
  children,
  n,
  on,
  selected,
  resolved,
}: {
  children: ReactNode;
  n: number;
  on: boolean;
  selected?: boolean;
  resolved?: boolean;
}) {
  if (!on) return <>{children}</>;
  return (
    <>
      <mark
        className="reader-range"
        data-selected={selected || undefined}
        data-resolved={resolved || undefined}
      >
        {children}
      </mark>
      <Marker n={n} selected={selected} resolved={resolved} />
    </>
  );
}

/** The selection and its round Annotate control (selection-control), inside the author's text. */
function Selection({ open }: { open: boolean }) {
  return (
    <span className="reader-selection-wrap">
      <span className="reader-selection">the selected tab and the primary action</span>
      {!open && (
        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              type="button"
              size="icon"
              className="reader-annotate"
              aria-label="Annotate"
              onClick={() => setQuery({ composer: '1' })}
            >
              <MessageSquarePlus aria-hidden="true" />
            </Button>
          </TooltipTrigger>
          <TooltipContent>Annotate</TooltipContent>
        </Tooltip>
      )}
    </span>
  );
}

/** The composer window under the selection (annotation-popover). */
function Composer() {
  return (
    <div className="reader-composer-anchor">
      <Surface level="overlay" className="reader-composer">
        <blockquote>the selected tab and the primary action</blockquote>
        <Textarea placeholder="Comment on this, or ask an agent…" aria-label="Comment" />
        <div className="reader-composer-foot">
          <span className="reader-quiet">Goes to</span>
          <Badge variant="outline">@sample-lead</Badge>
          <span className="reader-grow" />
          <Button
            type="button"
            variant="ghost"
            size="sm"
            onClick={() => setQuery({ composer: null })}
          >
            Cancel
          </Button>
          <Button type="button" size="sm" onClick={() => setQuery({ composer: null, ann: null })}>
            Comment
          </Button>
        </div>
      </Surface>
    </div>
  );
}

/** The question group card as the reader draws it (question-group-card.tsx). */
function Question({ answered }: { answered: boolean }) {
  const [choice, setChoice] = useState(0);
  if (answered)
    return (
      <Card className="reader-question" data-answered>
        <CardContent className="reader-qline">
          <MessagesSquare className="reader-qicon" aria-hidden="true" />
          <span className="reader-qhead">
            <span className="reader-eyebrow">Q&amp;A · sample-lead</span>
            <span className="reader-qtitle">Which radius ships with B?</span>
          </span>
          <span className="reader-qstate">
            <Check aria-hidden="true" /> Answered
          </span>
          <span className="reader-qanswer">2 / 4 (recommended)</span>
        </CardContent>
      </Card>
    );
  return (
    <Card className="reader-question">
      <CardHeader>
        <span className="reader-eyebrow">Q&amp;A · sample-lead · Needs your answer</span>
        <CardTitle>Which radius ships with B?</CardTitle>
      </CardHeader>
      <CardContent className="reader-qbody">
        <p className="reader-quiet">Single choice · Other available</p>
        <div className="reader-choices" role="radiogroup" aria-label="Which radius ships with B?">
          {['2 / 4 (recommended)', '4 / 6', 'Keep the current radius'].map((label, index) => (
            <button
              key={label}
              type="button"
              role="radio"
              aria-checked={choice === index}
              className="reader-choice"
              onClick={() => setChoice(index)}
            >
              <span className="reader-radio" aria-hidden="true" />
              {label}
              <kbd>{index + 1}</kbd>
            </button>
          ))}
        </div>
        <Textarea placeholder="Tell us what is missing…" aria-label="Your other answer" />
        <Separator />
        <div className="reader-qfoot">
          <span className="reader-quiet">Goes to</span>
          <Badge variant="outline">@sample-lead</Badge>
          <Button type="button" variant="ghost" size="icon" aria-label="Add recipient">
            <Plus aria-hidden="true" />
          </Button>
          <span className="reader-grow" />
          <Button type="button" onClick={() => setQuery({ q: 'answered' })}>
            Send answer
          </Button>
        </div>
      </CardContent>
    </Card>
  );
}

/** The answer batch card: answers kept on several questions, sent together. */
function AnswerBatch() {
  return (
    <Surface level="sheet" className="reader-batch">
      <div>
        <b>2 answers ready</b>
        <p className="reader-quiet">
          Radius · Default palette. They go to @sample-lead in one message.
        </p>
      </div>
      <Button type="button" variant="outline" size="sm">
        Review
      </Button>
      <Button type="button" size="sm">
        Send 2 answers
      </Button>
    </Surface>
  );
}

const threads = [
  {
    n: 1,
    quote: 'Corners are small: 2px on controls, 4px on surfaces.',
    resolved: false,
    turns: [
      ['sample-lead', '10:02', 'Agree on 2/4. Counts keep the same radius, no pills.'],
      ['sample-1', '10:05', 'Try 4/6 once on the gallery before we lock it.'],
    ],
  },
  {
    n: 2,
    quote: 'Status keeps muted hues with a mark and a word',
    resolved: false,
    turns: [['sample-2', '10:09', 'Is amber still the needs-you colour under B?']],
  },
  {
    n: 3,
    quote: 'Disabled is neutral grey on every variant',
    resolved: true,
    turns: [['sample-1', 'Yesterday', 'Done in the Button part.']],
  },
];

function Turn({ who, time, text }: { who: string; time: string; text: string }) {
  return (
    <div className="reader-turn">
      <span className="reader-avatar" aria-hidden="true">
        {who
          .split('-')
          .map((part) => part[0])
          .join('')
          .toUpperCase()}
      </span>
      <div>
        <p className="reader-who">
          {who} <span className="reader-quiet">{time}</span>
        </p>
        <p>{text}</p>
      </div>
    </div>
  );
}

type Thread = (typeof threads)[number];
type Filter = 'open' | 'needs' | 'all';
const filterLabels: Record<Filter, string> = { open: 'Open', needs: 'Needs you', all: 'All' };
const listedThreads = (filter: Filter) =>
  threads.filter(
    (thread) => filter === 'all' || (!thread.resolved && (filter === 'open' || thread.n === 2)),
  );

/** One thread: its marker and quote, then the turns and a reply; a resolved one collapses. */
function ThreadView({
  thread,
  selected,
  shown,
}: {
  thread: Thread;
  selected: boolean;
  shown: boolean;
}) {
  const collapsed = thread.resolved && !shown;
  return (
    <section
      className="reader-thread"
      data-selected={selected || undefined}
      data-resolved={thread.resolved || undefined}
    >
      <div className="reader-thread-head">
        <Marker n={thread.n} resolved={thread.resolved} selected={selected} />
        <q className="reader-thread-quote">{thread.quote}</q>
        {thread.resolved && <Badge variant="secondary">Resolved</Badge>}
      </div>
      {collapsed ? (
        <Button
          type="button"
          size="xs"
          variant="ghost"
          aria-pressed={false}
          className="reader-show-resolved"
          onClick={() => setQuery({ shown: '1' })}
        >
          Show resolved
        </Button>
      ) : (
        thread.turns.map(([who, time, text]) => (
          <Turn key={text} who={who!} time={time!} text={text!} />
        ))
      )}
    </section>
  );
}

/** Resolve all's confirmation (resolve-all-threads.tsx), listing the threads it will resolve. */
function ResolveAllDialog({ open }: { open: Thread[] }) {
  const cancel = useRef<HTMLButtonElement>(null);
  return (
    <Dialog open onOpenChange={(next) => !next && setQuery({ confirm: null })}>
      <DialogContent
        className="reader-confirm"
        showCloseButton={false}
        onOpenAutoFocus={(event) => {
          // As in main: the safe answer takes focus.
          event.preventDefault();
          cancel.current?.focus();
        }}
      >
        <DialogHeader>
          <DialogTitle>Resolve {open.length} open comments?</DialogTitle>
          <DialogDescription>Each thread closes for everyone on this page.</DialogDescription>
        </DialogHeader>
        <ul className="reader-confirm-list">
          {open.map((thread) => (
            <li key={thread.n}>
              <Marker n={thread.n} inert />
              <q className="reader-thread-quote">{thread.quote}</q>
            </li>
          ))}
        </ul>
        <DialogFooter>
          <Button
            ref={cancel}
            type="button"
            variant="outline"
            onClick={() => setQuery({ confirm: null })}
          >
            Cancel
          </Button>
          <Button type="button" onClick={() => setQuery({ confirm: null, report: '1' })}>
            Resolve all
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/**
 * The reader's page tools (#7026), composed from the design system's side rail and panel: Select,
 * Chat and Comments on the rail at the window's end, and Chat and Comments as tabs of one panel.
 * Comments opens straight into one thread: its caption holds the counter, the filter, Previous and
 * Next, Resolve or Reopen and Resolve all; the panel's tab row holds Close. Escape and Close end the
 * panel and return focus to its opener.
 */
function ReaderTools({ selected, unread }: { selected: boolean; unread: boolean }) {
  const query = useQuery();
  const dock = query.get('dock');
  const filter = (query.get('filter') ?? 'open') as Filter;
  const listed = listedThreads(filter);
  const open = threads.filter((thread) => !thread.resolved);
  const active = listed.find((thread) => String(thread.n) === query.get('thread')) ?? listed[0];
  const position = active ? listed.indexOf(active) : -1;
  const drafts = query.get('drafts');
  const loading = query.get('loading') === '1';
  const step = (by: number) => setQuery({ thread: String(listed[position + by]!.n), shown: null });
  const close = () => setQuery({ dock: null, thread: null, shown: null });
  const panelId = useId();
  const tabIds = useId();
  const [reply, setReply] = useState<RichInputValue>(emptyRichInputValue);
  const [message, setMessage] = useState<RichInputValue>(emptyRichInputValue);
  const mentions = [
    {
      kind: 'mention',
      trigger: '@',
      options: (text: string) =>
        ['sample-lead', 'sample-1', 'sample-2']
          .filter((name) => name.startsWith(text))
          .map((name) => ({ text: `@${name}` })),
    },
  ];
  // Main's composer row: attach and mention, the audience, then send.
  const composerTools = (
    <>
      <Button type="button" variant="ghost" size="icon-sm" aria-label="Attach file">
        <Paperclip aria-hidden="true" />
      </Button>
      <Button type="button" variant="ghost" size="icon-sm" aria-label="Mention">
        <AtSign aria-hidden="true" />
      </Button>
      <span className="reader-grow" />
      <Button type="button" variant="outline" size="xs">
        Comment only
      </Button>
    </>
  );
  const sendAction = (
    <Button type="button" size="icon-sm" aria-label="Send">
      <ArrowUp aria-hidden="true" />
    </Button>
  );
  const action = (label: string, icon: ReactNode, onActivate: () => void, disabled = false) => (
    <BrowserIconAction
      type="button"
      variant="text"
      label={label}
      icon={icon}
      disabled={disabled}
      onActivate={onActivate}
    />
  );
  const commentsCaption = (
    <div className="reader-caption">
      {active && (
        <span className="reader-counter">
          {position + 1} / {listed.length}
        </span>
      )}
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button type="button" variant="ghost" size="xs" aria-label="Thread filter">
            {filterLabels[filter]} <ChevronDown aria-hidden="true" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="start">
          <DropdownMenuRadioGroup
            value={filter}
            onValueChange={(value) =>
              setQuery({ filter: value === 'open' ? null : value, thread: null, shown: null })
            }
          >
            {(['open', 'needs', 'all'] as const).map((key) => (
              <DropdownMenuRadioItem key={key} value={key}>
                {filterLabels[key]}
              </DropdownMenuRadioItem>
            ))}
          </DropdownMenuRadioGroup>
        </DropdownMenuContent>
      </DropdownMenu>
      <span className="reader-grow" />
      {active && (
        <>
          {action('Previous', <ChevronLeft />, () => step(-1), position <= 0)}
          {action('Next', <ChevronRight />, () => step(1), position >= listed.length - 1)}
          {active.resolved
            ? action('Reopen', <RotateCcw />, () => undefined)
            : action('Resolve', <Check />, () => undefined)}
          {action(
            `Resolve all open (${open.length})`,
            <CheckCheck />,
            () => setQuery({ confirm: '1' }),
            open.length === 0,
          )}
        </>
      )}
    </div>
  );
  const comments: BrowserSidePanelRegion = {
    caption: commentsCaption,
    body: (
      <>
        {query.get('report') === '1' && (
          <Alert variant="destructive" className="reader-report">
            <AlertDescription>
              1 comment could not be resolved. Not notified: @sample-2
            </AlertDescription>
          </Alert>
        )}
        {loading ? (
          <p role="status" className="reader-quiet">
            Loading comments…
          </p>
        ) : (
          <>
            {drafts === 'saved' && (
              <Surface level="sheet" className="reader-draft">
                <q className="reader-thread-quote">Counts keep the same radius</q>
                <p className="reader-quiet">Select this quote again to continue.</p>
                <Button type="button" variant="ghost" size="xs">
                  Discard draft
                </Button>
              </Surface>
            )}
            {drafts === 'unsaved' && (
              <p role="status" className="reader-quiet">
                Drafts are not saved on this device.
              </p>
            )}
            {active ? (
              <ThreadView thread={active} selected={selected} shown={query.get('shown') === '1'} />
            ) : (
              <p className="reader-quiet">Nothing waiting here. You are caught up in this view.</p>
            )}
          </>
        )}
        {query.get('confirm') === '1' && <ResolveAllDialog open={open} />}
      </>
    ),
    footer:
      active && !active.resolved && !loading ? (
        <div className="reader-composer-stack">
          <RichInput
            shape="multi"
            label={`Reply to comment ${active.n}`}
            placeholder="Write a message…"
            value={reply}
            onChange={setReply}
            onSubmit={() => setReply(emptyRichInputValue)}
            suggestions={mentions}
            toolbar={composerTools}
            trailing={sendAction}
          />
          <p className="reader-quiet reader-hint">
            Comment only, no agent is asked · Enter to send
          </p>
        </div>
      ) : undefined,
  };
  const chat: BrowserSidePanelRegion = {
    caption: 'With @sample-lead · everyone with access to this page can read it',
    body: (
      <>
        <Turn
          who="sample-1"
          time="10:12"
          text="Looks much calmer. What happens to the amber counts?"
        />
        <Turn who="sample-2" time="10:14" text="They stay amber: status is never the accent." />
        {unread && <p className="reader-new">New</p>}
        <Turn
          who="sample-lead"
          time="10:15"
          text="Ship B as the default once the Colab pages are swept."
        />
      </>
    ),
    footer: (
      <RichInput
        shape="multi"
        label="Message"
        placeholder="Message @sample-lead…"
        value={message}
        onChange={setMessage}
        onSubmit={() => setMessage(emptyRichInputValue)}
        suggestions={mentions}
        toolbar={composerTools}
        trailing={sendAction}
      />
    ),
  };
  const tab = dock === 'chat' ? 'chat' : 'comments';
  return (
    <>
      <BrowserSideRail
        label="Page tools"
        items={[
          {
            id: 'chat',
            label: unread && dock !== 'chat' ? 'Chat · Unread' : 'Chat',
            shortLabel: 'Chat',
            icon: <MessageCircle />,
            attention: unread && dock !== 'chat',
            controls: panelId,
            expanded: dock === 'chat',
            onActivate: () => setQuery({ dock: dock === 'chat' ? null : 'chat' }),
          },
          {
            id: 'comments',
            label: `Comments (${open.length})`,
            shortLabel: 'Comments',
            icon: <MessagesSquare />,
            count: open.length,
            controls: panelId,
            expanded: dock === 'comments',
            onActivate: () =>
              setQuery({ dock: dock === 'comments' ? null : 'comments', thread: null }),
          },
          {
            id: 'select',
            label: 'Select',
            icon: <MousePointer2 />,
            onActivate: () => setQuery({ composer: '1' }),
          },
        ]}
      />
      <BrowserSidePanel
        id={panelId}
        open={dock === 'chat' || dock === 'comments'}
        label="Discussion"
        tabs={[
          { id: 'chat', label: 'Chat', tabId: `${tabIds}-chat`, panelId: `${tabIds}-chat-panel` },
          {
            id: 'comments',
            label: 'Comments',
            count: open.length,
            tabId: `${tabIds}-comments`,
            panelId: `${tabIds}-comments-panel`,
          },
        ]}
        current={tab}
        onTab={(next) => setQuery({ dock: next })}
        closeLabel="Close discussion"
        onDismiss={close}
      >
        {(current) => (current.id === 'chat' ? chat : comments)}
      </BrowserSidePanel>
    </>
  );
}

export interface StateControl {
  key: string;
  label: string;
  options: [string, string][];
}
const controls: StateControl[] = [
  {
    key: 'dock',
    label: 'Dock',
    options: [
      ['', 'Closed'],
      ['chat', 'Chat'],
      ['comments', 'Comments'],
    ],
  },
  {
    key: 'thread',
    label: 'Discussion',
    options: [
      ['', 'List'],
      ['1', 'One thread'],
      ['3', 'Resolved thread'],
    ],
  },
  {
    key: 'filter',
    label: 'Thread filter',
    options: [
      ['', 'Open'],
      ['needs', 'Needs you'],
      ['all', 'All'],
    ],
  },
  {
    key: 'confirm',
    label: 'Resolve all',
    options: [
      ['', 'Closed'],
      ['1', 'Confirm'],
    ],
  },
  {
    key: 'report',
    label: 'Resolve report',
    options: [
      ['', 'None'],
      ['1', 'Failure'],
    ],
  },
  {
    key: 'drafts',
    label: 'Drafts',
    options: [
      ['', 'None'],
      ['saved', 'Saved draft'],
      ['unsaved', 'Not saved'],
    ],
  },
  {
    key: 'loading',
    label: 'Comments',
    options: [
      ['', 'Loaded'],
      ['1', 'Loading'],
    ],
  },
  {
    key: 'ann',
    label: 'Annotations',
    options: [
      ['none', 'None'],
      ['', 'Some'],
      ['selected', 'One selected'],
    ],
  },
  {
    key: 'composer',
    label: 'Composer',
    options: [
      ['', 'Closed'],
      ['1', 'Open'],
    ],
  },
  {
    key: 'unread',
    label: 'Chat unread',
    options: [
      ['', 'Off'],
      ['1', 'On'],
    ],
  },
  {
    key: 'parent',
    label: 'Parent',
    options: [
      ['', 'Yes'],
      ['0', 'No'],
    ],
  },
  {
    key: 'subs',
    label: 'Sub-pages',
    options: [
      ['', 'Some'],
      ['0', 'None'],
    ],
  },
  {
    key: 'panel',
    label: 'Work band',
    options: [
      ['', 'Collapsed'],
      ['expanded', 'Expanded'],
      ['empty', 'No sub-pages'],
    ],
  },
  {
    key: 'add',
    label: 'Add dialog',
    options: [
      ['', 'Closed'],
      ['1', 'Open'],
    ],
  },
  {
    key: 'q',
    label: 'Question',
    options: [
      ['', 'Unanswered'],
      ['answered', 'Answered'],
    ],
  },
];

/** The mock's state drawer (lead note 8): each state is a query value, so links reproduce it. */
export function StatePanel({
  children,
  controls,
}: {
  children?: ReactNode;
  controls: StateControl[];
}) {
  const query = useQuery();
  const [open, setOpen] = useState(false);
  return (
    <Surface level="overlay" className="reader-states" data-open={open || undefined}>
      <button
        type="button"
        className="reader-states-head"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
      >
        <b>States</b>
        <ChevronDown data-open={open} aria-hidden="true" />
      </button>
      {open && (
        <div className="reader-states-body">
          {controls.map((control) => (
            <div key={control.key} className="reader-states-row">
              <span className="reader-quiet">{control.label}</span>
              <div className="reader-states-options">
                {control.options.map(([value, label]) => {
                  const pressed = (query.get(control.key) ?? '') === value;
                  return (
                    <Button
                      key={value}
                      type="button"
                      size="xs"
                      variant={pressed ? 'secondary' : 'ghost'}
                      aria-pressed={pressed}
                      onClick={() => setQuery({ [control.key]: value || null })}
                    >
                      {label}
                    </Button>
                  );
                })}
              </div>
            </div>
          ))}
          {children}
        </div>
      )}
    </Surface>
  );
}

const missing = [
  'Annotation marker (numbered circle and +n pill after a range): a styled button here.',
  'Highlighted range: a mark with the annotation highlight tokens.',
  'Status chip with its own menu: a DropdownMenu trigger styled as a chip.',
  'Progress bar: a token-filled span.',
  'RadioGroup for single-choice questions: buttons with role=radio.',
  'Avatar: initials in a span.',
  'Tree row (twisty, indent, drag handle, columns): plain rows here.',
];

export function ReaderScreen({ globals }: { globals: ReactNode }) {
  const query = useQuery();
  const ann = query.get('ann') ?? 'some';
  const composer = query.get('composer') === '1';
  const unread = query.get('unread') === '1';
  const panel = (query.get('panel') ?? 'collapsed') as 'collapsed' | 'expanded' | 'empty';
  const annotations = ann !== 'none';
  const selected = ann === 'selected';
  return (
    <TooltipProvider>
      <SubNav
        parent={query.get('parent') !== '0'}
        subs={query.get('subs') !== '0' && panel !== 'empty'}
      />
      <WorkBand mode={query.get('subs') === '0' ? 'empty' : panel} />
      <div className="reader-page">
        <article className="tmt-ui-prose reader-body">
          <h1>Theme B review</h1>
          <p>
            Palette B moves every surface to one warm neutral family and keeps red for four jobs:
            the brand, focus, <Selection open={composer} />. This page asks for one decision before
            B becomes the default.
          </p>
          {composer && <Composer />}
          <h2>What changes</h2>
          <ul>
            <li>Surfaces read the ref tier; a theme switch only remaps roles.</li>
            <li>
              <Annotated n={2} on={annotations}>
                Status keeps muted hues with a mark and a word
              </Annotated>
              : <code>◆ Waiting</code>, <code>✕ Blocked</code>.
            </li>
            <li>
              <Annotated n={3} on={annotations} resolved>
                Disabled is neutral grey on every variant
              </Annotated>
              , never a faded red.
            </li>
          </ul>
          <blockquote>
            <Annotated n={1} on={annotations} selected={selected}>
              Corners are small: 2px on controls, 4px on surfaces.
            </Annotated>
          </blockquote>
          <h2>Decision</h2>
        </article>
        <div className="reader-blocks">
          <Question answered={query.get('q') === 'answered'} />
          {query.get('q') !== 'answered' && <AnswerBatch />}
        </div>
        <section className="reader-notes">
          <h2>Missing parts</h2>
          <ul>
            {missing.map((item) => (
              <li key={item}>{item}</li>
            ))}
          </ul>
          <h2>Today</h2>
          <p className="reader-quiet">
            Reference captures of main&apos;s reader (chrome, chat-dock, comments-dock, annotation
            look and badge, answer batch card, column bands) follow from the Colab e2e specs at
            10:00 JST under the night rule.
          </p>
        </section>
      </div>
      <ReaderTools selected={selected} unread={unread} />
      {query.get('add') === '1' && <AddDialog />}
      <StatePanel controls={controls}>{globals}</StatePanel>
    </TooltipProvider>
  );
}
