"""QA-144: a person deletes a member on the board, in every state, on every host. It works the first time,
or the dialog offers a choice that ends in a deleted member."""
import os, re, signal, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from member_states import back_on_the_board, choose, dialog, member_in, new_shell, reached, running
from world import Board, NotTested, Terminal, main, until

LAST = ('Stop it now and delete', 'Delete anyway', 'End it and delete', 'Delete and close the terminal', 'Delete identity')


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
        took, said = finish(w, view, 'worker', 75)  # A stop may take a minute.
        if not deleted(w, 'worker'):
            ways = [label for label in LAST[:-1] if said and label in said[-1]]
            if state not in ('paused', 'ctrlz', 'stays', 'program'):
                w.check(False, 'the member is deleted the first time', '\n'.join(said) or view.text()[:1500])
            elif not w.check(ways, 'the dialog offers a choice that ends in a deleted member', '\n'.join(said) or view.text()[:1500]):
                press(view, 'Delete identity') if said and LAST[-1] in said[-1] else None
                time.sleep(5)
                print('     after the only button that is there:\n' + (dialog(view) or view.text()[:800]))
                return
            else:
                careful(w, view, state)
                press(view, ways[0])
                w.check(reached('the delete', lambda: deleted(w, 'worker'), 30), 'and that choice deletes the member', dialog(view))
        print(f'     {took:.1f} s; the board said: {said}')
        w.check(deleted(w, 'worker'), 'the member is not known any more', view.text()[:800])
        w.check(reached('the row to go', lambda: not listed(view, 'worker'), 10), 'its row leaves the board', view.text()[:2500])
        w.check(reached('the agent to end', lambda: not running(w, first), 5), 'its agent has ended', [a['pid'] for a in w.agents()])
        usable(w, view)
    return case


def careful(w, view, state=''):
    """A question that ends something begins on the button that changes nothing, and names the program that would end."""
    w.check(re.search(r'›(Cancel|Close)(?! and)', dialog(view)), 'the first button chosen is Cancel or Close', dialog(view))
    if state == 'program':
        w.check('sleep' in dialog(view), 'the question names the program', dialog(view))


def program_no(w):
    """Cancel at the question about a program: member and program stay."""
    view, first = member_in(w, 'program')
    ask(view)
    finish(w, view, 'worker')
    if deleted(w, 'worker') or 'End it and delete' not in dialog(view):
        w.check(False, 'a delete asks before it ends the program', dialog(view) or view.text()[:1200])
        return
    careful(w, view, 'program')
    view.send('\r', 2)
    w.check(not deleted(w, 'worker') and sleeps(w), 'after Cancel the member and the program are there', view.text()[:1200])
    usable(w, view)


def sleeps(w):
    """The program in the member's shell, by its parent, as others on this computer may run the same words."""
    from one_question import FIRST, lives
    return lives(w, FIRST)


def silent(host, state='idle'):
    """The terminal does not answer any more. The person can still take the member away, and reads that its agent may run on."""
    def case(w):
        from dead_ends import supervisor
        view, first = member_in(w, state, host)
        still = supervisor(w)
        os.kill(still, signal.SIGSTOP)
        try:
            time.sleep(3)
            ask(view)
            took, said = finish(w, view, 'worker', 75)
            print(f'     after {took:.1f} s: {"deleted" if deleted(w, "worker") else "not deleted"}' + (f', the program {"runs" if sleeps(w) else "has ended"}' if state == 'program' else ''))
            if not w.check(said and 'Delete anyway' in said[-1], 'the dialog offers Delete anyway', '\n'.join(said) or view.text()[:1500]):
                return
            careful(w, view, state)
            w.check('may still run' in ' '.join(dialog(view).split()), 'and says before that the agent may still run', dialog(view))
            press(view, 'Delete anyway')
            w.check(reached('the delete', lambda: deleted(w, 'worker'), 30), 'and that choice deletes the member', dialog(view) or view.text()[:900])
            w.check(reached('the word', lambda: 'still run' in view.text(), 8), 'the board then says that the agent may still run', view.text()[:2500])
            print(f'     {took:.1f} s; the board said: {said}; and then:\n' + '\n'.join(line.strip() for line in view.lines() if 'still run' in line))
        finally:
            os.kill(still, signal.SIGCONT)
        if state == 'program':
            time.sleep(4)
            w.check(sleeps(w), 'the program still runs after the terminal answers again, as "stops nothing" says')
        usable(w, view)
    return case


def silent_close(w):
    """The other choice there: the terminal is closed with all that runs in it, also when it does not answer."""
    from dead_ends import supervisor
    view, first = member_in(w, 'program')
    still = supervisor(w)
    os.kill(still, signal.SIGSTOP)
    try:
        time.sleep(3)
        ask(view)
        finish(w, view, 'worker', 75)
        if not w.check('Delete and close the terminal' in dialog(view), 'the dialog offers to close the terminal', dialog(view) or view.text()[:1200]):
            return
        press(view, 'Delete and close the terminal')
        if not w.check(reached('the delete', lambda: deleted(w, 'worker'), 30), 'and that deletes the member', dialog(view) or view.text()[:900]):
            return
        w.check(reached('the end', lambda: still not in w.programs() and not sleeps(w), 8), 'its terminal and the program in it have ended', w.programs())
    finally:
        try:
            os.kill(still, signal.SIGCONT)
        except ProcessLookupError:
            pass
    usable(w, view)


def commands(w):
    """`tmt rm` and `tmt stop` while a program runs in the shell of the member: a script is refused, a person is asked."""
    view, first = member_in(w, 'program')
    for argv in (('rm', 'worker', '--force'), ('rm', 'worker', '--force', '--json'), ('stop', 'worker', '--json')):
        code, said = w.tmt(*argv)
        print(f'     tmt {" ".join(argv)}: {code} {said.strip()[:400]}')
        if argv[0] == 'rm':
            w.check(code and 'sleep' in said, f'`tmt {" ".join(argv)}` without a terminal is refused and names the program', f'{code} {said}')
        w.check(not deleted(w, 'worker') and sleeps(w), 'and the member and its program are there', said)
    term = Terminal(w, 'tmt', 'rm', 'worker', '--force', rows=24, cols=150)
    reached('a question or an end', lambda: term.ended or re.search(r'\[y/[nN]\]', term.text()), 15)
    time.sleep(1)
    shown = term.text().strip()
    print('     a person sees: ' + shown[:900])
    if not w.check(not term.ended and 'sleep' in shown, 'a person is asked, and the question names the program', shown):
        return
    term.send('n\r')
    time.sleep(2)
    w.check(not deleted(w, 'worker') and sleeps(w), 'after no the member and its program are there', term.text().strip())
    term = Terminal(w, 'tmt', 'rm', 'worker', '--force', rows=24, cols=150)
    reached('the question', lambda: term.ended or re.search(r'\[y/[nN]\]', term.text()), 15)
    term.send('y\r')
    w.check(reached('the delete', lambda: deleted(w, 'worker'), 20), 'after yes the member is deleted', term.text().strip())
    w.check(reached('the program to end', lambda: not sleeps(w), 5), 'and the named program has ended')


def usable(w, view):
    view.send('?')
    w.check(reached('the help', lambda: re.search(r'┌ help |effective scoped bindings', view.text()), 5), 'the board takes keys again', view.text()[:1200])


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


def restored(host):
    """After a delete the conversation and the notes are still on the disk, and a restore brings only the others back."""
    def case(w):
        from moving import notes
        w.members_of_qa = []
        for name in ('worker', 'stays'):
            w.member(name, 'claude', host)
            w.must('talk', name, 'first turn', '--detach', '--no-reply')
            until('its first turn', lambda: w.turns(w.agent(name)['session']))
        w.squad('qa', 'worker', 'stays')
        first, other, book = w.agent('worker'), w.agent('stays'), notes(w)
        with open(book, 'w') as file:
            file.write('a note of the member\n')
        kept = lambda: [os.path.join(at, file) for at, _, files in os.walk(w.home) for file in files if first['session'] in file and file.endswith('.jsonl')]
        if not kept():
            raise NotTested('the stand-in agent has no file of its conversation')
        time.sleep(32)  # Hooks save the workspace at most once in 30 seconds.
        w.must('talk', 'worker', 'so that it is saved', '--detach', '--no-reply', '--urgent')
        w.must('talk', 'stays', 'so that it is saved', '--detach', '--no-reply', '--urgent')
        time.sleep(4)
        view = Board(w, 'worker', rows=46, cols=170)
        choose(view, 'worker')
        ask(view)
        finish(w, view, 'worker')
        if not w.check(deleted(w, 'worker'), 'the member is deleted', dialog(view) or view.text()[:900]):
            return
        w.check(kept(), 'its conversation is still on the disk')
        w.check(os.path.exists(book) and 'a note of the member' in open(book).read(), 'and so are its notes', book)
        w.end_everything()
        pane, done = w.pane(), f'{w.root}/restored'
        w.type(pane, f'tmt workspace restore --host {host}; echo $? >{done}')
        try:
            until('the question', lambda: 'q = stop]' in w.screen(pane), 15)
            w.type(pane, '')  # Enter: yes. An older version did not ask.
        except NotTested:
            pass
        until('the restore', lambda: os.path.exists(done) and open(done).read().strip(), 40)
        print('     ' + '\n     '.join(w.screen(pane).strip().splitlines()[-10:]))
        w.check(reached('the other member', lambda: running(w, other) or w.agent('stays'), 20), 'a restore brings the other member back', w.screen(pane)[-900:])
        time.sleep(5)
        w.check(not running(w, first) and deleted(w, 'worker') and len(w.agents()) == 1, 'and not the deleted one', w.agents())
    return case


if __name__ == '__main__':
    variants = {f'{state}-{host}': one(state, {'built-in': 'pty'}.get(host, host))
                for host in ('built-in', 'tmux') for state in ('idle', 'working', 'stays', 'paused', 'ctrlz', 'slow', 'ended', 'gone')}
    main({**variants, 'shell': one('shell'), 'program': one('program'), 'plain-shell': plain, 'program-no': program_no, 'silent-built-in': silent('pty'), 'silent-program': silent('pty', 'program'), 'silent-close': silent_close, 'commands': commands,
          'twenty-built-in': twenty('pty'), 'twenty-tmux': twenty('tmux'), 'restored-built-in': restored('pty'), 'restored-tmux': restored('tmux')}, __doc__)
