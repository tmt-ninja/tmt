import type { RegisteredAgent } from './question-registry.js';
import type { AgentDirectoryObservation } from './live-ask.js';
import { useOwnerActivity } from './owner-activity.js';
import { text } from './strings.js';
import './agent-page-chip.css';

/**
 * Beside an agent's own page title (#7522): that the page belongs to an agent, and what the agent
 * is doing now, from Remote's agent row through the page's Ask binding, read as the owner's
 * activity is. It names the agent on hover and sends nothing.
 */
export function AgentPageChip({
  agent,
  binding,
}: {
  agent: RegisteredAgent;
  binding: { observeDestinations?(): Promise<AgentDirectoryObservation> } | undefined;
}) {
  const state = useOwnerActivity(binding, { agentId: agent.id }, undefined)?.state;
  const label = text.agentPages.chip(state);
  return (
    <span
      className="template-badge agent-page-chip"
      data-kind="agent"
      data-state={state ?? 'unknown'}
      title={text.agentPages.chipTitle(agent.name)}
    >
      <span className="agent-page-chip-dot" aria-hidden="true" />
      {label}
    </span>
  );
}
