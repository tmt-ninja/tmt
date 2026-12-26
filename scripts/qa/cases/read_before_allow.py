"""QA-420: on a small board, nobody allows a command that the board has not shown."""
import os, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import NotTested, main, until
from agent_form import DOWN, ENTER, Agent  # Beside this file.

END = '&& rm -rf build'  # The end of the command. The row in the list has no room for it.
BUTTONS = ('Read on', 'Show the choices', 'Answer')


def small(w, host):
    asker = Agent(w, host)
    asker.board.resize(30, 80)
    asker.board.wait('asker')
    return asker


def click(asker):
    for label in BUTTONS:
        if label in asker.board.text():
            asker.board.clicked(*asker.board.find(label))
            return


WAYS = {'Enter': lambda asker: asker.board.send(ENTER),
        'a digit and Enter': lambda asker: (asker.board.send('1', .2), asker.board.send(ENTER)),
        'the mouse': click}


def command(host, menu):
    def case(w):
        asker = small(w, host)
        for number, (way, act) in enumerate(WAYS.items(), 1):
            asker.order('ask', menu)
            asker.board.wait('PERMISSION')
            if number == 1:
                asker.board.send(ENTER, .8)  # From the list to the form.
            seen = False
            for _ in range(12):
                time.sleep(.7)  # Longer than the time in which a new card takes no key.
                seen = seen or END in asker.board.text()
                before = asker.board.text()
                act(asker)
                time.sleep(.5)
                if len(asker.answers()) == number:
                    break
            else:
                raise NotTested(f'{way} never answers:\n{asker.board.text()}')
            w.check(seen, f'with {way}, the command was on the board before the answer', before)
            w.check(asker.answers()[-1] == '1', f'control: with {way}, the agent gets the first option', asker.answers())
            until('the form to leave the board', lambda: 'PERMISSION' not in asker.board.text(), 15)
            time.sleep(1)
    return case


def cut(host):
    """The request is longer than what TMT reads: the board offers no choice, and the terminal takes the answer."""
    def case(w):
        asker = small(w, host)
        asker.order('ask', 'long-command')
        asker.board.wait('PERMISSION')
        asker.board.send(ENTER, .8)
        for act in (*WAYS.values(), lambda asker: asker.board.send(DOWN), *WAYS.values()):
            time.sleep(.7)
            act(asker)
        time.sleep(1)
        shown = asker.board.text()
        w.check(not asker.answers(), 'no key and no click answers', asker.answers())
        w.check('1  Yes' not in shown and 'answers in the terminal' in shown, 'the board says that it has only a part, and where to answer', shown)
        asker.order('close')
        until('the control: the menu was still open', asker.answers, 5)
    return case


if __name__ == '__main__':
    main({'claude': command('pty', 'claude-command'), 'claude-tmux': command('tmux', 'claude-command'),
          'codex': command('pty', 'codex-command'), 'codex-tmux': command('tmux', 'codex-command'),
          'cut': cut('pty'), 'cut-tmux': cut('tmux')}, __doc__)
