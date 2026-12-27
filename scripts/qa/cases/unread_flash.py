"""QA-309: the list never calls an answer unread that comes into the chat in front of the person."""
import os, re, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
sys.path.insert(0, os.path.dirname(os.path.realpath(__file__)))
from steady_chat import Chat, Frames
from world import Failed, NotTested, main, until

AFTER = 7  # seconds: the board reads everything again at least once


def unread(screen):
    return [line.strip() for line in screen if re.search(r'\d unread', line)]


def opened(w):
    """Six messages with their answers, every single frame."""
    chat, bad, looked = Chat(w, (50, 180)), [], 0
    time.sleep(AFTER)
    frames = Frames(w, chat.board)
    frames.seen = len(chat.board.raw)
    for n in range(6):
        chat.say(f'new-{n:02d} words')
        time.sleep(1.3)  # not in step with the refresh
    time.sleep(AFTER)
    chat.board.text()
    for count, screen in frames.next():
        looked += any('new-' in line for line in screen)
        bad += [(count, line) for line in unread(screen)]
    frames.close()
    if not looked:
        raise NotTested('no frame shows the new messages')
    print(f'     {looked} frames with a new message, {len(bad)} with an unread count')
    w.check(not bad, 'no frame counts an answer of the open chat as unread', bad[:4])


def away(w):
    """The person is in another program: the answer counts, until they come back."""
    chat = Chat(w, (50, 180))
    time.sleep(AFTER)
    chat.board.send('new-00 words', .1)
    chat.board.send('\r')
    chat.board.send('\x1b[O')
    until('the answer to count as unread', lambda: unread(chat.board.lines()), 15, Failed)
    chat.board.send('\x1b[I')
    until('nothing to be unread for the person who came back', lambda: not unread(chat.board.lines()), 10, Failed)
    w.check(True, 'an answer behind the back of the person counts, and is read when they come back')


if __name__ == '__main__':
    main({'open': opened, 'away': away}, __doc__)
