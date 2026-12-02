import { BrowserAction } from '@tmt/browser-ui/react';
import { Check, ListChecks } from 'lucide-react';
import { useId } from 'react';
import type { TodoGroup } from './section-view.js';
import { text } from './strings.js';
import './tidy-panel.css';

/** The rail's To-dos tab (#7157): the page's to-dos under their sections, read only, a subsection
 * indented under its heading. A heading's progress is the outline's own (`counts`), so the tab and
 * the page never disagree, and a heading the page counts nothing for shows none. Nothing is sent
 * from here except by the footer's Send. */
export function TidyTodos({
  groups,
  counts,
}: {
  groups: readonly TodoGroup[];
  counts: ReadonlyMap<string, string>;
}) {
  if (!groups.length)
    return (
      <div className="tidy-empty" data-testid="tidy-empty">
        <ListChecks aria-hidden />
        <h3>{text.tidy.empty}</h3>
        <p>{text.tidy.emptyHint}</p>
      </div>
    );
  return (
    <div className="tidy-todos">
      {groups.map((group) => {
        const title = group.title || text.tidy.untitled;
        // Only the to-dos before the first heading, which no page heading counts, count their own.
        const count =
          group.id === undefined
            ? text.sections.count(
                group.todos.filter((todo) => todo.checked).length,
                group.todos.length,
              )
            : counts.get(group.id);
        return (
          <section
            key={group.id ?? ''}
            className="tidy-group"
            data-level={group.level > 2 ? group.level : undefined}
            aria-label={title}
          >
            <h3>
              <span className="tidy-group-title">{title}</span>
              {count && <span className="tidy-group-count">{count}</span>}
            </h3>
            {group.todos.length > 0 && (
              <ul>
                {group.todos.map((todo) => (
                  <li key={todo.id} data-checked={todo.checked ? '' : undefined}>
                    <span className="tidy-mark" aria-hidden="true">
                      {todo.checked && <Check />}
                    </span>
                    <span className="tidy-text">
                      {todo.checked && (
                        <span className="tmt-ui-visually-hidden">{text.tidy.done} </span>
                      )}
                      {todo.text.trim() || text.tidy.emptyTodo}
                    </span>
                  </li>
                ))}
              </ul>
            )}
          </section>
        );
      })}
    </div>
  );
}

/** The To-dos tab's one action: ask the page's agent to tidy the checklists (#7157). */
export function TidySend({
  owner,
  disabled,
  reason,
  send,
}: {
  owner: string | undefined;
  disabled: boolean;
  /** Why Send is unavailable, read with it while it is. */
  reason?: string;
  send(button: HTMLButtonElement): void;
}) {
  const reasonId = useId();
  return (
    <div className="tidy-send">
      <BrowserAction
        type="button"
        variant="primary"
        label={text.tidy.send(owner)}
        disabled={disabled}
        disabledReason={disabled ? reason : undefined}
        disabledReasonId={reasonId}
        onActivate={(event) => {
          if (event.isTrusted) send(event.currentTarget);
        }}
      />
    </div>
  );
}
