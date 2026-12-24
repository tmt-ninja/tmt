"""QA-144: a person deletes a member on the board, in every state, on every host. It works the first time,
or the dialog offers a choice that ends in a deleted member."""
import os, re, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from member_states import back_on_the_board, choose, dialog, member_in, new_shell, reached, running
from world import Board, NotTested, main, until

LAST = ('Stop it now and delete', 'Delete anyway', 'Delete identity')


def press(view, label):
    """Chooses a button of the open dialog with Tab, and presses it."""
    for _ in range(6):
        if '›' + label in dialog(view):
            view.send('\r')
            return
        view.send('\t', .3)
    raise NotTested(f'{label!r} cannot be chosen:\n{dialog(view)}')


def listed(view, name):
    return any(re.search(r'[├└]─ ' + re.escape(name) + r'\b', line) for line in view.lines())


def deleted(w, name):
    return w.identity(name) is None


def ask(view):
    view.send('x', .8)
    if 'Close and delete' in dialog(view):
        press(view, 'Close and delete')
        time.sleep(.8)
    press(view, 'Delete')


def finish(w, view, name, seconds=30):
    """Waits for the end of a delete; what the person has to read on the way is returned."""
    began, said = time.time(), []

    def over():
        text = dialog(view)
        if text and 'Checking and applying' not in text and text not in said:
            said.append(text)
        return deleted(w, name) or any(label in text for label in LAST)
    reached('the delete to end', over, seconds)
    return time.time() - began, said


def one(state, host='pty'):
    def case(w):
        view, first = member_in(w, state, host)
        ask(view)
        took, said = finish(w, view, 'worker')
        if not deleted(w, 'worker'):
            ways = [label for label in LAST[:2] if said and label in said[-1]]
            if state not in ('paused', 'stays'):
                w.check(False, 'the member is deleted the first time', '\n'.join(said) or view.text()[:1500])
            elif not w.check(ways, 'the dialog offers a choice that ends in a deleted member', '\n'.join(said) or view.text()[:1500]):
                press(view, 'Delete identity') if said and LAST[2] in said[-1] else None
                time.sleep(5)
                print('     after the only button that is there:\n' + (dialog(view) or view.text()[:800]))
                return
            else:
                press(view, ways[0])
                w.check(reached('the delete', lambda: deleted(w, 'worker'), 30), 'and that choice deletes the member', dialog(view))
        print(f'     {took:.1f} s')
        w.check(deleted(w, 'worker'), 'the member is not known any more', view.text()[:800])
        w.check(reached('the row to go', lambda: not listed(view, 'worker'), 10), 'its row leaves the board', view.text()[:2500])
        w.check(reached('the agent to end', lambda: not running(w, first), 5), 'its agent has ended', [a['pid'] for a in w.agents()])
        usable(w, view)
    return case


def usable(w, view):
    view.send('?')
    w.check(reached('the help', lambda: 'effective scoped bindings' in view.text(), 5), 'the board takes keys again', view.text()[:1200])


def plain(w):
    """A member that is only a shell, made with the form of the board."""
    w.members_of_qa = []
    w.member('worker', 'claude', 'pty')
    w.squad('qa', 'worker')
    view = Board(w, 'worker', rows=46, cols=170)
    new_shell(view, 'terminal')
    until('the member', lambda: w.identity('terminal'))
    back_on_the_board(view, 'terminal')
    ask(view)
    took, said = finish(w, view, 'terminal')
    w.check(deleted(w, 'terminal'), 'a plain-shell member is deleted the first time', '\n'.join(said) or view.text()[:1500])
    w.check(w.agent('worker'), 'the other member still runs')


def twenty(host):
    """Twenty ordinary deletes, one after another, without a second try."""
    def case(w):
        names, late = [f'm{n:02}' for n in range(20)], []
        for name in names:
            w.member(name, 'claude', host)
        w.squad('qa', *names)
        view = Board(w, names[0], rows=60, cols=170)
        for name in names:
            choose(view, name)
            ask(view)
            took, said = finish(w, view, name, 25)
            if not deleted(w, name):
                late.append((name, said or view.text()[:1200]))
                view.send('\x1b', .5)
            else:
                reached('the row to go', lambda: not listed(view, name), 10)
        w.check(not late, '20 of 20 members are deleted the first time', f'{len(late)} not: {late[:2]}')
        w.check(not w.agents(), 'and no agent is left', len(w.agents()))
    return case


if __name__ == '__main__':
    variants = {f'{state}-{host}': one(state, {'built-in': 'pty'}.get(host, host))
                for host in ('built-in', 'tmux') for state in ('idle', 'working', 'stays', 'paused', 'ended', 'gone')}
    main({**variants, 'shell': one('shell'), 'program': one('program'), 'plain-shell': plain,
          'twenty-built-in': twenty('pty'), 'twenty-tmux': twenty('tmux')}, __doc__)
