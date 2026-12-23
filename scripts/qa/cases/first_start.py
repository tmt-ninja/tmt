"""QA-112: a new user installs TMT as the website says and gets an answer from a first agent.

It runs the public installer, so it runs only on a hosted CI runner that is thrown away afterwards.
Everywhere else it changes nothing and reports "not tested"."""
import os, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import PRODUCTS, NotTested, Terminal, main, until

INSTALL = 'curl -fsSL https://install.tmt.ninja | sh'


def hosted():
    return os.environ.get('GITHUB_ACTIONS') == 'true' and os.environ.get('RUNNER_ENVIRONMENT') == 'github-hosted'


def first_start(w):
    if not hosted():
        raise NotTested('it runs the real installer: only on a hosted CI runner')
    wanted = w.tmt('--version')[1].strip()
    for name in PRODUCTS:  # The new account has no TMT; the installer has to bring it.
        os.unlink(f'{w.bin}/{name}')
    for name in ('TMT_HOME', 'TMT_EXECUTABLE', 'TMT_HINTS'):
        del w.env[name]
    w.env['PATH'] = f'{w.home}/.local/bin:{w.env["PATH"]}'
    began, view = time.time(), Terminal(w)
    view.shell(INSTALL + '; echo "installer: $?"', 'installer: ', 180)
    said = view.text()
    w.check('installer: 0' in said, 'the installer succeeds', said)
    if not w.check(w.run('tmt', '--version')[1].strip() == wanted, 'it installs the release under test', f'wanted {wanted}\n{said}'):
        return
    w.check('tmt ' in said.split('installer: ')[0], 'its last lines name the next command', said)
    view.shell('clear; tmt setup; echo "setup: $?"')
    for _ in range(12):  # A new user accepts what is proposed.
        time.sleep(3)
        if 'setup: ' in view.text():
            break
        view.send('\r')
    said = view.text()
    w.check('setup: 0' in said, '`tmt setup` succeeds with the proposed answers', said)
    pane = w.pane()
    w.type(pane, 'tmt run --save helper claude')
    until('the first agent', lambda: w.agents() or w.shows(pane), 30)
    code, said = w.run('tmt', 'talk', 'helper', 'hello', '--detach')
    w.check(code == 0, 'a message to it is accepted', said)
    try:
        until('the message', lambda: w.deliveries('hello'), 20)
    except NotTested:
        pass
    w.check(len(w.deliveries('hello')) == 1, 'and arrives once', w.screen(pane))
    w.check(time.time() - began < 300, 'all of it takes less than 5 minutes', f'{time.time() - began:.0f} s')


if __name__ == '__main__':
    main({'first-start': first_start}, __doc__)
