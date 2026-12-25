"""QA-180: no keys into tmux copy mode, no false delivery or replay."""
import json, os, re, sys, time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Failed, NotTested, main, until
from agent_form import Agent, ENTER

TEXT = 'during-180 東京'


def copying(w, pane):
    return w.tmux('display-message', '-p', '-t', pane, '#{pane_in_mode}') == '1'


def enter(w, pane):
    w.tmux('copy-mode', '-t', pane)
    if not copying(w, pane):
        raise NotTested('the pane did not enter copy mode')


def leave(w, pane):
    if w.check(copying(w, pane), 'the reader keeps their place'):
        w.tmux('send-keys', '-t', pane, '-X', 'cancel')
    until('copy mode ended', lambda: not copying(w, pane))


def start(w):
    pane = w.member('worker')
    pid = w.agent('worker')['pid']
    w.must('talk', 'worker', 'before-180', '--detach')
    until('control finished', lambda: any(row['event'] == 'Stop' and 'error' not in row for row in w.rows('hooks')))
    if len(w.turns()) != 1 or 'before-180' not in w.turns()[0]['text']:
        raise NotTested('normal delivery did not work')
    return pane, pid, len(w.received(pid))


def inbox(w):
    return [i['messageState']['state'] for i in json.loads(w.must('inbox', '--identity', 'worker', '--json'))['items']
            if i['preview'] == TEXT]


def reason(out):
    return re.search(r'scroll|copy.mode', out, re.I) is not None


def scrolling(w):
    pane, pid, mark = start(w)
    w.type(w.pane(), 'tmt tick run')
    until('clock started', lambda: json.loads(w.must('tick', 'status', '--json')).get('state') == 'running')
    enter(w, pane)
    code, out = w.tmt('talk', 'worker', TEXT, '--detach')
    # A member that is in digest mode at this moment is named so; its request waits for the next checklist.
    w.check((reason(out) or 'digest mode' in out) and re.search(r'wait|held|queue|batch', out, re.I) and 'sent request' not in out.lower(),
            'the sender sees why the request waits', (code, out))
    for elapsed in (0, 90):
        if elapsed:
            time.sleep(elapsed)  # The clock has a full minute in which to try again.
        states = inbox(w)
        w.check(states in (['batched'], ['not_sent']), f'waiting in the inbox at {elapsed}s', states)
        if not w.check(len(w.received(pid)) == mark and len(w.turns()) == 1 and copying(w, pane),
                       f'no input or exit from copy mode at {elapsed}s'):
            break
    leave(w, pane)
    until('the waiting message without manual intervention', lambda: w.deliveries(TEXT), 90, Failed)
    until('the turn ended', lambda: sum(h['event'] == 'Stop' for h in w.rows('hooks')) >= 2, 15, Failed)
    w.check(len(w.turns()) == 2 and len(w.deliveries(TEXT)) == 1, 'one separate turn after leaving copy mode')
    w.must('talk', 'worker', 'after-180', '--detach')
    until('the next message', lambda: w.deliveries('after-180'), 15, Failed)
    # A message comes as typed text or in the context that a hook gives, so both ways are counted.
    came = w.deliveries(TEXT), w.deliveries('after-180')
    ends = [row['at'] / 1000 for row in w.rows('hooks') if row['event'] == 'Stop']
    w.check(len(w.turns()) == 3 and [len(times) for times in came] == [1, 1] and any(came[0][0] < end < came[1][0] for end in ends),
            'the next message is separate and nothing came twice', (len(w.turns()), came, ends))


def between(w):
    pane, pid, mark = start(w)
    w.must('config', 'set', '--global', 'pasteEnterDelayMs', '2000')
    with ThreadPoolExecutor(1) as pool:
        sent = pool.submit(w.tmt, 'talk', 'worker', TEXT, '--detach')
        until('the paste', lambda: TEXT.encode() in w.received(pid)[mark:])
        enter(w, pane)
        if sent.done() or len(w.turns()) != 1:
            raise NotTested('missed the gap before Enter')
        code, out = sent.result()
    w.check(code and re.search(r'uncertain|unconfirmed|could not confirm', out, re.I),
            'the sender learns that submission is unconfirmed', out)
    w.check(inbox(w) == ['unconfirmed'], 'no delivered state')
    leave(w, pane)
    time.sleep(3)  # Observe an unwanted second Enter.
    w.check(len(w.turns()) == 1 and w.received(pid)[mark:].endswith(b'\x1b[201~'), 'no automatic Enter')


def stop(w):
    pane, pid, mark = start(w)
    enter(w, pane)
    code, out = w.tmt('stop', 'worker')
    w.check(code == 0, 'stop works while the person reads the scrollback, and says so', (code, out))
    until('the agent ended', lambda: pid not in w.programs(), 15, Failed)
    # Where Escape ends copy mode the agent quits by its own command; else nothing is typed.
    typed = w.received(pid)[mark:]
    w.check(not typed or typed.endswith(b'\r'), 'no half command was typed', typed)
    w.check(len(w.turns()) == 1, 'and no turn came of it', w.turns())


def no_hooks(w):
    Path(w.home, 'quietstart').touch()
    pane = w.pane()
    w.type(pane, 'tmt run --save worker claude')
    until('an agent without hooks', lambda: 'READY' in w.screen(pane) and w.agents())
    pid = w.agents()[0]['pid']
    if w.rows('hooks') or not w.identity('worker'):
        raise NotTested('expected a bound member without hook evidence')
    enter(w, pane)
    code, out = w.tmt('talk', 'worker', TEXT, '--detach')
    w.check(code and reason(out) and inbox(w) == ['not_sent'], 'a refusal explains why the request stays in the inbox', out)
    w.check(not w.received(pid) and copying(w, pane), 'nothing was typed')


def form(w):
    asker = Agent(w, 'tmux')
    asker.ask('question')
    asker.board.send(ENTER, 1)
    enter(w, asker.pane)
    asker.board.send(ENTER)
    until('an explanation on the board', lambda: reason(asker.board.text()) or asker.answers(), 10, Failed)
    screen = asker.board.text()
    w.check(not asker.answers() and reason(screen) and re.search(r'retry|again|leave|exit', screen, re.I),
            'the form explains how to retry and sends no answer', asker.shown())
    leave(w, asker.pane)
    if not asker.answers():
        asker.board.send(ENTER)
        until('the answer after leaving copy mode', asker.answers, 10, Failed)
        w.check(asker.answers() == ['1'], 'the intended choice arrived once')


if __name__ == '__main__':
    main({'copy-mode': scrolling, 'before-enter': between, 'stop': stop, 'no-hooks': no_hooks, 'form': form}, __doc__)
