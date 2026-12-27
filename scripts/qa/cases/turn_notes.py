"""QA-304 to QA-308: what an agent writes between its steps is in the chat of the person who asked, while it works and afterwards."""
import json, os, re, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Board, NotTested, main, until

SAYS = 'The export is ready for you.'
SAID = re.compile(r'ask-[a-z]+|Step \d+ of the work')


def start(w, provider, steps):
    """The board shows the steps of a turn only where the hooks of TMT are set up."""
    folder, file = {'claude': ('.claude', 'settings.json'), 'codex': ('.codex', 'hooks.json')}[provider]
    os.makedirs(f'{w.home}/{folder}', 0o700, exist_ok=True)
    with open(f'{w.home}/{folder}/{file}', 'w') as settings:
        json.dump({'hooks': {'Stop': [{'hooks': [{'type': 'command', 'command': f"'{w.bin}/tmt' __hook {provider}", 'timeout': 3}]}]}}, settings)
    for name, text in (('steps', str(steps)), ('joins', '')):
        with open(f'{w.home}/{name}', 'w') as told:
            told.write(text)
    w.member('worker', provider)
    w.squad('team', 'worker')


def chat(w):
    board = Board(w, 'worker', rows=60, cols=160)
    board.send('\r', 1)
    return board


def shown(board):
    """What the chat says, from the top; a message box or a list beside it does not count."""
    rows = [line.split('│', 1)[1] if '│' in line else line for line in board.lines()[6:]]
    return SAID.findall(re.sub(r'answers (?:\d+ of )?yours.*', '', '\n'.join(rows)))


def happened(w):
    """The same from the agent's own transcript and the moments at which the person sent."""
    said = [(row[0], text) for row in w.query('SELECT prepared_at_ms, message_text FROM request_attempts') for text in SAID.findall(row[1] if len(row) > 1 else '')]
    folder = w.home
    for base, _, files in os.walk(folder):
        for name in files:
            if not name.endswith('.jsonl') or 'projects' not in base and 'sessions' not in base:
                continue
            for line in open(os.path.join(base, name)):
                row = json.loads(line)
                stamp = row.get('timestamp', '')
                for text in SAID.findall(line) if 'assistant' in line else []:
                    whole, part = re.match(r'(.*?)\.(\d+)Z', stamp).groups()
                    at = time.mktime(time.strptime(whole, '%Y-%m-%dT%H:%M:%S')) - time.timezone
                    said.append((at * 1000 + int(part[:3].ljust(3, '0')), text))
    return [text for _, text in sorted(said)]


def ended(w, count):
    until('the turn to end', lambda: sum(row['event'] == 'Stop' for row in w.rows('hooks')) >= count, 40)


def only_us(w):
    board = chat(w)
    board.send('\x0f')
    board.wait('You + agent')
    return board


def filtered(provider, others_first):
    def run(w):
        """Two messages go into one turn: one of the person, one of another agent. Then a board with "You + agent" opens."""
        start(w, provider, 16)
        w.must('identity', 'create', 'colleague')
        senders = ('colleague', 'qa-person') if others_first else ('qa-person', 'colleague')
        steps = lambda: {text for text in happened(w) if 'Step' in text}
        for number, sender in enumerate(senders):
            until('the step before', lambda: len(steps()) >= number, 20)
            if sender == 'qa-person':
                w.must('talk', 'worker', 'ask-mine', '--identity', sender, '--passthrough')  # As the board sends it.
            else:
                w.must('talk', 'worker', 'ask-other', '--identity', sender, '--detach')
            until(f'the message of {sender}', lambda: len(w.turns()) == number + 1, 20)
        before = steps()
        board = only_us(w)
        new = lambda: {text for text in shown(board) if 'Step' in text} - before
        end = time.time() + 10
        while time.time() < end and not new() and len(steps()) < 16:
            time.sleep(.1)
        seen, running = new(), not any(row['event'] == 'Stop' for row in w.rows('hooks'))
        w.check(running and seen, 'a step is in the chat while the turn runs', f'new {sorted(seen)}, running {running}, before {len(before)}, now {len(steps())}, chat {shown(board)}')
        ended(w, 1)
        for name in ('after the turn', 'on a board that is opened later'):
            if name != 'after the turn':
                board = only_us(w)
            end = time.time() + 10
            wanted = {f'Step {n} of the work' for n in range(13, 17)}  # The older ones are folded.
            while time.time() < end and not wanted <= set(shown(board)):
                time.sleep(.2)
            w.check(wanted <= set(shown(board)) and 'ask-mine' in shown(board), f'{name}: the steps are there', board.text())
            board.close()
    return run


def others(provider):
    def run(w):
        """Only another agent asks: with "You + agent" its steps are not in the chat."""
        start(w, provider, 3)
        w.must('identity', 'create', 'colleague')
        board = only_us(w)
        w.must('talk', 'worker', 'ask-other', '--identity', 'colleague', '--detach')
        until('the message', lambda: w.turns(), 20)
        seen = set()
        until('the end of the turn', lambda: seen.update(shown(board)) or any(row['event'] == 'Stop' for row in w.rows('hooks')), 40)
        time.sleep(3)
        w.check(len(happened(w)) == 4 and not seen | set(shown(board)), 'nothing of it is there, during the turn and after it', f'{seen}\n' + board.text())
    return run


def answer(provider, others_first):
    def run(w):
        """Two messages go into one turn, one of the person and one of another agent. Its last text is for the person."""
        start(w, provider, 3)
        w.must('identity', 'create', 'colleague')
        with open(f'{w.home}/report', 'w') as told:
            told.write('ask\n' + SAYS + '\n')
        senders = ('colleague', 'qa-person') if others_first else ('qa-person', 'colleague')
        live = only_us(w)
        for number, sender in enumerate(senders):
            until('the step before', lambda: sum('Step' in text for text in happened(w)) >= number, 20)
            how, text = ('--passthrough', 'ask-mine') if sender == 'qa-person' else ('--detach', 'ask-other')
            w.must('talk', 'worker', text, '--identity', sender, how)
            until(f'the message of {sender}', lambda: len(w.turns()) == number + 1, 20)
        ended(w, 1)

        def right(text):
            return text.count(SAYS) == 1 and 'worker → qa-person' in text and '▸' not in text and 'worker → colleague' not in text
        for opened in ('in the open chat', 'on a board that is opened later'):
            board = live if opened == 'in the open chat' else only_us(w)
            for shows in ('You + agent', 'Everyone'):
                end = time.time() + 8
                while time.time() < end and not right(chat_text(board)):
                    time.sleep(.2)
                w.check(right(chat_text(board)), f'{opened}, {shows}: the answer is there once, in full, to the person', chat_text(board))
                board.send('\x0f')
                time.sleep(.5)
            board.close()
    return run


def chat_text(board):
    """The chat beside the list, or below it."""
    return '\n'.join(line.split('│', 1)[1] if '│' in line else line for line in board.lines()[6:])


def same(w, board, what):
    wanted = happened(w)
    end = time.time() + 8
    while time.time() < end and shown(board) != wanted:
        time.sleep(.3)
    w.check(shown(board) == wanted, what, f'chat {shown(board)}\n     told {wanted}\n' + board.text())


def joined(provider):
    def run(w):
        """Three messages go into one turn, with a step before and after each."""
        start(w, provider, 4)
        board = chat(w)
        for number, name in enumerate(('ask-first', 'ask-second', 'ask-third')):
            if number:
                until('the next step', lambda: sum('Step' in text for text in happened(w)) >= number, 20)
                time.sleep(.2)
            board.send(name + ' please', .1)
            board.send('\r', .1)
        ended(w, 1)
        same(w, board, 'each step stands after the message before it')
        board.close()
        same(w, chat(w), 'the same on a board that is opened later')
    return run


def joined_others(provider):
    def run(w):
        """Another agent begins the turn, the person joins it; the chat shows everyone."""
        start(w, provider, 4)
        w.must('identity', 'create', 'colleague')
        board = chat(w)
        w.must('talk', 'worker', 'ask-other', '--identity', 'colleague', '--detach')
        until('two steps', lambda: sum('Step' in text for text in happened(w)) >= 2, 20)
        time.sleep(.2)
        board.send('ask-mine please', .1)
        board.send('\r', .1)
        ended(w, 1)
        same(w, board, 'each step stands on its side of the message')
        board.close()
        same(w, chat(w), 'the same on a board that is opened later')
    return run


def long(provider):
    def run(w):
        """A turn of 14 steps with a message after the third; the board opens in the middle."""
        start(w, provider, 14)
        steps = lambda board: [text for text in shown(board) if 'Step' in text]
        w.must('talk', 'worker', 'ask-first', '--identity', 'qa-person', '--detach')
        until('three steps', lambda: sum('Step' in text for text in happened(w)) >= 3, 20)
        w.must('talk', 'worker', 'ask-second', '--identity', 'qa-person', '--passthrough')
        until('five steps', lambda: sum('Step' in text for text in happened(w)) >= 5, 20)
        board, seen = chat(w), []
        while not any(row['event'] == 'Stop' for row in w.rows('hooks')):
            seen.append(steps(board))
            time.sleep(.2)
        numbers = [[int(text.split()[1]) for text in look] for look in seen if look]
        if not numbers:
            raise NotTested('the turn ended before the board showed a step')
        w.check(all(look == list(range(look[-1] - len(look) + 1, look[-1] + 1)) for look in numbers), 'no step is left out between two that are there', numbers)
        for opened in ('after the turn', 'on a board that is opened later'):
            if opened != 'after the turn':
                board = chat(w)
            wanted = [f'Step {number} of the work' for number in range(11, 15)]
            end = time.time() + 8
            while time.time() < end and steps(board) != wanted:
                time.sleep(.3)
            w.check(steps(board) == wanted, f'{opened}: the latest four steps are there, the oldest are folded', board.text())
            board.close()
    return run


def unwatched(provider):
    def run(w):
        """Two turns run while no board is open."""
        start(w, provider, 2)
        for number, name in enumerate(('ask-first', 'ask-second'), 1):
            w.must('talk', 'worker', name, '--identity', 'qa-person', '--detach')
            ended(w, number)
        same(w, chat(w), 'the steps of both turns are there, each with its turn')
    return run


def once(provider):
    def run(w):
        """Another agent asks alone. With "Everyone" its answer is in the chat once."""
        start(w, provider, 2)
        w.must('identity', 'create', 'colleague')
        with open(f'{w.home}/report', 'w') as told:
            told.write('ask\n' + SAYS + '\n')
        board = chat(w)
        w.must('talk', 'worker', 'ask-other', '--identity', 'colleague', '--detach')
        ended(w, 1)
        for opened in ('in the open chat', 'on a board that is opened later'):
            if opened != 'in the open chat':
                board = chat(w)
            until('the answer', lambda: SAYS in chat_text(board), 10)
            time.sleep(2)  # The reply that Core records comes with the last text or just after it.
            text = chat_text(board)
            w.check(text.count(SAYS) == 1 and text.count('→ worker') == 1, f'{opened}: the answer is there once', text)
            board.close()
    return run


def states(provider):
    def run(w):
        """The person asks, and a second message joins the running turn. Both end with it."""
        start(w, provider, 4)
        board = chat(w)
        for number, name in enumerate(('ask-first', 'ask-second')):
            until('the step before', lambda: sum('Step' in text for text in happened(w)) >= number, 20)
            time.sleep(.2)
            board.send(name + ' please', .1)
            board.send('\r', .1)
        ended(w, 1)
        w.check(len(w.turns()) == 2, 'both messages went into one turn', w.turns())
        for opened in ('in the open chat', 'on a board that is opened later'):
            if opened != 'in the open chat':
                board = chat(w)
            end, text = time.time() + 8, ''
            while time.time() < end and text.count('↩ answered') != 2:
                time.sleep(.2)
                text = chat_text(board)
            w.check(text.count('↩ answered') == 2 and '\n  ✓ delivered' not in text, f'{opened}: both messages are answered', text)
            board.close()
    return run


if __name__ == '__main__':
    main({
        'into-others-claude': filtered('claude', True),
        'into-others-codex': filtered('codex', True),
        'into-own-claude': filtered('claude', False),
        'into-own-codex': filtered('codex', False),
        'others-claude': others('claude'),
        'others-codex': others('codex'),
        'answer-others-codex': answer('codex', True),
        'answer-own-codex': answer('codex', False),
        'answer-others-claude': answer('claude', True),
        'joined-claude': joined('claude'),
        'joined-codex': joined('codex'),
        'joined-others-claude': joined_others('claude'),
        'joined-others-codex': joined_others('codex'),
        'long-claude': long('claude'),
        'long-codex': long('codex'),
        'once-codex': once('codex'),
        'once-claude': once('claude'),
        'states-codex': states('codex'),
        'states-claude': states('claude'),
        'unwatched-claude': unwatched('claude'),
        'unwatched-codex': unwatched('codex'),
    }, __doc__)
