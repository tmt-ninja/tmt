"""QA-131: a driver that a person approved in one terminal, used from another one with another state folder."""
import os, re, shutil, sys
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import NotTested, Terminal, main

CAPABILITIES = ('{"ok":{"protocols":[1],"kind":"host","name":"qafake","version":"1","ops":["snapshot","caller"],'
                '"callerEnv":["QAFAKE_PANE"],"paneId":{"prefix":"qafake_"},"target":"q{n}"}}')


def driver(w):
    """A host driver that records each start; it knows no pane."""
    path, calls = w.home + '/tmt-driver-qafake', w.home + '/driver-calls'
    with open(path, 'w') as file:
        file.write(f"""#!/bin/sh
echo "$*" >>{calls}
case "$*" in *capabilities*) printf '%s\\n' '{CAPABILITIES}';; *snapshot*) echo '{{"ok":{{"panes":[]}}}}';; *) echo '{{"ok":{{"pane":null}}}}';; esac
""")
    os.chmod(path, 0o700)
    return path, lambda: open(calls).read().splitlines() if os.path.exists(calls) else []


def two_terminals(w, same=False):
    """B is an ordinary terminal; in A the state folder of the person is another, private one."""
    b = Terminal(w)
    os.mkdir(w.home + '/state-of-a', 0o700)
    a = Terminal(w)
    for terminal in (a, b) if same else (a,):
        terminal.shell(f'export XDG_STATE_HOME={w.home}/state-of-a; echo "set: $?"', 'set: 0')
    return a, b


def says(terminal, line, answer=None):
    terminal.shell(f'clear; {line}; echo "ended: $?"')
    if answer:
        terminal.wait('press Enter')
        terminal.send(answer + '\r')
    terminal.wait([f'ended: {n}' for n in range(8)])
    return terminal.text()


def flat(text):
    return ' '.join(text.split())


def state(terminal, name):
    text = says(terminal, 'tmt driver ls')
    row = next((line for line in text.splitlines() if re.search(rf'\b{name}\b', line)), '')
    if not row:
        raise NotTested(f'tmt driver ls has no line for {name}:\n{text}')
    return row, text


IN_PANE = 'QAFAKE_PANE=qafake_1 tmt whoami'  # It asks each host whose pane this is.


def own(w):
    a, b = two_terminals(w)
    path, calls = driver(w)
    said = says(a, f'tmt driver install {path} --yes')
    w.check('ended: 0' in said, 'the person installs the driver in A', said)
    before = len(calls())
    said = says(a, IN_PANE)
    if len(calls()) == before:
        raise NotTested(f'the driver does not start in A either:\n{said}')

    before = len(calls())
    said, later = says(b, IN_PANE), says(b, IN_PANE)
    row, listed = state(b, 'qafake')
    w.check(len(calls()) == before, 'in B the driver does not start', calls()[before:])
    w.check('changed' in row and 'tmt approve' in flat(listed), 'the list in B says that it is not approved, and the next step', listed)
    w.check('tmt approve' in flat(said), 'the first command that fails in B names the next step', said)
    w.check('tmt approve' in flat(later), 'and so does the next one that fails for the same reason', later)

    said = says(b, 'tmt approve', 'all')
    w.check(path in said.replace('\n', '') and 'ended: 0' in said, 'the person approves it in B, and sees which program it is', said)
    for name, terminal in (('B', b), ('A', a)):
        before = len(calls())
        said = says(terminal, IN_PANE)
        w.check(len(calls()) > before and 'tmt approve' not in flat(said), f'then it works in {name} without a question', said)


def shipped(w):
    source = w.binaries + '/tmt-driver-herdr'
    if not os.path.exists(source):
        raise NotTested('the build has no tmt-driver-herdr')
    shutil.copy(source, w.bin + '/tmt-driver-herdr')
    a, b = two_terminals(w)
    said = says(a, f'tmt driver install {w.bin}/tmt-driver-herdr --yes')
    w.check('ended: 0' in said, 'the person installs the shipped driver in A', said)
    says(b, 'tmt ls')  # The next command that works with hosts writes the record.
    row, listed = state(b, 'herdr')
    w.check('changed' not in row and 'tmt approve' not in listed, 'a driver that comes with tmt works in B without a question', listed)
    said = says(b, 'tmt approve')
    w.check('Nothing waits' in said, 'and nothing waits for an approval', said)


def same(w):
    a, b = two_terminals(w, same=True)
    path, calls = driver(w)
    says(a, f'tmt driver install {path} --yes')
    before = len(calls())
    said = says(b, IN_PANE)
    row, listed = state(b, 'qafake')
    w.check(len(calls()) > before and 'changed' not in row and 'tmt approve' not in flat(said + listed), 'with one state folder it works in both terminals, and nobody is asked', said + listed)


if __name__ == '__main__':
    main({'own': own, 'shipped': shipped, 'same': same}, __doc__)
