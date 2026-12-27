"""QA-422: every state in which a member without a terminal can stand has one plain line and a way on."""
import json, os, shutil, signal, subprocess, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from chat_only import DOWN, ENTER, Member
from world import Board, Terminal, main, until

WAY_OUT = 'Go on in a terminal'
RESET = 1893456000  # 2030-01-01, UTC


class Small(Board):
    """The board in a small window, which has no room for every word that a Board waits for."""

    def __init__(self, world, member):
        Terminal.__init__(self, world, 'tmt', 'ops', 'ui', rows=30, cols=80)
        self.member = member
        self.wait('Squads')
        self.select()


class Player(Member):
    """A member without a terminal whose stand-in sends the rows that a case gives it."""

    def __init__(self, w, size=None):
        super().__init__(w, size=size)
        self.go()
        until('the news of the move to go', lambda: '✓ restarted' not in self.shown(), 90)  # It stands in the row for a while.

    def play(self, *rows):
        with open(f'{self.w.home}/play.json', 'w') as file:
            json.dump(rows, file)
        self.says('please ask:play')

    def wait(self):
        return self.listed().get('wait') or {}

    def server(self):
        return next(one['pid'] for one in self.w.agents() if one.get('server'))

    def runner(self):
        return int(subprocess.run(['ps', '-o', 'ppid=', '-p', str(self.server())], capture_output=True, text=True).stdout)

    def stands(self, kind, *words, row=None, action=WAY_OUT):
        """The state in the list, on this board, on one that opens later and on a small one: a line and an action."""
        try:
            until(kind, lambda: self.wait().get('kind') == kind, 10)
        except Exception:  # noqa: BLE001 - the next line says what is there instead.
            pass
        self.w.check(self.wait().get('kind') == kind and self.wait().get('actions'), f'`tmt ls` knows the state {kind}, with an action', self.listed())
        self.seen('this board', *words, row=row, action=action)
        self.board.close()
        self.board = Small(self.w, 'bert')
        self.seen('a new board of 80 x 30', words[0][:30], row=row, action=action)
        self.board.close()
        self.board = Board(self.w, 'bert', rows=50, cols=160)

    def seen(self, where, *words, row=None, action=WAY_OUT):
        def missing():
            shown = self.shown()
            return [text for text in (*words, action, *([row] if row else [])) if text not in shown]
        end = time.time() + 12
        while missing() and time.time() < end:
            time.sleep(.2)
        self.w.check(not missing(), f'{where} says it, with the way on', f'missing {missing()}\n' + self.shown()[self.shown().find('SQUAD / AGENT'):])

    def goes_on(self):
        """After the state the member takes a message and answers it, and the state is gone."""
        self.says('and further')
        until('the message', lambda: 'and further' in self.turns()[-1]['text'])
        self.idle()
        until('the state to go', lambda: self.wait().get('kind') in (None, 'message'), 10)


def note(method, **params):
    return {'method': method, 'params': params}


def request(number, method, **params):
    return {'id': number, 'method': method, 'params': params}


def command(number, text):
    return request(number, 'item/commandExecution/requestApproval', itemId=f'c{number}', command=text, cwd='/tmp', reason='It is needed.')


def failed(info, words):
    return {'error': {'message': words, 'codexErrorInfo': info}}


def plan(w):
    m = Player(w)
    m.play(note('item/completed', item={'type': 'plan', 'id': 'p1', 'text': '1. Read the cart\n2. Write the test'}), {'end': 'interrupted'})
    m.idle()
    m.play(note('item/completed', item={'type': 'plan', 'id': 'p2', 'text': '1. Read the cart\n2. Write the test'}), {'end': 'completed', 'words': 'This is my plan.'})
    m.idle()
    m.board.wait('This is my plan.')
    until('its card', lambda: m.wait().get('kind') == 'plan')
    time.sleep(5)  # The words of a plan may come after those of the message.
    w.check('Write the test' in m.shown(), 'the plan itself can be read in the chat', f"{m.wait()}\n{m.shown()[m.shown().find('SQUAD / AGENT'):]}")


def mcp_sign_in(w):
    m = Player(w)
    m.play(request(7, 'mcpServer/elicitation/request', serverName='docs', mode='url', message='Sign in', url='https://example.com/in'))
    m.stands('mcpSignIn', 'MCP server docs', row='MCP sign-in')


def mcp_failed(w):
    m = Player(w)
    m.play(note('mcpServer/startupStatus/updated', name='docs', status='failed'))
    m.stands('mcpFailed', 'MCP server docs did not start', row='MCP failed', action='Stop this turn')


def context(w):
    m = Player(w)
    m.play(failed('contextWindowExceeded', 'Too long.'))
    m.stands('contextFull', 'The conversation is full', row='context full')


def reset(w):
    """The person sees when the limit ends, which Codex says beside the failed turn."""
    m = Player(w)
    limits = {'limitId': 'codex', 'primary': {'usedPercent': 100, 'resetsAt': RESET}, 'secondary': {'usedPercent': 40, 'resetsAt': RESET + 86400}}
    m.play(note('account/rateLimits/updated', rateLimits=limits), failed('usageLimitExceeded', 'You have hit your usage limit.'))
    when = time.strftime('%b %-d %H:%M', time.localtime(RESET))
    m.stands('usageLimit', 'usage limit', row='usage limit')
    w.check(when in m.wait().get('line', ''), 'the line says when the limit ends', m.wait())
    limits['primary']['usedPercent'] = 3  # Codex says it with the next turn that works.
    m.play(note('account/rateLimits/updated', rateLimits=limits), {'end': 'completed', 'words': 'It works again.'})
    m.board.wait('It works again.')
    m.goes_on()


def network(w):
    """The connection is lost in a turn, Codex tries again, and then gives up."""
    m = Player(w)
    lost = {'responseStreamDisconnected': {'httpStatusCode': None}}
    m.play({'method': 'error', 'params': {'willRetry': True, 'error': {'message': 'Reconnecting 1/5', 'codexErrorInfo': lost}}})
    m.stands('network', 'tries again', action='Stop this turn')
    m.w.run('tmt', 'api', text=json.dumps({'version': 1, 'operation': 'member.interrupt', 'input': {'identityId': m.listed()['id']}}))
    m.idle()
    m.play(failed(lost, 'stream disconnected'))
    m.stands('network', 'No connection', row='no connection')
    m.goes_on()


def signed_out(w):
    """Between two turns, without a failed one."""
    m = Player(w)
    m.play(note('account/updated', authMode=None), {'end': 'completed', 'words': ''})
    m.stands('signedOut', 'signed out', row='signed out')


def elsewhere(w):
    """Codex waits for something that never reached TMT."""
    m = Player(w)
    m.play(note('thread/status/changed', status={'type': 'active', 'activeFlags': ['waitingOnApproval']}))
    m.stands('input', 'waiting for approval', row='waits for you')


def news(w):
    """Notifications that nobody knows change nothing."""
    m = Player(w)
    m.play(note('item/somethingNew/changed', value=1), note('turn/mood/updated', mood=[1, 2]), note('thread/news', item='text'), {'end': 'completed', 'words': 'All as before.'})
    m.board.wait('All as before.')
    m.idle()
    m.goes_on()


def two(w):
    """Two questions in one turn: both are reached, and each gets its own answer."""
    m = Player(w)
    m.play(command(11, 'make first'), command(12, 'make second'))
    m.board.wait('Run this command?')
    for number in (1, 2):
        time.sleep(.8)
        w.check(('make first', 'make second')[number - 1] in m.shown(), f'question {number} is on the screen', m.shown())
        m.board.send(ENTER, 1)
        if len(m.answers()) >= number:
            raise AssertionError('Enter alone answered')
        m.board.send(DOWN, .3)
        m.board.wait('⏎ Allow once')
        m.board.send(ENTER)
        until('the answer', lambda: len(m.answers()) >= number, 10)
    w.check([row['id'] for row in m.rows('answers.jsonl')] == [11, 12] and all(a == {'decision': 'accept'} for a in m.answers()), 'both are answered, once', m.rows('answers.jsonl'))
    m.idle()


def forms(m):
    answer = json.loads(m.w.run('tmt', 'api', text=json.dumps({'version': 1, 'operation': 'forms.list', 'input': {}}))[1])
    return (answer.get('data') or answer.get('result') or answer).get('forms', [])


def give(m, form, env=None):
    body = {'version': 1, 'operation': 'forms.answer', 'input': {'formId': form, 'answer': {'decision': 'allow'}}}
    return m.w.run('tmt', 'api', text=json.dumps(body), env=env)[1]


def twice(w):
    """Two places answer the same question, and one answers after the end of the turn."""
    m = Player(w)
    m.play(command(21, 'make once'), command(22, 'make open'))
    first = until('the question', lambda: forms(m), 15)[0]['formId']
    said = [give(m, first), give(m, first)]
    until('the answer', m.answers)
    w.check(len(m.answers()) == 1 and ('FORM_CLOSED' in said[1] or 'FORM_NOT_FOUND' in said[1]), 'the second answer is refused, and the agent got one', f'{said}\n{m.answers()}')
    second = until('the other question', lambda: [f for f in forms(m) if f['formId'] != first])[0]['formId']
    m.w.run('tmt', 'api', text=json.dumps({'version': 1, 'operation': 'member.interrupt', 'input': {'identityId': m.listed()['id']}}))
    m.idle()
    late = give(m, second)
    w.check(('FORM_CLOSED' in late or 'FORM_NOT_FOUND' in late) and len(m.answers()) == 1, 'an answer after the end of the turn is refused too', f'{late}\n{m.answers()}')


def agent(w):
    """Another member tries to allow it."""
    m = Player(w)
    pane = w.member('anna', 'claude')
    m.play(command(31, 'git push'))
    form = until('the question', lambda: forms(m), 15)[0]['formId']
    body = json.dumps({'version': 1, 'operation': 'forms.answer', 'input': {'formId': form, 'answer': {'decision': 'allow'}}})
    with open(w.home + '/body', 'w') as file:
        file.write(body)
    w.type(pane, f'sh:tmt api <{w.home}/body >{w.home}/said 2>&1; echo >>{w.home}/said END')
    said = until('its try', lambda: os.path.exists(w.home + '/said') and 'END' in open(w.home + '/said').read() and open(w.home + '/said').read(), 15)
    w.check('HUMAN_REQUIRED' in said and not m.answers(), 'only a person can answer', said)
    m.board.wait('Run this command?')


def huge(w):
    """A command of 300 lines is read to its end before it can be allowed."""
    m = Player(w, size={'rows': 34, 'cols': 160})
    m.play(command(41, '\n'.join(f'echo part {n} of it' for n in range(1, 301))))
    m.board.wait('more lines')
    time.sleep(.8)
    m.board.send(ENTER, 1)
    seen = set()
    for _ in range(40):
        shown = m.shown()
        seen |= {n for n in range(1, 301) if f'echo part {n} of it' in shown}
        if 'Allow once' in shown:
            break
        m.board.send(ENTER, .2)
        w.check(not m.answers(), 'nothing is allowed before it is read')
        m.board.send('\x1b[6~', .4)
    w.check('Allow once' in m.shown() and len(seen) == 300, 'the choices come after every line was on the screen', f'{len(seen)} lines\n{m.shown()}')


def ends(which, when):
    """Codex, or TMT's runner of it, is killed: idle, in a turn, or with a question open."""
    def case(w):
        m = Player(w)
        if when == 'turn':
            m.says('please ask:work')
            until('the turn', lambda: m.listed()['session']['activity']['state'] == 'working')
        if when == 'question':
            m.ask('command', 'Run this command?')
        if when == 'idle':
            m.says('one more')
            until('it', lambda: 'one more' in m.turns()[-1]['text'])
            m.idle()
        os.kill(m.server() if which == 'codex' else m.runner(), signal.SIGKILL)
        m.board.wait('NOT RUNNING', 30)
        w.check('Start it again' in m.shown(), 'with the way to start it again', m.shown())
        until('its programs to end', lambda: not any(one.get('server') for one in w.agents()), 20)
        m.board.send(ENTER, 1)
        m.board.send(DOWN, .3)
        m.board.send(ENTER)
        until('the start', lambda: m.listed().get('headless') and m.listed()['presence'] == 'active' and (m.listed().get('operation') or {}).get('state') == 'done', 40)
        w.check(m.listed()['resume']['session'] == m.session, 'the same conversation runs again', m.listed()['resume'])
        w.check(not m.answers(), 'nothing was answered for the person', m.answers())
        if when == 'question':
            m.board.wait('QUESTION LOST', 40)
        m.says('and now')
        until('its answer', lambda: 'and now' in m.turns()[-1]['text'])
        m.idle()
    return case


def updated(w):
    """Codex is updated under a running member; then to a version that is too old."""
    m = Player(w)
    program = f'{w.bin}/codex'
    shutil.copy(program, program + '.next')
    os.replace(program + '.next', program)
    time.sleep(6)
    m.says('after the update')
    until('the message', lambda: 'after the update' in m.turns()[-1]['text'])
    m.idle()
    m.stands('updated', 'The installed tool changed', action='erminal')
    with open(w.home + '/oldserver', 'w') as file:
        file.write('0.170.0')
    before = m.server()
    code, said = w.tmt('restart', '--host', 'headless', 'bert')
    time.sleep(3)
    now = [one['pid'] for one in w.agents() if one.get('server')]
    w.check((code != 0 or (m.listed().get('operation') or {}).get('state') == 'failed') and '0.170.0' in said + json.dumps(m.listed()), 'a version that is too old is named', f'{code} {said}\n{m.listed()}')
    w.check(now == [before], 'and the member runs on as before', now)
    m.says('still here')
    until('the message', lambda: 'still here' in m.turns()[-1]['text'])


if __name__ == '__main__':
    main({'plan': plan, 'mcp-sign-in': mcp_sign_in, 'mcp-failed': mcp_failed, 'context': context, 'reset': reset, 'network': network,
          'signed-out': signed_out, 'elsewhere': elsewhere, 'news': news, 'two': two, 'twice': twice, 'agent': agent, 'huge': huge,
          'updated': updated, 'codex-ends-idle': ends('codex', 'idle'), 'codex-ends-turn': ends('codex', 'turn'),
          'codex-ends-question': ends('codex', 'question'), 'runner-ends-idle': ends('runner', 'idle'),
          'runner-ends-turn': ends('runner', 'turn'), 'runner-ends-question': ends('runner', 'question')}, __doc__)
