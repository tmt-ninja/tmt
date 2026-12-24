"""QA-103: the agent of a built-in host member ended. A person starts it again where they are."""
import os, subprocess, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Board, Failed, NotTested, Terminal, main, until


def ended(w, how='/exit'):
    """A built-in member that had one turn and then ended while nobody watched."""
    w.member('worker', 'claude', 'pty')
    first = w.agent('worker')
    w.must('talk', 'worker', 'first turn', '--detach')
    until('the first turn', lambda: w.turns(first['session']))
    if how:
        view = Terminal(w, 'tmt', 'attach', 'worker')
        time.sleep(1)
        view.send(how + '\r')
        gone(w, first)
        view.close()
    return first


def gone(w, agent):
    until('the agent to end', lambda: all(a['pid'] != agent['pid'] for a in w.agents()))


def back(w, first, seconds=20):
    """The same conversation runs again, once."""
    try:
        until('the agent', lambda: (a := w.agent('worker')) and a['pid'] != first['pid'], seconds, Failed)
    except Failed:
        return False
    time.sleep(1)
    return [a['session'] for a in w.agents()] == [first['session']]


def shows(view, words, seconds=5):
    try:
        view.wait(words, seconds, Failed)
        return True
    except Failed:
        return False


def attach(how):
    def case(w):
        first = ended(w, how)
        view = Terminal(w, 'tmt', 'attach', 'worker')
        w.check(shows(view, 'ended'), 'attach says within 5 s that the agent ended', view.text().strip()[-800:])
        view.send('r\r')
        w.check(back(w, first), 'the answer r there starts the same conversation again', view.text().strip()[-800:])
        view.send('typed after it\r')
        w.check(w.took(first['session'], 'typed after it'), 'and what is typed next arrives once', view.text().strip()[-800:])
    return case


def resume(place):
    def case(w):
        first = ended(w)
        if place == 'tmux':
            code, out = w.ask(w.pane(), 'tmt resume worker', 40)
        else:
            shell = Terminal(w)
            shell.shell('tmt resume worker')
            code, out = 0, ''
        w.check(back(w, first), f'`tmt resume worker` from {place} starts the same conversation', out or (place != 'tmux' and shell.text()[-800:]))
        w.check(code == 0, 'and succeeds', out)
        known = w.identity('worker')
        w.check(known['host'] == 'pty', 'the member stays in the built-in host', known)
    return case


def board(choice):
    def case(w):
        first = ended(w, None)
        w.squad('qa', 'worker')
        view = Board(w, 'worker')
        view.zoom('READY claude')
        time.sleep(1)
        view.send('/exit\r')
        view.wait(('Agent ended', 'has ended'))  # The second form since #8859.
        gone(w, first)
        time.sleep(2)  # Since then keys typed across the end choose nothing.
        if choice == 'elsewhere':
            w.must('resume', 'worker')
        else:
            view.send({'resume': '\r', 'new': 'n', 'shell': 's'}[choice])
        if choice == 'shell':
            time.sleep(4)
            view.send('echo "in the shell" >"$HOME/shell"\r', 1.5)
            w.check(os.path.exists(w.home + '/shell'), 'the shell opens and takes a command', view.text()[:1200])
            return
        if choice == 'new':
            try:
                fresh = until('a new conversation', lambda: w.agent('worker'), 15, Failed)
            except Failed:
                fresh = None
            w.check(fresh and fresh['session'] != first['session'], '"Start a new session" starts one', view.text()[:1200])
            session = fresh and fresh['session']
        else:
            w.check(back(w, first), 'the same conversation runs again', view.text()[:1200])
            session = first['session']
        time.sleep(2)
        w.check(shows(view, '● connected', 8), 'the open view connects to it by itself', view.lines()[0])
        view.send('typed after it\r')
        w.check(session and w.took(session, 'typed after it'), 'and what is typed next arrives once', view.text()[:1200])
    return case


def suspended(how):
    return lambda w: attached_again(w, how)


def attached_again(w, how):
    first = ended(w, None)
    with open(w.home + '/suspend', 'w') as way:
        way.write(how)
    view = Terminal(w, 'tmt', 'attach', 'worker')
    time.sleep(1)
    view.send('\x1a', 2)
    view.close()
    again = Terminal(w, 'tmt', 'attach', 'worker')
    time.sleep(2)
    again.send('typed after it\r')
    w.check(w.took(first['session'], 'typed after it'), 'Ctrl-Z, then attach again: what is typed arrives once', again.text().strip()[-800:])


def paused(how):
    """Ctrl-Z in a member's terminal on the board. Only Enter on the dialog lets the agent run again."""
    def case(w):
        first = ended(w, None)
        with open(w.home + '/suspend', 'w') as way:
            way.write(how)
        w.squad('qa', 'worker')
        view = Board(w, 'worker')
        view.zoom('READY claude')
        time.sleep(1)
        view.send('control\r')
        if not w.took(first['session'], 'control'):
            raise NotTested('the control line did not arrive')
        view.send('\x1a', 0)
        began = time.time()
        if not w.check(shows(view, 'Member paused', 10), 'the board says within 10 s that the member is paused, without a key', view.text()[:1200]):
            return
        print(f'     seen after {time.time() - began:.1f} s')
        view.send('after-z\r', 2)
        w.check('Member paused' in view.text() and stopped(first), 'a line typed into that dialog does not let the agent run again', view.text()[:1200])
        w.check('Not sent' in view.text(), 'and the board says that it was not sent', view.text()[:1200])
        view.send('\r', 2)
        w.check(shows(view, '● connected', 8), 'Enter lets it run again', view.lines()[0])
        view.send('after-key\r')
        w.check(w.took(first['session'], 'after-key'), 'and what is typed next arrives once', view.text()[:1200])
        w.check(not any('after-z' in turn['text'] for turn in w.turns(first['session'])), 'the refused line never arrives')
    return case


def stopped(agent):
    return subprocess.run(['ps', '-o', 'stat=', '-p', str(agent['pid'])], capture_output=True, text=True).stdout.strip().startswith('T')


if __name__ == '__main__':
    main({'attach-exit': attach('/exit'), 'attach-crash': attach('/crash'), 'resume-terminal': resume('a terminal'), 'resume-tmux': resume('tmux'),
          'board-resume': board('resume'), 'board-new': board('new'), 'board-shell': board('shell'), 'board-elsewhere': board('elsewhere'),
          'suspended': suspended(''), 'suspended-itself': suspended('itself'), 'suspended-group': suspended('group'),
          'board-paused': paused(''), 'board-paused-itself': paused('itself'), 'board-paused-group': paused('group')}, __doc__)
