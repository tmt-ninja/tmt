"""QA-193: what a person types in a terminal opened on the board starts or continues an agent, with its squad."""
import json, os, subprocess, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from leads import squad
from member_states import board, ended, reached, session, shell, shows
from world import Board, NotTested, main, until


def keep_result(w):
    """A saved command result, over the API session that the board uses. Its terminal belongs to no member."""
    api = subprocess.Popen(['tmt', 'api', '--session'], env=w.env, cwd=w.work, stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)

    def ask(operation, value):
        api.stdin.write(json.dumps({'version': 1, 'operation': operation, 'input': value}) + '\n')
        api.stdin.flush()
        return json.loads(api.stdout.readline())
    ran = ask('terminal.command.run', {'target': {'kind': 'local', 'cwd': w.work}, 'command': 'echo kept'})
    kept = ask('terminal.command.keep', {'runId': ran.get('runId')})
    api.stdin.close()
    api.wait(10)
    if 'terminalId' not in json.dumps(kept):
        raise NotTested(f'no saved terminal: {ran} {kept}')


def stopped_member(w, name):
    """A member of no squad, with a conversation, that was stopped."""
    w.member(name, 'claude', 'pty')
    agent = w.agent(name)
    w.must('talk', name, 'an old turn', '--detach')
    until('the old turn', lambda: w.turns(agent['session']))
    w.must('stop', '--close', name)
    return agent


def terminal(w, place):
    """The keyboard is in a shell: an extra terminal, a saved one, or the member's own after its agent ended."""
    if place == 'saved':
        keep_result(w)
    w.members_of_qa = []
    view = board(w)
    if place == 'after':
        first = w.agent('worker')
        w.must('talk', 'worker', 'first turn', '--detach')
        until('the first turn', lambda: w.turns(first['session']))
        ended(w, view, first, 'pty')
        shell(w, view)
        return view
    if place == 'saved':
        for key in ('\x1b[H', *['\x1b[B'] * 20):
            view.send(key, .4)
            if 'shell here' in view.text():
                break
        else:
            raise NotTested('the saved terminal cannot be selected:\n' + view.text()[:2500])
    view.send('t', 3)
    return view


def in_qa(w, name):
    return name in (squad(w, 'qa') or (None, []))[1]


def works(w, view, name):
    """A message and what the person types next arrive in the member's one conversation, once each."""
    agent = reached(f'the agent of {name}', lambda: session(w, name), 20)
    if not w.check(agent, f'{name} runs', view.text()[:1500]):
        return None
    w.must('talk', name, 'a message', '--detach')
    w.check(reached('the message', lambda: w.deliveries('a message'), 10), 'a message reaches it', view.text()[:1500])
    view.send('typed next\r', 1)
    typed = lambda: [t['session'] for t in w.turns() if t['text'] == 'typed next']
    reached('the typed text', typed, 10)
    w.check(typed() == [agent['session']], 'and so does what is typed next', typed())
    w.check(len(w.deliveries('a message')) == 1, 'each once', len(w.deliveries('a message')))
    return agent


def start(place):
    """`tmt run NEW claude`."""
    def case(w):
        view = terminal(w, place)
        if place != 'after':
            view.send('tmt whoami\r', 1)
            w.check(shows(view, 'belongs to no member', 10), 'the terminal is no member\'s', view.text()[:1500])
        view.send('tmt run fresh claude\r', 2)
        works(w, view, 'fresh')
        if place == 'extra':
            w.check(reached('the squad', lambda: in_qa(w, 'fresh'), 15), 'it is in the squad of the one whose terminal this is')
            w.check(shows(view, 'fresh is now in qa', 5), 'and the board says so', view.text()[-400:])
    return case


def go_on(place):
    """`tmt this STOPPED` asks once, and continues the conversation."""
    def case(w):
        other = stopped_member(w, 'other')
        view = terminal(w, place)
        view.send('tmt this other\r', 1)
        if w.check(shows(view, 'Continue other here?', 10), 'it asks before it starts', view.text()[:1500]):
            w.check(session(w, 'other') is None, 'and starts nothing before the answer')
            view.send('y\r', 2)
            agent = works(w, view, 'other')
            w.check(agent and agent['session'] == other['session'], 'the conversation is the old one', agent)
    return case


def by_hand(w):
    """An agent that the person started with `claude` runs `tmt this NEW`: TMT cannot take it in, and names what works."""
    view = terminal(w, 'extra')
    view.send('claude\r', 3)
    view.send('said by hand\r', 2)
    until('the agent', lambda: [t for t in w.turns() if t['text'] == 'said by hand'])
    view.send('sh:tmt this fresh\r', 2)
    w.check(shows(view, 'TMT cannot take in the agent', 10), 'it says why not', view.text()[:1500])
    w.check('Start a new conversation' in view.text(), 'and that the named command begins a new conversation')
    w.check(w.identity('fresh') is None, 'and changes nothing')
    view.send('/quit\r', 2)
    view.send('tmt run -- fresh claude\r', 2)
    works(w, view, 'fresh')


def stays_out(w):
    """A member that the person took out of the squad stays out, also for a second board."""
    view = terminal(w, 'extra')
    view.send('tmt run fresh claude\r', 2)
    until('the squad', lambda: in_qa(w, 'fresh'), 30)
    w.must('ops', 'squad', 'rm', 'fresh', '--squad', 'qa')
    Board(w, 'worker')
    time.sleep(8)  # The boards look every two seconds; what is tested is that nothing comes.
    w.check(not in_qa(w, 'fresh'), 'no board puts it back', squad(w, 'qa'))


def two_squads(w):
    """The one whose terminal it is belongs to two squads: TMT does not choose, and the board names the command."""
    view = terminal(w, 'extra')
    w.must('ops', 'squad', 'init', 'other-squad')
    w.must('ops', 'squad', 'add', 'worker', '--squad', 'other-squad')
    time.sleep(3)  # The board looks every two seconds.
    view.send('tmt run fresh claude\r', 2)
    w.check(shows(view, 'tmt ops squad add', 20), 'the board names the command for the squad', view.text()[-600:])
    works(w, view, 'fresh')
    time.sleep(5)  # The boards look every two seconds; what is tested is that nothing comes.
    joined = [name for name in ('qa', 'other-squad') if 'fresh' in (squad(w, name) or (None, []))[1]]
    w.check(not joined, 'it is put in neither squad', joined)


if __name__ == '__main__':
    main({'run-extra': start('extra'), 'run-saved': start('saved'), 'run-after': start('after'),
          'this-extra': go_on('extra'), 'this-saved': go_on('saved'),
          'by-hand': by_hand, 'stays-out': stays_out, 'two-squads': two_squads}, __doc__)
