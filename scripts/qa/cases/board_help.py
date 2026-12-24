"""QA-186: complete exit hints and accurate navigation."""
import os, re, sys
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Failed, NotTested, main, until
from board_activity import roster


def compact(w):
    help_text = w.must('digest', '--help')
    w.check('\\n' not in help_text and re.search(r'\n +tmt digest <COMMAND>', help_text),
            'the two Digest forms occupy separate lines', help_text[:250])
    view = roster(w)
    view.resize(20, 40)
    view.wait('Squads')
    for key, title in [('?', '┌ help'), ('\x0c', 'Checklist · runner'), ('3', '▚ Flow')]:
        view.send(key)
        view.wait(title)
        screen = view.text()
        w.check(re.search(r'Esc (close|back)', screen, re.I), f'{title} shows an exit hint', screen[-450:])
        view.send('\x1b')
        until('the roster again', lambda: title not in view.text() and 'Squads' in view.text(), 5, Failed)


def keys(w):
    view = roster(w)
    view.send('?')
    view.wait('On this page')
    pages = []
    for _ in range(20):
        page = view.text()
        pages.append(page)
        if 'Live board' in page:
            break
        view.send('\x1b[6~')
        until('next help page', lambda: view.text() != page)
    else:
        raise NotTested('could not reach Live board')
    seen = '\n'.join(pages)
    w.check(not re.search(r'Press 4|Activity / Rankings|4 +Rankings', seen, re.I),
            'Help does not assign the removed Rankings shortcut')
    view.send('\x1b')
    until('Help closed', lambda: '┌ help' not in view.text())
    view.send('4', .3)
    w.check(view.selected() and 'Actions' in view.text(), '4 stays on Agents')


if __name__ == '__main__':
    main({'compact': compact, 'keys': keys}, __doc__)
