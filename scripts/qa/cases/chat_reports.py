"""QA-243: what an agent tells the person after a message of another agent or of a schedule, in the chat on the board."""
import json, os, re, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
sys.path.insert(0, os.path.dirname(os.path.realpath(__file__)))
from steady_chat import Chat, chat_part
from world import NotTested, main, until

FILTER = '\x0f'  # Ctrl+O
WIDE, STACKED = (50, 180), (50, 80)
FIRST, REST = 'Version 2.4 要讀的報告 is installed', 'the export says why it failed'
ASKED = 'far-01 the build is ready'


def reports(w, word):
    """A turn whose text has `word`, or one of several between |, ends with a report of several lines."""
    with open(w.home + '/report', 'w') as file:
        file.write(f'{word}\n**{FIRST}**.\n\n- {REST}.\n')


def reported(w, count=1):
    def ends():
        return len([row for row in w.rows('hooks') if row['event'] == 'Stop'])
    before = ends()
    return lambda: until('the turn to end', lambda: ends() >= before + count, 150)


def by_digest(chat, several=False):
    """bert, and also cora, write to anna, whose messages are delivered together: her turn starts with the checklist."""
    w = chat.w
    panes = [chat.panes['bert'], *([w.member('cora')] if several else [])]
    w.must('digest', 'anna', '30s')
    w.must('digest', 'tick')  # From here on her messages wait.
    reports(w, 'waiting')
    done = reported(w)
    for pane, text in zip(panes, (ASKED, 'far-02 the notes are ready')):
        w.type(pane, f'sh:tmt talk anna "{text}" --detach')

    def held():
        return next(row['heldCount'] for row in json.loads(w.must('digest', 'status', '--json'))['members'] if row['name'] == 'anna')
    until('the messages to wait for the checklist', lambda: held() == len(panes))
    w.type(w.pane(), 'tmt tick run')
    done()
    return 'bert, cora' if several else 'bert'


def by_several(chat):
    return by_digest(chat, True)


def by_schedule(chat):
    w = chat.w
    reports(w, 'far-01|waiting')  # it may come in the checklist
    done = reported(w)
    w.must('ops', 'squad', 'cron', 'add', 'qa', 'anna', '--every', '1m', ASKED, '--identity', 'anna')
    if w.tmt('service', 'status')[0] == 0:
        w.must('service', 'start')
    done()
    w.must('ops', 'squad', 'cron', 'pause', 'qa', 'c1', '--identity', 'anna')
    return 'job j1'  # as `tmt orch job` names it; a squad timer has no title


def by_hand(size):
    def run(w):
        """The person runs a job by hand: its message is not one that the person wrote."""
        chat = Chat(w, size)
        reports(w, 'far-01|waiting')  # it may come in the checklist
        w.must('ops', 'squad', 'cron', 'add', 'qa', 'anna', '--every', '6h', ASKED, '--identity', 'anna')
        done = reported(w)
        w.must('ops', 'squad', 'cron', 'send', 'qa', 'c1')
        done()
        until('the report on the board', lambda: FIRST in chat.board.text(), 20)
        for when in ('without the filter', 'with it'):
            seen = '\n'.join(chat_part(chat.board.lines()))
            w.check(ASKED in seen and 'sent by job j1' in seen, f'{when}: the message says that a job sent it', seen)
            w.check(REST in seen, f'{when}: the whole answer is there', seen)
            chat.board.send(FILTER, 1.5)
    return run


def report(size, turn):
    def run(w):
        chat = Chat(w, size)
        who = turn(chat)

        def rows():
            return chat_part(chat.board.lines())

        def row(text):
            return next((line for line in rows() if text in line), '')

        def whole(when):
            try:
                until('the report on the board', lambda: row(FIRST), 20)
            except NotTested as error:
                raise NotTested(f'{error}; anna took {[turn["text"][:60] for turn in w.turns()[-2:]]}\n{chat.board.text()}')
            time.sleep(1)
            seen = '\n'.join(rows())
            w.check(REST in seen and row(ASKED), f'{when}: without the filter the message and the whole report are there', seen)
            w.check(re.search(rf'after .*{who}', seen), f'{when}: the report says after whom it came', seen)

        def one(when):
            time.sleep(1.5)
            seen = '\n'.join(rows())
            w.check('▸' in row(FIRST), f'{when}: with "You + agent" the report is one row', seen)
            w.check(REST not in seen and not row(ASKED), f'{when}: without its other lines and without the message', seen)
            w.check('hidden' in chat.board.text(), f'{when}: the header counts what is hidden', chat.board.text()[:400])

        whole('at first')
        chat.board.send(FILTER)
        one('at first')
        chat.board.send('\x1b', 1)  # An open message box holds a reload back.
        before = len(chat.board.raw)
        w.touch_ops()  # as an upgrade does; the board starts itself again
        try:
            until('the board to reload', lambda: chat.board.text() and b'\x1b[?1049h' in bytes(chat.board.raw[before:]), 60)
        except NotTested as error:
            raise NotTested(f'{error}\n{chat.board.text()}')
        until('the chat after the reload', lambda: row(FIRST), 20)
        if '^O You' not in chat.board.text() and 'You + agent' not in chat.board.text():
            whole('after a reload')
            chat.board.send(FILTER)
        one('after a reload')
        chat.board.close()
        chat.open()
        chat.board.send('', 2)
        if 'You + agent' not in chat.board.text() and '^O You' not in chat.board.text():
            whole('on a board that is opened again')
            chat.board.send(FILTER)
        one('on a board that is opened again')
        column, line = chat.board.find(FIRST)
        chat.board.clicked(column, line)
        time.sleep(1)
        seen = '\n'.join(rows())
        w.check(REST in seen and '▾ anna' in seen and not row(ASKED), 'a click opens it', seen)
        chat.board.clicked(*chat.board.find('▾ anna'))
        time.sleep(1)
        w.check(REST not in '\n'.join(rows()) and '▸' in row(FIRST), 'and closes it', '\n'.join(rows()))
    return run


if __name__ == '__main__':
    main({'digest': report(WIDE, by_digest), 'digest-stacked': report(STACKED, by_digest), 'several': report(WIDE, by_several), 'schedule': report(WIDE, by_schedule), 'by-hand': by_hand(WIDE)}, __doc__)
