"""QA-113: every program is replaced by a new version while a team works. The installer itself is not part of it."""
import os, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Failed, NotTested, Terminal, main, until

TEAM = {'claude-tmux': ('claude', 'tmux'), 'codex-tmux': ('codex', 'tmux'), 'claude-pty': ('claude', 'pty'), 'codex-pty': ('codex', 'pty')}


def once(w, text, seconds):
    try:
        until(text, lambda: w.deliveries(text), seconds, Failed)
    except Failed:
        pass
    time.sleep(1)
    return len(w.deliveries(text)) == 1


def work(w, name, pane):
    """A person gives the agent something to do in its own terminal."""
    if pane:
        w.type(pane, '/busy 30')
        return
    view = Terminal(w, 'tmt', 'attach', name)
    view.wait('READY')
    view.send('/busy 30\r', 1)
    view.close()


def talk(w, name, text):
    code, out = w.tmt('talk', name, text, '--detach')
    w.check(code == 0, f'a message to {name} is accepted', f'exit {code}: {out}')


def team(busy, seconds=60):
    def case(w):
        if not w.old:
            raise NotTested('needs --old: a folder with an older release')
        w.install(w.old)
        panes = {name: w.member(name, provider, host) for name, (provider, host) in TEAM.items()}
        w.squad('qa', *TEAM)
        before = {name: w.agent(name) for name in TEAM}
        for name in TEAM:
            w.must('talk', name, f'before {name}', '--detach')
        for name in TEAM:
            if not once(w, f'before {name}', 20):
                raise NotTested(f'control: the old version does not deliver to {name}')
        for name in busy:
            work(w, name, panes[name])
        for name in busy:
            until(f'{name} to work', lambda: any(turn['text'].strip() == '/busy 30' for turn in w.turns(before[name]['session'])), 20)
        board = Terminal(w, 'tmt', 'ops', 'ui')
        board.wait('Actions')
        time.sleep(3)
        for name in busy:
            w.must('talk', name, f'waiting {name}', '--detach')
            if w.deliveries(f'waiting {name}'):
                raise NotTested(f'control: {name} does not work any more')
        w.install(w.binaries)
        at = time.time()
        for name in TEAM:
            talk(w, name, f'after {name}')
        for name in TEAM:
            w.check(once(w, f'after {name}', max(1, at + seconds - time.time())), f'{name} gets the message sent after the upgrade, once and within {seconds} s', f'{w.deliveries(f"after {name}")}\n{w.tmt("inbox", "--identity", name)[1]}')
        for name in busy:
            w.check(once(w, f'waiting {name}', 60), f'{name} gets the message that waited over the upgrade, once', f'{w.deliveries(f"waiting {name}")}\n{w.tmt("inbox", "--identity", name)[1]}')
        now = {name: w.agent(name) for name in TEAM}
        w.check(all(now[n] and now[n]['pid'] == before[n]['pid'] for n in TEAM), 'every agent runs on, with its conversation', f'{before}\n{now}')
        try:
            until('the new board', lambda: 'Board reloaded' in board.text() or board.ended, max(1, 60 - (time.time() - at)), Failed)
        except Failed:
            pass
        shown = board.text()
        w.check('Board reloaded' in shown or 'reload' in shown.lower(), 'the open board moves to the new version, or says that one waits', shown[:1200])
        w.check(not board.ended and all(name in shown for name in TEAM) or 'qa' in shown, 'and it still shows the team', shown[:1200])
    return case


if __name__ == '__main__':
    main({'idle': team(()), 'busy': team(('claude-tmux', 'codex-pty')), 'prompt': team((), 15)}, __doc__)
