"""QA-421: a member without a terminal: there and back from the board, its questions and approvals, and the way out."""
import json, os, re, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Board, NotTested, main, until

UP, DOWN, LEFT, RIGHT, ENTER, ESC, TAB = '\x1b[A', '\x1b[B', '\x1b[D', '\x1b[C', '\r', '\x1b', '\t'


class Member:
    """An existing Codex member with a conversation, and the board beside it."""

    def __init__(self, w, host='tmux', size=None, provider='codex'):
        self.w = w
        w.must('config', 'set', 'experimental.headless', 'true', '--global')
        w.must('config', 'set', 'user.name', 'qa-person', '--global')
        w.member('bert', provider, host)
        w.squad('qa', 'bert')
        w.must('talk', '--detach', '--no-reply', 'bert', 'hello from before')
        until('its first turn', lambda: self.turns())
        until('its end', lambda: self.listed().get('session', {}).get('activity', {}).get('state') == 'idle')
        self.session = self.listed()['resume']['session']
        self.board = Board(w, 'bert', **(size or {'rows': 50, 'cols': 160}))

    def listed(self):
        rows = json.loads(self.w.must('ls', '--json'))
        return next(row for row in rows['identities'] if row['name'] == 'bert')

    def turns(self):
        return self.rows('turns.jsonl')

    def rows(self, name):
        try:
            with open(f'{self.w.home}/{name}') as file:
                return [json.loads(line) for line in file]
        except FileNotFoundError:
            return []

    def shown(self):
        return self.board.text()

    def choose_place(self):
        """Opens Edit, goes to Runs in and changes it."""
        self.board.send('e', .3)
        self.board.wait('Runs in')
        until('the check', lambda: 'checking' not in self.shown())
        until('the settings', lambda: 'Loading' not in self.shown())
        for _ in range(8):
            if re.search(r'▌Runs in', self.shown()):
                break
            self.board.send(TAB, .2)
        else:
            raise NotTested('Runs in takes no focus:\n' + self.shown())
        self.board.send(ENTER, .5)

    def save(self):
        for _ in range(6):
            self.board.send(TAB, .2)
            if 'move' in self.shown() and self.pressed('Save and restart'):
                return
        raise NotTested('no Save:\n' + self.shown())

    def pressed(self, label):
        """Presses a button by mouse, as a person does."""
        for y, line in enumerate(self.board.lines()):
            if label in line:
                self.board.clicked(line.index(label) + 1, y + 1)
                return True
        return False

    def moved(self, headless):
        until('the move', lambda: (self.listed().get('operation') or {}).get('state') in ('done', 'failed'), 40)
        listed = self.listed()
        self.w.check(listed['operation']['state'] == 'done' and bool(listed.get('headless')) == headless,
                     'the member is ' + ('without' if headless else 'in') + ' a terminal', json.dumps(listed['operation']))
        self.w.check(listed['resume']['session'] == self.session, 'with the same conversation', listed['resume'])

    def go(self):
        """There, as the quick way of the cases that begin without a terminal."""
        self.w.must('restart', '--host', 'headless', 'bert')
        self.moved(True)
        self.board.wait('chat only')

    def says(self, text):
        self.w.must('talk', '--detach', '--no-reply', 'bert', text)


    def ask(self, what, question):
        self.says('please ask:' + what)
        self.board.wait(question)
        time.sleep(.7)  # The half second in which nothing can be answered.

    def answers(self):
        return [row['answer'] for row in self.rows('answers.jsonl')]

    def answered(self, *want):
        until('the answer', lambda: len(self.answers()) >= len(want), 10)
        self.w.check(self.answers() == list(want), 'the agent got exactly the chosen answer', self.answers())

    def idle(self):
        until('the end of the turn', lambda: self.listed()['session']['activity']['state'] == 'idle')


def there_and_back(host):
    def case(w):
        m = Member(w, host)
        m.choose_place()
        w.check('You will miss' in m.shown() and "TMT's own terminal" in m.shown(), 'the board says before the move what is missing and how it comes back', m.shown())
        m.save()
        m.moved(True)
        m.board.wait('chat only')
        m.says('are you there')
        until('the message without a terminal', lambda: m.turns()[-1].get('server') and 'are you there' in m.turns()[-1]['text'])
        m.idle()
        time.sleep(1)
        m.choose_place()
        m.save()
        until('the way back or a changed member', lambda: not m.listed().get('headless') or 'changed meanwhile' in m.shown(), 30)
        if 'changed meanwhile' in m.shown():
            m.save()  # Its agent reported only just now: the form took that and asks once more.
        until('the way back', lambda: not m.listed().get('headless'), 30)
        m.moved(False)
        w.check(m.listed()['location']['host'] == 'pty', "it is in TMT's own terminal", m.listed()['location'])
    return case


def approve(w):
    m = Member(w)
    m.go()
    m.ask('command', 'Run this command?')
    w.check('◆ permission' in m.shown(), 'the row says that it waits', m.shown())
    m.board.send(ENTER, 1)
    m.board.send('1 yes', .3)
    m.board.send(ENTER, 1)
    w.check(not m.answers(), 'typed words and Enter allow nothing', m.shown())
    m.board.send(ESC, .5)
    if 'go to the question' in m.shown():
        m.board.send(ENTER, 1)
    m.board.send(DOWN, .3)
    m.board.wait('⏎ Allow once')
    m.board.send(ENTER)
    m.answered({'decision': 'accept'})
    m.board.wait('I got your answer')


def refuse(w):
    m = Member(w)
    m.go()
    m.ask('files', 'Write these 2 changes?')
    w.check('src/new.ts' in m.shown() and '+another line' in m.shown(), 'the whole change is there, with the new name of a moved file', m.shown())
    m.board.send(ENTER, 1)
    for _ in range(3):
        m.board.send(DOWN, .2)
    m.board.send('keep the old name', .3)
    m.board.send(ENTER)
    m.answered({'decision': 'decline'})
    until('the reason', lambda: any('keep the old name' in row['text'] for row in m.turns()), 8)


def choose(w):
    m = Member(w)
    m.go()
    m.ask('choose', 'Which database')
    m.board.send(ENTER, 1)
    m.board.send(DOWN, .2)
    m.board.send(DOWN, .3)
    m.board.send(ENTER)
    m.answered({'answers': {'q1': {'answers': ['Postgres']}}})


def long(w):
    m = Member(w, size={'rows': 34, 'cols': 160})
    m.go()
    m.ask('long', 'more lines')
    m.board.send(ENTER, 1)
    seen = set()
    for _ in range(20):
        seen |= set(re.findall(r'\+line (\d+) of', m.shown()))
        if 'Allow once' in m.shown():
            break
        m.board.send(ENTER, .2)
        w.check(not m.answers(), 'nothing is allowed before it is read')
        m.board.send('\x1b[6~', .4)
    w.check('Allow once' in m.shown() and len(seen) == 120, 'the choices come after every line was on the screen', f'{len(seen)}\n{m.shown()}')


def elsewhere(w):
    """Its turn is stopped while the person looks at the question."""
    m = Member(w)
    m.go()
    m.ask('command', 'Run this command?')
    m.board.send(ENTER, .7)
    api = w.run('tmt', 'api', text=json.dumps({'version': 1, 'operation': 'member.interrupt', 'input': {'identityId': m.listed()['id']}}))
    m.board.wait('Nothing was sent')
    w.check('Allow once' not in m.shown() and not m.answers(), 'the question is gone and nothing was answered', f'{api}\n{m.shown()}')


def way_out(w):
    """In the middle of a question, on in a terminal."""
    m = Member(w)
    m.go()
    m.ask('command', 'Run this command?')
    m.board.send(ENTER, .7)
    m.board.send('t', .7)
    w.check('closes without an answer' in m.shown(), 'the board says what happens to the question', m.shown())
    m.pressed(' Go on in a terminal ')
    until('the way back', lambda: not m.listed().get('headless'), 30)
    m.moved(False)
    w.check(not m.answers(), 'nothing was answered for the person', m.answers())


def options(w):
    """A start that would lose an option of the member asks first, and has stopped nothing by then."""
    m = Member(w, 'headless', provider=['codex', '-c', 'mcp_servers.docs.command="/usr/bin/false"'])
    m.board.wait('chat only')
    m.board.send(ENTER, 1)
    m.board.send(ENTER, 1)
    m.board.send('please ask:command', .5)
    m.board.send(ENTER)
    m.board.wait('Run this command?')
    time.sleep(.7)
    m.board.send(ESC, .5)
    if 'go to the question' in m.shown():
        m.board.send(ENTER, 1)
    m.board.send('t', .7)
    m.pressed(' Go on in a terminal ')
    m.board.wait('without these options?')
    w.check('-c' in m.shown(), 'the board names the option', m.shown())
    w.check((m.listed().get('wait') or {}).get('kind') == 'approval', 'its question is still open', m.listed())
    m.board.send('y', 1)
    w.check('without these options?' not in m.shown() and 'Run this command?' in m.shown(), 'a letter leaves all as it is, with the question open', m.shown())
    w.check(m.listed().get('headless') and not m.listed().get('operation'), 'nothing was started', m.listed())
    m.board.send('t', .7)
    m.pressed(' Go on in a terminal ')
    m.board.wait('without these options?')
    m.pressed(' Start without them ')
    until('the way back', lambda: not m.listed().get('headless'), 30)
    m.moved(False)
    w.check(not m.answers(), 'nothing was answered for the person', m.answers())


def fails(w):
    """The start without a terminal fails: the member is back, and the board says why."""
    m = Member(w)
    open(w.home + '/noserver', 'w').close()
    m.w.must('restart', '--host', 'headless', 'bert')
    until('the failure', lambda: (m.listed().get('operation') or {}).get('state') == 'failed', 40)
    m.board.wait('✕ Codex could not start')
    w.check(not m.listed().get('headless') and m.listed()['resume']['session'] == m.session, 'it is where it was, with its conversation', m.listed())
    m.says('still there')
    until('a message after it', lambda: 'still there' in m.turns()[-1]['text'])


def untrusted(w):
    m = Member(w)
    open(w.home + '/untrusted', 'w').close()
    m.choose_place()
    w.check('Chat only is not possible' in m.shown() and 'trust' in m.shown(), 'the board says why it cannot move', m.shown())


def stop(w):
    m = Member(w)
    m.go()
    m.says('please ask:work')
    until('the turn', lambda: m.listed()['session']['activity']['state'] == 'working')
    m.board.send('\x12', 1.5)
    m.pressed('Actions')
    m.board.wait('Stop this turn')
    m.pressed('Stop this turn')
    m.board.wait('stopped. Its conversation stays')
    m.idle()


def chat(w, hooks):
    """What the agent says is in Chat: a plain question of its own and an answer, live, with both filters and later."""
    m = Member(w)
    if not hooks:  # A provider may run none of its hooks without a terminal.
        open(f'{w.home}/nohooks', 'w').close()
    m.go()

    def once(name, *texts):
        shown = m.shown()
        places = [shown.find(text) for text in texts]
        w.check(-1 not in places and places == sorted(places) and all(shown.count(text) == 1 for text in texts), name, shown)

    def reports(asked, words):
        with open(f'{w.home}/report', 'w') as file:
            file.write(asked + '\n' + words)

    reports('new page', 'Which color do you want for it?')
    m.board.send(ENTER, 1)
    m.board.send(ENTER, 1)
    m.board.send('make a new page', .5)
    m.board.send(ENTER)
    m.board.wait('Which color do you want for it?')
    reports('blue one', 'The page is blue now.')
    m.board.send('the blue one', .5)
    m.board.send(ENTER)
    m.board.wait('The page is blue now.')
    talk = ('make a new page', 'Which color do you want for it?', 'the blue one', 'The page is blue now.')
    time.sleep(2)
    once('the question and the answer are there live', *talk)
    w.check('answers are not captured' not in m.shown(), 'nothing says that answers are missing', m.shown())
    m.board.send(ESC, .5)
    m.board.send('\x0f', 2)
    w.check('You + agent' in m.shown(), 'the other filter', m.shown())
    once('with You + agent too', *talk)
    m.board.send('\x0f', 1)
    m.board.close()
    m.board = Board(w, 'bert', rows=50, cols=160)
    m.board.wait('The page is blue now.')
    time.sleep(2)
    once('and for a board that opens later', *talk)


def lost(w):
    """Agent and runner end while a question is open: the question is lost, says so, and is asked again."""
    m = Member(w)
    m.go()
    m.ask('die', 'Run this command?')
    m.board.wait('NOT RUNNING', 30)
    m.w.must('restart', 'bert')
    m.board.wait('QUESTION LOST', 40)
    m.board.send(ENTER, 1)
    m.board.send(DOWN, .3)
    m.board.send(ENTER)
    until('the message', lambda: 'Please ask it again' in m.turns()[-1]['text'], 15)
    w.check(not m.answers(), 'nothing was answered for the person', m.answers())


def limit(w):
    """A usage limit ends the turn: a line, an action, and it goes on."""
    m = Member(w)
    m.go()
    m.says('please ask:limit')
    m.board.wait('USAGE LIMIT')
    w.check('✕ usage limit' in m.shown() and 'Go on in a terminal' in m.shown(), 'the row and the chat say it, with the way out', m.shown())
    m.board.send(LEFT, .5)
    m.board.send(UP, .5)
    m.board.send(LEFT, .5)
    row = next((line for line in m.board.lines() if '▸ qa' in line), '')
    w.check('✕' in row and re.search(r'✕ Blocked +1 ', m.shown()), 'a folded squad shows it, and Blocked counts it', m.shown())
    m.board.send(RIGHT, .5)
    m.board.send(DOWN, .5)
    m.board.wait('USAGE LIMIT')
    m.board.send(ENTER, 1)
    m.board.send(DOWN, .3)
    m.board.send(ENTER)
    until('the message', lambda: m.turns()[-1]['text'].endswith('Go on'), 10)
    until('the card to go', lambda: 'USAGE LIMIT' not in m.shown(), 15)


def signed_out(w):
    m = Member(w)
    m.go()
    m.says('please ask:signedout')
    m.board.wait('SIGNED OUT')
    w.check('Go on in a terminal' in m.shown(), 'the way to sign in is there', m.shown())


def unknown(w):
    """A request that TMT does not know is shown and does not hang."""
    m = Member(w)
    m.go()
    m.says('please ask:unknown')
    m.board.wait('item/somethingNew/request')
    w.check('erminal' in m.shown(), 'with the way out', m.shown())


def command(w):
    """What runs, since when, and Stop beside it."""
    m = Member(w)
    m.go()
    m.says('please ask:run')
    m.board.wait('Runs npm run e2e')
    w.check('Stop this turn' in m.shown(), 'Stop stands beside it', m.shown())
    m.pressed('Stop this turn')
    m.board.wait('stopped. Its conversation stays')
    m.idle()


def crash(w):
    """The agent ends by itself: it says so, and starts again with its conversation."""
    m = Member(w)
    m.go()
    m.says('please ask:crash')
    m.board.wait('NOT RUNNING')
    m.board.send(ENTER, 1)
    m.board.send(DOWN, .3)
    m.board.send(ENTER)
    until('the start', lambda: m.listed().get('headless') and m.listed()['presence'] == 'active' and (m.listed().get('operation') or {}).get('state') == 'done', 40)
    w.check(m.listed()['resume']['session'] == m.session, 'the same conversation runs again without a terminal', m.listed())
    m.says('and now')
    until('its answer', lambda: 'and now' in m.turns()[-1]['text'])


def from_shell(w):
    """A shell that nobody knows asks: the answer is in the chat once, with both filters and later."""
    m = Member(w)
    m.go()
    with open(f'{w.home}/report', 'w') as file:
        file.write('from a shell\nThe answer to the shell.')
    m.w.must('talk', '--detach', 'bert', 'a question from a shell')  # It waits for a reply, which Core records too.
    m.board.wait('The answer to the shell.')

    def once(name):
        time.sleep(2)
        w.check(m.shown().count('The answer to the shell.') == 1, name, m.shown())

    once('the answer is there once')
    m.board.send('\x0f')
    once('with You + agent too')
    m.board.send('\x0f')
    m.board.close()
    m.board = Board(w, 'bert', rows=50, cols=160)
    m.board.wait('The answer to the shell.')
    once('and for a board that opens later')


def approver(w):
    """With "user" as its reviewer, the person approves, and the board says so before and after the move."""
    m = Member(w)
    m.choose_place()
    m.board.wait('You approve')
    m.save()
    m.moved(True)
    m.board.wait('you approve')
    w.check('Codex reviews' not in m.shown(), 'and nothing else', m.shown())


def reviewed(w):
    """Codex reviews the approvals itself: the board says so, and shows what it refused."""
    open(w.home + '/automatic', 'w').close()
    m = Member(w)
    m.choose_place()
    m.board.wait('Codex reviews its approvals itself, and may still ask you')
    m.save()
    m.moved(True)
    m.board.wait('Codex reviews')
    w.check('you approve' not in m.shown().lower(), 'nothing promises that the person approves', m.shown())
    m.says('please ask:reviewed')
    m.board.wait('Codex is reviewing this action')
    shown = m.shown()
    w.check('waits for you' not in shown and re.search(r'◆ Waiting +0 ', shown), 'a running review does not wait for the person', shown)
    m.w.run('tmt', 'api', text=json.dumps({'version': 1, 'operation': 'member.interrupt', 'input': {'identityId': m.listed()['id']}}))
    m.idle()

    refused, words = 'Codex refused the action. It pushes to a shared branch.', 'I left the branch alone.'

    def once(name):
        shown = m.shown()
        w.check(shown.count(refused) == shown.count(words) == 1 and shown.find(refused) < shown.find(words), name, shown)

    m.says('please ask:denied')
    m.board.wait(words)
    m.idle()
    time.sleep(2)
    once('the refusal is there, above the answer')
    w.check('waits for you' not in m.shown() and 'NOT APPROVED' not in m.shown(), 'a turn that went on waits for nobody', m.shown())
    m.board.send('\x0f', 2)
    w.check(re.search(r'\^O +You', m.shown()), 'the other filter', m.shown())
    w.check(refused in m.shown(), 'with You + agent too', m.shown())
    m.board.send('\x0f', 1)
    m.board.close()
    m.board = Board(w, 'bert', rows=50, cols=160)
    m.board.wait(words)
    time.sleep(2)
    once('and for a board that opens later')

    m.says('please ask:silent')
    m.board.wait('NOT APPROVED')
    w.check('◆ not approved' in m.shown() and 'Go on in a terminal' in m.shown(), 'a turn that ended with the refusal waits for a word', m.shown())
    m.says('go another way')
    until('the card to go', lambda: 'NOT APPROVED' not in m.shown(), 15)
    w.check(not m.answers(), 'nothing was answered for the person', m.answers())


def off(w):
    """With the experiment off, Edit has no such row."""
    m = Member(w)
    m.w.must('config', 'set', 'experimental.headless', 'false', '--global')
    m.board.send('e', 3)
    w.check('Edit agent' in m.shown() and 'Runs in' not in m.shown(), 'nothing of it is on the board', m.shown())


if __name__ == '__main__':
    main({'there-and-back': there_and_back('tmux'), 'there-and-back-pty': there_and_back('pty'), 'approve': approve, 'refuse': refuse,
          'choose': choose, 'long': long, 'elsewhere': elsewhere, 'way-out': way_out, 'options': options, 'fails': fails, 'untrusted': untrusted,
          'stop': stop, 'lost': lost, 'limit': limit, 'signed-out': signed_out, 'unknown': unknown, 'command': command, 'crash': crash,
          'chat': lambda w: chat(w, True), 'chat-no-hooks': lambda w: chat(w, False), 'from-shell': from_shell, 'approver': approver, 'reviewed': reviewed, 'off': off}, __doc__)
