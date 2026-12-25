"""QA-116: the conversation agrees with the request through queuing, reopening and retry."""
import json, os, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Board, Failed, NotTested, Terminal, main, until
from first_start import hosted  # Beside this file.

ANSWER = '答えは二番 🌸'


def send(board, text):
    board.send('\r')
    board.send(text)
    board.wait(text)
    board.send('\r')


def request(w, text):
    items = json.loads(w.must('inbox', '--identity', 'worker', '--json'))['items']
    return next((i for i in items if text in i['preview']), None)


def offline(w):
    w.must('identity', 'create', 'worker')
    w.squad('qa', 'worker')
    board = Board(w, 'worker', cols=120)
    send(board, 'QA offline 0')
    def eligible():
        item = request(w, 'QA offline 0')
        if item and item['messageState']['state'] == 'not_sent' and item['messageState']['canSendNow']:
            return item

    item = until('the offline request eligible for Send now', eligible)
    board.wait('Send now')
    return board, item


def queued(w):
    board, _ = offline(w)
    board.wait(['Sent as a request', 'Queued as a request'], 5, Failed)
    screen = board.text()
    w.check('Sent as a request' not in screen and 'Queued as a request' in screen
            and 'worker: ○ queued' in screen, 'the notice and status both say queued', screen[-500:])


def reopen(w):
    board, first = offline(w)
    send(board, 'QA offline 1')
    second = until('the second request', lambda: request(w, 'QA offline 1'))
    board.close()
    board = Board(w, 'worker', cols=120)
    for item in (first, second):
        exchange = json.loads(w.must('x', 'show', item['requestId'], '--identity', 'qa-person', '--json'))['exchange']
        prompt = exchange['prompt']
        if prompt['message'] != item['preview'] or len(prompt['message'].encode()) != prompt['messageBytes']:
            raise NotTested('the full prompt is not retained')
        board.wait(prompt['message'], 10, Failed)
    w.check('input truncated' not in board.text(), 'no warning for either complete message')


def check_frames(w, board, start):
    # A single redraw can contradict the footer. Replay synchronized output
    # through a second private terminal so sampling cannot skip that redraw.
    end = b'\x1b[?2026l'
    raw = bytes(board.raw)
    first = raw[:start].count(end)
    frames = raw.split(end)[:-1]
    draw = Terminal(w, 'cat', rows=board.size[0], cols=board.size[1])
    seen = False
    for index, frame in enumerate(frames):
        # The title follows the frame on the same pipe, and confirms tmux drew it.
        title = f'frame-{index}'
        draw.screen.write(frame + end + f'\x1b]2;{title}\x07'.encode())
        if index < first:
            continue
        until('the replayed frame', lambda: w.tmux(
            'display-message', '-p', '#{pane_title}', server=draw.draw) == title, 2)
        screen = draw.text()
        if 'worker: ✓ delivered' in screen or 'answered' in screen or ANSWER in screen:
            if 'Send now' in screen or 'not sent' in screen:
                rows = [line.strip() for line in screen.splitlines()
                        if any(label in line for label in ('worker:', 'Send now', 'not sent', 'answered', ANSWER))]
                raise Failed(f'frame {index} still offers retry after delivery: {rows}')
            seen |= ANSWER in screen
    if not seen:
        raise NotTested('the replay did not include the retained answer')
    w.check(True, 'no retry in any delivered or answered frame')


def retry(w):
    board, item = offline(w)
    w.member('worker')
    board.send('\x12')
    board.wait('Send now')
    pending = request(w, 'QA offline 0')
    if not pending or pending['requestId'] != item['requestId'] or not pending['messageState']['canSendNow']:
        raise NotTested('the same request must still be eligible')
    incoming = json.loads(w.must('x', 'show', item['requestId'], '--incoming', '--identity', 'worker', '--json'))
    receipt = incoming['exchange']['reply']['receipt']
    start = len(board.raw)
    board.send('\x13')
    until('delivery to the agent', lambda: w.deliveries('QA offline 0'), 10, Failed)
    code, _ = w.tmt('reply', item['requestId'], '--receipt', receipt, '--message', ANSWER)
    if code:
        raise NotTested('the recipient could not submit its reply')
    board.wait(ANSWER, 10, Failed)
    check_frames(w, board, start)
    exchange = json.loads(w.must('x', 'show', item['requestId'], '--identity', 'qa-person', '--json'))['exchange']
    w.check(exchange['final']['response'] == ANSWER and not exchange['messageState']['canSendNow']
            and len(w.deliveries('QA offline 0')) == 1, 'one delivery and a settled request')


def live(w, away=False):
    if not hosted():
        raise NotTested('it runs `tmt setup`, which writes settings of a provider: only on a hosted CI runner')
    for provider in ('claude', 'codex'):
        w.must('setup', provider, '--no-usage', '--yes')
        w.member(provider + '-qa', provider)
    w.squad('qa', 'claude-qa', 'codex-qa')
    board = Board(w, 'claude-qa', cols=120)
    for name in ('claude-qa', 'codex-qa'):
        if name != board.member:
            board.clicked(*board.find('─ ' + name))
            board.member = name
            until('the second member selected', board.selected)
        text = 'live-' + name
        send(board, text)
        switched = 0
        if away:
            board.clicked(*board.find('Activity'))
            board.wait('Recipients')
            switched = time.time()
        until('the live message', lambda: w.deliveries(text), 10, Failed)
        session = w.agent(name)['session']
        hook = until('the member gave its answer', lambda: next((
            h for h in w.rows('hooks') if h['session'] == session and h['event'] == 'Stop' and 'error' not in h
        ), None))
        answered = hook['at'] / 1000
        if answered < switched:
            raise NotTested('the reply preceded the page switch')
        if away:
            board.clicked(*board.find('Agents'))
        try:
            def received():
                if board.selected() and any(line.rstrip().endswith('  ok') for line in board.lines()):
                    return time.time() - answered

            delay = until('answer in the conversation', received, 8, Failed)
            w.check(delay <= 2, f'{name} answer within two seconds', f'{delay:.3f} s')
        except Failed:
            print(name, [line.split('│')[-1].strip() for line in board.lines()[9:] if line.split('│')[-1].strip()])
            raise
        w.check(len(w.deliveries(text)) == 1 and 'not sent' not in board.text(), f'{name} got one message')


if __name__ == '__main__':
    main({'queued': queued, 'reopen': reopen, 'retry': retry, 'live': live, 'away': lambda w: live(w, True)}, __doc__)
