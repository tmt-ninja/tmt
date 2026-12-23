"""QA-122: the board never changes where a person put the members."""
import json, os, re, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Board, Failed, NotTested, Terminal, main, until

NAMES = ('alpha', 'bravo', 'charlie', 'delta')


def tree(board):
    """The members as the board shows them: the name and the column of its branch."""
    rows = [re.search(r'^[^│]*?([└├])─ (?:[▸▾] )?(' + '|'.join(NAMES) + r')\b', line) for line in board.lines()]
    return {row[2]: row.start(1) for row in rows if row}


def saved(w):
    found = [os.path.join(folder, name) for folder, _, names in os.walk(w.home) for name in names if name == 'member-placement.json']
    if not found:
        return None
    ids = {w.identity(name)['id']: name for name in NAMES if w.identity(name)}
    with open(found[0]) as file:
        groups = json.load(file)['groups']
    return [(ids.get(entry['member']), ids.get(entry.get('parent'))) for group in groups.values() for entry in group]


class Tree(Board):
    def __init__(self, world):
        Terminal.__init__(self, world, 'tmt', 'ops', 'ui', rows=45, cols=150)
        self.wait('Actions')

    def select(self):
        self.send('\x1b[H', .3)
        for _ in range(12):
            if self.selected():
                return
            self.send('\x1b[B', .3)
        super().select()


def open_board(w):
    board = Tree(w)
    time.sleep(1.5)
    if 'Resume offline members' in board.text():
        board.send('\x1b', 1)  # A person who looks first and starts them later.
    if not tree(board):  # The squad is folded.
        board.member = 'qa '
        board.select()
        board.send('\x1b[C', 1)
    until('the members on the board', lambda: len(tree(board)) >= len(w.shown), 20)
    return board


def nested(w):
    """charlie is under bravo, bravo and delta under alpha: a person nests them with `m` and the arrow keys."""
    for name in NAMES:
        w.member(name, host='pty')
    w.squad('qa', *NAMES)
    w.shown = NAMES
    board = open_board(w)
    for name, times in (('bravo', 1), ('charlie', 2), ('delta', 1)):
        board.member = name
        board.select()
        board.send('m', .4)
        for _ in range(times):
            board.send('\x1b[C', .3)
        board.send('\r', 1)
    wanted = tree(board)
    if not wanted['alpha'] < wanted['bravo'] < wanted['charlie'] or wanted['delta'] != wanted['bravo']:
        raise NotTested(f'the members are not nested: {wanted}\n{board.text()[:2500]}')
    board.close()
    return wanted, until('the saved places', lambda: saved(w))


def same(w, wanted, places, when):
    board = open_board(w)
    try:
        until('the tree', lambda: tree(board) == wanted, 12, Failed)
    except Failed:
        pass
    w.check(tree(board) == wanted, f'{when}, each member has its old place on the board', f'{tree(board)} instead of {wanted}\n{board.text()[:1800]}')
    w.check(saved(w) == places, f'{when}, and the saved places are the same', f'{saved(w)}\nbefore: {places}')
    board.close()


def missing(name):
    def case(w):
        wanted, places = nested(w)
        w.must('ops', 'squad', 'rm', name, '--squad', 'qa')
        w.shown = [other for other in NAMES if other != name]
        board = open_board(w)
        time.sleep(6)  # The board reads the squads several times while the member is away.
        w.check(w.shown[-1] in tree(board), 'control: the board works while a member is away', board.text()[:1500])
        w.must('ops', 'squad', 'add', name, '--squad', 'qa')
        w.shown = NAMES
        time.sleep(3)
        board.close()
        same(w, wanted, places, f'after {name} was away')
    return case


def restarted(w):
    """Everything ends, the board opens while no member runs, then the members start one after another."""
    wanted, places = nested(w)
    w.end_everything()
    board = open_board(w)
    time.sleep(4)
    for name in reversed(NAMES):
        w.must('resume', name)
        time.sleep(1)
    board.close()
    same(w, wanted, places, 'after a restart')


if __name__ == '__main__':
    main({'parent-away': missing('bravo'), 'child-away': missing('charlie'), 'restarted': restarted}, __doc__)
