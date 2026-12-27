"""QA-424: the board and Rex: z shows a member, New member chooses a Rex session, Settings says how a host stands.

Needs Rex and QA_CLI, as QA-130; the Rex server is the case's own, without the Rex app. The app puts
REX_SERVER in each pane and a bare server does not, so the case sets it where the board runs."""
import json, os, re, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from rex_world import RexWorld, W, Failed, NotTested, until
from world import Terminal
import approve_driver, restore_elsewhere  # Beside this file.


class InRex:
    """The board in a pane of the private Rex."""
    def __init__(self, w):
        self.w, self.pane = w, w.block()
        w.rtype(self.pane, f"export REX_SERVER='{w.url()}'; tmt ops ui")
        opened(self)

    def text(self):
        return self.w.rscreen(self.pane)

    def key(self, name):
        self.w.rex('send-key', '-b', self.pane, name)

    def type(self, text):
        self.w.rex('send', '-b', self.pane, text)


class InTerminal:
    """The board in an ordinary terminal."""
    KEYS = {'enter': '\r', 'tab': '\t', 'esc': '\x1b', 'down': '\x1b[B', 'up': '\x1b[A', 'right': '\x1b[C', 'home': '\x1b[H'}

    def __init__(self, w):
        self.w, self.view = w, Terminal(w, 'tmt', 'ops', 'ui', rows=30, cols=100)
        opened(self)

    def text(self):
        return self.view.text()

    def key(self, name):
        self.view.send(self.KEYS[name])

    def type(self, text):
        self.view.send(text)


def sees(board, pattern, what, fault=NotTested, seconds=10):
    try:
        return until(what, lambda: re.search(pattern, board.text(), re.M), seconds, fault)
    except fault as error:
        raise fault(f'{error}, no /{pattern}/:\n{board.text()[:3000]}')


def opened(board):
    sees(board, 'SQUAD / AGENT|Got it', 'the board')
    time.sleep(1)
    if 'Got it' in board.text():
        board.key('enter')
        until('the first explanation to close', lambda: 'Got it' not in board.text())


def to(board, pattern, key='down', most=14):
    """Presses a key until the marked row is the wanted one."""
    for _ in range(most):
        if re.search(pattern, board.text(), re.M):
            return
        board.key(key)
        time.sleep(.35)
    raise NotTested(f'no /{pattern}/:\n{board.text()[:3000]}')


def begin(w, approved=True, running=True):
    w.must('config', 'set', 'user.name', 'qa-person', '--global')
    w.start_rex()
    w.rprivate()
    if approved:
        restore_elsewhere.approve(w)
    w.must('ops', 'squad', 'init', 'product')
    if not running:
        w.stop_rex()


def member(w, name, session):
    pane = w.block(session)
    w.rtype(pane, f'tmt run --save {name} claude')
    until(f'{name} to start', lambda: w.agent(name), 20)
    w.must('ops', 'squad', 'add', name, '--squad', 'product')
    return pane


def on_screen(w, session='work'):
    """The pane that Rex shows in a session."""
    said = json.loads(w.rex('window', 'ls', '-s', session, '--json'))
    return next(x['focused_block_id'] for x in said['windows'] if x['window_id'] == said['active_window_id'])


def tabs(w, session):
    if session not in sessions(w):
        return []
    return json.loads(w.rex('window', 'ls', '-s', session, '--json'))['windows']


def sessions(w):
    return sorted(s['name'] for h in json.loads(w.must('host', 'ls', '--json'))['hosts'] if h['host'] == 'rex' for s in h['status']['sessions'])


def focus(w):
    begin(w)
    near, far = member(w, 'worker', 'work'), member(w, 'away', 'other')
    w.block('other')  # Another tab, so that a wrong focus in that session would be seen.
    board = InRex(w)
    before, there = on_screen(w), on_screen(w, 'other')
    if near == before:
        raise NotTested('the member is on the screen already')
    board.key('down'); board.key('right')
    to(board, r'^▌.*─ worker')
    board.type('z')
    try: until('Rex to show the member', lambda: on_screen(w) == near, 8, Failed)
    except Failed: pass
    w.check(on_screen(w) == near, '`z` shows a member of the same session', board.text()[-600:])
    to(board, r'^▌.*─ away', 'up')
    board.type('z')
    sees(board, 'another Rex session', 'the reason', Failed)
    time.sleep(1)
    w.check((on_screen(w), on_screen(w, 'other')) == (near, there), 'for a member of another session nothing moves, and the board says where it is')
    w.check(len(w.agents()) == 2 and not w.turns(), 'nobody was typed to')


def form(board, name):
    board.key('down')
    to(board, '^▌▸ product')
    board.type('n')
    sees(board, 'New agent', 'the form')
    board.type(name)
    board.key('tab')
    sees(board, f'Name +{name}', 'the name')
    if not re.search(r'AI tool +claude +▾', board.text()):
        board.type('claude')
    to(board, '▌More', 'tab')
    board.key('right')
    sees(board, r'[│▌]\s*Host +', 'the folded fields')
    to(board, '▌Host')


def create(board):
    for _ in range(12):  # A plain screen does not show which button is chosen: the first Tab after the last field.
        if '│▌' not in board.text():
            return board.key('enter')
        board.key('tab')
        time.sleep(.35)
    raise NotTested(f'no way to Create:\n{board.text()[:3000]}')


def new(session=None):
    def case(w):
        begin(w)
        member(w, 'worker', 'work'); w.block('other')
        board = InRex(w)
        form(board, 'fresh')
        w.check(re.search(r'▌Host +Rex', board.text()) and re.search(r'Session +product', board.text()), 'a board in Rex offers Rex, and the squad as the session', board.text()[:2500])
        if session:
            board.key('down')
            sees(board, '▌Session', 'the field')
            board.key('enter')
            time.sleep(.6)
            w.check(all(re.search(rf'\b{name}\b', board.text()) for name in ('other', 'work')), 'the list has the sessions of Rex', board.text()[:2500])
            board.type(session)
            time.sleep(.5)
            board.key('enter')
            sees(board, f'Session +{session}', 'the chosen session', Failed)
        wanted = session or 'product'
        before = len(tabs(w, wanted))
        create(board)
        try: until('fresh to start', lambda: w.agent('fresh'), 25, Failed)
        except Failed as error: raise Failed(f'{error}\n{board.text()[:3000]}')
        w.check(len(w.agents()) == 2, 'the member starts once', w.agents())
        w.check(len(tabs(w, wanted)) == before + 1, f'in a new tab of the session {wanted}', tabs(w, wanted))
        w.check(sessions(w) == sorted({'work', 'other', wanted}), 'no other session was made', sessions(w))
        w.must('talk', 'fresh', 'for fresh only', '--detach')
        try: until('the message', lambda: w.deliveries('for fresh only'), 12, Failed)
        except Failed: pass
        w.check([t['session'] for t in w.turns() if 'for fresh only' in t['text']] == [w.agent('fresh')['session']], 'and it gets its own message, once')
    return case


def hosts(board):
    board.type(',')
    sees(board, 'Settings', 'the settings')
    to(board, '› Hosts')
    board.key('enter')
    sees(board, 'On this computer', 'the hosts')
    board.key('home')
    to(board, '› Rex')


def rex_row(board):
    return next((line for line in board.text().splitlines() if '› Rex' in line), '')


def stopped(w):
    begin(w, running=False)
    board = InTerminal(w)
    hosts(board)
    w.check('Not running' in rex_row(board) and 'driver approved' in rex_row(board) and 'Open Rex' in board.text(), 'a stopped Rex is shown as stopped, with the next step', board.text())
    w.check(not os.path.exists(w.sock) or w.rex('ls', may_fail=True) is None, 'and looking does not start it')
    w.start_rex()
    board.type('r')
    sees(board, r'› Rex.*✓ Running', '`r` to see the started Rex', Failed)
    w.check('driver approved' in rex_row(board), 'after Rex is open, `r` shows it running', board.text())


def unapproved(w):
    begin(w, approved=False)
    board = InTerminal(w)
    hosts(board)
    w.check('not approved' in rex_row(board) and 'tmt driver install rex' in board.text(), 'a driver nobody approved is shown as such, with the command', board.text())
    w.check('unapproved' in w.must('host', 'ls'), 'and looking approves nothing', w.must('host', 'ls'))
    said = approve_driver.says(Terminal(w), 'tmt driver install rex --yes')
    w.check('ended: 0' in said, 'the command that the board names approves it', said)
    board.type('r')
    try: sees(board, r'› Rex.*✓ Running', '`r` to see the approval', Failed)
    except Failed: pass
    w.check('driver approved' in rex_row(board) and 'Running' in rex_row(board), 'then `r` shows Rex ready', board.text())


def stops(w):
    """Rex ends while the form is open."""
    begin(w)
    member(w, 'worker', 'work')
    board = InTerminal(w)
    form(board, 'fresh')
    if not re.search(r'▌Host +Rex', board.text()):
        board.key('enter'); time.sleep(.5); board.type('Rex'); time.sleep(.5); board.key('enter')
        sees(board, r'Host +Rex', 'Rex as the host')
    w.stop_rex()
    until('the agents to end', lambda: not w.agents(), 10)
    create(board)
    sees(board, 'Open Rex', 'the reason', Failed)
    time.sleep(2)
    w.check(not w.agent('fresh') and w.identity('fresh') is None, 'nothing starts and no name is taken', w.must('ls'))
    w.check(re.search(r'Name +fresh', board.text()), 'the form is still there with what was typed', board.text()[:2500])


VARIANTS = {'focus': focus, 'new-default': new(), 'new-chosen': new('other'), 'new-typed': new('dev.2'),
            'stopped': stopped, 'unapproved': unapproved, 'stops-under-the-form': stops}

if __name__ == '__main__':
    W.World = RexWorld
    W.main(VARIANTS, __doc__)
