"""QA-189: an answer is read when the person looks at it on the board, also when the question was asked in a shell."""
import json, os

from read_mark import answered, reached, unread
from world import Board, NotTested, main, until

AWAY, BACK = '\x1b[O', '\x1b[I'  # What a terminal sends when the person goes to another window and returns.


def case(w):
    os.makedirs(w.home + '/.claude', 0o700, exist_ok=True)
    with open(w.home + '/.claude/settings.json', 'w') as settings:  # The end of a turn answers a message typed on the board.
        json.dump({'hooks': {'Stop': [{'hooks': [{'type': 'command', 'command': f"'{w.bin}/tmt' __hook claude", 'timeout': 3}]}]}}, settings)
    w.member('worker', 'claude', 'pty')
    w.squad('qa', 'worker')
    board = Board(w, 'worker')
    board.send('\r', 1)
    board.send('typed on the board 問題', .1)
    board.send('\r', .05)
    board.send(AWAY, .1)
    until('the answer to the typed message', lambda: unread(w) == 1, 15)
    board.send(BACK, .5)
    if not reached('the control', lambda: unread(w) == 0, 15):
        raise NotTested('control: the answer to a message typed on the board is not read either')
    board.send(AWAY, .5)
    answered(w, 'asked in a shell 問題')
    w.check(reached('the answer', lambda: unread(w) == 1, 15), 'an answer that comes while the person is elsewhere is unread', unread(w))
    board.wait('an answer', 15)
    w.check(unread(w) == 1, 'it stays unread while nobody looks', unread(w))
    board.send(BACK, .5)
    w.check(reached('the read mark', lambda: unread(w) == 0, 10), 'it is read when the person looks at it', unread(w))


if __name__ == '__main__':
    main({'shell': case}, __doc__)
