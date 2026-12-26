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


def goes(w):
    chat = Chat(w, (50, 180))
    # Where the person wrote in this board, the last question stays below that text.
    chat.board.close()
    chat.open()
    for name, end in (('ask-withdrawn', lambda request: w.must('x', 'withdraw', '--reason', 'obsolete', request, '--identity', 'anna')),
                      ('ask-answered', lambda request: w.must('answer', 'anna', 'blue', '--request', request, '--identity', 'qa-person'))):
        _, request = asks(chat, name)
        time.sleep(1.3)
        end(request)
        begun = time.time()
        until(f'{name} to go', lambda: name not in chat_text(chat), 20)
        took = time.time() - begun
        print(f'     {name}: gone after {took:.1f} s')
        w.check(took <= SOON, f'{name}: gone within {SOON} s', took)
        steady(chat, 0, name, f'{name}: it does not come back')


if __name__ == '__main__':
    main({'arrives': arrives, 'goes': goes}, __doc__)
