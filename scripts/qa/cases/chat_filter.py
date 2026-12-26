"""QA-242: a paste, and the rows below the last text, in a long chat on the board."""
import os, re, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
sys.path.insert(0, os.path.dirname(os.path.realpath(__file__)))
from steady_chat import Chat, chat_part, slowly
from world import Board, NotTested, main, until

FILTER = '\x0f'  # Ctrl+O
WIDE, STACKED = (50, 180), (50, 100)
TEXT = re.compile(r'(?:old|new|far|far2)-\d\d\d?[a-z]?')


def shown(board):
    """The known texts in the chat part of the screen, from top to bottom."""
    return TEXT.findall('\n'.join(chat_part(board.lines())))


def paste(board, lines, end='\n'):
    board.send('\x1b[200~' + end.join(lines) + '\x1b[201~', .5)
    board.send('\r')


def quiet(chat):
    """The agent says nothing at the end of a turn that another agent began, so the person has no line of it."""
    with open(chat.w.home + '/quiet', 'w') as file:
        file.write('far-')


def talk(chat, first, count):
    """bert sends that many messages to anna; the board counts them all, with their answers."""
    before = sum(chat.counted())
    chat.w.type(chat.panes['bert'], f'sh:for n in $(seq {first} {first + count - 1}); do tmt talk anna "far-$(printf %03d $n) between agents" --detach; done')
    last = f'far-{first + count - 1:03d}'
    until(f'anna to take {last}', lambda: any(last in turn['text'] for turn in chat.w.turns()), 150)
    time.sleep(3)
    return before


def bottom(board):
    board.send('\x1b[F', .5)


def order(size, lines, marks=False, filtered=False, typed=False, end='\n'):
    def run(w):
        chat = Chat(w, size)
        if marks:
            open(w.home + '/pastemarks', 'w').close()
        talk(chat, 1, 5)
        if filtered:
            chat.only_us()
        text = [f'new-01 第一行 the first line', *[f'line {n} 的內容 of the pasted text' for n in range(2, lines)], 'the last line 最後一行'][:max(lines, 1)]
        if typed:
            chat.say(text[0], answered=False)
        else:
            paste(chat.board, text, end)
        until('anna to take the message', lambda: any('new-01' in turn['text'] for turn in w.turns()), 15)
        chat.answered('new-01')
        # The board says under the message that it is answered; what it shows after ten seconds is what a person reads.
        start = time.time()

        def told():
            screen = chat_part(chat.board.lines())
            foot = [row for row, line in enumerate(screen) if (text[-1] if lines > 1 else 'new-01')[:13] in line]
            return foot and any('answered' in line for line in screen[foot[-1]:foot[-1] + 5])
        while not told() and time.time() - start < 10:
            time.sleep(.1)
        print(f'     says answered: {bool(told())}, after {time.time() - start:.1f} s')

        def places(when):
            screen = chat_part(chat.board.lines())
            head = [row for row, line in enumerate(screen) if 'new-01' in line]
            foot = [row for row, line in enumerate(screen) if (text[-1] if lines > 1 else 'new-01')[:13] in line]
            answers = [row for row, line in enumerate(screen) if re.fullmatch(r'\W*ok\W*', line[line.find('│') + 1:] if '│' in line else line)]
            picture = '\n'.join(screen[-34:])
            if not head or not foot:
                raise NotTested(f'{when}: the message is not on the screen:\n{picture}')
            print('\n'.join(f'     |{line}' for line in screen))
            w.check(any(row > foot[-1] for row in answers), f'{when}: the answer stands below its message', f'message {head}-{foot}, answers {answers}\n{picture}')
            return head
        print('     the agent took', [repr(t['text']) for t in w.turns() if 'new-01' in t['text']])
        places('after the answer')
        if lines > 1:
            glued = [line for line in chat_part(chat.board.lines()) if len(re.findall(r'line \d 的', line)) > 1]
            w.check(not glued, 'each pasted line has its own row', '\n'.join(glued))
        chat.say('new-02 a question', answered=False)
        chat.answered('new-02')
        time.sleep(2)
        seen = shown(chat.board)
        w.check('new-01' in seen and 'new-02' in seen and seen.index('new-01') < seen.index('new-02'), 'a later message stands below the earlier one', f'{seen}\n' + '\n'.join(chat_part(chat.board.lines())[-34:]))
        chat.board.close()
        chat.open()
        chat.board.wait('new-02', 20)
        time.sleep(2)
        seen = shown(chat.board)
        w.check('new-01' in seen and seen.index('new-01') < seen.index('new-02'), 'also on a board that is opened again', seen)
    return run


def only(size):
    def run(w):
        """The filter on and off, while messages of others come in: how long, and what stands there."""
        chat = Chat(w, size)
        quiet(chat)
        # Six own messages stand between the others, so both views have rows at the end.
        for part in range(6):
            talk(chat, 1 + part * 5, 5)
            chat.say(f'new-{part:02d} my own', answered=False)
            chat.answered(f'new-{part:02d}')
        others = 30
        bottom(chat.board)
        chat.w.type(chat.panes['bert'], f'sh:for n in $(seq {others + 1} {others + 60}); do tmt talk anna "far-$(printf %03d $n) between agents" --detach; done')
        until('new messages to come in', lambda: any(f'far-{others + 2:03d}' in turn['text'] for turn in w.turns()), 20)
        slow, wrong, times = [], [], {'on': [], 'off': []}
        for turn in range(8):
            for way in ('on', 'off'):
                start = time.time()
                chat.board.send(FILTER)

                def good():
                    seen, head = shown(chat.board), chat.board.text()
                    others_seen = any(name.startswith('far') for name in seen)
                    return ('You + agent' in head and seen and not others_seen) if way == 'on' else ('You + agent' not in head and others_seen)
                while not good() and time.time() - start < 6:
                    time.sleep(.02)
                took = time.time() - start
                times[way].append(round(took * 1000))
                if took >= 6:
                    wrong.append(f'{way} {turn}: {shown(chat.board)}')
                    if len(wrong) == 1:
                        print('\n'.join(chat.board.lines()))
                time.sleep(.6)
        still = sum(1 for t in w.turns() if 'far-' in t['text'])
        print(f'     ms until the rows are right: {times}; messages between agents so far {still}')
        w.check(not wrong, 'each press brings the right rows within 6 s', '\n'.join(wrong))
        slow = [t for t in times['on'] + times['off'] if t > 500]
        w.check(not slow, 'and within half a second', f'{len(slow)} of 16 slower: {times}')
        until('the last message', lambda: any(f'far-{others + 60:03d}' in turn['text'] for turn in w.turns()), 60)
        time.sleep(4)
        chat.board.send(FILTER, 3)
        mine = set()
        for _ in range(60):
            mine |= set(shown(chat.board))
            if 'old-00' in mine:
                break
            column, row = (130, 20) if size[1] > 120 else (40, 40)
            chat.board.send(f'\x1b[<64;{column};{row}M' * 3, .4)
        w.check(all(f'old-{n:02d}' in mine for n in range(12)), 'under the filter every own message can be reached', sorted(mine))
        w.check(not [name for name in mine if name.startswith('far')], 'and none of the others', sorted(mine))
    return run


def empty(size, steps=0, filtered=True, others=60, answers=False):
    def run(w):
        """How many rows between the last text and the message box are empty."""
        chat = Chat(w, size)
        if not answers:
            quiet(chat)
        if others:
            talk(chat, 1, others)
            # A board that was open all the time holds the older messages already.
            chat.board.close()
            chat.open()
            time.sleep(3)
        bottom(chat.board)
        if filtered:
            chat.only_us()
        time.sleep(4)

        def rows(when):
            lines = chat.board.lines()
            screen = chat_part(lines) or lines
            body = [line[line.rfind('│', 0, 60) + 1:] if size[1] > 120 else line for line in screen]
            texts = [row for row, line in enumerate(body) if line.strip(' │|')]
            last = max((row for row, line in enumerate(body) if TEXT.search(line) or re.search(r'\bok\b|answered|of the work', line)), default=0)
            gap = len(body) - 1 - last
            top = min((row for row, line in enumerate(body) if TEXT.search(line)), default=0)
            older = 'old-00' not in shown(chat.board)
            print(f'     {when}: {gap} rows below the last text, first text at row {top}, {len(texts)} rows with text, older ones left: {older}')
            print('\n'.join(f'     |{line}' for line in screen))
            w.check(not (gap > 6 and older), f'{when}: no empty area while there are older messages', '\n'.join(lines))
        rows('at first')
        if others and filtered and not answers:  # The newest page holds none of the person's messages; an older one has all twelve.
            w.check(any(text.startswith('old-') for text in shown(chat.board)), 'the older messages of the person are read', chat.board.text())
        if steps:
            slowly(chat, steps)
            chat.say('new-01 a longer task', answered=False)
            chat.answered('new-01', 40)
            time.sleep(12)
            rows('after a turn of several steps')
            slowly(chat, 0)
        chat.board.send(FILTER, 3)
        chat.board.send(FILTER, 3)
        rows('after the filter was switched twice')
    return run


if __name__ == '__main__':
    main({'pasted': order(WIDE, 8, True), 'pasted-stacked': order(STACKED, 8, True), 'pasted-filtered': order(WIDE, 8, True, True),
          'lines': order(WIDE, 8), 'one-line': order(WIDE, 1), 'typed': order(WIDE, 1, typed=True), 'lines-cr': order(WIDE, 8, end='\r'), 'filter': only(WIDE), 'filter-stacked': only(STACKED),
          'empty': empty(WIDE), 'empty-stacked': empty(STACKED), 'empty-answered': empty(STACKED, answers=True), 'empty-steps': empty(WIDE, 4), 'empty-steps-all': empty(WIDE, 4, False, 0)}, __doc__)
