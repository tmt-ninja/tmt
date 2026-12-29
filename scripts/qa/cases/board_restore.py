"""QA-431: "Restore team" on the board: who would start and where, then exactly that (#9264).

Needs Rex and QA_CLI, as QA-130; the Rex server is the case's own."""
import os, re, shutil, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from rex_world import RexWorld, W, Failed, NotTested, until
from restore_elsewhere import Place, approve, lose, saved  # Beside this file.
from rex_board import InTerminal, sees, to

TEAM = {'worker': 'claude', 'second': 'codex'}


def begin(w, rex=False):
    """Two members in tmux with a conversation, saved; then everything ends, as at a restart of the computer."""
    if rex:
        w.start_rex()
        w.rprivate()
        approve(w)
    first = {}
    for name, provider in TEAM.items():
        os.makedirs(f'{w.work}/{name}')
        Place(w, 'tmux').type(f'cd {w.work}/{name} && tmt run --save {name} {provider}')
        until(f'{name} to start', lambda: w.agent(name))
        w.must('talk', name, 'first turn', '--detach', '--no-reply')
        until('its first turn', lambda: w.turns(w.agent(name)['session']))
        first[name] = w.agent(name)
    w.squad('qa', *TEAM)
    saved(w, first)
    lose(w, rex)
    if w.agents():
        raise NotTested(f'still running: {w.agents()}')
    return first


def form(w):
    """Opens Snapshots and Restore team; the list of places is on the screen."""
    board = InTerminal(w)
    board.type('w')
    enter(board)
    return board


def enter(board, press=True):
    sees(board, r'Restore team…', 'the entry', Failed)
    to(board, '[›▌] *Restore team…')
    time.sleep(1.5)  # An Enter right after typing does nothing, on purpose.
    if press:
        board.key('enter')


def places(board):
    sees(board, 'Where they were', 'the places', Failed, 20)


def preview(board, start):
    sees(board, f'{start} to start', 'the preview', Failed, 20)


def alive(w, one):
    return [a for a in w.agents() if a['session'] == one['session']]


def came(w, first, names, host):
    try:
        until('the members', lambda: all(alive(w, first[name]) for name in names), 30, Failed)
    except Failed:
        pass
    time.sleep(2)
    for name in names:
        w.check(len(alive(w, first[name])) == 1 and (w.identity(name) or {}).get('host') == host, f'{name} runs in {host}, once, with its conversation', (w.identity(name), w.agents()))
    w.check(len(w.agents()) == len(names), 'nobody else runs', w.agents())


def confirm(board, wanted):
    board.key('enter')
    sees(board, wanted, 'the report', Failed, 60)


def in_place(w):
    first = begin(w)
    board = form(w)
    places(board)
    board.key('enter')
    preview(board, 2)
    time.sleep(1)
    w.check(all(name in board.text() for name in TEAM) and not w.agents(), 'the preview names both, and nobody starts yet', board.text())
    confirm(board, '2 started')
    came(w, first, TEAM, 'tmux')


def to_rex(w):
    first = begin(w, rex=True)
    board = form(w)
    places(board)
    to(board, '[›▌] *Rex')
    board.key('enter')
    preview(board, 2)
    time.sleep(1)
    w.check('Rex' in board.text() and not w.agents(), 'the preview says Rex, and nobody starts yet', board.text())
    confirm(board, '2 started')
    came(w, first, TEAM, 'rex')


def changed(w):
    """Somebody starts one member by hand while the preview is open."""
    first = begin(w)
    board = form(w)
    places(board)
    board.key('enter')
    preview(board, 2)
    Place(w, 'tmux').type('tmt resume worker')
    until('worker by hand', lambda: alive(w, first['worker']))
    time.sleep(3)
    board.key('enter')
    sees(board, 'Plan changed', 'the refusal', Failed, 30)
    preview(board, 1)
    time.sleep(2)
    w.check('Nothing started' in board.text() and [a['session'] for a in w.agents()] == [first['worker']['session']], 'nothing started, and the new plan is there to review', board.text())
    confirm(board, '1 started')
    came(w, first, TEAM, 'tmux')


def missing(w):
    """The folder of one member is gone."""
    first = begin(w)
    shutil.rmtree(f'{w.work}/second')
    board = form(w)
    places(board)
    board.key('enter')
    preview(board, 1)
    time.sleep(1)
    named = r'second +◆ missing.*directory(.|\n)*tmt resume -- second'
    w.check(re.search(named, board.text()), 'the preview names who cannot start, why, and what to do', board.text())
    confirm(board, '1 started')
    w.check(re.search(named.replace('missing', 'failed'), board.text()), 'and so does the report', board.text())
    came(w, first, ['worker'], 'tmux')


def fails(w):
    """One provider does not start; after its repair the same way brings the rest."""
    first = begin(w)
    repair = w.break_provider('codex')
    board = form(w)
    places(board)
    board.key('enter')
    preview(board, 2)
    confirm(board, '1 failed')
    shown = board.text()
    w.check(re.search(r'second +◆ failed(.|\n)*tmt resume -- second', shown), 'the report names who failed, and the command that helps', shown)
    came(w, first, ['worker'], 'tmux')
    repair()
    board.key('enter')
    enter(board)
    places(board)
    board.key('enter')
    preview(board, 1)
    confirm(board, '1 started')
    came(w, first, TEAM, 'tmux')


def unread(w):
    """The plan cannot be read: Try again, and Back."""
    first = begin(w)
    board = InTerminal(w)
    board.type('w')
    enter(board, press=False)
    program = os.path.realpath(w.bin + '/tmt')  # The board starts this file, not the name in PATH.
    os.rename(program, program + '.aside')
    with open(program, 'w') as stub:
        stub.write(f'#!/bin/sh\ncase "$*" in *restore*--plan*) echo broken >&2; exit 1;; esac\nexec {program}.aside "$@"\n')
    os.chmod(program, 0o755)
    board.key('enter')
    sees(board, 'Try again', 'the way on', Failed, 20)
    w.check('Nothing started' in board.text() and not w.agents(), 'it says that nothing started', board.text())
    os.replace(program + '.aside', program)
    board.key('enter')
    places(board)
    board.key('esc')
    sees(board, r'Restore team…', 'the list again', Failed)
    time.sleep(1)
    w.check(not w.agents(), 'and going back starts nobody', w.agents())


VARIANTS = {'in-place': in_place, 'to-rex': to_rex, 'plan-changed': changed, 'missing': missing, 'start-fails': fails, 'plan-unread': unread}

if __name__ == '__main__':
    W.World = RexWorld
    W.main(VARIANTS, __doc__)
