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


def folder_of(agent):
    out = subprocess.run(['lsof', '-a', '-d', 'cwd', '-Fn', '-p', str(agent['pid'])], capture_output=True, text=True).stdout
    return os.path.realpath(next((line[1:] for line in out.splitlines() if line.startswith('n')), '/nowhere'))


def in_its_folder(w, home, before, now, said):
    w.check(now and now['session'] == before['session'], 'from another folder the member returns with its conversation', said)
    if now:
        w.check(folder_of(now) == os.path.realpath(home), 'and works in the folder of that conversation', folder_of(now))
        w.check(home in said.replace('\n', ''), 'and TMT says in which folder', said)


def other_folder(w):
    home, before = stopped(w)
    now, said = resumed(w, w.home)
    print('     ' + flat(said)[-500:])
    in_its_folder(w, home, before, now, said)


def folder_gone(w):
    """The folder of the conversation has another name now. TMT names it and starts nothing; once it is back the member returns."""
    home, before = stopped(w)
    os.rename(home, home + '-away')
    now, said = resumed(w, w.home)
    print('     ' + flat(said)[-600:])
    w.check(not now and not w.agents(), 'no agent starts in a wrong folder', said)
    w.check(home in said.replace('\n', ''), 'TMT names the folder that is missing', said)
    os.rename(home + '-away', home)
    now, said = resumed(w, w.home)
    in_its_folder(w, home, before, now, said)


def options(w):
    home, before = stopped(w, OPTIONS)
    w.check(OPTIONS[1] in before['command'], 'the member started with the option of the person', before['command'])
    now, said = resumed(w, home)
    kept = now and OPTIONS[1] in command(now)
    w.check(kept or OPTIONS[0] in said.split('echo ended')[-1], 'the option is there again, or TMT says that it is not', said)



LIMITS = {'claude': ['--permission-mode plan', '--disallowedTools Bash'], 'codex': ['--sandbox read-only', '--ask-for-approval untrusted']}


def limits(host):
    """What limits an agent is there again after a stop and resume, and after a restart. To say that it is gone is not enough."""
    def case(w):
        for tool, given in LIMITS.items():
            name, pane = tool.title(), w.pane()
            w.type(pane, f'tmt run --host {host} --save {name} {tool} {" ".join(given)}')
            until(f'{name} to start', lambda: w.agent(name))
            first = w.agent(name)
            missing = lambda: [words for words in given if words not in command(w.agent(name))]
            w.check(not missing(), f'{name} starts with its limits', command(first))
            w.must('stop', name)
            until(f'{name} to end', lambda: not w.agent(name))
            pane = w.pane()
            w.type(pane, f'tmt resume {name}')
            until(f'{name} to come back', lambda: w.agent(name) or w.screen(pane).rstrip().endswith('[y/n]'), 30)
            w.check(w.agent(name) and not missing(), f'after stop and resume {name} has the same limits', (command(w.agent(name)) if w.agent(name) else '') + '\n' + w.screen(pane))
            old = w.agent(name)['pid']
            until('a settled restart', lambda: (said := w.tmt('restart', name)) and 'already restarting' not in said[1] and said[0] == 0, 45)
            until(f'another {name}', lambda: (now := w.agent(name)) and now['pid'] != old and command(now), 60)
            w.check(not missing(), f'after a restart {name} has the same limits', command(w.agent(name)))
    return case


if __name__ == '__main__':
    main({'same-folder': same_folder, 'other-folder': other_folder, 'folder-gone': folder_gone, 'options': options, 'limits-tmux': limits('tmux'), 'limits-built-in': limits('pty')}, __doc__)
