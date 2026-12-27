import { Fragment, useEffect, useRef, useState, useSyncExternalStore } from 'react';
import {
  UiTheme,
  DropdownMenu,
  DropdownMenuTrigger,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
} from '@tmt/browser-ui/ui';
import '@tmt/browser-ui/ui.css';
import { BrowserAvatar, BrowserAction, BrowserDialog } from '@tmt/browser-ui/react';
import { AgentList } from './components/agent-chip.js';
import type { NeedsYouCandidate } from './needs-you.js';
import { useNotificationModalPresence } from './reply-notification-context.js';
import { getTheme, subscribeTheme } from './theme.js';
import { text } from './strings.js';
import { openModifiedPage, plainPageClick } from './page-link.js';

/** The agents named on a row; a section or page that names none has an empty name to skip. */
const agentNames = (item: NeedsYouCandidate) => item.agents.filter((name) => name.trim() !== '');

export interface PageAttention {
  items: readonly NeedsYouCandidate[];
  ready: boolean;
  href(item: NeedsYouCandidate): string;
  onPick(item: NeedsYouCandidate): void;
  onClear?(items: readonly NeedsYouCandidate[]): Promise<void>;
}

/** More owns activation. Keep the captured confirmation alive while projections refresh. */
export function NeedsYouMenu({
  items,
  ready,
  href,
  onPick,
  onClear,
  open,
  onOpenChange: setOpen,
}: PageAttention & {
  open: boolean;
  onOpenChange(open: boolean): void;
}) {
  const anchor = useRef<HTMLSpanElement>(null);
  const more = () =>
    anchor.current
      ?.closest('.page-header-actions')
      ?.querySelector<HTMLButtonElement>('button[aria-haspopup="menu"]') ?? null;
  const theme = useSyncExternalStore(subscribeTheme, getTheme, () => 'light' as const);

  const [clearItems, setClearItems] = useState<readonly NeedsYouCandidate[]>();
  const [clearing, setClearing] = useState(false);
  const [clearError, setClearError] = useState(false);
  const clearBusy = useRef(false);
  async function clearAll() {
    if (!onClear || !clearItems || clearBusy.current) return;
    clearBusy.current = true;
    setClearing(true);
    setClearError(false);
    try {
      await onClear(clearItems);
      setClearItems(undefined);
    } catch {
      setClearError(true);
    } finally {
      clearBusy.current = false;
      setClearing(false);
    }
  }
  const pending = useRef<string | undefined>(undefined);
  const report = useNotificationModalPresence();
  useEffect(() => {
    if (open && (!ready || !items.length)) {
      setOpen(false);
      more()?.focus({ preventScroll: true });
    }
    report(open && ready && items.length > 0);
  }, [open, ready, items.length, report, setOpen]);
  function choose(item: NeedsYouCandidate) {
    pending.current = item.id;
    setOpen(false);
  }
  return (
    <>
      {ready && !items.length && (
        <span className="tmt-ui-visually-hidden" aria-label={text.needsYouNothing} />
      )}
      <UiTheme theme={theme}>
        <DropdownMenu open={open && ready && items.length > 0} onOpenChange={setOpen}>
          <DropdownMenuTrigger asChild>
            <span ref={anchor} className="page-needs-anchor" aria-hidden="true" tabIndex={-1} />
          </DropdownMenuTrigger>
          <DropdownMenuContent
            className="needs-you-header-menu"
            align="end"
            onCloseAutoFocus={(event) => {
              const id = pending.current;
              pending.current = undefined;
              const item = items.find((value) => value.id === id);
              event.preventDefault();
              if (item) onPick(item);
              else more()?.focus({ preventScroll: true });
            }}
            onClickCapture={(event) => {
              if (!event.isTrusted) {
                event.preventDefault();
                event.stopPropagation();
              }
            }}
            onKeyDownCapture={(event) => {
              if (!event.isTrusted || event.nativeEvent.isComposing) {
                event.preventDefault();
                event.stopPropagation();
              }
            }}
          >
            {(['reading', 'answer', 'review'] as const).map((kind) => {
              const rows = items.filter((item) => item.kind === kind);
              if (!rows.length) return null;
              const label = text.needsYouGroup(kind, rows.length);
              return (
                <Fragment key={kind}>
                  <DropdownMenuLabel className="needs-you-header-group">{label}</DropdownMenuLabel>
                  <DropdownMenuGroup aria-label={label}>
                    {rows.map((item) => (
                      <DropdownMenuItem
                        asChild
                        key={item.id}
                        data-needs-you-id={item.id}
                        data-needs-you-kind={item.kind}
                        onSelect={(event) => {
                          event.preventDefault();
                          choose(item);
                        }}
                      >
                        <a
                          href={href(item)}
                          onClickCapture={(event) => {
                            // Radix selection must not consume a modified anchor activation.
                            if (!plainPageClick(event)) event.stopPropagation();
                          }}
                          onClick={(event) => {
                            if (!plainPageClick(event)) return;
                            event.preventDefault();
                            choose(item);
                          }}
                          onKeyDownCapture={(event) => {
                            if (openModifiedPage(event.nativeEvent, href(item))) {
                              event.preventDefault();
                              event.stopPropagation();
                            } else if (
                              (event.key === 'Enter' || event.key === ' ') &&
                              !event.repeat &&
                              !event.altKey &&
                              !event.ctrlKey &&
                              !event.metaKey &&
                              !event.shiftKey
                            ) {
                              event.preventDefault();
                              event.stopPropagation();
                              choose(item);
                            }
                          }}
                        >
                          <span className="needs-you-header-row" title={item.title}>
                            {agentNames(item).length > 0 ? (
                              <BrowserAvatar
                                name={agentNames(item)[0]!}
                                kind="agent"
                                size="s"
                                decorative
                              />
                            ) : (
                              <span className="needs-you-header-avatar-gap" aria-hidden="true" />
                            )}
                            <span className="needs-you-header-text">
                              <span className="needs-you-header-title">{item.title}</span>
                              {(agentNames(item).length > 0 ||
                                (item.kind === 'answer' && item.questionCount)) && (
                                <span className="needs-you-header-agent">
                                  {agentNames(item).length > 0 && (
                                    <>
                                      <span className="tmt-ui-visually-hidden"> · </span>
                                      <AgentList names={agentNames(item)} mark={false} />
                                    </>
                                  )}
                                  {item.kind === 'answer' && item.questionCount && (
                                    <>
                                      {agentNames(item).length > 0 ? ' · ' : null}
                                      <span
                                        className="question-line-mark"
                                        data-state="waiting"
                                        aria-hidden="true"
                                      >
                                        ◆
                                      </span>{' '}
                                      {item.questionCount.waiting} of {item.questionCount.total}{' '}
                                      questions waiting
                                    </>
                                  )}
                                </span>
                              )}
                            </span>
                          </span>
                        </a>
                      </DropdownMenuItem>
                    ))}
                  </DropdownMenuGroup>
                </Fragment>
              );
            })}
            {onClear && (
              <DropdownMenuItem
                onSelect={() => {
                  setClearItems([...items]);
                  setClearError(false);
                  setOpen(false);
                }}
              >
                {text.needsYouClear}
              </DropdownMenuItem>
            )}
          </DropdownMenuContent>
        </DropdownMenu>
      </UiTheme>
      <BrowserDialog
        open={clearItems !== undefined}
        title={text.needsYouClearTitle}
        onDismiss={() => {
          if (!clearBusy.current) setClearItems(undefined);
        }}
        focusFallback={more}
        actions={
          <>
            <BrowserAction
              type="button"
              variant="secondary"
              label={text.reviewCancel}
              disabled={clearing}
              onActivate={() => setClearItems(undefined)}
            />
            <BrowserAction
              type="button"
              variant="primary"
              label={text.needsYouClear}
              busy={clearing}
              onActivate={(event) => {
                if (event.isTrusted) void clearAll();
              }}
            />
          </>
        }
      >
        <p>{text.needsYouClearBody(clearItems?.length ?? 0)}</p>
        {clearError && <p role="alert">{text.needsYouClearFailed}</p>}
      </BrowserDialog>
    </>
  );
}
