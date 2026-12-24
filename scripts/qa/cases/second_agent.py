"""QA-132: a member whose pane was unbound while its agent still runs never gets a second agent on the same conversation."""
import os, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Failed, NotTested, main, until


def running(w, first):
    return [a for a in w.agents() if a['session'] == first['session']]


def let_go(w, pane):
    """Ctrl-Z, then `tmt unbind` in the shell below: the agent is still there, but the member has no pane."""
    w.tmux('send-keys', '-t', pane, 'C-z')
    until('the shell', lambda: 'suspended' in w.screen(pane), 15)
    time.sleep(1)
    code, said = w.ask(pane, 'tmt unbind')
    if code or w.identity('worker')['host']:
        raise NotTested(f'tmt unbind: {said}')


def refused(w, first, command, words):
    """In another pane: the command answers with a reason and a next step, and starts nothing."""
    before = {a['pid'] for a in w.agents()}
    pane = w.pane()
    w.type(pane, f'{command}; echo ended with $?')
    try:
        until('an answer', lambda: 'ended with ' in w.screen(pane).split('$?', 1)[-1] or {a['pid'] for a in w.agents()} - before, 30, Failed)
    except Failed:
        pass
    said, now = w.screen(pane), w.agents()
    w.check({a['pid'] for a in now} == before and len(running(w, first)) == 1, f'{command}: no second agent starts', f'{now}\n{said}')
    w.check(all(word in said for word in words), f'{command}: it says what holds the conversation and what to do', said)
    for agent in now:
        if agent['pid'] not in before:
            raise Failed('the second agent already has the conversation')


def back(w, first, old, command):
    """The first agent ends as its person asks; then the same command brings the conversation back."""
    w.type(old, 'fg')
    until('the agent in front', lambda: 'BACK' in w.screen(old), 15)
    w.tmux('send-keys', '-t', old, 'C-c')
    until('the end of the first agent', lambda: not running(w, first), 20)
    w.type(w.pane(), command)
    try:
        until('the member', lambda: running(w, first), 25, Failed)
    except Failed:
        pass
    w.check(len(w.agents()) == len(running(w, first)) == 1, f'{command}: after its end the same conversation comes back, once', w.agents())


def switch(w):
    old = w.member('worker')
    first = w.agent('worker')
    let_go(w, old)
    for command in ('tmt resume --driver claude worker', 'tmt resume worker', 'tmt resume --move worker'):
        refused(w, first, command, ('suspended in process', 'fg'))
    back(w, first, old, 'tmt resume --driver claude worker')


def quiet(w):
    """Codex reports a session in a turn, so after a resume without one no hook has named its process."""
    w.member('worker', 'codex')
    first = w.agent('worker')
    old = w.identity('worker')['pane']
    w.tmux('send-keys', '-t', old, 'C-c')
    until('the end of codex', lambda: not running(w, first), 20)
    open(w.home + '/quietstart', 'w').close()
    old = w.pane()
    w.type(old, 'tmt resume worker')
    until('codex again', lambda: running(w, first) and 'READY' in w.screen(old), 25)
    time.sleep(1)
    let_go(w, old)
    for command in ('tmt resume worker', 'tmt resume --driver codex worker', 'tmt resume --move worker'):
        refused(w, first, command, ('suspended in process', 'fg'))
    back(w, first, old, 'tmt resume worker')


if __name__ == '__main__':
    main({'switch': switch, 'before-a-turn': quiet}, __doc__)
