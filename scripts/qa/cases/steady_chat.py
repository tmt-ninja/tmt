"""QA-138: the text of a chat on the board moves only for new content."""
import json, os, re, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Board, NotTested, main, until

END = b'\x1b[?2026l'
KNOWN = re.compile(r'(?:old|new|far)-\d\d[a-z]?')


class Frames:
    """Draws a recording again, one frame of the board after the other, on a private screen."""

    def __init__(self, w, board):
        self.w, self.board, self.seen = w, board, 0
        self.draw = f'{w.root}/replay-{len(os.listdir(w.root))}'
        os.mkdir(self.draw, 0o700)
        os.mkfifo(self.draw + '/output', 0o600)
        rows, cols = board.size
        w.tmux('new-session', '-d', '-x', str(cols), '-y', str(rows), f'stty raw -echo; exec cat {self.draw}/output', server=self.draw)
        w.tmux('set-option', '-g', 'status', 'off', server=self.draw)
        w.tmux('resize-window', '-x', str(cols), '-y', str(rows), server=self.draw)
        self.out, self.count = open(self.draw + '/output', 'wb', buffering=0), 0

    def next(self):
        """The screens after each frame since the last call."""
        data = bytes(self.board.raw)
        while (end := data.find(END, self.seen)) >= 0:
            end += len(END)
            self.count += 1
            self.out.write(data[self.seen:end] + f'\x1b]2;frame-{self.count}\x07'.encode())
            self.seen = end
            until('the frame', lambda: self.w.tmux('display-message', '-p', '#{pane_title}', server=self.draw) == f'frame-{self.count}', 5)
            yield self.count, self.w.tmux('capture-pane', '-p', server=self.draw).split('\n')

    def close(self):
        self.w.end_drawing(self.draw)


def chat_part(screen):
    """The rows of the chat, without the words of a message that the title of a later answer quotes."""
    bar = max((row for row, line in enumerate(screen) if re.search('more [↑↓]', line)), default=0)
    return [re.sub(r'answers (?:\d+ of )?yours.*', '', line) for line in screen[:bar]]


def places(screen):
    """The row of each known text of the chat; a text that is there twice says nothing. Below the line that
    counts what is further up are the state and the message box."""
    found = {}
    for row, line in enumerate(chat_part(screen)):
        for text in KNOWN.findall(line):
            found[text] = None if text in found else row
    return {text: row for text, row in found.items() if row is not None}


def said(screen):
    """The rows of the chat that have text, without the list beside it."""
    return [row for line in chat_part(screen) if (row := line.split('│', 1)[-1].strip())]


def reports(screen):
    """The rows that stand for a turn that bert asked for."""
    return [row for row in said(screen) if re.match(r'▸ .*after bert', row)]


class Chat:
    """The board with a long chat of anna; bert talks to her too."""

    def __init__(self, w, size):
        self.w = w
        # The board tells the steps of a turn only where the hooks of TMT are set up.
        os.makedirs(w.home + '/.claude', 0o700, exist_ok=True)
        with open(w.home + '/.claude/settings.json', 'w') as file:
            json.dump({'hooks': {'Stop': [{'hooks': [{'type': 'command', 'command': f"'{w.bin}/tmt' __hook claude", 'timeout': 3}]}]}}, file)
        self.panes = {name: w.member(name) for name in ('anna', 'bert')}
        w.squad('qa', *self.panes)
        self.size = size
        self.open()
        for n in range(12):
            self.say(f'old-{n:02d} 要讀的字 words to read')

    def open(self):
        self.board = Board(self.w, 'anna', rows=self.size[0], cols=180)
        if self.size[1] != 180:  # The first screen of a narrow board is a greeting over the list.
            self.board.resize(*self.size)
            time.sleep(1)
        self.board.send('\r', 1)

    def say(self, text, answered=True):
        self.board.send(text, .1)
        self.board.send('\r')
        if answered:
            self.shown(text)

    def shown(self, text, seconds=20):
        """The board says under the message that it is answered; the answer comes with it."""
        name = KNOWN.search(text)[0]

        def done():
            lines = self.board.lines()
            rows = [row for row, line in enumerate(lines) if name in line]
            return rows and any('answered' in line for line in lines[rows[-1]:rows[-1] + 6])
        until(f'the answer to {name} on the board', done, seconds)

    def settle(self, seconds=3):
        """Nothing in the chat moved for a while: what was still on its way does not count for the next step."""
        last, since, end = None, time.time(), time.time() + 30
        while time.time() - since < seconds:
            now = places(self.board.lines())
            if now != last:
                last, since = now, time.time()
            if time.time() > end:
                raise NotTested('the chat does not come to rest:\n' + self.board.text()[-2500:])
            time.sleep(.2)

    def answered(self, text, seconds=20):
        """The agent took the message and its turn is over."""
        def done():
            turns = [turn for turn in self.w.turns() if text in turn['text']]
            return turns and any(row['event'] == 'Stop' and row['session'] == turns[-1]['session'] and row['at'] >= turns[-1]['at'] for row in self.w.rows('hooks'))
        until(f'the answer to {text!r}', done, seconds)

    def between(self, text, answered=True):
        """bert, an agent, asks anna something. It is over when the board counts the message and its answer; the filter hides only the message."""
        before = self.counted()
        self.w.type(self.panes['bert'], f'sh:tmt talk anna "{text}" --detach')
        if answered:
            self.answered(text)
            self.arrived(before)

    def counted(self):
        """How many messages the filter hides; without it, how many are new below."""
        screen = self.board.text()
        if 'You + agent' in screen:
            return [int(found) for found in re.findall(r'(\d+) hidden', screen)[:1]] or [0]
        return [int(found) for found in re.findall(r'latest · (\d+) new|Latest \+(\d+)', screen)[:1] for found in found if found] or [0]

    def arrived(self, before):
        until('the board to count the message and its answer', lambda: sum(self.counted()) >= sum(before) + (1 if 'You + agent' in self.board.text() else 2), 20)

    def only_us(self):
        self.board.send('\x0f')
        self.board.wait('You + agent')
        time.sleep(1.5)

    def up(self):
        """Reads further up, with the wheel over the chat."""
        column, row = self.board.find('要讀的字')
        for _ in range(4):
            self.board.send(f'\x1b[<64;{column};{row}M', .2)
        time.sleep(1)
        if not places(self.board.lines()):
            raise NotTested('no known text after the wheel:\n' + self.board.text()[-2500:])

    def moves(self, what, step, rest=3):
        """Each frame in which known text moved while `step` ran: its number and by how many rows, up is negative."""
        self.settle()
        frames = Frames(self.w, self.board)
        self.moved = []  # The screens before and after each movement.
        last = [[], *(screen for _, screen in frames.next())][-1]
        before, found = places(last), []
        if not before:
            raise NotTested('no known text in the chat:\n' + self.board.text()[-2500:])
        step()
        time.sleep(rest)
        twice = {}
        for number, screen in frames.next():
            now = places(screen)
            shown = re.findall(r'new-\d\d', '\n'.join(chat_part(screen)))
            for text in {text for text in shown if shown.count(text) > 1}:
                twice.setdefault(text, []).append(number)
            steps = sorted({now[text] - before[text] for text in now.keys() & before.keys()})
            if steps != [0] and steps:
                found.append(steps)
                self.moved.append((last, screen))
                if os.environ.get('QA_FRAMES'):  # To look at them.
                    with open(f"{os.environ['QA_FRAMES']}/{what}-{number:04d}.txt", 'w') as file:
                        file.write(f'{steps}\n' + '\n'.join(screen))
            before, last = now or before, screen
        frames.close()
        self.w.check(not twice, f'{what}: an own message is never there twice', f'frames in which it was: {twice}')
        print(f'     {what}: {frames.count} frames, text moved {found}')
        return found

    def still(self, what, step, saying):
        found = self.moves(what, step)
        self.w.check(not found, saying, f'rows in each frame that moved: {found}')

    def report(self, what, turn, rows, saying):
        """A turn of others adds the one row of its report: one movement up, by this many rows, in the frame that has the row."""
        found = self.moves(what, turn)
        self.w.check(found == [[-rows]], saying, f'rows in each frame that moved: {found}, want {[[-rows]]}')
        before, after = self.moved[0] if self.moved else ([], [])
        new = len(reports(after)) - len(reports(before))
        self.w.check(new == 1 and reports(after)[-1] == said(after)[-1], f'{what}: the new row is the report of that turn', f'{new} new, the last rows: {said(after)[-3:]}')

    def once(self, what, step, new, saying):
        found = self.moves(what, step)
        self.w.check(not [steps for steps in found if steps[-1] > 0], f'{saying}: no text goes back down', f'rows in each frame that moved: {found}')
        self.w.check(not [steps for steps in found if len(steps) > 1], f'{saying}: all text moves together', f'rows in each frame that moved: {found}')
        self.w.check(len(found) <= new, f'{saying}: text moves at most {new} times', f'rows in each frame that moved: {found}')


def send(chat):
    chat.once('send', lambda: chat.say('new-01 a question'), 2, 'a message and its answer')
    chat.only_us()
    chat.once('send-only-us', lambda: chat.say('new-02 a question'), 2, 'the same with "You + agent"')
    chat.between('far-01 between agents')
    chat.once('send-after-others', lambda: chat.say('new-03 a question'), 2, 'and after a message between agents')


def long(chat):
    """The message box has several rows, and is empty after Enter."""
    text = 'new-04 ' + '一個比較長的問題 a longer question ' * 12
    chat.board.send(text, 1.5)
    chat.once('send-long', lambda: (chat.board.send('\r'), chat.shown('new-04')), 2, 'a long message and its answer')


def traffic(chat):
    chat.only_us()
    chat.between('far-01 between agents')
    for number in (2, 3, 4):
        chat.report(f'others-{number}', lambda: chat.between(f'far-{number:02d} between agents'), 1, 'one more turn between agents adds one row')
    chat.say('new-01 a question')
    chat.report('others-first', lambda: chat.between('far-05 between agents'), 2, 'the first one after an own message adds a blank line and its row')


def slowly(chat, steps):
    """From now on each turn has this many steps, and the board tells them."""
    with open(chat.w.home + '/steps', 'w') as file:
        file.write(str(steps))


def steps(chat):
    """The notes of a turn come before its answer; each of them may move the text once: three notes in each turn."""
    slowly(chat, 3)
    chat.once('steps', lambda: chat.say('new-05 a longer task'), 5, 'a message to an agent that works in steps')
    chat.between('far-01 between agents', answered=False)
    chat.board.wait('Step 1 of the work', 12)

    def two():
        chat.say('new-06 a question', answered=False)
        time.sleep(1)
        chat.say('new-07 a question', answered=False)
        chat.shown('new-06', 40)
        chat.shown('new-07', 40)
    chat.once('steps-queued', two, 11, 'two messages while the agent works for another agent')


def working(chat):
    slowly(chat, 3)
    chat.between('far-01 between agents', answered=False)
    try:
        chat.board.wait('Step 2 of the work', 12)  # The control: the board does show the steps of a turn.
    finally:
        chat.answered('far-01', 30)
    chat.only_us()
    chat.report('others-working', lambda: chat.between('far-02 between agents'), 1, 'a turn that another agent asked for adds one row, its steps none')


def ended(chat):
    """Turns that another agent asked for are over: under "You + agent" nothing of them stays in the chat."""
    slowly(chat, 3)
    chat.between('far-01 between agents', answered=False)
    chat.board.wait('Step 2 of the work', 12)  # The control: without the filter the board shows the steps.
    chat.answered('far-01', 30)
    chat.only_us()
    before = chat.counted()
    chat.between('far-02 between agents', answered=False)
    chat.answered('far-02', 30)
    chat.arrived(before)

    def nothing(when):
        time.sleep(8)
        seen = [line.strip()[-90:] for line in chat.board.lines() if 'of the work' in line]
        chat.w.check(not seen, f'{when}, no step of an ended turn is left', '\n'.join(seen))
    nothing('after the turn')
    chat.board.send('\x0f', 2)
    chat.board.send('\x0f', 2)
    nothing('after the filter was off and on')
    chat.board.close()
    chat.open()
    chat.board.wait('between agents')
    if 'You + agent' not in chat.board.text():
        chat.only_us()
    nothing('on a board that is opened again')


def up(chat):
    chat.up()
    chat.still('up-send', lambda: chat.between('far-01 between agents'), 'further up, a message between agents moves nothing')

    def from_terminal():
        before = chat.counted()
        chat.w.must('talk', 'anna', 'far-02 from a terminal', '--detach')
        chat.answered('far-02')
        chat.arrived(before)
    chat.still('up-answer', from_terminal, 'nor does a message from a terminal and its answer')


def up_filtered(chat):
    chat.only_us()
    chat.up()
    chat.still('up-only-us', lambda: chat.between('far-03 between agents'), 'the same with "You + agent"')
    slowly(chat, 3)
    chat.still('up-steps', lambda: chat.between('far-04 between agents'), 'and while the agent works in steps for another agent')


def at(size, steps):
    return lambda w: steps(Chat(w, size))


if __name__ == '__main__':
    wide, stacked = (50, 180), (50, 100)
    main({'send': at(wide, send), 'send-stacked': at(stacked, send), 'long': at(wide, long), 'long-stacked': at(stacked, long),
          'steps': at(wide, steps), 'steps-stacked': at(stacked, steps),
          'ended': at(wide, ended), 'ended-stacked': at(stacked, ended), 'traffic': at(wide, traffic), 'traffic-stacked': at(stacked, traffic), 'working': at(wide, working),
          'working-stacked': at(stacked, working), 'up': at(wide, up), 'up-stacked': at(stacked, up),
          'up-filtered': at(wide, up_filtered), 'up-filtered-stacked': at(stacked, up_filtered)}, __doc__)
