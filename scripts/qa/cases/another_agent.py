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
        until('the message', lambda: MESSAGE in w.screen(panes['bert']), 20, Failed)  # The agent records it before it shows it.
    except Failed:
        pass
    seen = {name: w.screen(pane) for name, pane in panes.items()}
    w.check(len(w.deliveries(MESSAGE)) == 1 and MESSAGE in seen['bert'] and MESSAGE not in seen['anna'], 'the message goes to bert and not to anna', seen)
    board.clicked(*board.find('─ anna'))
    try:
        board.wait(DRAFT, 5, Failed)
    except Failed:
        pass
    w.check(DRAFT in board.text() and DRAFT not in seen['anna'], 'the text begun for anna is still there, and was not sent', board.text()[-2500:])


def sentence(text, pause=1, says=None):
    """A person types to bert at once. The list has the keyboard, so nothing of it may change a member or run anywhere."""
    def case(w):
        _, board = clicked(w)
        before, ran = w.must('ls'), w.home + '/ran'
        for key in text:
            board.send(key, .06)
        time.sleep(pause)
        board.send('\r', .5)
        shown = ' '.join(board.text().split())
        time.sleep(2.5)
        after = w.must('ls')
        w.check(before == after, f'"{text}" and Enter right after the click change no member', f'before:\n{before}\nafter:\n{after}')
        w.check(not os.path.exists(ran), 'and run nothing in a shell', board.text()[-1500:])
        if says:
            w.check(says in shown, 'the board says why Enter did nothing, and what to do', shown[-1500:])
    return case


def command(w):
    """The other side of `sentence-bang`: ! still opens the form of a command, and Enter runs it once it can be read."""
    _, board = clicked(w)
    ran = w.home + '/ran'
    for key in '!touch $HOME/ran':
        board.send(key, .06)
    time.sleep(1)
    w.check('touch $HOME/ran' in board.text() and not os.path.exists(ran), 'the form shows the whole command, and it did not run yet', board.text()[-2500:])
    board.send('\r')
    try:
        until('the command', lambda: os.path.exists(ran), 5, Failed)
    except Failed:
        pass
    w.check(os.path.exists(ran), 'Enter in the open form runs it', board.text()[-2500:])


if __name__ == '__main__':
    main({'switch': switch, 'sentence': sentence('ok yes do it'), 'sentence-x': sentence('x-ray the build'),
          'sentence-j': sentence('just do it'), 'sentence-k': sentence('keep going'),
          'sentence-t': sentence('try it; echo it >$HOME/ran'),
          'sentence-bang': sentence('!touch $HOME/ran', .06, 'Press it again'), 'command': command}, __doc__)
