"""QA-179: the board shows a member that lives in tmux, and that view ends. Before tmux 3.8 the end of a view could end the
whole tmux server, with every agent in it (#9099, tmux #5497), when another tmux command ended in the same moment. So other
commands run here all the time. A pass on 3.8 alone does not prove the repair: put the folder with a tmux 3.6a first in PATH."""
import os, signal, sys, threading, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from member_states import member_in, reached, running
from world import Board, main, until

VIEW = 'tmt-view-'


def told(w, *argv):
    """The answer of the team's server, or nothing when it does not live."""
    return w.tmux(*argv, may_fail=True) or ''


def server(w):
    return next(iter(told(w, 'list-sessions', '-F', '#{pid}').split()), '')


def viewers(w):
    return [line.split()[1] for line in told(w, 'list-clients', '-F', '#{session_name} #{client_name}').splitlines() if line.startswith(VIEW)]


def busy(w):
    """Other tmux clients that come and go without a pause, as TMT's own do."""
    over = threading.Event()

    def ask():
        while not over.is_set():
            told(w, 'list-sessions')
    for _ in range(4):
        threading.Thread(target=ask, daemon=True).start()
    return over


def opened(w, view):
    view.send('z')
    until('the view', lambda: viewers(w), 15)
    until('the agent on the screen', lambda: 'READY claude' in view.text(), 15)


def alive(w, first, before, round_):
    """The same server answers, now and a moment later, and the agent runs."""
    for moment in ('', ', and two seconds later'):
        if not w.check(server(w) == before, f'{round_}: the same tmux server answers{moment}', f'{before} / {server(w)}'):
            return False
        if not w.check(running(w, first), f'{round_}: the agent works on{moment}'):
            return False
        time.sleep(0 if moment else 2)
    return True


WAYS = {
    'key': lambda w, view: view.send('\x07'),
    'detach': lambda w, view: view.send('\x02d'),
    'board-closed': lambda w, view: os.kill(view.pid, signal.SIGTERM),
    'board-killed': lambda w, view: os.kill(view.pid, signal.SIGKILL),
    'terminal-closed': lambda w, view: os.close(view.fd),
}


def ends(way):
    def case(w):
        print(w.run('tmux', '-V')[1].strip(), flush=True)
        view, first = member_in(w, 'idle', 'tmux')
        before, over = server(w), busy(w)
        same_board = way in ('key', 'detach')
        try:
            for number in range(1, 9 if same_board else 4):
                if number > 1 and not same_board:
                    view = Board(w, 'worker', rows=46, cols=170)
                opened(w, view)
                WAYS[way](w, view)
                reached('the end of the view', lambda: not viewers(w), 10)
                if not alive(w, first, before, f'end {number}'):
                    return
                left = lambda: told(w, 'list-sessions', '-F', '#{session_name}')
                w.check(reached('no session of the view', lambda: left() == 'team', 10), f'end {number}: no session of the view is left', left())
                if same_board:
                    until('the board', lambda: '••• Actions' in view.text())
        finally:
            over.set()
    return case


def own_session_closed(w):
    """The person closes the member's own tmux session while the view is open: the view holds its last window."""
    print(w.run('tmux', '-V')[1].strip(), flush=True)
    view, first = member_in(w, 'idle', 'tmux')
    before, over = server(w), busy(w)
    try:
        opened(w, view)
        w.tmux('kill-session', '-t', '=team')
        view.send('\x07')
        reached('the end of the view', lambda: not viewers(w), 10)
        if not alive(w, first, before, 'the end of the view'):
            return
        until('the board', lambda: '••• Actions' in view.text())
        opened(w, view)
        view.send('typed after the end\r')
        w.check(w.took(first['session'], 'typed after the end'), 'z opens the member again, and what is typed arrives once', view.text()[:1200])
    finally:
        over.set()


if __name__ == '__main__':
    main({**{way: ends(way) for way in WAYS}, 'own-session-closed': own_session_closed}, __doc__)
