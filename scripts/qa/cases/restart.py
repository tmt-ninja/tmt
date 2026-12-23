"""QA-104: `tmt restart` ends a provider and starts it again in the same place and conversation."""
import os, sys
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Terminal, main, until, Failed


def restart(host, provider):
    def case(w):
        pane = w.member('worker', provider, host)
        other = w.member('other', provider, host)
        view = Terminal(w, 'tmt', 'attach', 'worker') if host == 'pty' else None
        if view:
            until('the attached terminal', lambda: view.raw)
        def say(text):
            view.send(text + '\r') if view else w.type(pane, text)
        neighbour = w.agent('other')
        for n in range(1, 4):
            before = w.agent('worker')
            # A restart that has just ended may still be settling; TMT says so and changes nothing.
            code, out = until('a settled restart', lambda: (r := w.tmt('restart', 'worker')) and 'already restarting' not in r[1] and r, 10, Failed)
            w.check(code == 0, f'restart {n} succeeds', out)
            after = until('the restarted agent', lambda: (a := w.agent('worker')) and a['pid'] != before['pid'] and a, 20, Failed)
            w.check(after['session'] == before['session'], f'restart {n} keeps the conversation', after)
            w.check(sum(a['session'] == before['session'] for a in w.agents()) == 1, f'restart {n} leaves one agent', w.agents())
            say(f'after restart {n} 測試')
            w.check(w.took(before['session'], f'after restart {n} 測試'), f'a line typed after restart {n} arrives whole', w.turns()[-3:])
        w.check(w.agent('other') == neighbour, 'another member goes on undisturbed')
        known = w.identity('worker')
        w.check(known['host'] == host and (host == 'pty' or known['pane'] == pane), 'the member stays in its place', known)
    return case


if __name__ == '__main__':
    main({f'{host}-{provider}': restart(host, provider) for host in ('tmux', 'pty') for provider in ('claude', 'codex')}, __doc__)
