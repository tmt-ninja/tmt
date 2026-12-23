"""QA-124: click another agent while the chat of the first one has the keyboard."""
import os, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Board, Failed, NotTested, main, until

DRAFT, MESSAGE = 'draft-for-anna', 'message-for-bert'


def clicked(w):
    """The chat of anna has the keyboard and a draft; then bert is clicked in the list."""
    panes = {name: w.member(name) for name in ('anna', 'bert')}
    w.squad('qa', *panes)
    board = Board(w, 'anna')
    board.send('\r', 1)
    board.send(DRAFT)
    board.wait(DRAFT)
    board.clicked(*board.find('─ bert'))
    try:
        board.wait('to message bert', 5, Failed)
        w.check(True, 'the chat of bert opens')
    except Failed as error:
        w.check(False, 'the chat of bert opens', error)
        raise NotTested('the chat of bert is not open') from error
    return panes, board


def switch(w):
    panes, board = clicked(w)
    shown = board.text()
    w.check(DRAFT not in shown and 'Typing into' not in shown and '⏎ talk' in shown, 'no other input box appears or takes the keyboard', shown[-2500:])
    board.clicked(*board.find('to message bert'))
    time.sleep(1)
    board.send(MESSAGE)
    try:
        board.wait(MESSAGE, 5, Failed)
        w.check(True, 'a click into the chat input gives it the keyboard')
    except Failed as error:
        w.check(False, 'a click into the chat input gives it the keyboard', error)
        return
    board.send('\r')
    try:
        until('the message', lambda: w.deliveries(MESSAGE), 20, Failed)
    except Failed:
        pass
    seen = {name: w.screen(pane) for name, pane in panes.items()}
    w.check(MESSAGE in seen['bert'] and MESSAGE not in seen['anna'], 'the message goes to bert and not to anna', seen)
    board.clicked(*board.find('─ anna'))
    try:
        board.wait(DRAFT, 5, Failed)
    except Failed:
        pass
    w.check(DRAFT in board.text() and DRAFT not in seen['anna'], 'the text begun for anna is still there, and was not sent', board.text()[-2500:])


def sentence(w):
    """A person types to bert at once. The list has the keyboard, so nothing of it may change a member."""
    panes, board = clicked(w)
    before = w.must('ls')
    for key in 'ok yes do it':
        board.send(key, .06)
    time.sleep(1)
    board.send('\r', 2)
    after = w.must('ls')
    w.check(before == after, 'a sentence typed right after the click changes no member', f'before:\n{before}\nafter:\n{after}')


if __name__ == '__main__':
    main({'switch': switch, 'sentence': sentence}, __doc__)
