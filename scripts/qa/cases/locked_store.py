"""QA-187: another program holds TMT's store for a long time while a person opens the board, or while it is open.
The board says that it waits, q ends it at once, and it goes on by itself when the store is free."""
import os, sqlite3, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from member_states import reached
from world import Terminal, main

HELD = 12


class Locked:
    """Holds the store of this world as one long write does."""

    def __init__(self, w):
        self.path = w.home + '/tmt/tmt.db'

    def __enter__(self):
        self.store = sqlite3.connect(self.path, isolation_level=None, timeout=10)
        self.mode = self.store.execute('PRAGMA journal_mode').fetchone()[0]
        self.store.execute('BEGIN EXCLUSIVE')
        self.since = time.time()
        return self

    def __exit__(self, *_):
        self.store.execute('ROLLBACK')
        self.store.close()


def team(w):
    w.member('worker', 'claude', 'pty')
    w.squad('alpha', 'worker')


def shows(view):
    if 'Welcome' in view.text():
        view.send('\r', 1)  # The card of the first start covers the list; go on when it is gone.
        return False
    return 'alpha' in view.text()  # Its row is closed at first, so no member stands there.


def opened(w):
    return Terminal(w, 'tmt', 'ops', 'ui', rows=40, cols=150)


def quits(w, view, when):
    began = time.time()
    view.send('q')
    ended = reached('the end of the board', lambda: view.ended, 10)
    w.check(ended and time.time() - began < 3, f'q ends the board within 3 s {when}', f'{time.time() - began:.1f} s, ended: {bool(ended)}\n{view.text().strip()[:700]}')


def says(w):
    """Opened while the store is held: it says so, and the squads come afterwards."""
    team(w)
    with Locked(w) as lock:
        view = opened(w)
        said = reached('a word about the wait', lambda: 'Still waiting' in view.text() or shows(view), 5)
        print(f'journal {lock.mode}; after {time.time() - lock.since:.1f} s it shows:\n{view.text().strip()[:900]}', flush=True)
        w.check(said, 'within 5 s the board says that it still waits, or it shows the squad', view.text().strip()[:700])
        if said and not shows(view):
            w.check('q quits' in view.text(), 'and it names the key that ends it', view.text().strip()[:700])
        time.sleep(max(0, HELD - (time.time() - lock.since)))
    w.check(reached('the squad', lambda: shows(view), 10), 'the squad appears within 10 s after the store is free', view.text().strip()[:700])


def quit_opening(w):
    team(w)
    with Locked(w):
        view = opened(w)
        time.sleep(4)
        w.check(not view.ended, 'the board stays open while it waits', view.text().strip()[:700])
        quits(w, view, 'while the store is held')


def quit_free(w):
    """The control: nobody holds the store."""
    team(w)
    view = opened(w)
    w.check(reached('the board', lambda: shows(view), 20), 'the board shows the squad', view.text())
    quits(w, view, 'while the store is free')


def quit_open(w):
    """The board was open before the store was held."""
    team(w)
    view = opened(w)
    if not reached('the board', lambda: shows(view), 20):
        w.check(False, 'control: the board shows the squad', view.text()[:700])
        return
    with Locked(w):
        time.sleep(4)
        w.check(shows(view), 'an open board keeps showing the squad', view.text().strip()[:700])
        quits(w, view, 'while the store is held')


if __name__ == '__main__':
    main({'opened-while-locked': says, 'quit-while-opening': quit_opening, 'quit-an-open-board': quit_open, 'control': quit_free}, __doc__)
