"""QA-104: `tmt restart` ends a provider and starts it again in the same place and conversation."""
import os, sys, time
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
            try:
                after = until('the restarted agent', lambda: (a := w.agent('worker')) and a['pid'] != before['pid'] and a, 20, Failed)
            except Failed as error:
                shown = w.screen(pane) if pane else view.text()
                raise Failed(f'{error}\n     restart said: {out}\n     member: {w.identity("worker")}\n     agents: {w.agents()}\n     hooks: {w.rows("hooks")[-4:]}\n     {shown.strip()[-1500:]}')
            w.check(after['session'] == before['session'], f'restart {n} keeps the conversation', after)
            w.check(sum(a['session'] == before['session'] for a in w.agents()) == 1, f'restart {n} leaves one agent', w.agents())
            say(f'after restart {n} 測試')
            w.check(w.took(before['session'], f'after restart {n} 測試'), f'a line typed after restart {n} arrives whole', w.turns()[-3:])
        w.check(w.agent('other') == neighbour, 'another member goes on undisturbed')
        known = w.identity('worker')
        w.check(known['host'] == host and (host == 'pty' or known['pane'] == pane), 'the member stays in its place', known)
    return case


def after_a_turn(provider):
    """The restart comes while TMT still records the end of the member's turn."""
    def case(w):
        pane = w.member('worker', provider)
        for n in range(1, 6):
            before = w.agent('worker')
            w.type(pane, f'line {n}')
            until('the turn', lambda: any(turn['text'].strip() == f'line {n}' for turn in w.turns(before['session'])))
            code, out = until('a settled restart', lambda: (r := w.tmt('restart', 'worker')) and 'already restarting' not in r[1] and r, 10, Failed)
            try:
                until('the restarted agent', lambda: (a := w.agent('worker')) and a['pid'] != before['pid'], 12, Failed)
                continue
            except Failed:
                shown = w.tmt('ls', '--', 'worker')[1]
            named = 'restart' in shown.lower() and 'fail' in shown.lower() and 'tmt restart' in shown
            w.check(named, f'restart {n}, right after a turn, restarts the agent, or `tmt ls` names the failed restart and the command',
                    f'exit {code}: {out}\n{shown}')
            return
        w.check(True, 'five restarts, each right after a turn, restart the agent')
    return case


def failed_start(how):
    """The provider ends at once, one time. After that it works again, and the person does what TMT says."""
    def case(w):
        old = w.member('worker')
        first = w.agent('worker')
        w.type(old, 'hello')
        until('a turn', lambda: w.turns(first['session']))
        time.sleep(2)
        if how != 'move':
            w.type(old, '/exit')
            until('the end', lambda: not w.agents())
            time.sleep(2)
        repair = w.break_provider('claude')
        pane = old if how == 'same pane' else w.pane()
        w.type(pane, 'tmt resume --move worker' if how != 'same pane' else 'tmt resume worker')
        until('the failed start', lambda: 'provider is broken' in w.screen(pane))
        time.sleep(3)
        repair()
        w.follow(first, pane=pane if how == 'same pane' else None)
        w.check(len(w.agents()) == 1, 'and no other agent runs', w.agents())
    return case


if __name__ == '__main__':
    main({'after-a-turn': after_a_turn('claude'), 'after-a-turn-codex': after_a_turn('codex'), 'failed-start-same-pane': failed_start('same pane'), 'failed-start-other-pane': failed_start('other pane'), 'failed-start-move': failed_start('move'), **{f'{host}-{provider}': restart(host, provider) for host in ('tmux', 'pty') for provider in ('claude', 'codex')}}, __doc__)
