"""QA-111: create a squad and add members on the board. The steps are tui-claude-13's, from #8834."""
import json, os, re, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Failed, NotTested, Terminal, main, until

HOME, UP, DOWN, RIGHT, ESCAPE = '\x1b[H', '\x1b[A', '\x1b[B', '\x1b[C', '\x1b'


class Screen(Terminal):
    def sees(self, pattern, what, seconds=12, fault=NotTested):
        try:
            return until(what, lambda: re.search(pattern, self.text(), re.M), seconds, fault)
        except fault as error:
            raise fault(f'{error}, no /{pattern}/:\n{self.text()[:3500]}')

    def choose(self, pattern, key, what):
        """Presses a key until the wanted choice is marked."""
        for _ in range(12):
            if re.search('›' + pattern, self.text()):
                return
            self.send(key, .2)
        raise NotTested(f'{what}:\n{self.text()[:3500]}')

    def select(self, pattern):
        self.send(HOME, .3)
        for _ in range(30):
            row = next((line for line in self.lines() if line.startswith('▌')), '')
            if re.search(pattern, row):
                return
            self.send(DOWN, .2)
        raise NotTested(f'no row {pattern}:\n{self.text()[:3500]}')

    def select_agent(self, name):
        self.select('[▸▾] product')
        if re.search('^▌▸', self.text(), re.M):
            self.send(RIGHT)
            self.sees('^▌▾ product', 'the squad to unfold')
        self.select(name)


def board(w):
    """A squad with one agent; three more agents are free. None of them is saved."""
    w.must('config', 'set', 'user.name', 'qa-person', '--global')
    w.free = ('auth-fix', 'helper', 'late')
    for name in w.free:
        pane = w.pane()
        w.must('add', pane, name, env={'TMUX': f'{w.server}/tmux.sock,{w.tmux("display-message", "-p", "#{pid}")},0'})
    w.must('ops', 'squad', 'init', 'product')
    w.must('ops', 'squad', 'add', 'auth-fix', '--squad', 'product')
    return lambda: opened(w)


def opened(w):
    view = Screen(w, 'tmt', 'ops', 'ui', rows=43, cols=150)
    view.sees('[▸▾] product', 'the board')
    if 'Got it' in view.text():  # The first start explains the key that leaves a terminal.
        view.send('\r')
        until('the first explanation to close', lambda: 'Got it' not in view.text())
    return view


def members(w, squad):
    code, out = w.tmt('room', 'show', f'squad-{squad}', '--json')
    return None if code else sorted(name for name in w.free if (w.identity(name) or {}).get('id') in json.loads(out)['room']['memberIds'])


def settled(w, squad, wanted, seconds=6):
    try:
        until('the squad', lambda: members(w, squad) == wanted, seconds, Failed)
    except Failed:
        pass
    return members(w, squad)


def create(w):
    """N, a name, Tab, Enter; then the lead and the member are typed straight away."""
    view = board(w)()
    view.send('N')
    view.sees('Squad name', 'the form')
    for text, following in (('alpha', r'Lead \(optional'), ('helper', r'Member \(tmt/agent'), ('late', None)):
        view.send(text)
        view.sees(f'› {text}', f'the typed {text!r} in the field', 3, Failed)
        view.send('\t')
        view.sees('›Review', 'Tab to reach Review')
        view.send('\r')
        if following:
            view.sees(following, 'the next step')
    time.sleep(.6)
    if '›Create squad' not in view.text():
        view.send('\t', .3)
        view.send('\r')
    view.sees('›Create squad|Create squad.*Cancel', 'the last question', fault=Failed)
    view.send('\r')
    w.check(settled(w, 'alpha', ['helper', 'late'], 10) == ['helper', 'late'], 'the squad has the lead and the member that were typed', (members(w, 'alpha'), view.text()[:2500]))


def add(w):
    """Someone else joins between the question and the answer."""
    view = board(w)()
    view.select('[▸▾] product')
    view.send('e')
    view.sees('Add member', 'the squad menu')
    view.choose(r'\s*Add member', DOWN, 'no Add member in the menu')
    view.send('\r')
    view.sees(r'Member \(|Add to product', 'the form')
    view.send('late', .5)
    view.send('\r')
    view.sees(r'›Add member\s+Cancel|›(Apply|Add)\b.*Cancel', 'the question')
    w.must('ops', 'squad', 'add', 'helper', '--squad', 'product')
    view.send('\r')
    w.check(settled(w, 'product', ['auth-fix', 'helper', 'late']) == ['auth-fix', 'helper', 'late'], 'both are in the squad', (members(w, 'product'), view.text()[:2500]))


def join(w):
    """An agent that is not saved joins a second squad."""
    start = board(w)
    w.must('ops', 'squad', 'init', 'beta')
    view = start()
    view.sees('[▸▾] beta', 'the second squad')
    view.select_agent('auth-fix')
    view.send('m')
    view.sees('Tab squads', 'the agent to be lifted')
    view.send('\t')
    view.choose(r'[^│\n]*beta', DOWN, 'beta cannot be chosen')
    view.send('\r')
    view.sees('Also join', 'the question Move or Also join')
    view.choose('Also join', RIGHT, 'Also join cannot be chosen')
    view.send('\r')
    w.check(settled(w, 'beta', ['auth-fix']) == ['auth-fix'], 'the agent is in both squads', (members(w, 'beta'), view.text()[:2500]))
    w.check(members(w, 'product') == ['auth-fix'], 'and stays in the first', members(w, 'product'))


def new(w):
    """`n` after an unfinished Edit opens an empty New agent form."""
    view = board(w)()
    view.select_agent('auth-fix')
    view.send('e')
    view.sees('Edit', 'the Edit form')
    time.sleep(.5)
    view.send('x', .4)
    view.send(ESCAPE, .8)
    view.select('[▸▾] product')
    view.send('n')
    view.sees('New agent|Edit (agent|auth-fix)', '`n` to open a form')
    time.sleep(.6)
    w.check(re.search(r'╭[^\n]*New agent', view.text()), '`n` opens New agent', re.findall('╭ [^─\n]*', view.text()))


if __name__ == '__main__':
    main({'create': create, 'add': add, 'join': join, 'new': new}, __doc__)
