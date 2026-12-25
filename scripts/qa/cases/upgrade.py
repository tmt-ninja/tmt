"""QA-102: a new version arrives while a member's terminal is open and a message is not sent yet."""
import glob, os, shutil, subprocess, sys, termios, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Board, Failed, NotTested, Terminal, main, until

RELOADED = 'Board reloaded'


def recorder(w):
    w.must('run', '--host', 'pty', '--save', 'rec', w.bin + '/recorder')
    return until('the recorder', lambda: next((a['pid'] for a in w.agents() if a['provider'] == 'recorder'), None))


def reloading(w, seconds):
    """The old board leaves a file for the new one while it reloads. It exists for a moment only."""
    end = time.time() + seconds
    while time.time() < end:
        if glob.glob(w.home + '/.cache/**/reload/resume-*.json', recursive=True):
            return True
        time.sleep(.002)
    return False


def noticed(w, board):
    """Without this the case could pass only because the board never saw the new version."""
    try:
        until('the reload', lambda: RELOADED in board.text(), 20, Failed)
        return True
    except Failed:
        return False


def runs_the_file(w):
    """The board runs the file that is there now. It may change under an open terminal, and then its word has gone before anybody looks."""
    now = os.stat(w.bin + '/tmt-ops').st_ino
    boards = [pid for pid, line in w.programs().items() if line.startswith(w.bin + '/tmt-ops')]
    used = [subprocess.run(['lsof', '-a', '-p', str(pid), '-d', 'txt', '-Fi'], capture_output=True, text=True).stdout.split() for pid in boards]
    return bool(used) and all(f'i{now}' in files for files in used)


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
    moved = reloading(w, 6)  # Long enough for a board without keys to notice the version and reload.
    time.sleep(1)
    w.check(moved or 'reload waiting' in board.lines()[0], 'the board moved to the new version, or its header says that one waits', board.lines()[0])
    for key in ' the menu now':
        board.send(key, .15)
    time.sleep(1)
    w.check(w.received(pid) == b'please fix the menu now', 'every key typed after it still goes to the member', f'{w.received(pid)}\n{board.text()[:1500]}')
    w.check(board.lines()[0].startswith('▌ rec'), 'the terminal is still open', board.lines()[0])
    w.check('Rename' not in board.text() and len(w.agents()) == 1, 'no key started something on the board', board.text()[:1500])
    if board.lines()[0].startswith('▌ rec'):
        board.send('\x07', 1)
        w.check(moved or noticed(w, board), 'the board moves to the new version, at the latest once the terminal is closed', board.text()[-600:])


def during(panel):
    def case(w):
        """A person types without a stop while the board reloads, five times. The script of tui-claude-10 for #8850."""
        pid = None if panel else recorder(w)
        if panel:
            w.must('run', '--host', 'pty', '--save', 'rec', 'claude')
        w.squad('qa', 'rec')
        board = Board(w, 'rec')
        if panel:
            board.send('t', .2)
            board.wait('Typing into')
            board.send(f'exec {w.bin}/recorder\r', 1.5)
            pid = until('the recorder', lambda: next((a['pid'] for a in w.agents() if a['provider'] == 'recorder'), None))
        else:
            board.zoom('READY recorder')
        time.sleep(1)
        want = b'before'
        board.send('before', .8)
        if w.received(pid) != want:
            raise NotTested(f'control: typed text does not arrive before the new version: {w.received(pid)}')
        there = lambda: 'Typing into' in board.text() if panel else board.lines()[0].startswith('▌ rec')
        for turn in range(1, 6):
            w.touch_ops()
            started = reloading(w, 12)
            w.check(started, f'reload {turn} begins while the terminal is open', board.lines()[0])
            if not started:
                return
            text = f'<{turn}:'.encode() + 'abc測試\x03\r'.encode() * 12 + b'>'
            for at in range(len(text)):  # One byte at a time, for about a second.
                board.send(text[at:at + 1], .006)
            want += text
            end = time.time() + 10
            while time.time() < end and w.received(pid) != want:
                time.sleep(.1)
            got = w.received(pid)
            w.check(got == want, f'reload {turn}: the program gets exactly the {len(text)} bytes that were typed', f'{len(got)} of {len(want)} bytes, end: {got[-90:]}')
            w.check(there() and not board.ended, f'reload {turn}: the board shows the same terminal', board.text()[:900])
            if got != want or board.ended:
                return
            time.sleep(.5)
        board.send('\x07', .8)
        board.send('q', 1.5)
        first_modes(w, board)
    return case


def first_modes(w, board):
    end = time.time() + 5
    while time.time() < end and not board.ended:
        time.sleep(.1)
    w.check(board.ended, 'q closes the board', board.text()[-900:])
    if not board.ended:
        return
    mode = termios.tcgetattr(board.fd)[3]
    w.check(all(mode & flag for flag in (termios.ICANON, termios.ECHO, termios.ISIG)), 'after q the terminal has its first modes', oct(mode))


def older(state):
    def case(w):
        """The board is replaced by an older one, as when a release is taken back. From a script of tui-claude-10 (#9004)."""
        if not w.old:
            raise NotTested('needs --old: a folder with an older release')
        pid, text = recorder(w), 'unsent draft 草稿'
        w.squad('qa', 'rec')
        board = Board(w, 'rec')
        if state == 'terminal':
            board.zoom('READY recorder')
            time.sleep(1)
            board.send('before', .5)
        if state == 'draft':
            board.send('\r', .8)
            board.send(text, .5)
            board.send('\x1b', .8)
        shutil.copy(w.old + '/tmt-ops', w.bin + '/tmt-ops.next')
        os.replace(w.bin + '/tmt-ops.next', w.bin + '/tmt-ops')
        if state == 'terminal':
            time.sleep(6)
            board.send(' after', 1)
            got = w.received(pid)
            w.check(got == b'before after' and board.lines()[0].startswith('▌ rec'), 'the terminal stays open and gets every key', f'{got}\n{board.text()[:900]}')
            board.send('\x07', 1)
        reloaded, held = noticed(w, board), board.text()
        if state == 'draft':
            board.send('\r', 1.5)
            w.check(text in board.text(), 'the draft is kept', f'reloaded: {reloaded}\n{board.text()[-1500:]}')
            if not reloaded:
                w.check('reload waiting' in held and 'message to rec' in held, 'the board says that another version waits, and names the message that holds it (#9010)', held[-900:])
            board.send('\x1b', .8)
        else:
            w.check(reloaded or runs_the_file(w), 'the board changes to the older version', board.text()[-900:])
        board.send('q', 2)
        first_modes(w, board)
    return case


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
    main({'keys': keys, 'during': during(False), 'during-panel': during(True),
          'older-idle': older('idle'), 'older-draft': older('draft'), 'older-terminal': older('terminal'),
          'draft': draft, 'attach': attach}, __doc__)
