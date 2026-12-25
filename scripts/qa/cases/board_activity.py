"""QA-185: live board controls and data across page changes."""
import json, os, re, signal, sys
from pathlib import Path
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Board, Failed, NotTested, main, until
from first_start import hosted  # Beside this file.


def roster(w):
    w.must('identity', 'create', 'runner')
    w.squad('qa', 'runner')
    return Board(w, 'runner', cols=120)


def filtering(w):
    view = roster(w)
    view.send('/runner')
    view.wait('runner▏')
    view.clicked(*view.find('Activity'))
    view.wait('Recipients')
    view.send('abc')
    view.wait('No matching recipients', 5, Failed)
    w.check('runnerabc▏' in view.text(), 'the active query and caret remain visible', view.footer())
    view.send('\x1b')
    view.wait('2 agents', 5, Failed)


def owner(w):
    w.member('runner')
    w.squad('qa', 'runner')
    w.must('ops', 'squad', 'cron', 'add', 'qa', 'runner', '--every', '1h', 'owner-test', '--identity', 'runner')
    w.must('ops', 'squad', 'cron', 'pause', 'qa', 'c1', '--identity', 'runner')
    view = Board(w, 'runner', cols=120)
    # Hold only this board's private Core read until the first frame is visible.
    sessions = [pid for pid, command in w.programs().items() if ' api --session' in command]
    if len(sessions) != 1:
        raise NotTested('expected one private board API session')
    pid, = sessions
    os.kill(pid, signal.SIGSTOP)
    try:
        view.send('2')
        view.wait('Reading delivery rules', 2)
        col, row = view.find('O Owner')
        cold = view.text()
    finally:
        os.kill(pid, signal.SIGCONT)
    if 'O Owner' not in cold or 'Reading delivery rules' not in cold:
        raise NotTested('missed the first Activity frame')
    # Older boards omit the job count. The schedule marks a completed read on both.
    view.wait('No rules · n new rule')
    view.wait('J Jobs')
    loaded = view.find('O Owner')
    view.clicked(col + 2, row)
    view.wait(['Digest owner', 'Jobs ·'], 5, Failed)
    w.check('Digest owner' in view.text(), 'the original Owner click still opens Owner',
            f'cold {(col, row)}, loaded {loaded}')


def flow(w):
    name = 'long-3-' + 'z' * 42
    w.must('identity', 'create', name)
    w.squad('qa', name)
    w.must('talk', 'qa-person', 'route', '--identity', name, '--detach')
    view = Board(w, 'long-3-')
    view.resize(20, 40)
    view.wait('Squads')
    view.send('3')
    view.wait('Flow')
    view.wait('long-3-', 10, Failed)
    route = next(line for line in view.lines() if 'long-3-' in line)
    w.check(re.search(r'long-3-.*→.*qa-person\s+1\b', route), 'the recipient and count fit', route)


def usage(w):
    if not hosted():
        raise NotTested('it runs `tmt setup`, which writes settings of a provider: only on a hosted CI runner')
    # The Providers panel on Agents replaced the separate Rankings page.
    w.must('setup', 'claude', '--usage', '--yes')
    view = roster(w)
    pane = w.member('runner')
    session = w.agent('runner')['session']
    path = next(Path(w.home, '.claude', 'projects').glob('*/' + session + '.jsonl'))
    for n in (1, 2):
        w.type(pane, '/busy 2')
        until('prompt', lambda: sum(h['event'] == 'UserPromptSubmit' for h in w.rows('hooks')) == n)
        message = dict(id=f'm{n}', model='claude-sonnet', content=[dict(type='text', text='hello')],
                       usage=dict(input_tokens=197000, output_tokens=74, cache_read_input_tokens=0, cache_creation_input_tokens=0))
        with path.open('a') as transcript:
            print(json.dumps(dict(type='assistant', requestId=f'r{n}', message=message)), file=transcript)
        until('turn end', lambda: sum(h['event'] == 'Stop' for h in w.rows('hooks')) == n)

    def recorded():
        rows = json.loads(w.must('ops', 'squad', 'rankings', '--json'))['agents']
        return any(r['name'] == 'runner' and r['tokens'] == 394148 for r in rows)

    until('394148 tokens in the CLI', recorded)
    view.send('\x12')
    fresh = Board(w, 'runner', cols=120)
    for board in (fresh, view):
        until('the Claude usage total', lambda: any('Claude' in line and '394.1k' in line for line in board.lines()),
              15, NotTested if board is fresh else Failed)
    w.check(recorded() and '1/2 reporting' in view.text(), 'both boards agree with the unchanged CLI total')


def snapshots(w):
    view = roster(w)
    for key, label in [('1', 'Actions'), ('2', 'Recipients')]:
        view.send(key)
        view.wait(label)
        col, row = view.find('Snapshots')
        view.clicked(col + 4, row)
        view.wait('Workspace snapshots', 5, Failed)
        view.send('\x1b')
        until('closed', lambda: 'Workspace snapshots' not in view.text())
        w.check(True, f'Snapshots opens and closes on page {key}')


if __name__ == '__main__':
    main({'filter': filtering, 'owner': owner, 'flow': flow, 'usage': usage, 'snapshots': snapshots}, __doc__)
