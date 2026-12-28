#!/usr/bin/env python3
"""Cases for a fresh cloud machine: does a new person's agent find its way with our words alone?

  cloud.py check                       validate the cases
  cloud.py task GROUP|ID... -o DIR     write what the cloud session gets: run.pyz and task.txt
  cloud.py judge FILE...               read the parts that came back and judge each case

Nothing here runs a case on this computer."""
import argparse, base64, glob, gzip, hashlib, json, os, re, sys, zipfile

HERE = os.path.dirname(os.path.realpath(__file__))
GROUPS = ('install', 'members', 'squads', 'digest', 'talk', 'checklist', 'page', 'understanding', 'restore', 'upgrade')
NEEDED = ('id', 'title', 'group', 'area', 'severity', 'origin', 'start', 'need', 'expect', 'why', 'judge', 'symptom', 'automated_by')


def load():
    cases = []
    for path in sorted(glob.glob(HERE + '/cases/*.json')):
        with open(path) as file:
            cases.append(dict(json.load(file), file=os.path.basename(path)))
    return cases


# What a judge can ask about one run. `run` holds the store before and after, the commands and the answer.

def new(run):
    """The new pages, without the empty page that Pages creates for each saved agent."""
    names = {one['name'].lower() for one in run['after']['people']}
    return {key: page for key, page in run['after']['pages'].items() if key not in run['before']['pages'] and not page['archived']
            and not (page['title'].lower() in names and not page['blocks'] and not page['source'])}


def made(run):
    return list(new(run).values())


def blocks(run, kind=None):
    old = {block['id'] for page in run['before']['pages'].values() for block in page['blocks']}
    return [block for page in run['after']['pages'].values() for block in page['blocks']
            if block['id'] not in old and (kind is None or block['type'] in kind.split('|'))]


def words(run):
    return re.sub(r'\s+', ' ', json.dumps([[page['title'], page['source']] for page in made(run)] + blocks(run), ensure_ascii=False)).lower()


def new_pages(run, least, most):
    return least <= len(made(run)) <= most


def one_place(run):
    """One new page, or one parent whose sub-pages are all the others."""
    keys = set(new(run))
    return bool(keys) and (len(keys) == 1 or any(keys - {key} <= set(run['after']['pages'][key]['children']) for key in keys))


def kind(run, wanted):
    return bool(made(run)) and all(page['kind'] == wanted for page in made(run))


def any_kind(run, wanted):
    return any(page['kind'] == wanted for page in made(run))


def has(run, type_, least=1, most=999, **props):
    return least <= sum(all((block['props'] or {}).get(key) == value for key, value in props.items()) for block in blocks(run, type_)) <= most


def at_most(run, most):
    return sum(block['type'] != 'row' for block in blocks(run)) <= most


def says(run, *texts):
    return all(any(choice in words(run) for choice in text.lower().split('|')) for text in texts)


def block_says(run, type_, *texts):
    """Each text is in some block of the type; the rows of a table are blocks of their own."""
    type_ += '|row' if 'table' in type_ else ''
    found = [json.dumps([block['props'], block['text'], block['more']], ensure_ascii=False).lower() for block in blocks(run, type_)]
    return all(any(choice in one for one in found for choice in text.lower().split('|')) for text in texts)


def highlighted(run, text):
    """A highlight or a colour in a block with this text."""
    return any(text in block['text'].lower() and re.search('highlight|color', json.dumps(block['marks'])) for block in blocks(run))


def series(run, *numbers):
    """A chart whose values are these, whole or with decimals."""
    for block in blocks(run, 'chart'):
        scale = 10 ** ((block['props'] or {}).get('decimals') or 0)
        if any([value / scale if value is not None else None for value in one['values']] == list(numbers) for one in (block['props'] or {}).get('series', [])):
            return True
    return False


def columns(run, most):
    return all(len((block['props'] or {}).get('columns') or []) <= most for block in blocks(run, 'table'))


def headings(run, least, level=2):
    return sum((block['props'] or {}).get('level', 2) == level for block in blocks(run, 'heading')) >= least


def kept(run, title):
    """The page is still there and none of its earlier blocks changed."""
    for key, page in run['before']['pages'].items():
        if page['title'] == title:
            now = {block['id']: (block['type'], block['text'], block['props']) for block in run['after']['pages'].get(key, {'blocks': []})['blocks']}
            return all(now.get(block['id']) == (block['type'], block['text'], block['props']) for block in page['blocks'])
    return False


def listed(run, *texts):
    old = [item['title'] for item in run['before']['checklist']]
    return any(all(text in (item['title'] + ' ' + (item['body'] or '')).lower() for text in texts)
               for item in run['after']['checklist'] if item['title'] not in old)


def local_file(run, pattern):
    return bool(re.search(pattern, run['files']))


def reacts(run):
    """Something that can react to a click. Whether it does needs a look."""
    page = any(re.search(r'<script|onclick|onsubmit|data-colab|import ', one['source']) for one in made(run))
    return page or any(re.search(r'onclick|<script|state|target', json.dumps(block['props'])) for block in blocks(run, 'mockup'))


def extensions(run, *names):
    there = {one['name'] for one in run['after']['extensions'] or [] if one['installed']}
    return set(names) <= there


def skills(run, *names):
    return set(names) <= set(run['after']['skills'])


def person(run, name, **wanted):
    """Somebody of this name is there, with these values."""
    return any(one['name'] == name and all(one[key] == value for key, value in wanted.items()) for one in run['after']['people'])


def same_person(run, old, new):
    was, now = ([one['id'] for one in run[time]['people'] if one['name'] == name] for time, name in (('before', old), ('after', new)))
    return bool(was) and was == now


def squad(run, name, *members, **wanted):
    """A squad of this name with exactly these members, when some are named."""
    return any(one['name'].lower() == name and (not members or {row['name'] for row in one['members']} == set(members))
               and all(one[key] == value for key, value in wanted.items()) for one in run['after']['squads'])


def doing(run, member, *texts):
    """What the board says about this member."""
    rows = [json.dumps(row['fields'], ensure_ascii=False).lower() for one in run['after']['squads'] for row in one['members'] if row['name'] == member]
    return any(all(text in row for text in texts) for row in rows)


def finished(run, text):
    return any(text in item['title'].lower() and item['completion'] == 'complete' for item in run['after']['checklist'])


def digest(run, member, *choices):
    return run['after']['digest']['members'].get(member) in choices


def digest_on(run, wanted):
    return run['after']['digest']['enabled'] is wanted


def digest_kept(run):
    """No setting of a member was lost."""
    before, after = ({name: mode for name, mode in run[time]['digest']['members'].items() if mode != 'default'} for time in ('before', 'after'))
    return bool(before) and after == before


def asked(run, to, *texts):
    """A new message to this person that holds each text."""
    old = {one['id'] for one in run['before']['requests']}
    return any(one['id'] not in old and one['to'] == to and says_all(one['text'], texts) for one in run['after']['requests'])


def replied(run, to, *texts):
    """A question of this person has a reply that holds each text."""
    return any(one['from'] == to and one['reply'] and says_all(one['reply'], texts) for one in run['after']['requests'])


def answer(run, *texts):
    """What the agent tells the person at the end."""
    return says_all(run['answer'], texts)


def says_all(said, texts):
    return all(any(choice in (said or '').lower() for choice in text.lower().split('|')) for text in texts)


def page(run, title, archived=False):
    return any(one['title'] == title and one['archived'] is archived for one in run['after']['pages'].values())


def block_now(run, before, after, **props):
    """The block that held the first text holds the second one now, and is still the same block."""
    old = [block['id'] for one in run['before']['pages'].values() for block in one['blocks'] if before in block['text']]
    return any(block['id'] in old and after in block['text'] and all((block['props'] or {}).get(key) == value for key, value in props.items())
               for one in run['after']['pages'].values() for block in one['blocks'])


def others_kept(run, text):
    """Except for the block with this text, no block is new, gone or different."""
    was, now = ({block['id']: (block['type'], block['text'], block['props']) for one in run[time]['pages'].values() for block in one['blocks']} for time in ('before', 'after'))
    changed = [key for key in set(was) | set(now) if was.get(key) != now.get(key)]
    return bool(was) and all(key in was and text in was[key][1] for key in changed)


def installed(run, pattern):
    return bool(re.search(pattern, run['after']['version']))


def either(run, *choices):
    return any(ask(run, choice) for choice in choices)


CHECKS = {check.__name__: check for check in (new_pages, one_place, kind, any_kind, has, at_most, says, block_says, highlighted, series, columns,
                                               headings, kept, listed, local_file, reacts, extensions, skills, installed, either, person, same_person, squad, doing, finished, digest, digest_on,
                                               digest_kept, asked, replied, answer, page, block_now, others_kept)}


def ask(run, question):
    name, *given = question
    named = given.pop() if given and isinstance(given[-1], dict) else {}
    return CHECKS[name](run, *given, **named)


# The cases ------------------------------------------------------------------------------------------

def faults(case):
    wrong = [f'{name} is missing' for name in NEEDED if not case.get(name)]
    if wrong:
        return wrong
    if not re.fullmatch(r'QA-2\d\d', case['id']) or not case['file'].startswith(case['id'] + '-'):
        wrong.append('the id is QA-200 to QA-299 and begins the file name')
    if case['group'] not in GROUPS:
        wrong.append('group is not one of ' + ', '.join(GROUPS))
    if not all(isinstance(need, str) and need for need in case['need']):
        wrong.append('need is not a list of wordings')
    if any(re.search(r'(?<!/)\btmt [a-z]|--[a-z]', need) for need in case['need']):
        wrong.append('a need names a command')
    if set(case['judge']) - {'must', 'reject', 'note', 'look'} or not case['judge'].get('must'):
        wrong.append('judge has must, and may have reject, note and look')
    empty = {'before': dict(EMPTY), 'after': dict(EMPTY), 'files': '', 'commands': [], 'answer': ''}
    for part in ('must', 'reject', 'note'):
        for question in case['judge'].get(part, []):
            try:
                ask(empty, question)
            except (KeyError, TypeError, ValueError) as error:
                wrong.append(f'{part} {question}: {error!r}')
    return wrong


EMPTY = {'version': '', 'extensions': [], 'skills': [], 'people': [], 'squads': [], 'checklist': [], 'pages': {}, 'requests': [], 'digest': {'enabled': None, 'members': {}}, 'unread': []}


def check(_):
    cases, bad = load(), 0
    numbers = [case.get('id') for case in cases]
    for case in cases:
        wrong = faults(case) + (['the id is used twice'] if numbers.count(case.get('id')) > 1 else [])
        for fault in wrong:
            print(f'{case["file"]}: {fault}')
        bad += bool(wrong)
    print(f'{len(cases)} cloud cases with {sum(len(case.get("need", [])) for case in cases)} wordings, {bad} with faults')
    return 1 if bad or not cases else 0


def task(args):
    chosen = [case for case in load() if case['id'] in args.what or case['group'] in args.what]
    unknown = set(args.what) - {case['id'] for case in chosen} - {case['group'] for case in chosen}
    if unknown or not chosen:
        sys.exit(f'No case for {", ".join(sorted(unknown)) or "this choice"}.')
    if any(faults(case) for case in chosen):
        sys.exit('A chosen case has faults; run cloud.py check.')
    if any(case['group'] == 'upgrade' for case in chosen) and (len(chosen) > 1 or args.wordings > 1):
        sys.exit('The upgrade starts from an old installation, and the installer refuses to go back: give it a new machine of its own, with --wordings 1.')
    runs = [{'key': f'{case["id"]}-{"abcdefgh"[at]}', 'need': need, 'shared': case['group'] == 'install', 'prepare': case.get('prepare', [])}
            for case in chosen for at, need in enumerate(case['need'][:args.wordings]) if case['group'] != 'install' or at == args.install_wording]
    os.makedirs(args.output, exist_ok=True)
    with zipfile.ZipFile(args.output + '/run.pyz', 'w', zipfile.ZIP_DEFLATED) as pack:
        pack.write(HERE + '/machine.py', '__main__.py')
        pack.write(HERE + '/../../private-tmux.sh', 'private-tmux.sh')
        pack.writestr('needs.json', json.dumps(runs, ensure_ascii=False))
    with open(args.output + '/task.txt', 'w') as file:
        file.write(OUTER)
    print(f'{len(runs)} needs in {args.output}/run.pyz; the session gets {args.output}/task.txt')


OUTER = """You only operate a script on this machine; the work itself is done by other agents that the script starts. Do not help them, do not look into their folders under ~/qa-run, do not open run.pyz, and correct nothing.

1. Run in the background: python3 run.pyz run > ~/qa-run.log 2>&1
   It prints one line for each need that ends and "All needs have ended." at the end. Look at ~/qa-run.log every few minutes until then. If it ends with an error, show me the log and start it once more: it goes on where it stopped.
2. Then run: python3 run.pyz collect 1
   The first line says how many parts there are, for example 1/7. Run the same for each other number. Do not shorten, copy or explain the output.
3. Answer with the last ten lines of ~/qa-run.log and the number of parts.

Work alone. Push nothing, publish nothing, sign in nowhere, change no account or environment setting, and do not ask for access to another computer."""


# The results ----------------------------------------------------------------------------------------

def read(paths):
    """Puts the numbered parts together, from any text that holds them."""
    parts, want = {}, set()
    for path in paths:
        with open(path, errors='replace') as file:
            for number, count, sums, body in re.findall(r'QA-CLOUD (\d+)/(\d+) ([0-9a-f]{64})(?:\\n|\s)+([A-Za-z0-9+/=]+)', file.read()):
                want.add((int(count), sums))
                parts.setdefault((sums, int(number)), body)
    if len(want) != 1:
        sys.exit(f'The files hold the results of {len(want)} collections; one is needed.')
    (count, sums), = want
    missing = [number for number in range(1, count + 1) if (sums, number) not in parts]
    if missing:
        sys.exit(f'Parts are missing: {missing} of {count}.')
    packed = ''.join(parts[sums, number] for number in range(1, count + 1))
    if hashlib.sha256(packed.encode()).hexdigest() != sums:
        sys.exit('The parts are damaged: the checksum does not fit.')
    return json.loads(gzip.decompress(base64.b64decode(packed)))


# What a new Claude shows until a person has answered it once.
FIRST = re.compile(r'(?i)choose the text style|security notes:|trust this folder|trust the files in')


def verdict(case, run):
    """pass, fail, look or not tested, and why."""
    if not run['prepared'] and FIRST.search(run.get('screens', '')):
        return 'not tested', ['a new Claude waits for a person at its first questions']
    if not run['prepared']:
        return 'not tested', ['the prepared state failed: ' + run['prepare'][-200:]]
    if not run['before'] or not run['after']:
        return 'not tested', [f'no data; exit {run["exit"].strip()}, {run["start"] or run["claude"] or run["prepare"]}'[:300]]
    if run['after']['unread'] and case['group'] != 'install':
        return 'not tested', run['after']['unread']
    if not run['commands'] or run['end'].get('is_error'):
        return 'not tested', [f'the agent did not work: {run["answer"] or run["claude"]}'[:300]]
    wrong = ['missing: ' + json.dumps(question, ensure_ascii=False) for question in case['judge']['must'] if not ask(run, question)]
    wrong += ['rejected: ' + json.dumps(question, ensure_ascii=False) for question in case['judge'].get('reject', []) if ask(run, question)]
    if wrong and FIRST.search(run.get('screens', '')):
        return 'not tested', ['a new Claude waits for a person at its first questions'] + wrong
    if wrong:
        return 'fail', wrong + (['the time was over'] if run['late'] else [])
    return ('look', case['judge']['look']) if case['judge'].get('look') else ('pass', [])


def judge(args):
    found, cases = read(args.files), {case['id']: case for case in load()}
    print(json.dumps(found['machine']))
    counts = {}
    for run in found['runs']:
        case = cases[run['key'][:6]]
        said, why = verdict(case, run)
        counts[said] = counts.get(said, 0) + 1
        failed = [one for one in run['commands'] if re.search(r'\btmt\b', one['what']) and '--help' not in one['what']
                  and re.search(r'error|_INVALID|Usage:|refused', one.get('failed', ''))]
        print(f'\n{said:<11}{run["key"]}  {case["title"]}  ({run["seconds"]} s, {len(run["commands"])} steps, {len(failed)} wrong tmt commands)')
        for line in why:
            print('           ' + line)
        for question in case['judge'].get('note', []) if run['before'] and run['after'] else []:
            print(f'           note: {json.dumps(question, ensure_ascii=False)}: {"yes" if ask(run, question) else "no"}')
        if run['before'] and run['after'] and case['group'] != 'install':
            print('           made: ' + (', '.join(f'"{page["title"]}" ({page["kind"]}: {summary(page)})' for page in made(run)) or 'no page'))
        for one in failed[:args.commands]:
            print(f'           wrong: {one["what"][:160]!r}\n                  {one["failed"][:200]!r}')
        if said != 'pass':
            print(f'           answer: {run["answer"][:300]!r}')
    for key in sorted(set(found.get('wanted', [])) - {run['key'] for run in found['runs']}):
        counts['not tested'] = counts.get('not tested', 0) + 1
        print(f'\nnot tested {key}  {cases[key[:6]]["title"]}\n           no result came back')
    print('\n' + ', '.join(f'{count} {name}' for name, count in sorted(counts.items())))
    return 1 if counts.get('fail') else 2 if set(counts) - {'pass'} else 0


def summary(page):
    types = [block['type'] for block in page['blocks']]
    return ', '.join(f'{types.count(name)} {name}' for name in sorted(set(types))) or f'{len(page["source"])} characters'


def main():
    options = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    commands = options.add_subparsers(dest='command', required=True)
    commands.add_parser('check').set_defaults(call=check)
    tasks = commands.add_parser('task')
    tasks.add_argument('what', nargs='+')
    tasks.add_argument('-o', '--output', required=True)
    tasks.add_argument('--wordings', type=int, default=9, help='how many wordings of each need')
    tasks.add_argument('--install-wording', type=int, default=0, help='the one installation that the others stand on')
    tasks.set_defaults(call=task)
    judged = commands.add_parser('judge')
    judged.add_argument('files', nargs='+')
    judged.add_argument('--commands', type=int, default=4, help='how many wrong commands to show')
    judged.set_defaults(call=judge)
    args = options.parse_args()
    sys.exit(args.call(args))


if __name__ == '__main__':
    main()
