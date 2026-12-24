"""QA-170: a read mark that TMT cannot store stops neither a reload, a jump to a member nor a quit, and is not lost."""
import os, re, sqlite3, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Board, Failed, NotTested, Terminal, main, until

# In front of the real tmt: while the file `silent` exists, a read mark gets no answer.
SILENT = '''#!/bin/sh
[ "$*" = api ] || exec "{tmt}" "$@"
request=$(cat)
case "$request" in *requests.ack*) echo asked >>"{root}/asked"; [ ! -e "{root}/silent" ] || exec sleep 60 ;; esac
printf '%s\\n' "$request" | "{tmt}" api
'''


class Direct(Board):
    """The board with a stand-in for Core, which `tmt ops ui` would replace with the real one."""

    def __init__(self, world, member):
        Terminal.__init__(self, world, 'tmt-ops', 'ui')
        self.member = member
        self.wait('Actions')
        self.select()


def unread(w):
    """How many answers the store still holds as unread for the person."""
    return w.query('''SELECT count(*) FROM request_attempts a JOIN identities i ON i.id = a.originator_identity_id
        LEFT JOIN request_attention_identities t ON t.identity_id = i.id
        WHERE i.name = 'qa-person' AND a.attention_revision > max(a.attention_acknowledged_revision, coalesce(t.acknowledged_through, 0))''')[0][0]


def reached(what, ready, seconds):
    try:
        return bool(until(what, ready, seconds, Failed))
    except Failed:
        return False


def resume_here(board):
    """Ends the board for the member's command, as a person does: Session in Actions, Resume here, Continue."""
    column, row = board.find('worker')
    board.clicked(column + 1, row, button=2)
    board.wait('Enter runs')
    for _ in range(60):
        if re.search('› *Member session', board.text()):
            break
        board.send('\x1b[B', .15)
    board.send('\r')
    board.wait('Launch preset:', 20)
    board.send('\x1b[H\x1b[B', .5)
    board.wait('› Resume here')
    board.send('\r')
    board.wait('The board closes here')
    board.send('\x1b[F', .5)
    board.send('\r')


def case_of(trouble, end):
    def case(w):
        w.member('worker', 'claude', 'pty')
        w.squad('qa', 'worker')
        shim = w.root + '/core'
        with open(shim, 'w') as program:
            program.write(SILENT.format(tmt=w.bin + '/tmt', root=w.root))
        os.chmod(shim, 0o755)
        w.must('talk', 'worker', 'a question 問題', '--detach')
        until('the answer', lambda: unread(w) == 1)
        if end == 'jump':
            w.must('stop', 'worker')
            until('the end of the agent', lambda: not w.agents())
        if trouble == 'silent':
            w.env['TMT_EXECUTABLE'] = shim
        board = Direct(w, 'worker') if trouble == 'silent' else Board(w, 'worker')
        board.wait('1 unread', 20)
        lock = None
        if trouble == 'locked':
            lock = sqlite3.connect(w.home + '/tmt/tmt.db', isolation_level=None, check_same_thread=False)
            lock.execute('BEGIN IMMEDIATE')
        else:
            open(w.root + '/silent', 'w').close()
        board.send('u')
        board.wait('a all read')
        time.sleep(1.2)  # A letter right behind another one is typing, not a shortcut (#8932).
        board.send('a')
        board.wait('Mark all unread answers read?')
        board.send('\r', 7)  # Longer than the board waits for one write.
        board.send('\x1b', .5)
        if unread(w) != 1:
            raise NotTested('control: the read mark is stored although TMT cannot store it')
        before = len(board.raw)
        if end == 'reload':
            w.touch_ops()
            done = reached('the reload', lambda: 'Board reloaded' in board.text() or board.ended, 30)
        elif end == 'jump':
            resume_here(board)
            done = reached('the command of the member', lambda: b'\x1b[?1049l' in bytes(board.raw[before:]), 20)
        else:
            board.send('q')
            done = reached('the end of the board', lambda: board.ended, 15)
        if lock:
            lock.execute('ROLLBACK')
            lock.close()
        elif os.path.exists(w.root + '/silent'):
            os.remove(w.root + '/silent')
        said = bytes(board.raw[before:]).decode('utf-8', 'replace').split('\x1b[?1049l')[-1]
        w.check(done, f'the board does it: {end}', board.text()[-900:])
        if end == 'reload':
            w.check(not board.ended, 'the board comes back', said[-900:])
        elif end == 'jump':
            w.check(reached('the agent', lambda: w.agents(), 25), 'the agent of the member runs in this terminal', said[-900:])
        else:
            code = os.waitstatus_to_exitcode(os.waitpid(board.pid, 0)[1])
            w.check(code == 0 and not said.strip(), 'the shell shows no error and exit code 0', f'{code}: {said[-900:]}')
        w.check('Unread update failed' not in said and 'API_UNAVAILABLE' not in said, 'no internal words', said[-900:])
        w.env['TMT_EXECUTABLE'] = w.bin + '/tmt'
        if end != 'reload':
            Board(w, 'worker')
        w.check(reached('the read mark', lambda: unread(w) == 0, 25), 'the read mark is stored afterwards, without a new action', unread(w))
        w.must('talk', 'worker', 'a later question 後來', '--detach')
        w.check(reached('the later answer', lambda: unread(w) == 1, 20), 'an answer that comes later is unread', unread(w))
    return case


if __name__ == '__main__':
    main({f'{trouble}-{end}': case_of(trouble, end) for trouble in ('locked', 'silent') for end in ('reload', 'jump', 'quit')}, __doc__)
