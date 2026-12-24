"""QA-136: `tmt resume` brings a stopped member back as it was started."""
import os, shlex, subprocess, sys
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import main, until

OPTIONS = ['--permission-mode', 'acceptEdits']


def flat(text):
    return ' '.join(text.split())


def command(agent):
    return subprocess.run(['ps', '-ww', '-o', 'command=', '-p', str(agent['pid'])], capture_output=True, text=True).stdout


def stopped(w, options=()):
    """A member with a conversation in its own folder, stopped."""
    home = w.root + '/project'
    os.makedirs(home)
    pane = w.pane()
    w.type(pane, f'cd {home} && tmt run --save Poet claude {" ".join(options)}')
    until('Poet to start', lambda: w.agent('Poet'))
    before = w.agent('Poet')
    before['command'] = command(before)
    w.must('stop', 'Poet')
    until('Poet to end', lambda: not w.agent('Poet'))
    return home, before


def resumed(w, folder):
    pane = w.pane()
    w.type(pane, f'cd {shlex.quote(folder)} && tmt resume Poet; echo ended: $?')
    until('resume to start Poet or to end', lambda: w.agent('Poet') or 'ended: ' in w.screen(pane).split('echo ended')[-1], 30)
    return w.agent('Poet'), w.screen(pane)


def same_folder(w):
    home, before = stopped(w)
    now, said = resumed(w, home)
    w.check(now and now['session'] == before['session'], 'from its own folder the member returns with its conversation', said)


def other_folder(w):
    home, before = stopped(w)
    now, said = resumed(w, w.home)
    back = now and now['session'] == before['session']
    w.check(back or home in flat(said) or home in said.replace('\n', ''), 'from another folder it returns, or TMT names the folder that it needs', said)


def options(w):
    home, before = stopped(w, OPTIONS)
    w.check(OPTIONS[1] in before['command'], 'the member started with the option of the person', before['command'])
    now, said = resumed(w, home)
    kept = now and OPTIONS[1] in command(now)
    w.check(kept or OPTIONS[0] in said.split('echo ended')[-1], 'the option is there again, or TMT says that it is not', said)


if __name__ == '__main__':
    main({'same-folder': same_folder, 'other-folder': other_folder, 'options': options}, __doc__)
