"""QA-184: when Core refuses a restart that a person asked for on the board, the board says what to run next."""
import os, re, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from member_states import dialog, reached
from world import Board, NotTested, main, until

ENTER, TAB = '\r', '\t'


def started(w, *names):
    """Saved members that a person started with an option whose value TMT does not keep, as it can hold a secret."""
    for name in names:
        w.must('run', '--host', 'pty', '--save', name, 'claude', '--settings', '{"model": "x"}')
        first = until(f'{name} to start', lambda: w.agent(name))
        w.must('talk', name, 'first turn', '--detach')
        until('the first turn', lambda: w.turns(first['session']))
    w.squad('qa', *names)
    return Board(w, names[0], rows=46, cols=170)


def flat(view):
    """The words on the screen without the frames and line breaks of a dialog."""
    return re.sub(r'\s+', ' ', re.sub('[│┃║▌▐╭╮╰╯─━┌┐└┘]', ' ', view.text()))


def advice(w, name):
    """The command that Core itself names for this member."""
    code, said = w.tmt('restart', '--when-idle', '--', name)
    named = re.search(r'tmt restart [^\n`]*--accept-missing-options[^\n`]*', said)
    if code == 0 or not named:
        raise NotTested(f'Core does not refuse the restart of {name} with a command: exit {code}: {said[:600]}')
    return re.sub(r'\s+', ' ', named[0]).strip()


def press(view, label):
    """Presses the button of the open dialog with the keyboard."""
    for _ in range(12):
        at = next((line for line in dialog(view).splitlines() if label in line), '')
        if at and '▌' not in dialog(view):
            break
        view.send(TAB, .3)
    view.send(ENTER)


def says(w, view, *names):
    reached('the refusal', lambda: re.search('[Nn]ot restarted|not started', view.text()), 20)
    time.sleep(1)
    shown, screen = flat(view), view.text()
    w.check(re.search('[Nn]ot restarted|not started', shown), 'the board says that the restart did not happen', screen[-3500:])
    for name in names:
        way = advice(w, name)
        w.check(way in shown, f'and names the command that Core names for {name}: {way}', screen[-3500:])
        w.check(shown.count(way) == 1, 'once', shown.count(way))
    pids = {name: (w.agent(name) or {}).get('pid') for name in names}
    w.check(pids == w.first, 'and the same agents still run', pids)


def edit(w):
    """Edit agent, and its Restart button."""
    view = started(w, 'worker')
    w.first = {'worker': w.agent('worker')['pid']}
    view.send('e', 1.5)
    press(view, 'Restart')
    says(w, view, 'worker')


def batch(w):
    """Restart agents… in the Actions of the squad, for two members."""
    view = started(w, 'worker', 'second')
    w.first = {name: w.agent(name)['pid'] for name in ('worker', 'second')}
    column, row = view.find('▾ qa')
    view.clicked(column + 2, row)
    time.sleep(1)
    view.clicked(*view.find('••• Actions'))
    view.wait('Restart agents…')
    column, row = view.find('Restart agents…')
    view.clicked(column + 1, row)
    view.wait('Restart 2')
    column, row = view.find('Restart 2')
    view.clicked(column + 2, row)
    says(w, view, 'worker', 'second')


if __name__ == '__main__':
    main({'edit': edit, 'batch': batch}, __doc__)
