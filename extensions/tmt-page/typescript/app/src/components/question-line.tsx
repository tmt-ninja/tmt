import { ChevronDown, ChevronUp } from 'lucide-react';
import { forwardRef } from 'react';
import type { Question } from '../questions.js';
import './question-line.css';

/** The waiting card's byline and title. */
export const QuestionLine = forwardRef<
  HTMLDivElement,
  {
    question: Question;
    agent?: string;
    open: boolean;
    panelId: string;
    summary: string;
    onToggle(): void;
  }
>(function QuestionLine({ question, agent, open, panelId, summary, onToggle }, ref) {
  const Chevron = open ? ChevronUp : ChevronDown;
  return (
    <div ref={ref} className="question-line question-waiting-heading" tabIndex={-1}>
      <span className="question-waiting-eyebrow">
        <span aria-hidden="true">●</span> {agent || question.agent || 'Agent'} asks you · Waiting
        for your answer
      </span>
      <span className="question-line-title">{question.title}</span>
      <button
        className="question-fold"
        type="button"
        aria-label={(open ? 'Collapse ' : 'Expand ') + question.title}
        aria-expanded={open}
        aria-controls={panelId}
        onClick={onToggle}
      >
        <Chevron size={16} aria-hidden="true" />
      </button>
      {!open && summary && <span className="question-fold-summary">Draft · {summary}</span>}
    </div>
  );
});
