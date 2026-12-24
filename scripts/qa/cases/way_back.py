"""QA-161: from every state of a member a person gets back to a working agent, with the mouse alone and with the
keyboard alone. The person only uses what the screen offers; the case tries it as a person would, in that order.
"Resume here" in the member session does not count: it closes the board."""
import os, re, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from member_states import dialog, member_in, reached, session, shows, stopped
from world import main

WORDS = ('Resume', 'Continue', 'Reset terminal', 'Restart')  # What a way back may be called.
OFF = re.compile(r'exit the shell first|not paused now')


def alive(w, first):
    agent = session(w, 'worker')
    return agent if agent and not stopped(agent) else None


def click(view, label, inside=None):
    """Clicks the first place where the screen shows this label and it is not switched off."""
    for row, line in enumerate(view.lines(), 1):
        for found in re.finditer(re.escape(label), line):
            if OFF.search(line[found.start():found.start() + 60]) or (inside and inside not in line):
                continue
            at = view.find(line[found.start():].rstrip()[:40] or label)
            view.clicked(at[0] + 1, row)
            time.sleep(1)
            return True
    return False


def confirmed(view, click_it):
    """One question may follow, for example because a program still runs in the shell."""
    for word in ('Restart', 'Resume', 'Reset', 'Continue', 'OK'):
        if re.search(rf'[ ›]{word}\b', dialog(view)):
            if click_it:
                click(view, f' {word}') or click(view, f'›{word}')
            else:
                view.send('\r', 1)
            return


def by_mouse(view):
    """The ways that the mouse has, as a list of (what, how)."""
    def terminal():
        return 'Board' in view.lines()[0] or (click(view, '••• Actions') and click(view, 'jump') and shows(view, 'C-g', 5))

    def ways(open_first, word):
        return lambda: all(step() for step in open_first) and click(view, word) and (confirmed(view, True) or True)
    return [(f'{word} on the bar of the terminal', ways([terminal], word)) for word in WORDS[:2]] + \
           [(f'{word} in the session menu', ways([terminal, lambda: click(view, 'Session')], word)) for word in WORDS] + \
           [(f'{word} in Actions', ways([lambda: home(view, True), lambda: click(view, '••• Actions')], word)) for word in WORDS] + \
           [('Edit, then Restart', ways([lambda: home(view, True), lambda: click(view, '✎ Edit')], ' Restart '))]


def home(view, mouse):
    if 'Board' in view.lines()[0]:
        click(view, 'Board') if mouse else view.send('\x07', 1)
    return '••• Actions' in view.text()


def by_keys(view):
    def terminal(key):
        def way():
            view.send('z', 2)
            view.send(key, 1)
            return True
        return way

    def edit():
        home(view, False)
        view.send('e', 1.5)
        for _ in range(12):  # The first stop behind the fields is the button Restart.
            if 'Restart' in dialog(view) and '▌' not in dialog(view):
                view.send('\r', 1)
                return True
            view.send('\t', .3)
        return False
    return [('z, then Enter', terminal('\r')), ('e, then Restart', edit), ('e, then Restart, again', edit)]


def fg(view, open_it):
    """In tmux a shell has the terminal of a paused agent, and the bar says what to type there."""
    def way():
        open_it()
        if not shows(view, 'type fg', 5):
            return False
        view.send('fg\r', 1)
        return True
    return way


def back(state, hand, host='pty'):
    def case(w):
        view, first = member_in(w, state, host)
        tried = []
        ways = (by_mouse if hand == 'mouse' else by_keys)(view)
        if state == 'paused' and host == 'tmux':
            opened = (lambda: home(view, True) and click(view, '••• Actions') and click(view, 'jump')) if hand == 'mouse' else lambda: view.send('z', 2)
            ways = [('the terminal, then the word fg', fg(view, opened))]
        for what, way in ways:
            done = way()
            tried.append(what if done else f'({what}: not there)')
            agent = done and reached('the agent', lambda: alive(w, first), 12)
            if agent:
                break
            if done and dialog(view):
                print(f'     {what}:\n' + dialog(view))
            said = next((line.strip(' ▌│') for line in view.lines() if line.startswith('▌')), '')
            print(f'     after {what}: {re.sub(" {3,}", "  ", said)[:120]}')
            for _ in range(3):  # Out of what this way opened, as a person would; the message field may have the keys.
                if 'Board' not in view.lines()[0] and '↑↓←→ move' not in view.text():
                    view.send('\x1b', .6)
        print('     ' + ', '.join(tried))
        if not w.check(agent, f'a person with the {hand} alone gets back to a working agent', view.text()[:2000]):
            return
        w.check(agent['session'] == first['session'], 'with the same conversation', agent['session'])
        if state == 'paused' and host == 'tmux':
            w.check(agent['pid'] == first['pid'], 'in the same process', (first['pid'], agent['pid']))
        w.check(len(w.agents()) == 1, 'and only one agent runs', len(w.agents()))
        w.must('talk', 'worker', 'after the way back', '--detach')
        w.check(reached('the message', lambda: w.deliveries('after the way back'), 10), 'which gets messages', view.text()[:800])
    return case


if __name__ == '__main__':
    hands = {'mouse': ('mouse', 'pty'), 'keys': ('keys', 'pty'), 'tmux-mouse': ('mouse', 'tmux'), 'tmux-keys': ('keys', 'tmux')}
    main({f'{state}-{how}': back(state, *hand) for state in ('ended', 'shell', 'program', 'paused', 'crashed') for how, hand in hands.items()
          if hand[1] == 'pty' or state in ('ended', 'paused')}, __doc__)
