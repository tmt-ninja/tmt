"""QA-302: a person's message stands in the chat from the moment it is sent, at that place."""
import os, re, sqlite3, sys, time
from concurrent.futures import ThreadPoolExecutor
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Board, Failed, NotTested, main, until

MARK = re.compile(r'\b(?:mine|other)-[a-z0-9]+')


def start(w):
    pane = w.member('worker')
    w.squad('team', 'worker')
    w.must('identity', 'create', 'colleague')
    return pane


def away(w, pane):
    w.must('stop', 'worker')


def back(w, pane):
    w.type(pane, 'clear; tmt resume worker')
    until('the agent to be back', lambda: any(row['event'] == 'SessionStart' for row in w.rows('hooks')[-2:]), 20)
    time.sleep(1)


def flood(w, first, count):
    def one(n):
        w.must('talk', 'worker', f'other-{n:03d}', '--identity', 'colleague', '--detach')
    with ThreadPoolExecutor(4) as pool:
        list(pool.map(one, range(first, first + count)))


def chat(w):
    board = Board(w, 'worker', rows=44, cols=160)
    board.send('\r', 1)
    return board


def right(board):
    return [line.split('│', 1)[1] if '│' in line else '' for line in board.lines()[8:]]


def write(board, text):
    board.send(text, .4)
    board.send('\r', 1)


def seen(board, wanted, seconds=25):
    """Goes up through the chat as a person does; the marks that it showed."""
    board.send('\x1b', .3)
    board.send('\x1b[Z', .4)
    marks, end = set(), time.time() + seconds
    while time.time() < end and not wanted <= marks:
        marks |= set(MARK.findall('\n'.join(right(board))))
        board.send('\x1b[5~', .25)
    return marks


def two(w):
    """Two messages wait for an agent that is away; one press sends both, in their order."""
    pane = start(w)
    board = chat(w)
    away(w, pane)
    write(board, 'mine-a away')
    write(board, 'mine-b away')
    board.wait('Send 2 waiting', fault=Failed)
    back(w, pane)
    w.check(not w.deliveries('mine-a away'), 'nothing is sent by itself', w.turns())
    board.send('\x13', 1)
    until('both messages', lambda: w.deliveries('mine-a away') and w.deliveries('mine-b away'), 20, Failed)
    said = ' '.join(row['text'] for row in w.turns())
    w.check(said.index('mine-a away') < said.index('mine-b away'), 'the oldest goes first', said)
    w.check(all(len(w.deliveries(f'mine-{x} away')) == 1 for x in 'ab'), 'each is sent once')


def older(w):
    """The person's waiting message is older than one page of requests, in a board that is opened later."""
    pane = start(w)
    away(w, pane)
    w.must('talk', 'worker', 'mine-old', '--identity', 'qa-person', '--detach')
    flood(w, 0, 70)
    board = chat(w)
    until('the newest message', lambda: 'other-069' in '\n'.join(right(board)), 15)
    marks = seen(board, {'mine-old'})
    w.check('mine-old' in marks, "the person's message is in the chat", sorted(marks)[:5])


def filled(w):
    """With "You + agent" on, the chat of an agent that is away shows all that the person wrote."""
    pane = start(w)
    away(w, pane)
    for n in range(4):
        w.must('talk', 'worker', f'mine-{n}', '--identity', 'qa-person', '--detach')
        flood(w, n * 30, 30)
    board = chat(w)
    until('the newest message', lambda: 'other-11' in '\n'.join(right(board)), 15)
    board.send('\x0f', 1)
    wanted = {f'mine-{n}' for n in range(4)}
    end = time.time() + 12
    while time.time() < end and not wanted <= set(MARK.findall('\n'.join(right(board)))):
        time.sleep(.3)
    marks = set(MARK.findall('\n'.join(right(board))))
    w.check(marks == wanted, 'the chat fills with the messages of the person', sorted(marks))


def late(w):
    """A message waits, a later one is taken first, and then the agent takes the first."""
    pane = start(w)
    board = chat(w)
    away(w, pane)
    write(board, 'mine-first')
    back(w, pane)
    write(board, 'mine-second')
    until('the second message', lambda: w.deliveries('mine-second'), 20)
    time.sleep(3)
    board.send('\x13', 1)
    until('the first message', lambda: w.deliveries('mine-first'), 20, Failed)
    time.sleep(4)
    board.close()
    board = chat(w)  # Core's order, without what the first board remembers.
    time.sleep(2)
    shown = '\n'.join(right(board))
    marks = [m for m in MARK.findall(re.sub(r'answers .*', '', shown)) if m in ('mine-first', 'mine-second')]
    w.check(marks[:2] == ['mine-first', 'mine-second'], 'the first message stays where it was sent', shown)
    w.check('answers yours of' in shown, 'its answer, at the end, says which message it answers', shown)
    said = re.search(r'answers yours of (\d\d):(\d\d)', shown)
    now = time.localtime()
    passed = (now.tm_hour * 60 + now.tm_min - int(said[1]) * 60 - int(said[2])) % 1440 if said else None
    w.check(passed is not None and passed <= 10, 'the time of that message is in the zone of this computer', shown)


def aged(w, text, hours):
    """Makes a message of this private world older, since no case can wait that long."""
    store = sqlite3.connect(w.home + '/tmt/tmt.db', timeout=10)
    with store:
        found = store.execute('''UPDATE request_attempts SET prepared_at_ms = prepared_at_ms - ?1, expires_at_ms = expires_at_ms - ?1
            WHERE message_text = ?2''', (hours * 3600000, text)).rowcount
    store.close()
    if found != 1:
        raise NotTested(f'{found} messages are {text}')


def hours(w):
    """Two messages wait for hours, one of them after one that is too old; one press sends both."""
    pane = start(w)
    away(w, pane)
    for text, old in (('mine-ancient', 8 * 24), ('mine-a', 3), ('mine-b', 2)):
        w.must('talk', 'worker', text, '--identity', 'qa-person', '--detach')
        aged(w, text, old)
    board = chat(w)
    board.wait('Send 2 waiting', fault=Failed)
    w.check('it will not be sent any more' in board.text(), 'the message that is too old says so', board.text())
    back(w, pane)
    board.send('\x13', 1)
    until('both messages', lambda: w.deliveries('mine-a') and w.deliveries('mine-b'), 20, Failed)
    said = ' '.join(row['text'] for row in w.turns())
    w.check(said.index('mine-a') < said.index('mine-b'), 'the oldest goes first', said)
    w.check(all(len(w.deliveries(f'mine-{x}')) == 1 for x in 'ab'), 'each is sent once')
    w.check(not w.deliveries('mine-ancient'), 'the one that is too old is not sent')


if __name__ == '__main__':
    main({'two': two, 'older': older, 'filled': filled, 'late': late, 'hours': hours}, __doc__)
