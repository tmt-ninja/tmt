"""QA-112: a new user installs TMT as the website says and gets an answer from a first agent.

It runs the public installer, so it runs only on a hosted CI runner that is thrown away afterwards.
Everywhere else it changes nothing and reports "not tested"."""
import os, re, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import PRODUCTS, NotTested, Terminal, main, until

INSTALL = 'curl -fsSL https://install.tmt.ninja | sh'
NEWEST = 'https://github.com/tmt-ninja/tmt/releases/latest/download/install.sh'


def hosted():
    return os.environ.get('GITHUB_ACTIONS') == 'true' and os.environ.get('RUNNER_ENVIRONMENT') == 'github-hosted'


def accept(view, line, done, seconds):
    """Types one line, and Enter whenever the screen stands still: a new user takes what is proposed."""
    view.send(line + '\r')
    end, before = time.time() + seconds, ''
    while time.time() < end:
        time.sleep(3)
        now = view.text()
        if re.search(done + r'\d', now):
            break
        if now == before:
            view.send('\r')
        before = now
    return view.text()


def install(w):
    """Installs the newest public release into the world's own account. Returns the terminal and when it began."""
    if not hosted():
        raise NotTested('it runs the real installer: only on a hosted CI runner')
    code, script = w.run('curl', '-fsSL', NEWEST)
    found = re.search(r"version='([^']+)'", script)
    if code or not found:
        raise NotTested(f'the newest release is not known: {script[-300:]}')
    wanted = found[1]
    for name in PRODUCTS:  # The new account has no TMT; the installer has to bring it.
        os.unlink(f'{w.bin}/{name}')
    for name in ('TMT_HOME', 'TMT_EXECUTABLE', 'TMT_HINTS'):
        del w.env[name]
    w.env['PATH'] = f'{w.home}/.local/bin:{w.env["PATH"]}'
    began, view = time.time(), Terminal(w)
    said = accept(view, INSTALL + '; echo "installer: $?"', 'installer: ', 180)
    w.check('installer: 0' in said, 'the installer succeeds', said)
    if not w.check(w.run('tmt', '--version')[1].strip() == wanted, 'it installs the release under test', f'wanted {wanted}\n{said}'):
        return None, began
    w.check(re.search(r'\btmt [a-z]+', said.split('installer: ')[-2]), 'its last lines name a next command', said)
    os.rmdir(w.home + '/tmt')  # The world reads the store here; an installed TMT keeps it in its default place.
    os.symlink(w.home + '/.config/tmt', w.home + '/tmt')
    plain = w.pane

    def pane(*command):  # The tmux server is older than the installation: a pane gets what a new login has.
        new = plain(*command)
        w.type(new, f'unset TMT_HOME TMT_EXECUTABLE TMT_HINTS; PATH={w.env["PATH"]}; clear')
        return new
    w.pane = pane
    return view, began


def first_start(w):
    view, began = install(w)
    if not view:
        return
    said = accept(view, 'clear; tmt setup; echo "setup: $?"', 'setup: ', 60)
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
