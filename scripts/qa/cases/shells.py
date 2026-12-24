"""QA-139: the shell in a member's terminal: after its agent ended, or as a member without an agent. It is the
person's own shell, and TMT's commands work in it, in the same place."""
import os, re, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from member_states import board, dialog, ended, new_shell, reached, session, shell, shows
from world import main, until


def opened(w, kind):
    """A shell in the terminal of a member that the board shows: (view, member, the agent before)."""
    w.env['SHELL'] = '/bin/zsh'
    with open(w.home + '/.zshrc', 'w') as start:
        start.write('export FROM_ZSHRC=yes\nPROMPT="ZSHRC> "\n')
    w.members_of_qa = []
    view = board(w)
    first = w.agent('worker')
    w.must('talk', 'worker', 'first turn', '--detach')
    until('the first turn', lambda: w.turns(first['session']))
    if kind == 'after':
        ended(w, view, first, 'pty')
        shell(w, view)
        return view, 'worker', first
    new_shell(view, 'terminal')
    return view, 'terminal', None


def typed(view, line, pause=1.0):
    view.send(line + '\r', pause)


def starts(kind):
    def case(w):
        view, _, _ = opened(w, kind)
        typed(view, 'print -r -- "$ZSH_VERSION|$FROM_ZSHRC" >"$HOME/seen"')
        seen = reached('the answer', lambda: os.path.exists(w.home + '/seen') and open(w.home + '/seen').read().strip(), 5)
        w.check(seen and seen.endswith('|yes') and seen != '|yes', "it is the person's shell, zsh, and it read .zshrc", seen or view.text()[:1200])
    return case


def command(kind, line, by_hand=False):
    def case(w):
        view, name, first = opened(w, kind)
        others = {a['pid'] for a in w.agents()}
        line_here = line.format(name=name)
        if by_hand:
            started = view.text().count('READY claude')
            typed(view, 'claude')
            until('the agent that the person started', lambda: view.text().count('READY claude') > started)
            hand = re.findall(r'READY claude pid=(\d+) startup session=([0-9a-f-]+)', view.text())[-1]
            time.sleep(1)
        typed(view, line_here)
        if by_hand:
            # Started without TMT, so TMT may learn its conversation later; the name and the messages work at once.
            agent = shows(view, 'Bound saved identity', 15) and {'session': hand[1]}
        else:
            agent = reached('the agent', lambda: (a := session(w, name)) and a['pid'] not in others and a, 20)
        if not w.check(agent, f'`{line_here}` makes the member work again in this terminal', view.text()[:1500]):
            return
        if 'resume' in line:
            w.check(agent['session'] == first['session'], 'with the conversation that it had', agent['session'])
        w.check(w.identity(name)['host'] == 'pty', 'the member stays in the built-in host', w.identity(name))
        time.sleep(1)
        typed(view, 'typed after it')
        w.check(w.took(agent['session'], 'typed after it'), 'and what is typed next in the same view arrives once', view.text()[:1200])
        code, out = w.tmt('talk', name, 'a message after it', '--detach')
        w.check(code == 0 and reached('the message', lambda: w.deliveries('a message after it'), 10), 'and a message reaches it', out)
    return case


def whoami(kind):
    def case(w):
        view, name, _ = opened(w, kind)
        typed(view, 'tmt whoami >"$HOME/who" 2>&1', 3)
        with open(w.home + '/who') as said:
            who = said.read()
        w.check(name in who and 'error' not in who, '`tmt whoami` names the member', who)
    return case


def bar(w):
    view, _, first = opened(w, 'after')
    top = view.lines()[0]
    if not w.check('Resume' in top, 'the bar over the shell has a way back to the agent', top.strip()):
        return
    column, row = view.find('Resume')
    view.clicked(column + 1, row)
    if shows(view, ('end the shell', 'Resume here'), 2):
        view.send('\r')
    agent = reached('the agent', lambda: session(w, 'worker'), 20)
    w.check(agent and agent['session'] == first['session'], 'and a click on it starts the same conversation in this terminal', view.text()[:1200])


def one(w):
    """Restart one member from its Actions."""
    w.members_of_qa = []
    view = board(w)
    first = w.agent('worker')
    view.clicked(*view.find('••• Actions'))
    time.sleep(1)
    near = [row for row in dialog(view).splitlines()[:14] if 'Restart' in row]
    if not w.check(near, 'the Actions of a member offer Restart near the top', dialog(view)):
        return
    column, row = view.find(near[0].strip('│ ›').split('  ')[-1].strip())
    view.clicked(column + 1, row)
    time.sleep(1)
    if 'Restart' in dialog(view):
        column, row = view.find(' Restart ')
        view.clicked(column + 2, row)
    agent = reached('the new start', lambda: (a := session(w, 'worker')) and a['pid'] != first['pid'] and a, 30)
    w.check(agent and agent['session'] == first['session'], 'and it starts this member again with its conversation', view.text()[:2000])


if __name__ == '__main__':
    main({'start-files': starts('after'), 'start-files-new': starts('new'), 'whoami': whoami('after'), 'whoami-new': whoami('new'),
          'resume': command('after', 'tmt resume'), 'resume-name': command('after', 'tmt resume {name}'),
          'run': command('after', 'tmt run {name} claude'), 'run-new': command('new', 'tmt run {name} claude'),
          'this': command('after', 'sh:tmt this {name}', True), 'this-new': command('new', 'sh:tmt this {name}', True),
          'bar': bar, 'restart-one': one}, __doc__)
