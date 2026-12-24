"""QA-108: messages to a member that is busy, ended or restarting arrive once, in full and by priority."""
import json, os, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Failed, main, until


def talk(w, name, text, *options):
    code, out = w.tmt('talk', name, text, '--detach', *options)
    w.check(code == 0 or 'stays queued' in out, f'the sender is told that {text!r} is sent or waits', out)
    return out


def times(w, text):
    return len(w.deliveries(text))


def whole(w, texts):
    """Each message reached the agent once, or TMT says that it did not and still has it."""
    inbox = json.loads(w.must('inbox', '--identity', 'worker', '--json'))['items']
    waiting = {item['preview']: item['messageState'] for item in inbox if item['messageState']['canSendNow']}
    seen = {text: (times(w, text), text in waiting) for text in texts}
    w.check(all(count <= 1 for count, _ in seen.values()), 'none arrives twice', seen)
    w.check(all(count or waits for count, waits in seen.values()), 'each one arrived, or waits and is shown as not sent', seen)


def arrives(w, texts, seconds):
    try:
        until('all messages', lambda: all(times(w, text) for text in texts), seconds, Failed)
    except Failed:
        pass
    time.sleep(3)  # A second copy would come after the first.
    seen = {text: times(w, text) for text in texts}
    w.check(all(count == 1 for count in seen.values()), f'{len(texts)} messages arrive exactly once', seen)
    return [text for text in sorted(texts, key=lambda t: next((n for n, turn in enumerate(w.turns()) if t in turn['text']), 999))]


def busy(host):
    def case(w):
        pane = w.member('worker', 'claude', host)
        w.must('talk', 'worker', '/busy 12', '--detach', '--no-reply')
        until('the long turn', lambda: w.turns())
        texts = [f'message-{n} 內容' for n in range(4)]
        for text in texts:
            talk(w, 'worker', text)
        order = arrives(w, texts, 40)
        w.check(order == texts, 'in the order in which they were sent', order)
    return case


def urgent(w):
    """The member gets messages in groups; the urgent one does not wait for the group."""
    w.member('worker')
    clock = w.pane()
    w.type(clock, 'tmt tick run')
    w.must('digest', 'worker', '40s')
    until('the group mode', lambda: 'digest mode' in w.must('talk', 'worker', 'probe', '--detach'), 75)
    talk(w, 'worker', 'normal-1')
    talk(w, 'worker', 'low-1', '--priority', 'low')
    talk(w, 'worker', 'urgent-1', '--urgent')
    try:
        until('the urgent one', lambda: times(w, 'urgent-1'), 10, Failed)
    except Failed:
        pass
    w.check(times(w, 'urgent-1') == 1, 'the urgent message arrives within 10 s', w.turns())
    w.check(not times(w, 'normal-1') and not times(w, 'low-1'), 'the others still wait then', (w.turns(), w.rows('hooks')))
    arrives(w, ['normal-1', 'urgent-1'], 70)


def ended(host):
    def case(w):
        pane = w.member('worker', 'claude', host)
        w.must('stop', 'worker')
        until('the end', lambda: not w.agents())
        texts = ['while ended 1', 'while ended 2']
        said = [talk(w, 'worker', text) for text in texts]
        w.check(all('inbox' in out.lower() or 'queued' in out.lower() or 'when' in out.lower() for out in said), 'the sender learns that it waits', said)
        w.check(not w.turns(), 'nothing is typed into a shell')
        if pane:
            w.type(pane, 'tmt resume worker')
        else:
            w.must('resume', 'worker')
        until('the member', lambda: w.agent('worker'), 20, Failed)
        time.sleep(3)
        whole(w, texts)
    return case


def restarting(w):
    """Fourteen messages while the member restarts three times."""
    w.member('worker')
    texts, answers = [f'during-{n}.' for n in range(14)], []
    for n, text in enumerate(texts):
        if n in (1, 6, 11):
            w.tmt('restart', 'worker')
        answers.append(w.tmt('talk', 'worker', text, '--detach'))
        time.sleep(.4)
    w.check(all(code == 0 or 'stays queued' in out for code, out in answers), 'the sender is told that each one is sent or waits', [a for a in answers if a[0]])
    until('the member', lambda: w.agent('worker'), 20, Failed)
    time.sleep(6)
    whole(w, texts)


if __name__ == '__main__':
    main({'busy-tmux': busy('tmux'), 'busy-pty': busy('pty'), 'urgent': urgent, 'ended-tmux': ended('tmux'), 'ended-pty': ended('pty'),
          'restarting': restarting}, __doc__)
