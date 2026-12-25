"""QA-163 to QA-168: places where a person was stuck, from the inventory of #9084. Each one asks for the same: the
person reads what happened, and the step that is offered works. The steps are tui-claude-18's and tui-claude-16's."""
import os, re, signal, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from member_states import dialog, member_in, new_shell, reached, running, session, shows
from world import Board, NotTested, Terminal, main, until


def row(view, name='worker'):
    return next((line for line in view.lines() if re.search(r'[├└]─ \S*' + name + r'\b', line)), '')


def supervisor(w):
    """The process that holds the terminal of a built-in member."""
    found = [pid for pid, line in w.programs().items() if ' __pty-serve ' in line and ' worker' in line]
    if len(found) != 1:
        raise NotTested(f'{len(found)} terminals of the member: {w.programs()}')
    return found[0]


# QA-163 ---------------------------------------------------------------------------------------

def reset(state):
    """Session menu, "Reset terminal…": says what it ends, and leaves an ended member that can be resumed."""
    def case(w):
        view, first = member_in(w, 'shell' if state == 'shell' else 'idle')
        view.send('z', 2)
        if state == 'silent':
            os.kill(supervisor(w), signal.SIGSTOP)
            w.check(shows(view, 'no answer', 10), 'the bar says within 10 s that the terminal does not answer', view.lines()[0].strip())
        column, line = view.find('Session')
        view.clicked(column, line)
        time.sleep(1)
        if not w.check('Reset terminal' in view.text(), 'the session menu offers to reset the terminal', view.text()[:1200]):
            return
        column, line = view.find('Reset terminal')
        view.clicked(column + 1, line)
        time.sleep(1)
        said = dialog(view)
        w.check(re.search('end|stop', said), 'and says before what will end', said or view.text()[:800])
        view.send('\r', 1)
        w.check(shows(view, 'ended', 20), 'then the member has ended', view.text()[:800])
        w.check((w.identity('worker') or {}).get('session') == first['session'], 'and keeps its conversation')
        view.clicked(view.find('Resume')[0] + 1, view.find('Resume')[1])
        agent = reached('the agent', lambda: session(w, 'worker'), 20)
        w.check(agent and agent['session'] == first['session'] and w.identity('worker')['host'] == 'pty', 'Resume brings it back on the same host', view.text()[:800])
        w.check(len(w.agents()) == 1, 'once', len(w.agents()))
    return case


# QA-164 ---------------------------------------------------------------------------------------

def sign_in(action):
    """A new member whose agent waits for a sign-in: TMT started this program, so TMT can end it."""
    def case(w):
        open(w.home + '/signin', 'w').close()
        w.must('run', '--host', 'pty', '--save', 'worker', 'claude')
        waits = lambda: [pid for pid, line in w.programs().items() if line.startswith(w.bin + '/claude')]
        old = until('the agent at its sign-in', waits)
        time.sleep(3)
        said = []
        if action == 'restart':
            os.unlink(w.home + '/signin')
            said.append(w.tmt('restart', 'worker')[1])
            w.check(reached('the new start', lambda: [a for a in w.agents() if a['pid'] not in old], 25), 'after the sign-in `tmt restart` starts the agent again', '\n'.join(said) + w.tmt('ls')[1])
        else:
            said.append(w.tmt('stop', 'worker')[1])
            if action == 'delete':
                said.append(w.tmt('rm', 'worker', '--force')[1])
                w.check(w.identity('worker') is None, 'the member can be stopped and deleted', '\n'.join(said))
        w.check(reached('the program to end', lambda: old[0] not in w.programs(), 10), f'the program at the sign-in has ended after `tmt {"restart" if action == "restart" else "stop"}`', '\n'.join(said))
    return case


def first_question(word, host='pty'):
    """The board says what the agent asks before its first conversation, and `z` goes there."""
    def case(w):
        with open(w.home + '/signin', 'w') as file:
            file.write(word)
        if host == 'pty':
            w.must('run', '--host', 'pty', '--save', 'worker', 'claude')
        else:
            w.type(w.pane(), 'tmt run --save worker claude')
        until('the agent at its question', lambda: [pid for pid, line in w.programs().items() if line.startswith(w.bin + '/claude')])
        w.squad('qa', 'worker')
        view = Board(w, 'worker')
        w.check(reached('the row', lambda: '◆ ' + word in row(view), 20), f'the row says "{word}"', row(view)[:120])
        view.send('z', 3)
        asked = 'Do you trust' if word == 'trust' else 'Select login method'
        w.check(shows(view, asked, 5), 'and z opens the terminal at the question', view.text()[:1200])
    return case


# QA-165 ---------------------------------------------------------------------------------------

def split_window(by):
    """The member's pane is not the active one of its window, and somebody else looks at that window."""
    def case(w):
        view, first = member_in(w, 'idle', 'tmux')
        pane = w.identity('worker')['pane']
        w.tmux('split-window', '-t', pane, 'cat')
        socket = w.tmux('display-message', '-p', '#{socket_path}')
        Terminal(w, 'tmux', '-u', '-S', socket, 'attach-session', '-t', '=team', rows=30, cols=100)
        look = lambda what: w.tmux('list-clients', '-f', '#{==:#{session_name},team}', '-F', what)
        until('the other client', lambda: look('#{client_width}') == '100')
        w.tmux('select-window', '-t', pane)
        seen = lambda: look('#{window_id} #{pane_id} #{client_width} #{window_width}x#{window_height}')
        before = seen()
        view.send('z')
        w.check(shows(view, 'Show it', 15), 'the board asks before it changes the active pane', view.text()[:1200])
        w.check(seen() == before, 'and nothing has changed for the other client', f'{before} / {seen()}')
        view.send('no answer', 1)
        w.check(seen() == before, 'typing is no answer', seen())
        if by == 'mouse':
            view.clicked(view.find('Show it')[0] + 1, view.find('Show it')[1])
        else:
            view.send('\r')
        w.check(shows(view, 'READY claude', 10), 'after the yes the terminal opens', view.text()[:1200])
        window, active, *size = seen().split()
        w.check(active == pane and [window, *size] == [before.split()[0], *before.split()[2:]], 'the pane is the active one; window and size stay', f'{before} / {seen()}')
        view.send('typed after z\r')
        w.check(w.took(first['session'], 'typed after z'), 'and what is typed arrives once')
        os.kill(view.pid, signal.SIGKILL)
        w.check(reached('the end of the view', lambda: w.tmux('list-sessions', '-F', '#{session_name}') == 'team', 10), 'a board that crashes leaves no session behind', w.tmux('list-sessions'))
        w.check(running(w, first), 'and the agent works on')
    return case


def tmux_from_outside(w):
    """`z` on a member in tmux while the board is in an ordinary terminal."""
    view, first = member_in(w, 'idle', 'tmux')
    view.send('z', 3)
    text = view.text()
    opened = 'READY claude' in text
    told = re.search(r'tmux.*attach|tmt attach|tmt focus', text)
    w.check(opened or told, 'the terminal opens, or the board says why not and names a command', text[-1200:])
    if opened:
        view.send('typed after z\r')
        w.check(w.took(first['session'], 'typed after z'), 'and what is typed arrives once')


# QA-166 ---------------------------------------------------------------------------------------

def terminal_gone(way):
    """The terminal of a built-in member is gone, as after a reboot."""
    def case(w):
        view, first = member_in(w, 'idle')
        os.kill(supervisor(w), signal.SIGKILL)
        until('the agent to end', lambda: not running(w, first))
        w.check(reached('the row', lambda: 'ended' in row(view), 15), 'the row says that the member has ended', row(view)[:120])
        if way == 'open':
            view.send('z', 2)
            if not w.check('Resume' in view.text(), 'z opens the member and offers Resume', view.text()[:1500]):
                return
            view.send('\r')
        else:
            view.send('e', 1.5)
            for _ in range(12):
                if 'Restart' in dialog(view) and '▌' not in dialog(view):
                    break
                view.send('\t', .3)
            view.send('\r')
        agent = reached('the agent', lambda: session(w, 'worker'), 25)
        w.check(agent and agent['session'] == first['session'], 'the same conversation works again', view.text()[:1500])
        known = w.identity('worker')
        w.check(known['host'] == 'pty', 'the member is still in the built-in terminal', known)
    return case


# QA-167 ---------------------------------------------------------------------------------------

def restart_says(state, host='pty'):
    """`tmt restart` of a member that cannot be restarted now: either it works, or this command says that it did not."""
    def case(w):
        if state == 'silent':
            view, first = member_in(w, 'idle')
            os.kill(supervisor(w), signal.SIGSTOP)
        elif state == 'forgotten':
            view, first = member_in(w, 'ended', host)
            for folder, _, files in os.walk(w.home + '/.claude/projects'):
                for name in files:
                    os.unlink(f'{folder}/{name}')
        else:
            view, first = member_in(w, state, host)
        code, said = w.tmt('restart', 'worker', timeout=60)
        fresh = lambda: (a := session(w, 'worker')) and a['pid'] != first['pid']
        worked = reached('the new start', fresh, 25)
        print(f'     exit {code}: {said.strip()[:300]}')
        if code == 0:
            w.check(worked, 'after ✓ and exit 0 the member runs again', f'{said}\n{w.tmt("ls")[1]}')
        else:
            w.check(not worked and re.search(r'tmt \w+|exit|fg', said), 'a refusal names a next step', said)
            w.check('✓' not in said, 'and has no ✓', said)
    return case


# QA-168 ---------------------------------------------------------------------------------------

def rename(who, host='pty', command='tmt name third'):
    """The agent, or the person in a plain-shell member, gives the member another name from inside."""
    def case(w):
        view, first = member_in(w, 'idle', host)
        name = 'worker'
        if who == 'shell':
            new_shell(view, 'terminal')
            name = 'terminal'
            view.send(f'{command} >"$HOME/said" 2>&1; echo $? >>"$HOME/said"\r', 4)
        else:
            w.must('talk', 'worker', 'control', '--detach')
            until('control', lambda: w.deliveries('control'))
            line = f'sh:{command} >"{w.home}/said" 2>&1; echo $? >>"{w.home}/said"'
            if host == 'tmux':
                w.type(w.identity('worker')['pane'], line)
            else:
                view.send('z', 2)
                view.send(line + '\r')
            time.sleep(4)
        with open(w.home + '/said') as file:
            said = file.read()
        renamed = said.strip().endswith('0') and w.identity('third') and not w.identity(name)
        w.check(renamed or 'tmt mv' in said, f'`{command}` inside the member renames it, or names the command that does', said)
        if who == 'agent':
            w.check((w.identity('third') or w.identity('worker'))['session'] == first['session'], 'and it keeps its conversation')
    return case


if __name__ == '__main__':
    main({'reset-idle': reset('idle'), 'reset-shell': reset('shell'), 'reset-silent': reset('silent'),
          'signin-stop': sign_in('stop'), 'signin-delete': sign_in('delete'), 'signin-restart': sign_in('restart'),
          'signin-open': first_question('sign-in'), 'signin-open-tmux': first_question('sign-in', 'tmux'),
          'trust-open': first_question('trust'), 'trust-open-tmux': first_question('trust', 'tmux'),
          'z-on-tmux': tmux_from_outside, 'z-in-split-keys': split_window('keys'), 'z-in-split-mouse': split_window('mouse'), 'gone-open': terminal_gone('open'), 'gone-restart': terminal_gone('restart'),
          'restart-idle': restart_says('idle'), 'restart-shell': restart_says('shell'), 'restart-silent': restart_says('silent'), 'restart-forgotten': restart_says('forgotten'),
          'restart-paused': restart_says('paused'), 'restart-paused-tmux': restart_says('paused', 'tmux'),
          'rename-agent': rename('agent'), 'rename-shell': rename('shell'), 'rename-tmux': rename('agent', 'tmux'), 'rename-mv': rename('agent', 'pty', 'tmt mv worker third')}, __doc__)
