"""QA-132: answer the question of an agent on the board; it comes back, or closes while the person types."""
import os, re, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Board, Failed, NotTested, main, until

MENU = os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support', 'menu.py')
DOWN, ENTER = '\x1b[B', '\r'


class Agent:
    """An agent that shows a question in its terminal, and its member on the board."""

    def __init__(self, w, host):
        self.w, self.folder = w, w.home + '/menu'
        os.mkdir(self.folder, 0o700)
        command = [sys.executable, os.path.realpath(MENU), self.folder]
        if host == 'tmux':
            self.pane = w.pane()
            w.type(self.pane, 'tmt run --save asker ' + ' '.join(command))
        else:
            w.must('run', '--host', host, '--save', 'asker', *command)
        until('the member', lambda: (w.identity('asker') or {}).get('host'))
        w.squad('qa', 'asker')
        self.board = Board(w, 'asker')

    def order(self, name, text=''):
        with open(f'{self.folder}/{name}.new', 'w') as file:
            file.write(text)
        os.rename(f'{self.folder}/{name}.new', f'{self.folder}/{name}')

    def answers(self):
        try:
            with open(self.folder + '/answers') as file:
                return file.read().splitlines()
        except FileNotFoundError:
            return []

    def selected(self):
        """The number of the option that the board has selected, or None without a form."""
        found = re.search(r'┃▸ (\d) ', self.board.text())
        return found and int(found[1])

    def shown(self):
        """The right side of the board, where the form is."""
        return '\n'.join(line.rsplit('│', 1)[-1] for line in self.board.lines() if line.count('│') and line.rsplit('│', 1)[-1].strip())

    def ask(self, name):
        self.order('ask', name)
        until('the form on the board', self.selected, 15)

    def closed(self):
        until('the form to leave the board', lambda: not self.selected(), 15)


def choose(asker):
    """The person goes from the list to the form, takes the second option and presses Enter."""
    asker.ask('permission')
    asker.board.send(ENTER, 1)
    asker.board.send(DOWN, 2.5)  # Longer than two readings of the terminal.
    if asker.selected() != 2:
        raise NotTested('the second option is not selected:\n' + asker.shown())
    asker.board.send(ENTER)
    until('the answer', asker.answers, 10)
    asker.closed()
    if asker.answers() != ['2']:
        raise NotTested(f'the agent got {asker.answers()}, not the second option')


def again(host):
    def case(w):
        asker = Agent(w, host)
        choose(asker)
        time.sleep(1)
        asker.ask('permission')
        w.check(asker.selected() == 1, 'the same question comes back with the option selected that the terminal selects', asker.shown())
    return case


def stray(name, what):
    """An Enter that was meant for something else, at the moment when a question appears."""
    def case(w):
        asker = Agent(w, 'pty')
        choose(asker)
        time.sleep(1)
        asker.ask(name)
        asker.board.send(ENTER, 2)
        w.check(asker.answers() == ['2'], f'an Enter right when {what} answers nothing', asker.answers())
    return case


def typed(w):
    """The question is answered in the terminal while the person types an answer on the board."""
    asker, ran = Agent(w, 'pty'), w.home + '/ran'
    asker.ask('question')
    asker.board.send(ENTER, 1)
    asker.board.send('3', .5)
    asker.board.send('keep the old', .5)
    if 'keep the old' not in asker.board.text():
        raise NotTested('the form does not take text:\n' + asker.board.text()[-2500:])
    asker.order('close')
    until('the menu to close', asker.answers, 5)
    while asker.selected():  # A person who types on until the form is gone.
        asker.board.send('e', .1)
    for key in ' !touch $HOME/ran':
        asker.board.send(key, .1)
    asker.board.send(ENTER, 2)
    shown = asker.board.text()
    seen = '\n'.join(line for line in shown.split('\n')[8:] if line.strip(' │'))
    w.check(not os.path.exists(ran), 'the rest of the sentence and its Enter run no command', seen)
    w.check('┌' not in shown and '╭' not in shown, 'and open no dialog', seen)
    w.check('keep the old' in shown, 'the typed answer is still there', seen)


if __name__ == '__main__':
    main({'again': again('pty'), 'again-tmux': again('tmux'), 'stray': stray('permission', 'the same question comes back'),
          'stray-other': stray('question', 'another question appears'), 'typed': typed}, __doc__)
