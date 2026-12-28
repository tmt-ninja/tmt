"""QA-199: what a member can do is the same in every host and with every provider: start, message, answer, stop, resume, restart, restore.

Rex and Herdr need the program on this computer and QA_CLI, as QA-130; their server is the case's own."""
import json, os, re, shutil, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from rex_world import RexWorld, W, Failed, NotTested, until
from world import arrives
from member_states import reached
import close_host_pane, restore_elsewhere  # Beside this file.
from first_start import hosted

OPTIONS = {'claude': '--permission-mode plan', 'codex': '--sandbox read-only', 'agy': '--mode plan', 'pi': '--tools read'}


class Place:
    """The member's own terminal, and how a person types there."""

    def __init__(self, w, host):
        self.w, self.host = w, host
        if host == 'herdr':
            self.at = w.opened
        elif host != 'pty':
            self.at = w.block() if host == 'rex' else w.pane()
            time.sleep(1)

    def type(self, line):
        """In the built-in host the member has no shell of its own yet, so the command runs outside."""
        w = self.w
        if self.host == 'herdr':
            w.herdr('pane', 'run', self.at, line)
        elif self.host == 'rex':
            w.rtype(self.at, line) if line else w.rex('send-key', '-b', self.at, 'enter')
        elif self.host == 'tmux':
            w.type(self.at, line)
        else:
            code, out = w.run('/bin/sh', '-c', line)
            self.said = f'exit {code}: {out}'

    def text(self):
        if self.host == 'herdr':
            return self.w.herdr('pane', 'read', self.at, may_fail=True)
        return self.w.rscreen(self.at) if self.host == 'rex' else self.w.screen(self.at) if self.host == 'tmux' else self.said


def alive(w, first):
    return [a for a in w.agents() if a['session'] == first['session']]


def one(w, first, host, what, seen, before=None):
    """The member runs once, in this host, with its conversation and its start options."""
    reached(what, lambda: any(a['pid'] != before for a in alive(w, first)) and (w.identity('worker') or {}).get('host') == host, 25)
    time.sleep(1.5)
    live, known = alive(w, first), w.identity('worker')
    good = len(live) == 1 and live[0]['pid'] != before and len(w.agents()) == 1 and (known or {}).get('host') == host
    w.check(good, f'{what}: it runs once, in its host, with its conversation', (known, live, seen()[-900:]))
    if good:
        line = w.programs().get(live[0]['pid'], '')
        w.check(OPTIONS[first['provider']] in line, f'{what}: with the options it was started with', line)
        message(w, first, f'message after {what}')
    return good


def message(w, first, text):
    said = w.must('talk', 'worker', text, '--detach', '--no-reply', '--urgent')
    arrives(w, text, said)
    time.sleep(1)
    w.check(len(w.deliveries(text)) == 1, f'a {text} arrives once', (said, w.deliveries(text)))


def answer(w, place, first):
    """The agent answers with its own shell, and the sender reads the answer."""
    sent = json.loads(w.must('talk', 'worker', 'a question', '--detach', '--urgent', '--json'))['requestId']
    until('the question', lambda: w.deliveries('a question'), 15)
    shown = json.loads(w.must('x', 'show', sent, '--incoming', '--identity', 'worker', '--json'))['exchange']
    line = f'sh:tmt reply {sent} --receipt {shown["reply"]["receipt"]} --message "the answer 42"'
    if place.host == 'pty':
        view = W.Terminal(w, 'tmt', 'attach', 'worker', rows=30, cols=150)
        time.sleep(2)
        view.send(line + '\r')
        time.sleep(2)
        view.send('\x1c')
        w.check(reached('the way out', lambda: view.ended, 5), 'Ctrl-\\ leaves the terminal, and the agent runs on', view.text()[-600:])
    else:
        place.type(line)
    # TMT takes the last words of the turn of Codex and agy as the answer; the others answer with the command.
    words = 'ok' if first['provider'] in ('codex', 'agy') else 'the answer 42'
    got = reached('the answer', lambda: re.search(rf'^{words}$', w.tmt('result', sent)[1], re.M), 15)
    w.check(got, 'the answer of the agent reaches the sender', w.tmt('result', sent)[1])
    w.check(len(alive(w, first)) == 1, 'and the agent runs on')


def cell(provider, host):
    def case(w):
        if provider in ('agy', 'pi'):
            shutil.copy(w.bin + '/claude', f'{w.bin}/{provider}')
        if provider == 'agy':
            if not hosted():
                raise NotTested('agy needs `tmt setup agy`, which writes settings of a provider: only on a hosted CI runner')
            w.must('setup', 'agy', '--no-usage', '--yes')
        if host in ('rex', 'herdr'):
            w.begin()
        if host == 'rex':
            restore_elsewhere.approve(w)
        place = Place(w, host)
        flag = '--host pty ' if host == 'pty' else ''
        place.type(f'tmt run {flag}--save worker {provider} {OPTIONS[provider]}')
        if not w.check(reached('the start', lambda: w.agent('worker'), 25), 'start: the member runs', place.text()[-900:]):
            return
        first = w.agent('worker')
        first['provider'] = provider
        one(w, first, host, 'start', place.text)
        answer(w, place, first)

        code, out = w.tmt('stop', 'worker')
        w.check(code == 0 and reached('the end', lambda: not w.agents(), 10), 'stop: the agent has ended', (code, out))
        w.check((w.identity('worker') or {}).get('session') == first['session'], 'stop: its conversation is kept', w.identity('worker'))
        time.sleep(1.5)
        place.type('\x03' if host == 'tmux' else '') if host != 'pty' else None  # Leaves the offer to resume, where there is one.
        time.sleep(.5)
        place.type(f'tmt resume {flag}worker')
        if not one(w, first, host, 'resume', place.text):
            return

        before = alive(w, first)[0]['pid']
        code, out = w.tmt('restart', 'worker')
        print(f'     tmt restart: {code} {out.strip()[:300]}')
        one(w, first, host, 'restart', lambda: f'{code} {out}', before)
        if not alive(w, first):
            return

        time.sleep(32)  # Hooks save the workspace at most once in 30 seconds.
        message(w, first, 'message so that it is saved')
        W.until('the member to be in the saved workspace', lambda: 'worker' not in w.tmt('workspace', 'ls')[1], 10)  # It names who is missing.
        time.sleep(1)
        w.end_everything()
        if host == 'rex':
            w.start_rex()
        if host == 'herdr':
            w.begin()
        said = restore(w, host)
        one(w, first, host, 'restore', lambda: said)
    return case


def restore(w, host):
    if host != 'herdr':
        return restore_elsewhere.restore(w, host)
    place, done = Place(w, host), f'{w.root}/restored'
    place.type(f'tmt workspace restore --host herdr; echo $? >{done}')
    asked = 0
    for _ in range(200):
        if os.path.exists(done) and open(done).read().strip():
            break
        if re.search(r'(\[[Yy]/[Nn]\]|\?):?\s*$', place.text()) and asked < 3:
            asked += 1
            place.type('y')
            time.sleep(1)
        time.sleep(.2)
    print(f'     restore in Herdr: {place.text()[-700:]}')
    return place.text()


if __name__ == '__main__':
    chosen = sys.argv[1] if len(sys.argv) > 1 else ''
    W.World = close_host_pane.Rex if chosen.endswith('rex') else close_host_pane.Herdr if chosen.endswith('herdr') else W.World
    places = {'tmux': 'tmux', 'built-in': 'pty', 'rex': 'rex', 'herdr': 'herdr'}
    names = [f'{provider}-{host}' for provider in ('claude', 'codex', 'agy', 'pi') for host in places]
    W.main({name: cell(name.split('-', 1)[0], places[name.split('-', 1)[1]]) for name in names}, __doc__)
