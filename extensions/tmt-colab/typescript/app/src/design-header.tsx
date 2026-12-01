import type { ReactNode } from 'react';
import { BrowserMenu, BrowserTopBar } from '@tmt/browser-ui/react';

/** Design is a peer module. The pill names Design, so the bar's crumb starts at the selected
 * `<system>`, which opens the DS menu (#7113); it never inherits Colab page chrome. */
export function DesignHeader({
  system,
  systems,
  onSelect,
  actions,
  status,
}: {
  system: string;
  systems: readonly { id: string; name: string }[];
  onSelect(id: string): void;
  actions?: ReactNode;
  /** The header's status line, left of the actions. */
  status?: ReactNode;
}) {
  const current = systems.find((entry) => entry.id === system);
  return (
    <BrowserTopBar
      title={
        <h1 className="design-header-title">
          <span className="tmt-ui-topbar-title-current">
            <BrowserMenu
              label="Design system"
              valueLabel={current?.name ?? 'Design system'}
              variant="crumb"
              items={systems.map((entry) => ({
                key: entry.id,
                label: entry.name,
                role: 'menuitemradio' as const,
                checked: entry.id === system,
              }))}
              onSelect={(id) => {
                if (id !== system) onSelect(id);
              }}
            />
          </span>
        </h1>
      }
      status={status}
      actions={actions ? <div className="design-header-actions">{actions}</div> : undefined}
    />
  );
}
