/** Baseline overlay geometry. Fixture controls never prepare or dispatch a real Ask. */
import 'virtual:tokens.css';
import '@tmt/browser-ui/static.css';
import '../src/colab-header.css';
import '../src/style.css';
import { createRoot } from 'react-dom/client';
import { useState } from 'react';
import { MessageComposer, type ComposerEdit } from '../src/components/message-composer.js';
import {
  mount,
  panelSlot,
  setAgents,
  setCreator,
  setSurface,
  setInitialEdit,
} from './annotation-browser.js';
import { destination, id } from './ask-fixtures.js';

if (!new URL(location.href).searchParams.has('field')) {
  mount('multi');
  const popover = document.getElementById('annotation-fixture')!;
  panelSlot(popover);
  popover.setAttribute('role', 'dialog');
  popover.setAttribute('aria-label', 'Annotation baseline');
  // The reused fixture host is <main>; production SelectionAnnotation uses <div>.
  popover.style.minHeight = '0';
  const toolbar = document.createElement('nav');
  toolbar.setAttribute('aria-label', 'Fixture position');
  for (const position of ['Top', 'Bottom'] as const) {
    const button = document.createElement('button');
    button.textContent = position;
    button.addEventListener('click', () => {
      popover.style.top =
        position === 'Top' ? `${toolbar.getBoundingClientRect().bottom + 8}px` : 'auto';
      popover.style.bottom = position === 'Bottom' ? '12px' : 'auto';
    });
    toolbar.append(button);
  }
  document.body.prepend(toolbar);
  popover.style.top = `${toolbar.getBoundingClientRect().bottom + 8}px`;
}

/** Access changes retain one editor root and its session history. */
export function mountField() {
  const host = document.getElementById('root')!;
  function FieldFixture() {
    const [edit, setEdit] = useState<ComposerEdit>({ value: '' });
    const [disabled, setDisabled] = useState(false);
    return (
      <>
        <button type="button" onClick={() => setDisabled(!disabled)}>
          Toggle access
        </button>
        <MessageComposer
          label="Retained message"
          edit={edit}
          onChange={setEdit}
          disabled={disabled}
        />
      </>
    );
  }
  createRoot(host).render(<FieldFixture />);
}

/** Presentation states use the real composer and send handler with a bounded dispatch double. */
export function mountMentions(state: 'online' | 'offline' | 'not-found' | 'same-name') {
  const agent = { ...destination(), agentName: 'astra', presence: 'active' as const };
  setAgents(
    state === 'not-found'
      ? []
      : state === 'same-name'
        ? [agent, { ...agent, agent: id(13), machine: id(12), machineName: 'Office desktop' }]
        : [{ ...agent, presence: state === 'offline' ? 'offline' : 'active' }],
  );
  // A previously bound draft can outlive directory admission; never fabricate a fresh missing default.
  setInitialEdit(
    state === 'not-found'
      ? {
          value: '@Creator ',
          edited: true,
          mentions: [
            {
              key: { machine: agent.machine, agent: agent.agent },
              range: { start: 0, end: 8 },
            },
          ],
        }
      : undefined,
  );
  setCreator(true);
  setSurface('chat');
  mount('held');
  const host = document.getElementById('annotation-fixture')!;
  panelSlot(host);
  host.style.minHeight = '0';
  document.querySelector('[aria-label="Fixture position"]')?.remove();
}
