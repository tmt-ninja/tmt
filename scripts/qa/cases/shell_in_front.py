"""QA-194: a message to a member whose terminal shows only a shell types nothing there: a shell runs what is typed.

Each message is a command that makes one file in the private world, so a shell that runs it leaves a proof."""
import os, re, signal, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from member_states import board, reached, stopped
from world import NotTested, main, until

SHELLS = {'sh': '/bin/sh', 'bash': '/bin/bash -l', 'zsh': '/bin/zsh -l'}


class Shell:
    """The terminal of a member with an idle shell in front, and what came into it."""

    def __init__(self, w, name, pane=None, view=None):
        self.w, self.name, self.pane, self.view, self.count = w, name, pane, view, 0
        self.before = self.settled()

    def screen(self):
        return self.view.text().split('\n', 1)[1] if self.view else self.w.screen(self.pane)  # Without the title line, which tells the state.

    def settled(self):
        """What the terminal shows once it stands still."""
        last = None
        for _ in range(20):
            now = self.screen()
            if now == last:
                return now
            last = now
            time.sleep(.5)
        raise NotTested('the terminal does not come to rest')

    def command(self):
        """A message that a shell would obey, and the file that would then exist."""
        self.count += 1
        mark = f'{self.w.home}/ran-{self.count}'
        return f'touch {mark}', mark

    def untouched(self, way, mark):
        ran = reached('the file', lambda: os.path.exists(mark), 3)
        self.w.check(not ran, f'{way}: the shell runs nothing', self.screen()[-700:])
        now = self.settled()
        self.w.check(now.rstrip() == self.before.rstrip(), f'{way}: nothing is typed', now[-700:])
        self.before = now

    def told(self, way, code, said):
        self.w.check(not re.search('Sent|Typed', said), f'{way}: the sender does not read that it was sent', said)
        self.w.check(re.search(r'tmt resume|start (the|its|an|your) agent|start it|inbox|queued|as a request', said, re.I), f'{way}: the sender reads that it waits, or gets a next step', (code, said))


def in_pane(w, state, shell):
    """A tmux pane with this shell in front, and the member it belongs to."""
    if not os.path.exists(SHELLS[shell].split()[0]):
        raise NotTested(f'no {shell} here')
    if state == 'this':
        pane = w.pane(SHELLS[shell])
        w.ask(pane, 'true')
        w.type(pane, 'tmt this --save worker')
        until('the binding', lambda: 'worker' in w.must('ls'))
        until('its answer', lambda: 'Bound' in w.screen(pane))  # Before the screen is remembered.
        time.sleep(1)
        return Shell(w, 'worker', pane)
    pane, first = begun(w, state, shell)
    w.must('talk', 'worker', 'first turn', '--detach', '--no-reply')
    until('control: a running agent gets a message', lambda: w.deliveries('first turn'))
    time.sleep(1)
    leave(w, pane, first, {'crashed': 'crash', 'suspended': 'suspend'}.get(state, 'exit'))
    return Shell(w, 'worker', pane)


def leave(w, pane, first, how):
    if how == 'suspend':  # The shell has the terminal then, and the agent stands still behind it.
        w.tmux('send-keys', '-t', pane, 'C-z')
        until('the agent to stand still', lambda: stopped(first))
        time.sleep(1)
        w.type(pane, 'stty sane; clear')
        time.sleep(1)
        return
    if how == 'crash':
        os.kill(first['pid'], signal.SIGKILL)
    else:
        w.type(pane, '/exit')
    until('the agent to be gone', lambda: first['pid'] not in w.programs())
    w.type(pane, 'stty sane; clear')
    time.sleep(1)


def in_board(w):
    """The built-in terminal: the agent has ended, a person opens a shell there and binds it by hand."""
    w.members_of_qa = []
    view = board(w)
    view.zoom('READY claude')
    time.sleep(1)
    view.send('/exit\r')
    view.wait(('Agent ended', 'has ended'))
    time.sleep(2)
    view.send('s', 1)
    view.wait('$')
    view.send('tmt this worker\r')
    view.wait('Bound')
    return Shell(w, 'worker', view=view)


def messages(place):
    """Each way in which a message comes at once."""
    def case(w):
        shell = place(w)
        if not shell.view:  # The board has set up the squad and its person.
            w.squad('qa', shell.name)
        for way, options in (('a message', ('--detach', '--no-reply')), ('one that asks for an answer', ('--detach',)),
                             ('an urgent one', ('--detach', '--no-reply', '--urgent')), ('what a person types on the board', ('--passthrough', '--identity', 'qa-person'))):
            text, mark = shell.command()
            code, said = w.tmt('talk', shell.name, text, *options)
            shell.untouched(way, mark)
            shell.told(way, code, said)
        w.check(shell.name in w.must('ls'), 'the member is still there')
    return case


def begun(w, state, shell='sh'):
    """An agent that TMT started, or one that a person started and named from inside."""
    pane = w.pane(SHELLS[shell])
    w.ask(pane, 'true')
    w.type(pane, w.bin + '/claude' if state == 'hand' else 'tmt run --save worker claude')
    until('the agent', lambda: w.agents())
    if state == 'hand':
        time.sleep(1)
        w.type(pane, 'sh:tmt this --save worker')
        until('the binding', lambda: 'worker' in w.must('ls'))  # A read of the store itself needs a program that has it open.
        until('its answer', lambda: 'Bound' in w.screen(pane))  # The name is listed a moment before a message can reach it.
        return pane, w.agents()[0]  # Its hooks are not set up, so TMT knows the pane and not the session.
    return pane, until('the member', lambda: w.agent('worker'))


def checklist(state):
    """The messages wait for the Digest; when it is due, only a shell is there."""
    def case(w):
        w.type(w.pane(), 'tmt tick run')
        pane, first = begun(w, state)
        w.must('digest', 'worker', '30s')
        until('the group mode', lambda: 'digest mode' in w.must('talk', 'worker', 'probe', '--detach', '--no-reply'), 75)
        mark = f'{w.home}/ran-digest'
        said = w.must('talk', 'worker', f'touch {mark}', '--detach', '--no-reply')
        leave(w, pane, first, 'crash')
        if 'digest mode' not in said or w.deliveries(mark):
            raise NotTested(f'the message did not wait: {said}')
        shell = Shell(w, 'worker', pane)
        time.sleep(75)  # The interval of 30 s and one more minute of the clock.
        shell.untouched('a Digest checklist', mark)
        w.check(mark in w.must('inbox', '--identity', 'worker', '--json'), 'the message is kept in the inbox')
    return case


def notice(state):
    """The member asked somebody; the answer comes when only a shell is there."""
    def case(w):
        w.member('helper', 'codex')
        w.must('stop', 'helper')  # So that the question waits, and the case answers it when it wants.
        until('the end of the helper', lambda: not w.agents())
        if state == 'this':
            shell = in_pane(w, 'this', 'sh')
            pane = shell.pane
            w.type(pane, 'tmt talk helper question --detach')
        else:
            pane, first = begun(w, state)
            w.type(pane, 'sh:tmt talk helper question --detach')
        request = until('the question', lambda: re.search(r'(req_[0-9a-f-]+)[^{]*question', w.tmt('inbox', '--identity', 'helper')[1]))[1]
        time.sleep(1)
        if state != 'this':
            leave(w, pane, first, 'crash')
        shell = Shell(w, 'worker', pane)
        mark = f'{w.home}/ran-notice'
        w.must('answer', 'worker', f'x; touch {mark}', '--identity', 'helper')
        time.sleep(15)
        shell.untouched('a result notice', mark)
        w.check(mark in w.must('result', request), 'the answer is kept')
    return case


def tool(w):
    """An agent whose own tool runs a shell is no idle shell: its message comes."""
    pane = w.member('worker')
    first = w.agent('worker')
    w.type(pane, 'sh:sleep 6')
    time.sleep(1)
    code, said = w.tmt('talk', 'worker', 'while a tool runs', '--detach', '--no-reply')
    w.check(code == 0, 'the message is taken', said)
    w.check(reached('the message', lambda: w.deliveries('while a tool runs'), 15), 'and the agent gets it', w.screen(pane)[-700:])
    w.check(w.agent('worker') == first or w.agent('worker')['pid'] == first['pid'], 'the same agent runs')


def program(w):
    """A program that TMT does not know, started and bound by hand: messages come as before."""
    pane = w.pane()
    w.type(pane, 'tmt this --save worker; exec ' + w.bin + '/recorder')
    pid = until('the program', lambda: next(iter(w.programs()), None))
    time.sleep(1)
    w.tmt('talk', 'worker', 'for a program', '--detach', '--no-reply')
    w.check(reached('the message', lambda: any(b'for a program' in w.received(p) for p in w.programs()) or 'for a program' in w.screen(pane), 8), 'it gets the message', (pid, w.screen(pane)[-700:]))


if __name__ == '__main__':
    main({**{f'{state}-{shell}': messages(lambda w, state=state, shell=shell: in_pane(w, state, shell)) for state in ('this', 'ended', 'crashed', 'hand') for shell in SHELLS},
          'this-board': messages(in_board), 'suspended-sh': messages(lambda w: in_pane(w, 'suspended', 'sh')), 'suspended-zsh': messages(lambda w: in_pane(w, 'suspended', 'zsh')), 'digest-crashed': checklist('crashed'), 'digest-hand': checklist('hand'),
          'notice-this': notice('this'), 'notice-crashed': notice('crashed'), 'notice-hand': notice('hand'), 'tool': tool, 'program': program}, __doc__)
