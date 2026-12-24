"""QA-110: the team's data is on a second computer, the provider's conversations are not."""
import os, shutil, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Failed, main, until

TEAM = {'one': ('claude', 'tmux'), 'two': ('codex', 'tmux'), 'three': ('claude', 'pty')}


def moved(w):
    """The state after the data folder came to another computer: no process, no conversation."""
    for name, (provider, host) in TEAM.items():
        w.member(name, provider, host)
        w.must('talk', name, 'one turn', '--detach', '--no-reply')
    w.squad('qa', *TEAM)
    until('every first turn', lambda: len(w.turns()) >= len(TEAM))
    time.sleep(3)  # The snapshot follows the last change.
    before = {name: w.identity(name)['id'] for name in TEAM}
    w.end_everything()
    for folder in ('.claude', '.codex', 'agents'):
        shutil.rmtree(f'{w.home}/{folder}')
    return before


def kept(w, before):
    now = {name: (w.identity(name) or {}).get('id') for name in TEAM}
    w.check(now == before, 'every member is still known, as the same identity', now)


def restore(w):
    before = moved(w)
    pane = w.pane()
    code, out = w.ask(pane, 'tmt workspace restore', 90)
    if 'three' not in out:
        more, said = w.ask(pane, 'tmt workspace restore --host pty', 90)
        w.check(False, 'one restore speaks about the members of every host', out)
        code, out = code or more, out + said
        w.check(more != 0, 'the built-in host does not report success for a member that did not start', said)
    w.check(code != 0, 'restore does not report success', out)
    for name in TEAM:
        line = next((line for line in out.splitlines() if name in line and ('failed' in line or 'did not start' in line)), '')
        w.check(line, f'restore says that {name} did not start', out)
    w.check('conversation' in out or 'session' in out, 'and why: its conversation is not on this computer', out)
    kept(w, before)
    listed = w.must('ls')
    w.check(not any(line.strip().startswith('●') for line in listed.splitlines()), 'no member is shown as running', listed)


def resume(w):
    before = moved(w)
    for name, (_, host) in TEAM.items():
        pane = w.pane()
        code, out = w.ask(pane, f'tmt resume{" --host pty" if host == "pty" else ""} {name}', 40)
        code, out = w.ask(pane, f'tmt resume {name}', 40) if not code else (code, out)
        w.check(code != 0 and '--new' in out, f'resuming {name} is refused with the command that starts it fresh', out)
        w.type(pane, f'tmt resume --new{" --host pty" if host == "pty" else ""} -- {name}')
        try:
            until('the member', lambda: w.agent(name), 15, Failed)
            good = True
        except Failed:
            good = False
        w.check(good, f'and that command starts {name}', w.screen(pane).strip()[-600:])
    kept(w, before)


if __name__ == '__main__':
    main({'restore': restore, 'resume': resume}, __doc__)
