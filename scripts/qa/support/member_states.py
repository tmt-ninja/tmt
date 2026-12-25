"""The states that a member can be in, and how a person comes to each of them. QA-139, QA-144 and QA-161 share it."""
import os, re, signal, subprocess, time
from world import Board, Failed, NotTested, until

ENDED = ('Agent ended', 'has ended')


def shows(view, words, seconds=5):
    try:
        view.wait(words, seconds, Failed)
        return True
    except Failed:
        return False


def reached(what, probe, seconds):
    """What became true in time, or None; the caller says what a miss means."""
    try:
        return until(what, probe, seconds, Failed)
    except Failed:
        return None


def back_on_the_board(view, name=None):
    view.send('\x07', 1)
    until('the board', lambda: '••• Actions' in view.text())
    if name:
        choose(view, name)


def session(world, name):
    """The one agent that runs for the member, or None."""
    return next(iter(a for a in world.agents() if a['session'] == (world.identity(name) or {}).get('session')), None)


def board(w, name='worker', host='pty', provider='claude'):
    w.member(name, provider, host)
    if name not in w.members_of_qa:
        w.squad('qa', name)
        w.members_of_qa.append(name)
    return Board(w, name, rows=46, cols=170)


def member_in(w, state, host='pty'):
    """A member in this state, selected on the board: (view, its agent before)."""
    w.members_of_qa = []
    view = board(w, host=host)
    first = w.agent('worker')
    w.must('talk', 'worker', 'first turn', '--detach')
    until('the first turn', lambda: w.turns(first['session']))
    enter(w, view, first, state, host)
    return view, first


def enter(w, view, first, state, host):
    if state == 'idle':
        return
    if state == 'working':
        typed(w, view, '/busy 300', host)
        until('the agent to work', lambda: any(t['text'] == '/busy 300' for t in w.turns(first['session'])))
        if host == 'pty':
            back_on_the_board(view)
    elif state == 'stays':
        open(w.home + '/stays', 'w').close()
    elif state == 'paused':
        if host == 'tmux':  # As a person does, so that the shell has the terminal and `fg` helps.
            w.tmux('send-keys', '-t', w.identity('worker')['pane'], 'C-z')
        else:
            os.kill(first['pid'], signal.SIGSTOP)
        until('the agent to stand still', lambda: stopped(first))
    elif state == 'ctrlz':  # A person's own key, where 'paused' is a signal from outside.
        typed(w, view, '\x1a', host)
        until('the agent to be suspended', lambda: stopped(first) or 'suspended' in (view.text() if host == 'pty' else w.screen(w.identity('worker')['pane'])))
        time.sleep(1)
        if host == 'pty':
            back_on_the_board(view)
    elif state == 'slow':
        with open(w.home + '/slowend', 'w') as f:
            f.write('25s')
    elif state == 'signalled':  # Not by a key: the shell of a tmux pane does not get its terminal back.
        os.kill(first['pid'], signal.SIGSTOP)
        until('the agent to stand still', lambda: stopped(first))
    elif state in ('gone', 'crashed'):
        os.kill(first['pid'], signal.SIGKILL)
        until('the agent to be gone', lambda: not running(w, first))
    elif state in ('ended', 'shell', 'program'):
        ended(w, view, first, host)
        if state != 'ended':
            shell(w, view, host)
        if state == 'program':
            view.send('sleep 987\r', 1)
        if host == 'pty':
            back_on_the_board(view)
    else:
        raise NotTested(f'unknown state {state}')
    time.sleep(2)  # The board has read the new state.


def typed(w, view, line, host):
    """A line in the member's own terminal; on the built-in host the board stays in that terminal."""
    if host != 'pty':
        w.type(w.identity('worker')['pane'], line)
        return
    view.zoom('READY claude')
    time.sleep(1)
    view.send(line + '\r')


def ended(w, view, first, host):
    typed(w, view, '/exit', host)
    if host == 'pty':
        view.wait(ENDED)
        time.sleep(2)  # Since then keys typed across the end choose nothing.
    until('the agent to end', lambda: not running(w, first))


def shell(w, view, host='pty'):
    if host != 'pty':
        return  # In tmux the shell of the pane is there already.
    view.send('s')
    view.wait('○ shell')
    time.sleep(1.5)


def running(w, agent):
    return any(a['pid'] == agent['pid'] for a in w.agents())


def stopped(agent):
    return subprocess.run(['ps', '-o', 'stat=', '-p', str(agent['pid'])], capture_output=True, text=True).stdout.strip().startswith('T')


def dialog(view):
    """The text of the box that is open on the board."""
    lines = view.lines()
    top = next((i for i, line in enumerate(lines) if re.search(r'[╭┌]', line)), None)
    if top is None:
        return ''
    at = re.search(r'[╭┌]', lines[top]).start()
    end = next((i for i in range(top, len(lines)) if lines[i][at:at + 1] in '╰└' and lines[i][at:at + 1]), len(lines) - 1)
    return '\n'.join(line[at:].rstrip() for line in lines[top:end + 1])


def agree(view, mouse=False, seconds=8):
    """Says yes to a question that starts on Cancel ("End it …", "Reset …"); returns what it said, or '' without one."""
    asks = re.compile(r'^│ (›| ) (End it[^│]*?|Reset[^│]*?)  ', re.M)
    if not reached('the question', lambda: asks.search(dialog(view)), seconds):
        return ''
    said, label = dialog(view), asks.search(dialog(view))[2].strip()
    if mouse:
        row = max(n for n, line in enumerate(view.lines(), 1) if re.search(r'│ [› ] ' + re.escape(label), line))  # The title may have the same words.
        view.clicked(view.lines()[row - 1].index(label) + 1, row)
        return said
    for _ in range(4):
        if '› ' + label in dialog(view):
            break
        view.send('\x1b[B', .4)
    view.send('\r', 1)
    if '› ' + label in dialog(view):  # A question that has just opened ignores Enter for a moment, so that typing does not answer it.
        print('     the question took the second Enter only', flush=True)
        view.send('\r', 1)
    return said


def new_shell(view, name):
    view.send('n', 1)
    view.send(name + '\t', .5)
    for _ in range(9):
        if 'plain shell' in dialog(view):
            break
        view.send('\x1b[C', .3)
    column, row = view.find('Create ')
    view.clicked(column + 1, row)
    until('the new terminal', lambda: '••• Actions' not in view.text(), 20)  # The board opens it.
    time.sleep(1.5)


def choose(view, name):
    view.member = name
    for key in ('\x1b[H', *['\x1b[B'] * 30):
        view.send(key, .25)
        if view.selected():
            return
    raise NotTested(f'{name} cannot be selected:\n{view.text()[:2500]}')
