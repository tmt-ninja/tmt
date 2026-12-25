import type { ReactNode } from 'react';
import { browserUiClasses as c, commandWords, commandWordStyle } from './static.js';

export interface BrowserCommandProps {
  text: string;
  action?: ReactNode;
  feedback?: ReactNode;
}

/** Literal selectable text; the host owns copying, feedback and async lifetime. */
export function BrowserCommand({ text, action, feedback }: BrowserCommandProps) {
  return (
    <div className={c.command}>
      <pre className={c.commandText}>
        <code>
          {commandWords(text).map((part, index) =>
            part.whole ? (
              <span key={index} style={commandWordStyle}>
                {part.text}
              </span>
            ) : (
              part.text
            ),
          )}
        </code>
      </pre>
      {action}
      {feedback && (
        <p className={c.commandFeedback} role="status">
          {feedback}
        </p>
      )}
    </div>
  );
}
