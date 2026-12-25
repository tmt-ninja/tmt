"""QA-197: the answer to a menu is typed key by key; a program that ends before or between the keys leaves its shell,
which must run nothing of the rest."""
import json, os, re, signal, subprocess, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from member_states import reached
from world import NotTested, main, until
from shell_in_front import in_board, in_pane  # Beside this file.

# A menu as Claude Code draws it. It takes the keys, or ends at the first one, or has a cursor on the last option.
MENU = r'''
import os, sys, termios, tty
how, at, log = sys.argv[1], int(sys.argv[2]), sys.argv[3]
names, saved, typed = ['Red', 'Blue', 'Type something.'], termios.tcgetattr(0), b''
tty.setraw(0, termios.TCSANOW)
def draw():
    os.write(1, b'\x1b[2J\x1b[HWhich colour?\r\n\r\n' + b''.join(f'{"❯" if n == at else " "} {n + 1}. {name}\r\n'.encode() for n, name in enumerate(names)) + b'\r\nEnter to select \xc2\xb7 Esc to cancel\r\n')
draw()
while True:
    data = os.read(0, 3 if how == 'ends' else 512)
    with open(log, 'ab') as f: f.write(data)
    if how == 'ends': break
    typed += data
    for arrow, step in ((b'\x1b[B', 1), (b'\x1b[A', -1), (b'\x1bOB', 1), (b'\x1bOA', -1)):
        at += step * data.count(arrow)
    if data.endswith(b'\r'): break
    draw()
termios.tcsetattr(0, termios.TCSANOW, saved)
print('MENU ENDED', flush=True)
'''


def api(w, *steps):
    """Calls of the board, over one API session; each gets the answer before it."""
    server, last = subprocess.Popen(['tmt', 'api', '--session'], env=w.env, cwd=w.work, stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True), None
    for step in steps:
        operation, value = step(last)
        server.stdin.write(json.dumps({'version': 1, 'operation': operation, 'input': value}) + '\n')
        server.stdin.flush()
        last = json.loads(server.stdout.readline())
    server.stdin.close()
    server.wait(10)
    return last


def menu(host, how, start, option, text=''):
    def case(w):
        shell = in_board(w) if host == 'built-in' else in_pane(w, 'this', 'sh')
        type_line = (lambda line: shell.view.send(line + '\r')) if shell.view else (lambda line: w.type(shell.pane, line))
        program, log, mark = w.root + '/menu.py', w.root + '/menu.log', w.home + '/ran-menu'
        with open(program, 'w') as file:
            file.write(MENU)
        type_line(f'{sys.executable} {program} {"takes" if how == "gone" else how} {start} {log}')
        until('the menu', lambda: 'Esc to cancel' in shell.screen())
        time.sleep(1)
        who = w.identity('worker')['id']
        seen = api(w, lambda _: ('pane.glance', {'identityId': who}))
        found = re.search(r'"state":\s*"([^"]+)"', json.dumps(seen))
        if not found:
            raise NotTested(f'control: TMT does not see the menu: {seen}\n{shell.screen()[:900]}')
        if how == 'gone':  # The program ends, and its menu stays on the screen above the prompt.
            rows = subprocess.run(['ps', '-axww', '-o', 'pid=,command='], capture_output=True, text=True).stdout.splitlines()
            os.kill(next(int(row.split()[0]) for row in rows if program in row), signal.SIGKILL)  # Its path is in this world alone.
            time.sleep(1.5)
            seen = api(w, lambda _: ('pane.glance', {'identityId': who}))
            found = re.search(r'"state":\s*"([^"]+)"', json.dumps(seen)) or found
        before = shell.settled()
        answer = {'identityId': who, 'state': found[1], 'option': option, **({'text': text.format(mark)} if text else {})}
        said = api(w, lambda _: ('pane.choose', answer))
        print('     the answer to the board:', json.dumps(said)[:400])
        ran = reached('the file', lambda: os.path.exists(mark), 4)
        now = shell.settled()
        took = open(log, 'rb').read() if os.path.exists(log) else b''
        print('     the program took', took, '\n       ' + '\n       '.join(now.strip().splitlines()[-6:]))
        w.check(not ran, 'the shell runs nothing', now[-700:])
        if how == 'takes':
            w.check(took.endswith(b'\r') and text.format(mark).encode() in took, 'control: the program gets the whole answer', took)
            return
        w.check('"error"' in json.dumps(said) or '"code"' in json.dumps(said), 'the board does not hear that it was answered', said)
        if how == 'gone':
            w.check(now.rstrip() == before.rstrip() and not took, 'nothing is typed', now[-700:])
        else:
            w.check(len(re.findall(r'(?m)^\S*[$%] ?\s*$', now)) <= 1 and 'not found' not in now, 'no Enter comes to the shell', now[-700:])
    return case


if __name__ == '__main__':
    kinds = {'menu': ('takes', 0, 2, 'touch {}'), 'gone': ('gone', 2, 2, 'touch {}'),
             'ends-text': ('ends', 2, 2, 'x; touch {}'), 'ends-move': ('ends', 0, 2, 'touch {}')}
    names = ('menu-built-in', 'gone-built-in', 'ends-text-built-in', 'ends-move-built-in',
             'menu-tmux', 'gone-tmux', 'ends-text-tmux', 'ends-move-tmux')
    main({name: menu('tmux' if name.endswith('-tmux') else 'built-in', *kinds[name.removesuffix('-tmux').removesuffix('-built-in')])
          for name in names}, __doc__)
