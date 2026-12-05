import { describe, expect, it } from 'vite-plus/test';
import { readFileSync } from 'node:fs';
import { renderToStaticMarkup } from 'react-dom/server';
import type { MouseEvent, ReactElement } from 'react';
import type { BrowserIconActionProps } from '../src/react';
import {
  BrowserDrawer,
  BrowserHeader,
  BrowserNotice,
  BrowserField,
  BrowserAction,
  BrowserIconAction,
  BrowserToggle,
} from '../src/react';
import { calloutLabels } from '../src/blocks/content.js';

/** tokens.json's one mark for "failed or blocked" (#7278, #7304). */
const blockedMark = Object.entries(
  (
    JSON.parse(readFileSync(new URL('../../tokens/tokens.json', import.meta.url), 'utf8')) as {
      mark: Record<string, string>;
    }
  ).mark,
).find(([, meaning]) => meaning === 'failed or blocked')![0];

describe('presentation contracts', () => {
  it("draws a blocked state with the token's failed-or-blocked mark", () => {
    expect(blockedMark).toBe('✕');
    expect(calloutLabels.blocked[0]).toBe(blockedMark);
  });
  it('keeps the full accessible action name when a host shortens its visible text', () => {
    const html = renderToStaticMarkup(
      <BrowserAction
        type="button"
        label="Send & next · to @Reviewer"
        visibleLabel="Send & next"
        variant="primary"
        onActivate={() => {}}
      />,
    );
    expect(html).toContain('aria-label="Send &amp; next · to @Reviewer"');
    expect(html).toContain('tmt-ui-action-label">Send &amp; next</span>');
    const accessibleName = html.match(/aria-label="([^"]+)"/)?.[1];
    const visibleText = html.match(/tmt-ui-action-label">([^<]+)</)?.[1];
    expect(accessibleName?.startsWith(visibleText!)).toBe(true);
  });
  it('retains decorative mark and label slots across every action variant and busy state', () => {
    for (const variant of ['text', 'primary', 'secondary', 'destructive'] as const) {
      for (const busyMark of [undefined, '◌']) {
        for (const busy of [false, true]) {
          const html = renderToStaticMarkup(
            <BrowserAction
              type="button"
              label="Reconnect"
              variant={variant}
              busy={busy}
              busyMark={busyMark}
              onActivate={() => {}}
            />,
          );
          expect(html).toContain(`data-variant="${variant}"`);
          expect(html).toContain('tmt-ui-action-label">Reconnect</span>');
          if (busyMark === undefined) expect(html).not.toContain('tmt-ui-action-mark');
          else
            expect(html).toContain(
              // The first busy frame shows no mark; the delay gate reveals it later.
              `tmt-ui-action-mark" aria-hidden="true" data-busy="false">◌</span><span class="tmt-ui-action-label"`,
            );
          if (busy) {
            expect(html).not.toContain('disabled=""');
            expect(html).toContain('aria-disabled="true"');
            expect(html).toContain('aria-busy="true"');
          } else {
            expect(html).not.toContain('disabled=');
            expect(html).not.toContain('aria-busy=');
          }
        }
      }
    }
  });
  it('retains complete header copy and explicit caption association without a caption when absent', () => {
    const withCaption = renderToStaticMarkup(
      <BrowserHeader
        productLabel="Colab"
        title="Original title"
        caption="Original author"
        captionId="author"
        brandLink={(brand) => <a href="/host">{brand}</a>}
      />,
    );
    expect(withCaption).toContain('aria-describedby="author"');
    expect(withCaption).toContain('id="author"');
    expect(withCaption).toContain('href="/host"');
    expect(withCaption.match(/<h1/g)).toHaveLength(1);
    expect(
      renderToStaticMarkup(<BrowserHeader productLabel="Remote" title="Access" />),
    ).not.toContain('tmt-ui-caption');
  });
  it('places optional host attribution before the brand and prefix before the title', () => {
    const html = renderToStaticMarkup(
      <BrowserHeader
        productLabel="Colab"
        title="Notes"
        leading={<span>Remote label</span>}
        headingPrefix={<span aria-hidden="true">/</span>}
      />,
    );
    expect(html.indexOf('Remote label')).toBeLessThan(html.indexOf('tmt-ui-brand'));
    expect(html.indexOf('>/</span>')).toBeLessThan(html.indexOf('<h1'));
    expect(html.match(/<h1/g)).toHaveLength(1);
    const defaults = renderToStaticMarkup(<BrowserHeader productLabel="Remote" title="Access" />);
    expect(defaults).not.toContain('Remote label');
    expect(defaults).not.toContain('>/</span>');
    expect(defaults).toContain('tmt-ui-mark');
  });
  it('places an optional heading suffix after the title and before the caption', () => {
    const html = renderToStaticMarkup(
      <BrowserHeader
        productLabel="Colab"
        title="Pages"
        caption="Caption"
        captionId="caption"
        headingSuffix={<span>Project crumb</span>}
      />,
    );
    expect(html.indexOf('</h1>')).toBeLessThan(html.indexOf('tmt-ui-heading-suffix'));
    expect(html.indexOf('Project crumb')).toBeLessThan(html.indexOf('tmt-ui-caption'));
    expect(html.match(/<h1/g)).toHaveLength(1);
    const defaults = renderToStaticMarkup(<BrowserHeader productLabel="Colab" title="Pages" />);
    expect(defaults).not.toContain('tmt-ui-heading-suffix');
  });
  it('keeps tone, announcement and visible state independently supplied', () => {
    const html = renderToStaticMarkup(
      <BrowserNotice
        tone="blocked"
        announcement="none"
        mark={blockedMark}
        stateLabel="Blocked"
        title="Not saved"
        body="Original draft retained"
      />,
    );
    expect(html).toContain('data-tone="blocked"');
    expect(html).not.toContain('role=');
    expect(html).toContain(`aria-hidden="true">${blockedMark}`);
    expect(html).toContain('Blocked');
    expect(
      renderToStaticMarkup(
        <BrowserNotice
          tone="muted"
          announcement="status"
          mark="○"
          stateLabel="Waiting"
          title="Host title"
          body="Host copy"
        />,
      ),
    ).toContain('role="status"');
  });
  it('keeps neutral Notice markup unchanged and tinted presentation independent of tone and announcement', () => {
    for (const tone of ['waiting', 'working', 'review', 'blocked', 'muted'] as const) {
      for (const announcement of ['none', 'status', 'alert'] as const) {
        const render = (variant?: 'neutral' | 'tinted') =>
          renderToStaticMarkup(
            <BrowserNotice
              tone={tone}
              variant={variant}
              announcement={announcement}
              mark="◆"
              stateLabel="Host state"
              title="Host title"
              body="Host body"
            />,
          );
        const neutral = render();
        expect(render('neutral')).toBe(neutral);
        expect(neutral).not.toContain('data-tinted');
        expect(render('tinted').replace(' data-tinted=""', '')).toBe(neutral);
      }
    }
  });
  it('passes exactly the stable control association and drops absent error IDs', () => {
    const seen: unknown[] = [];
    const renderControl = (
      props: Parameters<Parameters<typeof BrowserField>[0]['renderControl']>[0],
    ) => {
      seen.push(props);
      return <input {...props} value="Original draft" readOnly />;
    };
    const html = renderToStaticMarkup(
      <BrowserField
        controlId="device-name"
        label="Name"
        description="Read only"
        descriptionId="access"
        error="Conflict"
        errorId="conflict"
        describedByIds={['limit', 'access', 'limit']}
        invalid={false}
        renderControl={renderControl}
      />,
    );
    expect(seen[0]).toEqual({
      id: 'device-name',
      className: 'tmt-ui-field-control',
      'aria-labelledby': 'device-name-label',
      'aria-describedby': 'limit access conflict',
      'aria-invalid': false,
    });
    expect(html).toContain('for="device-name"');
    expect(html).toContain('value="Original draft"');
    renderToStaticMarkup(
      <BrowserField
        controlId="device-name"
        label="Name"
        describedByIds={['limit']}
        renderControl={renderControl}
      />,
    );
    expect(seen[1]).toEqual({
      id: 'device-name',
      className: 'tmt-ui-field-control',
      'aria-labelledby': 'device-name-label',
      'aria-describedby': 'limit',
      'aria-invalid': undefined,
    });
    expect(() =>
      renderToStaticMarkup(
        <BrowserField
          controlId="name"
          label="Name"
          description="Copy"
          descriptionId="name"
          renderControl={renderControl}
        />,
      ),
    ).toThrow('distinct');
  });
  it('names one focusable contenteditable control and keeps ordered description IDs', () => {
    const html = renderToStaticMarkup(
      <BrowserField
        controlId="message"
        label="Message"
        description="Draft kept"
        descriptionId="draft"
        describedByIds={['limit draft', 'limit']}
        invalid
        renderControl={(props) => (
          <div {...props} role="textbox" aria-multiline="true" tabIndex={0} contentEditable />
        )}
      />,
    );
    expect(html).toContain('id="message-label"');
    expect(html).toContain('aria-labelledby="message-label"');
    expect(html).toContain('aria-describedby="limit draft"');
    expect(html).toContain('aria-invalid="true"');
    expect(html).toContain('role="textbox"');
    expect(html).toContain('aria-multiline="true"');
    expect(() =>
      renderToStaticMarkup(
        <BrowserField
          controlId="message"
          label="Message"
          description="Copy"
          descriptionId="message-label"
          renderControl={(props) => <textarea {...props} />}
        />,
      ),
    ).toThrow('distinct');
  });
  it('keeps icon names separate from visual tooltip copy and controlled pressed state', () => {
    const props = {
      type: 'button' as const,
      label: 'Show details',
      variant: 'text' as const,
      icon: (
        <svg>
          <title>Decorative details</title>
        </svg>
      ),
      onActivate: () => {},
    };
    for (const pressed of [undefined, false, true]) {
      const html = renderToStaticMarkup(<BrowserIconAction {...props} pressed={pressed} />);
      expect(html).toContain('aria-label="Show details"');
      expect(html).toContain('tmt-ui-icon-action-icon" aria-hidden="true"');
      expect(html).toContain('popover="manual" aria-hidden="true"');
      expect(html).toContain('tmt-ui-icon-action-tooltip-label">Show details');
      expect(html).not.toContain('aria-describedby');
      expect(html).not.toContain(' title=');
      if (pressed === undefined) expect(html).not.toContain('aria-pressed');
      else expect(html).toContain(`aria-pressed="${pressed}"`);
    }
    const shortcut = renderToStaticMarkup(
      <BrowserIconAction
        {...props}
        label="Collapse thread"
        tooltipLabel="Collapse · Esc"
        ariaKeyShortcuts="Escape"
      />,
    );
    expect(shortcut).toContain('aria-label="Collapse thread"');
    expect(shortcut).toContain('aria-keyshortcuts="Escape"');
    expect(shortcut).toContain('tmt-ui-icon-action-tooltip-label">Collapse · Esc');
    for (const variant of ['text', 'primary', 'secondary', 'destructive'] as const) {
      expect(renderToStaticMarkup(<BrowserIconAction {...props} variant={variant} />)).toContain(
        `data-variant="${variant}"`,
      );
    }
    const disabled = renderToStaticMarkup(
      <BrowserIconAction
        {...props}
        pressed
        disabled
        busy
        busyMark="◌"
        disabledReason="Access is read only"
        disabledReasonId="access-reason"
      />,
    );
    expect(disabled).toContain('disabled=""');
    expect(disabled).toContain('aria-busy="true"');
    expect(disabled).toContain('aria-describedby="access-reason"');
    expect(disabled).toContain('id="access-reason">Access is read only');
    expect(() => renderToStaticMarkup(<BrowserIconAction {...props} label=" " />)).toThrow(
      'nonempty label',
    );
    expect(() =>
      renderToStaticMarkup(<BrowserIconAction {...props} disabledReason="Blocked" />),
    ).toThrow('stable ID');
  });
  it('keeps disclosure attributes on the original button and excludes toggle semantics', () => {
    const props = {
      type: 'button' as const,
      label: 'More actions',
      variant: 'text' as const,
      icon: '+',
      onActivate: () => {},
    };
    const checkType = (_value: BrowserIconActionProps) => {};
    checkType({ ...props, expanded: false });
    checkType({ ...props, expanded: true, controls: 'host-menu' });
    // @ts-expect-error A menu trigger cannot also be a pressed toggle.
    checkType({ ...props, expanded: true, pressed: true });
    // @ts-expect-error A controlled target requires disclosure state.
    checkType({ ...props, controls: 'host-menu' });
    for (const expanded of [false, true]) {
      const html = renderToStaticMarkup(
        <BrowserIconAction {...props} expanded={expanded} controls="host-menu" />,
      );
      expect(html).toContain(`aria-expanded="${expanded}"`);
      expect(html).toContain('aria-controls="host-menu"');
      expect(html).not.toContain('aria-pressed');
    }
    const plain = renderToStaticMarkup(<BrowserIconAction {...props} />);
    expect(plain).not.toContain('aria-expanded');
    expect(plain).not.toContain('aria-controls');
  });
  it('forwards the original native-button activation object and fences busy and disabled', () => {
    const calls: unknown[] = [];
    const event = {
      preventDefault: () => {},
      nativeEvent: { type: 'click', detail: 0 },
    } as MouseEvent<HTMLButtonElement>;
    const onActivate = (value: MouseEvent<HTMLButtonElement>) => calls.push(value);
    // Call the component inside a render so its busy-mark hook has a dispatcher.
    function Probe() {
      for (const state of [{}, { busy: true }, { disabled: true }]) {
        const element = BrowserAction({
          type: 'button',
          label: 'Save',
          variant: 'primary',
          onActivate,
          ...state,
        });
        const button = (element.props as { children: ReactElement[] }).children[0];
        (button.props as { onClick: (event: MouseEvent<HTMLButtonElement>) => void }).onClick(
          event,
        );
      }
      return null;
    }
    renderToStaticMarkup(<Probe />);
    expect(calls).toEqual([event]);
    expect(calls[0]).toBe(event);
    const html = renderToStaticMarkup(
      <BrowserAction
        type="submit"
        label="Save"
        variant="primary"
        busy
        busyMark="◌"
        disabledReason="Saving"
        disabledReasonId="save-reason"
        onActivate={onActivate}
      />,
    );
    const ready = renderToStaticMarkup(
      <BrowserAction
        type="submit"
        label="Save"
        variant="primary"
        busyMark="◌"
        onActivate={onActivate}
      />,
    );
    expect(ready).toContain('data-busy="false"');
    expect(ready).toContain('◌');
    expect(html).toContain('aria-busy="true"');
    expect(html).toContain('aria-describedby="save-reason"');
    expect(html.indexOf('◌')).toBeLessThan(html.indexOf('>Save<'));
  });
  it('does not mutate controlled toggle state and keeps a fixed label and independent indicator', () => {
    const calls: unknown[] = [];
    const event = { nativeEvent: { type: 'click', detail: 0 } } as MouseEvent<HTMLButtonElement>;
    const props = {
      pressed: true,
      label: 'Enabled',
      onActivate: (value: MouseEvent<HTMLButtonElement>) => calls.push(value),
    };
    const element = BrowserToggle(props);
    (element.props as { onClick: (event: MouseEvent<HTMLButtonElement>) => void }).onClick(event);
    expect(calls[0]).toBe(event);
    expect(props.pressed).toBe(true);
    const html = renderToStaticMarkup(<BrowserToggle {...props} />);
    expect(html).toContain('aria-pressed="true"');
    expect(html).toContain('aria-hidden="true">✓');
    expect(html).toContain('Enabled');
    const named = renderToStaticMarkup(
      <BrowserToggle {...props} label={<b>Atlas</b>} ariaLabel="Send to Atlas" />,
    );
    expect(named).toContain('aria-label="Send to Atlas"');
    expect(named).toContain('<b>Atlas</b>');
    expect(html).not.toContain('aria-label=');
    const disabled = BrowserToggle({ ...props, disabled: true });
    (disabled.props as { onClick: (event: MouseEvent<HTMLButtonElement>) => void }).onClick(event);
    expect(calls).toHaveLength(1);
  });
});

it('keeps the default drawer header and puts optional host actions before Close', () => {
  const base = { open: false, title: 'Source', onDismiss: () => {} };
  const plain = renderToStaticMarkup(<BrowserDrawer {...base}>Draft</BrowserDrawer>);
  expect(
    renderToStaticMarkup(
      <BrowserDrawer {...base} headerActions={undefined}>
        Draft
      </BrowserDrawer>,
    ),
  ).toBe(plain);
  expect(plain).not.toContain('tmt-ui-drawer-header-actions');
  const html = renderToStaticMarkup(
    <BrowserDrawer
      {...base}
      headerActions={
        <BrowserAction type="button" variant="primary" label="Save" onActivate={() => {}} />
      }
    >
      Draft
    </BrowserDrawer>,
  );
  expect(html).toContain('tmt-ui-drawer-header-actions');
  expect(html.indexOf('>Save<')).toBeLessThan(html.indexOf('aria-label="Close Source"'));
  expect(html).not.toContain('headerActions=');
});
