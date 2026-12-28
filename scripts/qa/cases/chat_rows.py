"""QA-300: the rows of a chat on the board: their order, the filter "You + agent", and no empty area."""
import os, re, sys, threading, time
from concurrent.futures import ThreadPoolExecutor
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Board, Failed, NotTested, Terminal, main, until

FILTER = '\x0f'


def write(w, name, text=''):
    with open(f'{w.home}/{name}', 'w') as file:
        file.write(text)


def chat(view):
    """The right side of the board."""
    return '\n'.join(line.split('│', 1)[1] if '│' in line else '' for line in view.lines())


def rows(view):
    """The lines of the chat between its title and the line where a message is written."""
    lines = [line.rstrip() for line in chat(view).split('\n')]
    top = next((n for n, line in enumerate(lines) if 'Checklist' in line), None)
    end = next((n for n, line in enumerate(lines) if '⏎ to' in line or 'keep reply' in line), None)
    if top is None or end is None:
        raise NotTested('no chat on the screen:\n' + view.text())
    return lines[top + 1:end]


def when(view, probe, seconds):
    """Seconds until the screen shows it, or None. One look takes about 10 ms."""
    start = time.time()
    while time.time() < start + seconds:
        if probe():
            return time.time() - start
    return None


def order(w):
    """A pasted message of several lines, sent from the board, stands above its answer."""
    write(w, 'pastemarks')
    write(w, 'answer', 'THE-ANSWER')
    w.member('worker')
    w.squad('qa', 'worker')
    view = Board(w, 'worker', rows=46, cols=170)
    def stands(what):
        shown = '\n'.join(rows(view))
        w.check('PASTED' in shown and 'THE-ANSWER' in shown and shown.index('PASTED') < shown.index('THE-ANSWER'), f'{what}, the message stands above its answer', shown)
    view.send('\r', .5)
    view.send('\x1b[200~PASTED first line\nsecond line\n\nfourth line\x1b[201~', 1)
    view.send('\r')
    until('the turn', w.turns, 15, Failed)
    if '<pasted_content' in str(w.turns()):
        raise NotTested('the marks belong only into the report of the agent')
    view.wait('THE-ANSWER', 15, Failed)
    stands('at once')
    time.sleep(4)
    stands('after some seconds')
    view.send(FILTER, 1)
    stands('with You + agent')
    view.send(FILTER, 1)
    stands('with everyone again')
    view.close()
    view = Board(w, 'worker', rows=46, cols=170)
    view.wait('THE-ANSWER', 15, Failed)
    time.sleep(1)
    stands('on a new board')


def fill(w, total, own, live=True):
    """`total` messages to worker; every one in `own` of them is the viewer's, the others are Ada's."""
    for name in ('worker', 'ada', 'bert')[live:]:
        w.must('identity', 'create', name)
    if live:  # It works, so the messages wait for the end of its turn.
        pane = w.member('worker')
        w.type(pane, '/busy 600')
        until('the agent to work', w.turns)
    w.squad('qa', 'worker', 'ada', 'bert')
    def one(n):
        mine = n % own == own // 2
        w.must('talk', 'worker', f'{"MINE" if mine else "THEIRS"}-{n:03d} some words', '--identity', 'qa-person' if mine else 'ada', '--detach')
    start = time.time()
    with ThreadPoolExecutor(8) as pool:
        list(pool.map(one, range(total)))
    print(f'     {total} messages in {time.time() - start:.0f} s')


def keeps_changing(w, stop):
    """Core changes all the time, in another conversation."""
    n = 0
    while not stop.is_set():
        n += 1
        w.tmt('talk', 'bert', f'news {n}', '--identity', 'ada', '--detach')
        time.sleep(.1)


# Stands before the real tmt: the answers about the messages that the viewer sent come two seconds late.
WRAPPER = '''#!{python}
import json, os, subprocess, sys, time
REAL, HELD = {real!r}, {held!r}
if sys.argv[1:] != ['api', '--session']:
    os.execv(REAL, [REAL, *sys.argv[1:]])
core = subprocess.Popen([REAL, *sys.argv[1:]], stdin=subprocess.PIPE, stdout=subprocess.PIPE)
for line in sys.stdin.buffer:
    core.stdin.write(line)
    core.stdin.flush()
    answer = core.stdout.readline()
    asked = json.loads(line)
    given = asked.get('input') or {{}}
    sent = asked.get('operation') == 'requests.list' and given.get('recipientId') and 'view' not in given
    if sent or asked.get('operation') == 'responses.timeline' and given.get('includeWaiting'):  # The second one since #9399.
        open(HELD, 'w').close()
        time.sleep(2)
        os.unlink(HELD)
    sys.stdout.buffer.write(answer)
    sys.stdout.buffer.flush()
core.stdin.close()
'''


class LateBoard(Board):
    """A board whose Core is the wrapper. `tmt ops ui` would name the real one, so the extension starts directly."""

    def __init__(self, w, member, **size):
        self.held, wrapper = w.home + '/held', w.home + '/late-tmt'
        write(w, 'late-tmt', WRAPPER.format(python=sys.executable, real=w.bin + '/tmt', held=self.held))
        os.chmod(wrapper, 0o755)
        env, w.env = w.env, {**w.env, 'TMT_EXECUTABLE': wrapper}
        try:
            Terminal.__init__(self, w, 'tmt-ops', 'ui', **size)
        finally:
            w.env = env
        self.member = member
        self.wait('Actions', 40)
        self.select()


def late(w):
    """Something changed and Core has not told yet what the viewer sent: the board has the rows and filters them without that answer."""
    fill(w, 60, 10, False)
    view = LateBoard(w, 'worker', rows=46, cols=170)
    view.wait('THEIRS', 30)
    times = []
    for n in range(8):
        label = 'Everyone' if n % 2 else 'You + agent'
        until('a quiet board', lambda: not os.path.exists(view.held), 15)
        time.sleep(1)
        w.must('talk', 'worker', f'THEIRS new {n}', '--identity', 'ada', '--detach')
        until('the late answer', lambda: os.path.exists(view.held), 15)
        view.send(FILTER)
        button = when(view, lambda: label in chat(view), 5)
        took = when(view, lambda: ('THEIRS' in chat(view)) == (label == 'Everyone'), 10)
        times.append((button and round(button * 1000), took and round(took * 1000), os.path.exists(view.held)))
    print(f'     ms from the key to the button, from there to the rows, and whether the answer was still held: {times}')
    if not any(button and button < 500 for button, _, _ in times):
        raise NotTested(f'the button itself waits: {times}')
    w.check(all(took is not None and took < 500 for _, took, _ in times), 'the rows change with the button every time', times)


def filtered(w):
    """500 messages, one of ten with the viewer: the rows change with the button, and come back."""
    fill(w, 500, 10)
    view = Board(w, 'worker', rows=46, cols=170)
    view.wait('THEIRS')
    time.sleep(3)
    stop = threading.Event()
    threading.Thread(target=keeps_changing, args=(w, stop), daemon=True).start()
    time.sleep(1)
    before, on, off, apart = [line for line in rows(view) if '-' in line and 'ago' not in line], [], [], []
    try:
        for _ in range(8):
            for label, gone, there, times in (('You + agent', 'THEIRS', 'MINE', on), ('Everyone', 'MINE-xxx', 'THEIRS', off)):
                start = time.time()
                view.send(FILTER)
                button = when(view, lambda: label in chat(view), 5)
                changed = when(view, lambda: gone not in chat(view) and there in chat(view), 15)
                if button is None or changed is None:
                    w.check(False, f'the filter shows {label} and its rows within 15 s', chat(view))
                    return
                times.append(time.time() - start)
                apart.append(changed)
                time.sleep(.7)
    finally:
        stop.set()
    after = [line for line in rows(view) if '-' in line and 'ago' not in line]
    print(f'     key to rows, on: {[round(t * 1000) for t in on]} ms; off: {[round(t * 1000) for t in off]} ms; after the button: {[round(t * 1000) for t in apart]} ms')
    w.check(max(on + off) < 1, 'every change of the filter is on the screen within a second', (on, off))
    w.check(max(apart) < .25, 'the rows change with the button', apart)
    w.check(after == before, 'the same messages come back, in the same order', (before, after))


def fills(w, live=True):
    """500 messages, one of a hundred with the viewer: the pane reads on until it has them all, and says so meanwhile."""
    fill(w, 500, 100, live)
    view = Board(w, 'worker', rows=46, cols=170)
    view.wait('THEIRS')
    time.sleep(3)
    said = []
    def all_there():
        shown = chat(view)
        said.append('Reading older' in shown)
        return len(set(re.findall('MINE-[0-9]+', shown))) == 5
    view.send(FILTER)
    took = when(view, all_there, 20)
    print(f'     the pane is full after {took and round(took * 1000)} ms; it said "Reading older messages…" in {sum(said)} of {len(said)} looks')
    if not w.check(took is not None, 'the five messages of the viewer fill the pane, without a key', chat(view)):
        return
    w.check(took < 1, 'within a second', took)
    time.sleep(2)
    w.check('Reading older' not in chat(view), 'then it no longer says that it reads', chat(view))


def burst(w):
    """Another agent sends three times 12 messages without a pause: the open board shows each of them, like a new board."""
    write(w, 'answer', 'THE-ANSWER')
    w.member('worker')
    w.must('identity', 'create', 'ada')
    w.squad('qa', 'worker', 'ada')
    view = Board(w, 'worker', rows=200, cols=170)  # So tall that the last 50 rows are on the screen.
    time.sleep(2)
    gone = []
    for start in (0, 12, 24):
        batch = [f'THEIRS-{n:03d}' for n in range(start, start + 12)]
        missing = lambda text: [one for one in batch if one not in text]
        for one in batch:
            w.must('talk', 'worker', f'{one} some words', '--identity', 'ada', '--detach')
        until('the agent to take them all', lambda: not missing(str(w.turns())), 60)
        when(view, lambda: not missing(chat(view)), 15)
        gone += missing(chat(view))
    view.close()
    fresh = Board(w, 'worker', rows=200, cols=170)
    until('a new board to show the last ones', lambda: not missing(chat(fresh)), 20)
    w.check(not gone, 'the open board shows every message within 15 s', f'not there: {gone}')


def scroll(key, steps, pause):
    def case(w):
        """200 messages: on the way up to the first one, each of them is on the screen once."""
        fill(w, 200, 10)
        view = Board(w, 'worker', rows=46, cols=170)
        view.wait('-199', 20)
        view.send('\t', .4)
        shown = lambda: {int(n) for n in re.findall(r'(?:MINE|THEIRS)-(\d+)', chat(view))}
        seen = shown()
        rest = 8  # The first ones were sent at one moment, so 0 may stand below others.
        for _ in range(steps):
            view.send(key, pause)
            seen |= shown()
            rest -= 0 in seen
            if not rest:
                break
        if 0 not in seen:
            raise NotTested(f'the first message was not reached: {min(seen)}')
        gone = [n for n in range(200) if n not in seen]
        w.check(not gone, 'no message is jumped over', f'{len(gone)} of 200 were never on the screen: {gone}')
    return case


def numbers(view):
    return [n for _, n in re.findall(r'(MINE|THEIRS)-(\d+)', chat(view))]


def reading(w, total, own):
    """A person reads further up in a long chat."""
    fill(w, total, own)
    view = Board(w, 'worker', rows=46, cols=170)
    view.wait(f'-{total - 1}', 20)
    view.send('\t', .4)
    return view


def place_filter(w, during_it=False):
    """Further up, the filter on and off: the same message is at the top again."""
    view = reading(w, 200, 2)
    for steps in (15, 16, 17):
        for _ in range(steps):
            view.send('\x1b[<64;120;30M', .35)
        before = numbers(view)
        view.send(FILTER, 1.5)
        during = numbers(view)
        view.send(FILTER, 1.5)
        after = numbers(view)
        mine = next((n for n in before if int(n) % 2), None)
        if during_it:  # Messages that wait stand below one header, so it is harder than in an answered chat.
            w.check(mine in during[:8], f'with the filter on, message {mine} is still near the top', during)
        w.check(after[:1] == before[:1], f'after it, message {before[0]} is at the top again', f'{before[:4]} became {after[:4]}')


def place_reload(w):
    """Further up while the board starts itself again as a new version: the same message is at the top."""
    view = reading(w, 120, 4)
    for _ in range(14):
        view.send('\x1b[<64;120;30M', .35)
    before = numbers(view)
    w.touch_ops()
    view.wait('Board reloaded', 60)
    when(view, lambda: numbers(view)[:1] == before[:1], 8)
    w.check(numbers(view)[:1] == before[:1], f'message {before[0]} is at the top again', f'{before[:4]} became {numbers(view)[:4]}')


def page_keys(w):
    """Page Up and Page Down scroll the chat from the list and from the message box, and keep the member and the text."""
    fill(w, 120, 4)
    view = Board(w, 'worker', rows=46, cols=170)
    view.wait('-119', 20)
    for place, key in (('the list', ''), ('the message box', '\r')):
        view.send(key, .6)
        if key:
            view.send('half a text', .5)
        end = numbers(view)
        view.send('\x1b[5~', 1)
        up = numbers(view)
        w.check(up and up[0] != end[0] and view.selected(), f'Page Up scrolls from {place}, with the same member', view.text())
        view.send('\x1b[6~', 1)
        w.check(numbers(view)[-1:] == end[-1:] and view.selected(), f'Page Down goes back from {place}', view.text())
    w.check('half a text' in chat(view), 'the text in the message box stays', view.text())


def narrow(w):
    """A window of 44 columns: the names of the sender and the receiver can be read."""
    write(w, 'answer', 'THE-ANSWER')
    w.member('release-worker')
    w.squad('qa', 'release-worker')
    view = Board(w, 'release-worker', rows=46, cols=170)
    view.send('\r', .4)
    view.send('a question', .3)
    view.send('\r')
    view.wait('THE-ANSWER', 15)
    view.resize(80, 44)
    time.sleep(2)
    if 'THE-ANSWER' not in view.text():
        raise NotTested('the chat is not on the narrow screen:\n' + view.text())
    w.check('qa-person → release-worker' in view.text() and 'release-worker → qa-person' in view.text(), 'both headers name both in full', view.text())


def marks(w):
    """Chinese with code and bold: no row starts with a mark that closes the text before it."""
    write(w, 'answer', '開始' + ''.join(f'說明第{n}項的內容 `code{n}`，然後看**粗體字{n}**：接著是（括號{n}）。' for n in range(24)) + 'MARKSEND')
    w.member('worker')
    w.squad('qa', 'worker')
    view = Board(w, 'worker', rows=60, cols=170)
    view.send('\r', .4)
    view.send('a question', .3)
    view.send('\r')
    view.wait('MARKSEND', 15)
    bad = []
    for cols in (*range(160, 180), *range(60, 80)):
        view.resize(60, cols)
        time.sleep(.6)
        lines = [line.split('│', 1)[-1].strip() for line in view.lines()]
        bad += [(cols, line[:12]) for line in lines if line[:1] and line[0] in '，。：；！？、）」』']
    w.check(not bad, 'at 40 widths no row starts with such a mark', bad[:12])


if __name__ == '__main__':
    main({'place-filter': place_filter, 'place-waiting': lambda w: place_filter(w, True), 'place-reload': place_reload, 'page-keys': page_keys, 'narrow': narrow, 'marks': marks, 'order': order, 'burst': burst, 'scroll-page': scroll('\x1b[5~', 40, 1), 'scroll-wheel': scroll('\x1b[<64;120;30M', 200, .3), 'filter': filtered, 'filter-late': late, 'fills': fills, 'fills-offline': lambda w: fills(w, False)}, __doc__)
