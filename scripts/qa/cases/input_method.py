"""QA-162: the text that an input method has not committed yet appears in the input box of the program. The terminal
of the person draws it at its real cursor, so this checks where that cursor is after each paint."""
import os, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from member_states import board
from world import Terminal, main, width


def cursor(view):
    x, y, shown = view.world.tmux('display-message', '-p', '#{cursor_x} #{cursor_y} #{cursor_flag}', server=view.draw).split()
    return int(x), int(y), shown == '1'


def after(view, text):
    """The cell behind a text on the screen, from 0."""
    column, row = view.find(text)
    return column - 1 + width(text), row - 1


def place(where, hidden=False, paints=False):
    def case(w):
        w.members_of_qa = []
        if where == 'board':
            view = board(w)
            view.zoom('READY claude')
        else:
            w.member('worker', 'claude', 'pty')
            view = Terminal(w, 'tmt', 'attach', 'worker', rows=40, cols=140)
            view.wait('READY claude')
        time.sleep(1)
        with open(w.home + '/box.py', 'w') as program:
            program.write(BOX)
        view.send(f'sh:exec python3 "$HOME/box.py" {"hidden" if hidden else "shown"} {"paints" if paints else "still"} </dev/tty >/dev/tty 2>&1\r')
        view.wait('BOX>')
        time.sleep(1)
        wrong = []
        for _ in range(10):
            text = next(line for line in view.lines() if 'BOX>' in line)
            want = after(view, 'BOX>中文')
            now = cursor(view)[:2]
            if now != want:
                wrong.append((now, want, text.strip()[:40]))
            time.sleep(.13)
        w.check(not wrong, 'the real cursor is in the input box of the program, 10 of 10 looks', f'{len(wrong)} wrong; cursor, wanted: {wrong[:2]}')
    return case


BOX = '''import sys, time, os
hidden, paints = sys.argv[1] == 'hidden', sys.argv[2] == 'paints'
out = lambda text: (sys.stdout.write(text), sys.stdout.flush())
out('\\x1b[2J\\x1b[H' + ('\\x1b[?25l' if hidden else '\\x1b[?25h') + 'answer\\r\\n' * 4)
end, n = time.time() + 40, 0
while time.time() < end:
    n += 1
    out(f'\\x1b[2;30Hspinner {n % 10}\\x1b[8;1HBOX>\\u4e2d\\u6587' if paints or n == 1 else '')
    time.sleep(.1)
'''


def field(w):
    """The board's own message field has the cursor when the person types there."""
    w.members_of_qa = []
    view = board(w)
    view.send('\r', .8)
    view.send('half typed 中文', 1)
    want, now = after(view, 'half typed 中文'), cursor(view)
    w.check(now[:2] == want, 'the real cursor is behind the text in the message field', f'{now}, wanted {want}')


if __name__ == '__main__':
    main({'board': place('board'), 'board-hidden': place('board', hidden=True), 'board-spinner': place('board', True, True),
          'attach': place('attach'), 'attach-hidden': place('attach', hidden=True), 'field': field}, __doc__)
