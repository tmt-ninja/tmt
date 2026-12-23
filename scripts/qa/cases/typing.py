"""QA-106: what a person types or pastes into a member arrives whole, in order and nowhere else."""
import os, random, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Board, Failed, Terminal, main, until

MIXED = '繁體中文輸入，日本語テスト 한국어 👨‍👩‍👧 é ä'
KEYS = {'arrows': b'\x1b[A\x1b[B\x1b[C\x1b[D', 'control keys': b'\x01\x02\x05\x0b\x15\x17', 'Enter, Tab, Backspace': b'\r\t\x7f',
        'Alt keys': b'\x1bb\x1bf', 'Escape': b'\x1b'}


def paste(text):
    return b'\x1b[200~' + text + b'\x1b[201~'


def feed(w, view, pid, what, data, wanted=None, seconds=10):
    """Sends bytes and compares everything the member received since then."""
    wanted, start = data if wanted is None else wanted, len(w.received(pid))
    view.send(data)
    try:
        until(what, lambda: len(w.received(pid)) - start >= len(wanted), seconds, Failed)
    except Failed:
        pass
    time.sleep(.2)  # Anything sent twice arrives after the first copy.
    got = w.received(pid)[start:]
    at = next((n for n, (x, y) in enumerate(zip(got, wanted)) if x != y), min(len(got), len(wanted)))
    w.check(got == wanted, f'{what}: {len(wanted)} bytes arrive once and in order', f'{len(got)} bytes, first difference at {at}: {got[at:at + 60]!r}')


def member(w):
    w.must('run', '--host', 'pty', '--save', 'rec', w.bin + '/recorder')
    return until('the recorder', lambda: next((a['pid'] for a in w.agents() if a['provider'] == 'recorder'), None))


def through(kind):
    def case(w):
        pid = member(w)
        if kind == 'attach':
            view = Terminal(w, 'tmt', 'attach', 'rec')
            time.sleep(1)
        else:
            w.squad('qa', 'rec')
            view = Board(w, 'rec')
            view.send('z')
            view.wait('READY recorder')
            time.sleep(1)
        feed(w, view, pid, 'plain text', b'hello world')
        feed(w, view, pid, 'mixed scripts', MIXED.encode())
        for what, keys in KEYS.items():
            feed(w, view, pid, what, keys)
        feed(w, view, pid, 'a paste of three lines', paste('一\r二\rthree'.encode()))
        block = ('0123456789中文abcdef\r' * 3800).encode()
        feed(w, view, pid, 'a paste of 100 KB', paste(block), seconds=20)
        open(w.home + '/flood', 'w').close()
        time.sleep(.5)
        feed(w, view, pid, 'typing while output runs', b'typed during output ' * 20)
        feed(w, view, pid, 'a paste while output runs', paste(block[:27000]), seconds=20)
        os.unlink(w.home + '/flood')
        for rows, cols in ((20, 60), (55, 200), (40, 140)):
            view.resize(rows, cols)
            feed(w, view, pid, f'typing right after a resize to {cols}x{rows}', b'resized')
        # A person's pace, for half a minute, with pauses, wide letters and corrections.
        source, sent, start = random.Random(8858), b'', len(w.received(pid))
        end = time.time() + 30
        while time.time() < end:
            key = source.choice('abc def ghi jkl 中文測試日本語'.split() + [' ', '\x7f', '\r']).encode()
            view.send(key, source.choice((.02, .05, .15)))
            sent += key
        until('the last key', lambda: len(w.received(pid)) - start >= len(sent), 5, Failed)
        w.check(w.received(pid)[start:] == sent, f'half a minute of typing: {len(sent)} bytes arrive once and in order')
    return case


def opening(w):
    """Keys right after the member's terminal opens: they arrive, and none is lost while it says connecting."""
    pid = member(w)
    w.squad('qa', 'rec')
    board, lost = Board(w, 'rec'), []
    for n in range(12):
        start = len(w.received(pid))
        board.send('z', .8)
        board.send(b'hello', 1.2)
        got = w.received(pid)[start:]
        if got != b'hello':
            lost.append((n, got, board.lines()[-1].strip()[:80]))
        board.send('\x07', .8)
        if not board.selected():
            board.select()
    w.check(not lost, 'open the terminal and type 0.8 s later: every key arrives, 12 times', lost)


def own(w):
    """A person's own terminal on the board keeps the keyboard while the board refreshes."""
    member(w)
    w.squad('qa', 'rec')
    board = Board(w, 'rec')
    board.send('t', 3)
    if 'Typing into' not in board.text():
        board.send('\r', 1)
    if 'Typing into' not in board.text():
        raise Failed('`t`, then Enter does not lead into the new terminal; keys go to: ' + board.footer())
    ran = []
    for n in range(8):
        board.send(f'echo "n{n}" >>$HOME/ran\r', 2.5)
        path = w.home + '/ran'
        ran = open(path).read().split() if os.path.exists(path) else []
        if len(ran) != n + 1:
            break
    w.check(ran == [f'n{n}' for n in range(8)], 'eight commands typed over 20 seconds all run in the terminal', f'{ran}\n{board.text()[-900:]}')


if __name__ == '__main__':
    main({'board': through('board'), 'attach': through('attach'), 'opening': opening, 'own-terminal': own}, __doc__)
