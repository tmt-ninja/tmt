"""QA-181: stop --close after the stand-in reports its own SessionEnd."""
import json, os, shlex, sys
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Failed, NotTested, main, until


def close(host):
    def case(w):
        user = w.pane()
        panes = lambda: w.tmux('list-panes', '-a', '-F', '#{pane_id}').splitlines()
        if host == 'tmux':
            templates = json.loads(w.must('host', 'templates', '--json'))['hosts']
            launch = next(h['launch']['argv'] for h in templates if h['host'] == host)
            args = {'{session}': 'team', '{command}': 'tmt run --save worker claude'}
            code, out = w.ask(user, shlex.join([args.get(arg, arg) for arg in launch]))
            if code:
                raise NotTested(out)
            pane = out.strip()
            present = lambda: pane in panes()
        else:
            w.member('worker', 'claude', host)
            def present():
                return any(' __pty-serve ' in cmd for cmd in w.programs().values())

        agent = until('the agent', lambda: w.agent('worker'))
        identity = w.identity('worker')
        if not present() or identity['host'] != host or (host == 'tmux' and identity['pane'] != pane):
            raise NotTested(f'the expected terminal is absent: {identity}, {w.programs()}')
        w.must('talk', 'worker', 'control', '--detach')
        until('the control turn ended', lambda: w.turns() and any(h['event'] == 'Stop' for h in w.rows('hooks')))
        code, out = w.tmt('stop', 'worker', '--close', '--json')
        result = json.loads(out)
        w.check(code == 0 and result.get('outcome') == 'stopped' and result.get('pane') == 'closed',
                'stop succeeds and reports the terminal closed', out)
        until('the agent exited', lambda: agent['pid'] not in w.programs(), 10, Failed)
        w.check(any(h['event'] == 'SessionEnd' and h['session'] == agent['session'] for h in w.rows('hooks')),
                'the agent reported its own end')
        saved = w.identity('worker')
        w.check(saved and saved['id'] == identity['id'] and saved['session'] == agent['session'],
                'the saved conversation survives', saved)
        w.check(user in panes(), 'the unrelated pane survives')
        until('the member terminal closed', lambda: not present(), 5, Failed)
    return case


if __name__ == '__main__':
    main({'built-in': close('pty'), 'tmux': close('tmux')}, __doc__)
