"""QA-102: a new version arrives while a member's terminal is open and a message is not sent yet."""
import os, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Board, Failed, NotTested, Terminal, main, until

RELOADED = 'Board reloaded'


def recorder(w):
    w.must('run', '--host', 'pty', '--save', 'rec', w.bin + '/recorder')
    return until('the recorder', lambda: next((a['pid'] for a in w.agents() if a['provider'] == 'recorder'), None))


def noticed(w, board):
    """Without this the case could pass only because the board never saw the new version."""
    try:
        until('the reload', lambda: RELOADED in board.text(), 20, Failed)
        return True
    except Failed:
        return False


def keys(w):
    """The member's terminal is open in full screen. Before and after the new version a person goes on typing."""
    pid = recorder(w)
    w.squad('qa', 'rec')
    board = Board(w, 'rec')
    board.zoom('READY recorder')
    time.sleep(1)
    board.send('please fix', .5)
    w.check(w.received(pid) == b'please fix', 'control: typed text arrives before the new version', w.received(pid))
    w.touch_ops()
    time.sleep(6)  # Long enough for a board without keys to notice the version and reload.
    w.check('reload waiting' in board.lines()[0], 'the header says that a new version waits', board.lines()[0])
    for key in ' the menu now':
        board.send(key, .15)
    time.sleep(1)
    w.check(w.received(pid) == b'please fix the menu now', 'every key typed after it still goes to the member', f'{w.received(pid)}\n{board.text()[:1500]}')
    w.check(board.lines()[0].startswith('▌ rec'), 'the terminal is still open', board.lines()[0])
    w.check('Rename' not in board.text() and len(w.agents()) == 1, 'no key started something on the board', board.text()[:1500])
    if board.lines()[0].startswith('▌ rec'):
        board.send('\x07', 1)
        w.check(noticed(w, board), 'the board moves to the new version once the terminal is closed', board.text()[-600:])


def draft(w):
    """A message was typed and closed without sending; the new version comes; the text is still there."""
    recorder(w)
    w.squad('qa', 'rec')
    board, text = Board(w, 'rec'), 'unsent draft 草稿'
    board.send('\r', .8)
    board.send(text, .5)
    board.send('\x1b', .8)
    board.send('\r', .8)
    if text not in board.text():
        raise NotTested('the board does not keep a closed draft at all:\n' + board.text()[-900:])
    board.send('\x1b', .8)
    w.touch_ops()
    reloaded = noticed(w, board)
    board.send('\r', 1.5)
    w.check(text in board.text(), 'the draft is kept', f'reloaded: {reloaded}\n{board.text()[-1500:]}')
    if not reloaded:
        w.check('reload' in board.text(), 'the board says that a new version waits', board.footer())


def attach(w):
    """`tmt attach` is open in a plain terminal while every program is replaced."""
    if not w.old:
        raise NotTested('needs --old: a folder with an older release')
    w.install(w.old)
    pid = recorder(w)
    view = Terminal(w, 'tmt', 'attach', 'rec')
    time.sleep(1)
    view.send('before,', .5)
    w.install(w.binaries)
    w.must('ls')
    view.send('after', 1)
    w.check(w.received(pid) == b'before,after', 'the open terminal goes on over the upgrade', w.received(pid))
    second = Terminal(w, 'tmt', 'attach', 'rec')
    time.sleep(1.5)
    second.send(',new', 1)
    w.check(w.received(pid) == b'before,after,new', 'the new version attaches to the member that the old one started', f'{w.received(pid)}\n{second.text()[:600]}')


if __name__ == '__main__':
    main({'keys': keys, 'draft': draft, 'attach': attach}, __doc__)
