"""A person deletes, edits and starts a member in the states of #9100, where the only answer was a refusal."""
import os, signal, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from member_states import board, member_in, reached, running
from world import Terminal, main, until


def rm(state):
    """`tmt rm` on a person's terminal: one question, whose yes stops the agent and deletes the member."""
    def case(w):
        _, first = member_in(w, state)
        for answer in ('n', 'y'):
            person = Terminal(w, '/bin/sh')
            person.send('tmt rm worker\r')
            asked = reached('the question', lambda: 'Stop it and delete worker?' in ' '.join(person.text().split()), 10)
            if not w.check(asked, 'it asks whether to stop the agent and delete the member', person.text()[:900]):
                return
            words = ' '.join(person.text().split())
            w.check(('in the middle of a turn' in words) == (state == 'working'), 'it names a running turn only when there is one', words[:600])
            person.send(answer + '\r')
            if answer == 'n':
                person.send('echo free-$((40 + 2))\r')
                w.check(reached('the shell', lambda: 'free-42' in person.text(), 10), 'a no ends the command, with no question left', person.text()[:900])
                w.check(w.identity('worker') and running(w, first), 'a no changes nothing', person.text()[:900])
        w.check(reached('the delete', lambda: w.identity('worker') is None, 60), 'a yes deletes the member', person.text()[:900])
        w.check(reached('the end', lambda: not running(w, first), 5), 'and its agent has ended')
    return case


def temporary(w):
    """`tmt rm` of a member that was not saved, whose pane closes with its agent, while others list members."""
    pane = w.pane('tmt run worker claude')
    first = until('the agent', lambda: next(iter(w.agents()), None))
    until('the member', lambda: (w.identity('worker') or {}).get('pane') == pane)
    person = Terminal(w, '/bin/sh')
    person.send('tmt rm worker\r')
    if not w.check(reached('the question', lambda: 'Stop it and delete worker?' in ' '.join(person.text().split()), 10), 'it asks', person.text()[:900]):
        return
    person.send('y\r')

    def ended():
        w.tmt('ls')
        return 'Removed identity' in person.text() or 'error' in person.text()
    reached('the answer', ended, 60)
    w.check('Removed identity' in person.text(), 'a yes says that it is deleted', person.text()[:900])
    w.check(w.identity('worker') is None and not running(w, first), 'the member and its agent are gone')


def renames(view, name):
    view.send('e', 2)
    view.send('\x15' + '\x7f' * 12, .3)
    view.send(name, .5)


def taken(w):
    """Edit with a name that another member has."""
    w.member('other', host='pty')
    w.members_of_qa = []
    view = board(w)
    renames(view, 'other')
    view.send('\r', 4)
    said = ' '.join(view.text().split())
    w.check('another member is named other' in said and 'Edit agent' in said, 'the form stays open and says why', view.text()[:2500])
    view.send('\x7f' * 12, .3)
    view.send('third', .5)
    view.send('\r', 1)
    w.check(reached('the name', lambda: w.identity('third'), 15), 'another name is saved from the same form', view.text()[:2500])


def ends(w):
    """The agent ends while Edit is open."""
    w.members_of_qa = []
    view = board(w)
    first = w.agent('worker')
    renames(view, 'third')
    os.kill(first['pid'], signal.SIGKILL)
    until('the end', lambda: not running(w, first))
    time.sleep(6)
    w.check('Edit agent' in view.text() and 'third' in view.text(), 'the form and the draft are there', view.text()[:2500])
    view.send('\r', 1)
    w.check(reached('the name', lambda: w.identity('third'), 15), 'Save works', view.text()[:2500])


def renamed(w):
    """Somebody else renames the member while Edit is open: both names are shown, and nothing is overwritten unasked."""
    w.members_of_qa = []
    view = board(w)
    renames(view, 'third')
    until('the typed name in the form', lambda: 'Edit agent' in view.text() and 'third' in view.text())
    w.must('mv', 'worker', 'helper')
    shown = reached('both names', lambda: 'saved helper · yours third · Save keeps yours.' in ' '.join(view.text().split()), 15)
    w.check(shown, 'the form shows the saved name and the typed one', view.text()[:2500])
    w.check(w.identity('helper') and not w.identity('third'), 'the other name is not overwritten')
    view.send('\r', 1)
    w.check(reached('the name', lambda: w.identity('third'), 15), 'Save then writes the typed name', view.text()[:2500])


def shell(w):
    """An agent is started in the shell that runs as the program of a member in tmux."""
    pane = w.pane()
    w.type(pane, 'tmt run --save scout bash')
    until('the shell of scout', lambda: w.identity('scout') and (w.identity('scout').get('pane') == pane))
    time.sleep(2)
    w.type(pane, 'tmt run scout claude')
    said = reached('the refusal', lambda: 'Type exit to end this shell' in ' '.join(w.screen(pane).split()), 10)
    if not w.check(said, 'the refusal says to leave the shell', w.screen(pane)):
        return
    w.type(pane, 'exit')
    time.sleep(2)
    w.type(pane, 'tmt run scout claude')
    w.check(reached('the agent', lambda: any(a for a in w.agents()), 20), 'that step starts the agent', w.screen(pane))


main({'rm-idle': rm('idle'), 'rm-working': rm('working'), 'rm-temporary': temporary, 'name-taken': taken, 'edit-ends': ends,
      'edit-renamed': renamed, 'shell-tmux': shell}, __doc__)
