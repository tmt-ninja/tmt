"""QA-137: a member that is restarted or edited keeps what it had, or TMT says what is gone."""
import json, os, re, subprocess, sys, time, uuid
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Board, Failed, NotTested, main, until

OPTIONS = {'claude': ['--permission-mode', 'acceptEdits'], 'codex': ['--ask-for-approval', 'untrusted']}
QUESTION = 'Which tree is the oldest?'
ENTER, DOWN = '\r', '\x1b[B'


def command(agent):
    return subprocess.run(['ps', '-ww', '-o', 'command=', '-p', str(agent['pid'])], capture_output=True, text=True).stdout


def folder(agent):
    said = subprocess.run(['lsof', '-a', '-p', str(agent['pid']), '-d', 'cwd', '-Fn'], capture_output=True, text=True).stdout
    return [os.path.realpath(line[1:]) for line in said.splitlines() if line.startswith('n')]


class Member:
    """Poet, with a folder, a squad, notes, a checklist item and a question of Ada that waits."""

    def __init__(self, w, host, tool, options=()):
        self.w, self.project = w, os.path.realpath(w.root) + '/project'
        os.makedirs(self.project)
        ada = w.pane()
        w.ask(ada, 'tmt name --save Ada')
        self.pane = w.pane()
        w.type(self.pane, f'cd {self.project} && tmt run --host {host} --save Poet {tool} {" ".join(options)}')
        until('Poet to start', lambda: self.agent() or w.shows(self.pane))
        w.squad('cedar', 'Poet', 'Ada')
        w.must('ops', 'squad', 'set', 'Poet', 'task=count the trees')
        self.id = w.identity('Poet')['id']
        self.room = json.loads(w.must('ops', 'squad', 'ls', '--json'))['squads'][0]['squad']['roomId']
        w.must('ops', 'squad', 'checklist', 'create', '--room', self.room, '--member', 'Poet', '--item', str(uuid.uuid4()), '--expect-inventory', 'absent', 'Buy paper')
        self.notes = f'{w.home}/tmt/notes/{self.id}/notes.md'
        os.makedirs(os.path.dirname(self.notes), exist_ok=True)
        with open(self.notes, 'a') as file:
            file.write('Remember the trees.\n')
        w.ask(ada, f'tmt talk Poet "{QUESTION}" --detach')
        self.first = self.state()

    def agent(self):
        running = [agent for agent in self.w.agents() if agent.get('pid')]
        return self.w.agent('Poet') or (running[-1] if running else None)

    def state(self):
        known = self.w.identity('Poet')
        return {'id': known['id'], 'pane': known.get('pane'), 'folder': folder(self.agent()),
                'notes': 'Remember the trees.' in open(self.notes).read(),
                'checklist': 'Buy paper' in self.w.must('ops', 'squad', 'checklist', 'ls', '--room', self.room, '--member', 'Poet'),
                'squad and task': bool(re.search(r'Poet.*count the trees', self.w.must('ops', 'squad', 'ls'))),
                'open request': self.w.query("SELECT count(*) FROM request_attempts a LEFT JOIN request_responses r USING (request_id) WHERE a.message_text = ? AND r.request_id IS NULL", QUESTION)[0][0]}

    def restarted(self, *options, by=None):
        """Restarts Poet and waits for the other agent; a change of the tool first waits 30 s for a handoff."""
        old = self.agent()['pid']
        if by:
            by()
        else:
            until('a settled restart', lambda: (said := self.w.tmt('restart', 'Poet', *options)) and self.told(said[1]) and 'already restarting' not in said[1] and said[0] == 0, 45, Failed)
        return until('the restarted agent', lambda: (now := self.agent()) and now['pid'] != old and self.settled() and now, 70, Failed)

    def told(self, output):
        self.said = output
        return True

    def settled(self):
        """The record of the restart says that it ended, or that the agent runs and has not reported itself."""
        row = next(one for one in json.loads(self.w.must('ls', '--json'))['identities'] if one['name'] == 'Poet')
        return (row.get('operation') or {}).get('state') not in ('queued', 'handoff', 'stopping', 'waiting')

    def keeps(self, what):
        now = self.state()
        lost = {key: (self.first[key], now[key]) for key in now if now[key] != self.first[key]}
        self.w.check(not lost, f'after {what}, Poet has the same identity, place, folder, squad, task, notes, checklist and open request', lost)


def keeps(host):
    def case(w):
        poet = Member(w, host, 'claude')
        session = poet.agent()['session']
        w.check(poet.restarted()['session'] == session, 'a restart keeps the conversation')
        poet.keeps('a restart')
        now = poet.restarted('--model', 'fake-2', '--effort', 'high')
        w.check('fake-2' in command(now) and 'high' in command(now), 'the new model and effort are used', command(now))
        poet.keeps('a new model and effort')
        poet.restarted('--driver', 'codex')
        poet.keeps('the change to Codex')
        w.check(poet.restarted('--driver', 'claude')['session'] == session, 'back in Claude the first conversation goes on')
        poet.keeps('the change back')
    return case


def says_or_keeps(w, poet, now, tool):
    option, value = OPTIONS[tool]
    shown = w.must('ls') + w.must('ops', 'squad', 'ls') + (w.screen(poet.pane).split('READY', 1)[-1])
    w.check(value in command(now) or option in shown, f'after the restart {option} is there again, or TMT says that it is not', command(now)[:200] + '\n' + shown[-900:])


def options(tool):
    def case(w):
        poet = Member(w, 'tmux', tool, OPTIONS[tool])
        w.check(OPTIONS[tool][1] in command(poet.agent()), 'Poet started with the option of the person', command(poet.agent()))
        says_or_keeps(w, poet, poet.restarted(), tool)
    return case


def older(host, *change):
    """Poet runs since before an upgrade that changed the store. The program that started Poet is still the old one."""
    def case(w):
        if not w.old:
            raise NotTested('needs --old: a folder with an older release')
        store = lambda: w.query('SELECT max(version) FROM _migrations')[0][0]
        w.install(w.old)  # Nothing of the new version may touch the store before the upgrade.
        poet = Member(w, host, 'claude')
        before, places = store(), panes(w)
        w.install(w.binaries)
        w.must('ls')
        if store() == before:
            raise NotTested(f'the store did not change with the upgrade: {before}')
        now = poet.restarted(*change)
        time.sleep(2)  # What the old program says after the end of the agent comes now.
        if host == 'pty' and not asks(w.old):
            # The old program that shows Poet cannot read the new store and leaves. No newer
            # version can change that, so the restart has to say it, with a command that works.
            w.check('Show it there again with: tmt attach -- Poet' in poet.said, 'the restart says that the terminal may leave Poet, and the way back', poet.said)
            w.type(poet.pane, 'clear; tmt attach -- Poet')
            until('Poet in its terminal again', lambda: f"pid={now['pid']} " in w.screen(poet.pane, 0), 20, Failed)
        w.check(panes(w) == places, 'no terminal came or went', f'before {places}\nnow {panes(w)}')
        w.check(f"pid={now['pid']} " in w.screen(poet.pane), 'the terminal of Poet shows the agent that runs now', w.screen(poet.pane)[-900:])
        if host == 'tmux' or asks(w.old):  # Else the old program wrote it in the built-in terminal itself, above the new agent.
            w.check('was not recorded' not in w.screen(poet.pane, 0), 'the terminal of Poet has no message that its end was not recorded', w.screen(poet.pane)[-900:])
        poet.keeps('a restart after an upgrade')
    return case


def asks(folder):
    """Whether a program of this release asks the installed tmt for the restart of its member (#9510)."""
    with open(f'{folder}/tmt', 'rb') as file:
        return b'__member-take-over' in file.read()


def panes(w):
    return sorted(w.tmux('list-panes', '-a', '-F', '#{pane_id} #{window_id}').split('\n'))


def board(w):
    """Edit agent on the board, and its Restart button."""
    poet = Member(w, 'tmux', 'claude', OPTIONS['claude'])
    screen, form = Board(w, 'Poet'), []

    def save():
        screen.send('e')
        screen.wait(' Restart ')
        form.append(screen.text())
        for _ in range(7):  # Tool, model, effort, context, squad, more, Restart.
            screen.send(DOWN, .3)
        form.append(screen.text())
        screen.send(ENTER, 1)
    now = poet.restarted(by=save)
    poet.keeps('Restart in Edit agent')
    option, value = OPTIONS['claude']
    shown = ''.join(form) + screen.text()
    w.check(value in command(now) or option in shown or 'permission' in shown.lower(), 'the option is there again, or the board says that it is not', command(now)[:200] + '\n' + shown[-3500:])


if __name__ == '__main__':
    main({'keeps-tmux': keeps('tmux'), 'keeps-built-in': keeps('pty'), 'options-claude': options('claude'), 'options-codex': options('codex'), 'options-board': board,
          'older-tmux': older('tmux'), 'older-tmux-codex': older('tmux', '--driver', 'codex'), 'older-built-in': older('pty'), 'older-built-in-codex': older('pty', '--driver', 'codex')}, __doc__)
