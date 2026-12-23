"""QA-107: scrolling, selecting and copying in a member's terminal on the board."""
import os, re, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Board, main, until

ROW = 'abcdefghijklmnopqrstuvwxyz 中文測試'


def numbers(view):
    return [int(n) for n in re.findall(r'line (\d{6})', view.text())]


def flooded(w):
    """A member whose terminal holds some thousand numbered lines, open in full screen."""
    w.must('run', '--host', 'pty', '--save', 'rec', w.bin + '/recorder')
    pid = until('the recorder', lambda: next((a['pid'] for a in w.agents()), None))
    w.squad('qa', 'rec')
    view = Board(w, 'rec')
    view.zoom('READY recorder')
    flood(w, .8)
    until('the output to stop', lambda: (a := numbers(view)) and (time.sleep(.5) or a == numbers(view)))
    return view, pid


def flood(w, seconds):
    path = w.home + '/flood'
    open(path, 'w').close()
    time.sleep(seconds)
    os.unlink(path)


def wheel(view, notches, button=64):
    view.clicked(20, 10, button, notches)
    time.sleep(.7)


def scroll(w):
    view, pid = flooded(w)
    shown, last = numbers(view), numbers(view)[-1]
    w.check(shown == list(range(shown[0], last + 1)), 'control: the last screen has every line once', shown)
    wheel(view, 5)
    up = numbers(view)
    w.check(up and up[-1] < last, 'the wheel goes back', (last, up))
    w.check(up == list(range(up[0], up[-1] + 1)), 'no line is missing or double after scrolling', up)
    place = up[0]
    flood(w, .3)
    time.sleep(.7)
    w.check(numbers(view)[:3] == up[:3], 'new output does not move the place that is read', (up[:3], numbers(view)[:3]))
    before = len(w.received(pid))
    view.send('q', .8)
    now = numbers(view)
    w.check(w.received(pid)[before:] == b'q', 'a key typed while scrolled back reaches the member', w.received(pid)[before:])
    w.check(now and now[-1] > place + len(up), 'and the view returns to the newest line', (place, now[-3:]))
    view.send('\x1b[1;2H', .8)
    first = numbers(view)[0]
    view.send('\x1b[1;2F', .8)
    w.check(numbers(view)[-1] == now[-1] and first < place, 'Shift+Home goes to the oldest line and Shift+End to the newest', (first, numbers(view)[-1:]))


def resize(w):
    """The program does not draw again, as a shell does not: only the terminal can keep the lines."""
    view, _ = flooded(w)
    last = numbers(view)[-1]
    for rows, cols in ((30, 100), (20, 80), (40, 140)):
        view.resize(rows, cols)
        time.sleep(1)
        w.check(numbers(view)[-1:] == [last], f'the newest line is still there at {cols}x{rows}', (last, numbers(view)[-1:]))
    wheel(view, 3)
    view.resize(30, 100)
    time.sleep(1)
    view.send('x', .8)
    w.check(numbers(view)[-1:] == [last], 'and a key returns to it after a resize while scrolled back', (last, numbers(view)[-1:]))


def drag(view, start, end):
    mark = len(view.raw)
    view.send(f'\x1b[<0;{start[0]};{start[1]}M', .15)
    view.send(f'\x1b[<32;{end[0]};{end[1]}M', .15)
    view.send(f'\x1b[<0;{end[0]};{end[1]}m', .8)
    return view.copied(mark)


def copy(w):
    view, pid = flooded(w)
    row = 10
    line = view.lines()[row - 1].rstrip()
    before = len(w.received(pid))
    w.check(drag(view, (1, row), (11, row)) == [line[:11]], 'dragging over 11 letters copies exactly them', line)
    w.check(drag(view, (1, row), (80, row)) == [line], 'dragging over the whole line copies it, wide letters included', line)
    following = view.lines()[row].rstrip()
    w.check(drag(view, (1, row), (11, row + 1)) == [line + '\n' + following[:11]], 'dragging over two lines copies both', (line, following))
    mark = len(view.raw)
    view.clicked(3, row, times=2)
    time.sleep(.8)
    w.check(view.copied(mark) == ['line'], 'a double click copies the word', view.copied(mark))
    w.check(w.received(pid)[before:] == b'', 'selecting sends nothing to the member', w.received(pid)[before:])
    drag(view, (1, row), (11, row))
    mark = len(view.raw)
    view.send('\x03', .6)
    w.check(view.copied(mark) == [line[:11]] and w.received(pid)[before:] == b'', 'Ctrl-C with a selection copies and does not interrupt the member', (view.copied(mark), w.received(pid)[before:]))
    view.send('\x03', .6)
    w.check(w.received(pid)[before:] == b'\x03', 'the next Ctrl-C reaches the member', w.received(pid)[before:])


if __name__ == '__main__':
    main({'scroll': scroll, 'copy': copy, 'resize': resize}, __doc__)
