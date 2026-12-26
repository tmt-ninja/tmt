"""QA-303: what an agent writes to the person by itself, in its open chat on the board."""
import json, os, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
sys.path.insert(0, os.path.dirname(os.path.realpath(__file__)))
from steady_chat import Chat, chat_part
from world import main, until

SOON = 2  # seconds: the board looks once a second
REFRESHES = 11  # seconds in which the board reads everything again, twice


def chat_text(chat):
    return '\n'.join(chat_part(chat.board.lines()))


def asks(chat, name):
    """anna writes to the person; how long until it is in the chat, and its request."""
    sent = json.loads(chat.w.must('talk', 'qa-person', f'{name} which colour do you want?', '--identity', 'anna', '--detach', '--json'))
    begun = time.time()
    until(f'{name} in the chat', lambda: name in chat_text(chat), 20)
    return time.time() - begun, sent['requestId']


def steady(chat, count, name, what):
    """Through two refreshes the message is there as often as it was."""
    seen, end = set(), time.time() + REFRESHES
    while time.time() < end:
        seen.add(chat_text(chat).count(name))
        time.sleep(.1)
    chat.w.check(seen == {count}, what, f'it was there {sorted(seen)} times')


def arrives(w):
    chat = Chat(w, (50, 180))
    took = []
    for n in range(6):
        time.sleep(1.3)  # not in step with the refresh
        took.append(asks(chat, f'ask-{n}')[0])
    print('     in the chat after', ', '.join(f'{one:.1f}' for one in took), 's')
    w.check(max(took) <= SOON, f'each message is in the open chat within {SOON} s', took)
    steady(chat, 1, 'ask-5', 'and stays there, once')


def closes(opened_again):
    def run(w):
        """One question is withdrawn and one answered; then the person writes again."""
        chat = Chat(w, (50, 180))
        if opened_again:
            chat.board.close()
            chat.open()
        for name, says, end in (('ask-withdrawn', 'withdrawn', lambda request: w.must('x', 'withdraw', '--reason', 'obsolete', request, '--identity', 'anna')),
                                ('ask-second', 'answered', lambda request: w.must('answer', 'anna', 'blue-as-the-sea', '--request', request, '--identity', 'qa-person'))):
            _, request = asks(chat, name)
            time.sleep(1.3)
            end(request)
            begun = time.time()
            while says not in below(chat, name) and time.time() - begun < REFRESHES:
                time.sleep(.1)
            took = time.time() - begun
            print(f'     {name}: closed after {took:.1f} s')
            w.check(took <= SOON, f'{name}: the chat says so within {SOON} s', took)
            steady(chat, 1, name, f'{name}: it stays there, once')
        w.check(chat_text(chat).count('blue-as-the-sea') == 1, 'the answer is there once', chat_text(chat))
        chat.say('new-01 words after it')
        in_order(chat, 'after the person wrote again')
        chat.board.close()
        chat.open()
        until('the chat of the new board', lambda: 'new-01' in chat_text(chat), 20)
        in_order(chat, 'on a board that is opened again')
    return run


def below(chat, name):
    """The row under a message."""
    rows = chat_text(chat).split('\n')
    at = [index for index, row in enumerate(rows) if name in row]
    return rows[at[-1] + 1] if at and at[-1] + 1 < len(rows) else ''


def in_order(chat, when):
    text = chat_text(chat)
    places = [text.find(one) for one in ('ask-withdrawn', 'ask-second', 'blue-as-the-sea', 'new-01')]
    chat.w.check(-1 not in places and places == sorted(places), f'{when}: both questions and the answer stand at their time', text)
    chat.w.check('withdrawn' in below(chat, 'ask-withdrawn') and 'answered' in below(chat, 'ask-second'), f'{when}: each says what became of it', text)


if __name__ == '__main__':
    main({'arrives': arrives, 'closed': closes(False), 'closed-new': closes(True)}, __doc__)
