// Runtime 4 supplies the real browser-ui QuestionBlock. The page owns answer persistence: the tag
// emits `tmt-question-answer` from its own element when the part sends.
export default ({ React, ui }) =>
  function QuestionBlockTag(props) {
    const host = React.useRef(null);
    let choices;
    try {
      choices = JSON.parse(props.choices || '[]');
    } catch {
      choices = [];
    }
    choices = (Array.isArray(choices) ? choices : [])
      .filter((choice) => typeof choice === 'string')
      .slice(0, 20);
    const send = (detail) =>
      host.current?.dispatchEvent(new CustomEvent('tmt-question-answer', { bubbles: true, detail }));
    return React.createElement(
      'div',
      { ref: host, style: { display: 'contents' } },
      React.createElement(ui.QuestionBlock, {
        title: props.label || 'Question',
        description: props.description || undefined,
        agent: props.agent || '',
        kind: ['single', 'multiple', 'short'].includes(props.kind) ? props.kind : 'single',
        choices,
        state: ['answered', 'dismissed'].includes(props.state) ? props.state : 'waiting',
        answer: props.answer,
        onSend: send,
      }),
    );
  };
