"""QA-175: a program runs in the shell of a member's terminal, and a person wants the agent back. TMT asks once and names
the program; a yes ends that program and nothing else, a no ends nothing, and a script gets a refusal."""
import os, re, signal, subprocess, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
import way_back
from member_states import agree, dialog, member_in, reached, session
from world import NotTested, Terminal, main, until

FIRST, OTHER = 'sleep 987', 'sleep 654'


def lives(w, line):
    """The process of this world with this command line; others on the computer may run the same words."""
    rows = [row.split(None, 2) for row in subprocess.run(['ps', '-axww', '-o', 'pid=,ppid=,command='], capture_output=True, text=True).stdout.splitlines()]
    parents, own = {int(row[0]): int(row[1]) for row in rows}, w.programs()
    for row in rows:
        pid = int(row[0])
        if len(row) == 3 and row[2] == line:
            above = pid
            while above > 1 and above not in own:
                above = parents.get(above, 0)
            if above in own:
                return pid
    return None


def back(w, first):
    agent = session(w, 'worker')
    return agent and agent['pid'] != first['pid'] and agent


def asked(w):
    """`tmt restart` in a terminal of the person, up to its question."""
    term = Terminal(w, 'tmt', 'restart', 'worker', rows=20, cols=150)
    term.wait('[y/N]')
    return term


def runs(pid):
    state = subprocess.run(['ps', '-o', 'stat=', '-p', str(pid)], capture_output=True, text=True).stdout.strip()
    return bool(state) and not state.startswith('Z')


def replaced(w, line=OTHER):
    """Another client ends the program and starts another one in the same shell."""
    other = Terminal(w, 'tmt', 'attach', 'worker', rows=40, cols=150)
    other.wait('READY claude')
    os.kill(until('the first program', lambda: lives(w, FIRST)), signal.SIGKILL)
    until('the first program to end', lambda: not lives(w, FIRST))
    time.sleep(1)
    before = other.text().count('READY claude')
    other.send(line + '\r')
    if line == OTHER:
        until('the other program', lambda: lives(w, OTHER))
    else:
        until('the agent by hand', lambda: other.text().count('READY claude') > before)
        return int(re.findall(r'READY claude pid=(\d+)', other.text())[-1])


def spared(w, first, said):
    """The other program was in no question, so a yes to the old one must not end it."""
    end = time.time() + 6
    while time.time() < end and lives(w, OTHER):
        time.sleep(.2)
    w.check(lives(w, OTHER), 'a program that the question did not name still runs', said())
    w.check(not back(w, first), 'and no agent took its place', said())
    answer = said().split('[y/N] y', 1)[-1].strip()
    w.check(answer and '✓' not in answer, 'and the person is told or asked again', said())
    print('     it says: ' + answer[:500], flush=True)


def yes(w):
    view, first = member_in(w, 'program')
    term = asked(w)
    w.check('sleep' in term.text(), 'the question names the program', term.text().strip())
    w.check(lives(w, FIRST), 'nothing has ended before the answer')
    time.sleep(1)
    term.send('y\r')
    agent = reached('the agent', lambda: back(w, first), 25)
    w.check(agent and agent['session'] == first['session'], 'after yes the agent works again, with its conversation', term.text().strip())
    w.check(not lives(w, FIRST), 'and the program has ended')


def options_first(w):
    """The member had an option that TMT does not keep. A script gets that refusal before any question about the program, and nothing ends."""
    pane = w.pane()
    w.type(pane, "tmt run --save worker claude --settings '{}'")
    first = until('the agent', lambda: w.agent('worker'))
    w.ask(w.pane(), 'tmt talk worker "first turn" --detach')
    until('the first turn', lambda: w.turns(first['session']))
    w.type(pane, '/exit')
    until('the agent to end', lambda: not runs(first['pid']))
    time.sleep(1)
    w.type(pane, FIRST)
    shell = w.tmux('display-message', '-p', '-t', pane, '#{pane_pid}').strip()
    below = lambda: subprocess.run(['pgrep', '-P', shell, '-f', FIRST], capture_output=True, text=True).stdout.strip()
    until('the program', below)
    code, said = w.tmt('restart', 'worker')
    w.check(code and '--settings' in said and 'sleep' not in said, 'a script is refused because of the option, and not asked about the program', f'{code} {said}')
    term = Terminal(w, 'tmt', 'restart', 'worker', rows=24, cols=150)
    reached('a question or an end', lambda: term.ended or re.search(r'\[y/[nN]\]', term.text()), 15)
    time.sleep(1)
    shown = term.text().strip()
    print('     a person sees: ' + shown[:900], flush=True)
    w.check('--settings' in shown and ('sleep' not in shown or shown.index('--settings') < shown.index('sleep')), 'a person reads about the option before the question about the program', shown)
    time.sleep(1)
    if not term.ended:
        term.send('n\r')
        time.sleep(2)
    w.check(below() and not back(w, first), 'and nothing has ended', term.text().strip())


def no(w):
    view, first = member_in(w, 'program')
    term = asked(w)
    time.sleep(1)
    term.send('n\r')
    until('the end of the command', lambda: term.ended)
    time.sleep(2)
    w.check(lives(w, FIRST) and not back(w, first), 'after no the program runs on and no agent starts', term.text().strip())


def script(w):
    view, first = member_in(w, 'program')
    for argv in (('restart', 'worker'), ('restart', 'worker', '--json')):
        code, said = w.tmt(*argv)
        w.check(code and 'sleep' in said, f'`tmt {" ".join(argv)}` without a terminal is refused and names the program', f'{code} {said}')
    time.sleep(2)
    w.check(lives(w, FIRST) and not back(w, first), 'and nothing has ended')


def ahead(w):
    """A y that was typed before the question is no answer to it."""
    view, first = member_in(w, 'program')
    term = Terminal(w, rows=20, cols=150)
    time.sleep(1)
    term.send('tmt restart worker\ry\r')
    term.wait('[y/N]')
    time.sleep(4)
    w.check(lives(w, FIRST) and not back(w, first), 'a y typed before the question ends nothing', term.text().strip())
    if '[y/N]' in term.text().strip().splitlines()[-1]:
        term.send('y\r')
        w.check(reached('the agent', lambda: back(w, first), 25), 'a y after the question counts', term.text().strip())


def swapped(w):
    view, first = member_in(w, 'program')
    term = asked(w)
    replaced(w)
    term.send('y\r')
    spared(w, first, lambda: term.text().strip())


def swapped_for_an_agent(w):
    view, first = member_in(w, 'program')
    term = asked(w)
    agent = replaced(w, 'claude')
    if not runs(agent):
        raise NotTested('the agent by hand does not run')
    term.send('y\r')
    time.sleep(8)
    w.check(runs(agent), 'an agent that the person started meanwhile still runs, the same process', f'{agent}\n{term.text().strip()}')
    answer = term.text().split('[y/N] y', 1)[-1].strip()
    w.check(answer and '✓' not in answer, 'and the person is told or asked again', term.text().strip())
    print('     it says: ' + answer[:500], flush=True)


def swapped_on_the_board(w):
    view, first = member_in(w, 'program')
    way_back.home(view, False)
    view.send('e', 1.5)
    for _ in range(12):
        if 'Restart' in dialog(view) and '▌' not in dialog(view):
            break
        view.send('\t', .3)
    view.send('\r', 1)
    until('the question', lambda: 'End it' in dialog(view), 10)
    w.check('sleep' in dialog(view), 'the question names the program', dialog(view))
    replaced(w)
    agree(view)
    spared(w, first, lambda: dialog(view) or next((line for line in view.lines()[1:4] if 'sleep' in line or 'end' in line), ''))


if __name__ == '__main__':
    main({'yes': yes, 'no': no, 'script': script, 'options-first': options_first, 'typed-ahead': ahead, 'swapped': swapped, 'swapped-for-an-agent': swapped_for_an_agent, 'swapped-on-the-board': swapped_on_the_board}, __doc__)
