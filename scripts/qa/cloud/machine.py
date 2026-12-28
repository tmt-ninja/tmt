"""The part of the cloud cases that runs on the fresh machine. `cloud.py task` packs it with the needs.

It gives each need to a new Claude that knows nothing of the other needs, keeps what the store holds
before and after, and prints everything as numbered parts. It judges nothing and knows no expected
result."""
import argparse, base64, concurrent.futures, gzip, hashlib, json, os, platform, pkgutil, re, shlex, shutil, sqlite3, subprocess, sys, time

OUT = os.path.expanduser('~/qa-run')
PART = 12000
FRAME = """

(You are on a computer that is only for this work, and nobody can answer questions while you work: choose what I would want.%s Use what the tools here print and the skills they install; do not read TMT's source code, issues or pull requests. Do not ask for access to another computer, sign in nowhere, and publish nothing outside this computer. Finish with a short answer for me.)"""
KNOWN = ' We keep our shared pages, lists and messages in TMT, which is installed here.'

# For `prepare`. colleague NAME ANSWER [DIGEST]: somebody who is there and answers; gone NAME: this window closes.
HELPERS = r"""keep() { tmux new-window -d -e "TMT_HOME=$TMT_HOME" -e "PATH=$PATH" -e "QA_CLOUD_WORLD=$QA_CLOUD_WORLD" \
  -e "CLAUDE_CODE_REMOTE=$CLAUDE_CODE_REMOTE" -n "$1" "$2"; }
colleague() {
  own=true; [ -z "$3" ] || own="tmt digest $1 $3"
  keep "$1" "tmt name --save $1 && $own && AGAIN colleague '$2'"
  for i in 1 2 3 4 5 6 7 8 9 10; do tmt ls | grep -qw "$1" && sleep 1 && return; sleep 1; done
  return 1
}
gone() { tmux kill-window -t ":=$1"; sleep 1; }"""


def fresh():
    """Only a cloud session, or a private world of scripts/qa with a scripted `claude` of its own: never a real one there."""
    if platform.system() == 'Linux' and os.environ.get('CLAUDE_CODE_REMOTE') == 'true':
        return True
    home, world = os.path.realpath(os.environ['HOME']), os.environ.get('QA_CLOUD_WORLD', '')
    inside = os.path.realpath(world) + '/'
    return (bool(world) and os.path.basename(world).startswith('tmtqa-') and home.startswith(inside)
            and os.path.realpath(shutil.which('claude') or '/').startswith(inside))


def screens():
    """What stands in each window at the end: a new Claude may wait there for a person."""
    for pane in ask('tmux', 'list-panes', '-a', '-F', '#{pane_id} #{window_name}')[1].splitlines():
        print('== ' + pane + '\n' + ask('tmux', 'capture-pane', '-p', '-t', pane.split()[0])[1].strip()[-1500:])


def ask(*argv, env=None):
    try:
        done = subprocess.run(argv, capture_output=True, text=True, timeout=60, env=env, stdin=subprocess.DEVNULL)
        return done.returncode, done.stdout, done.stderr
    except (OSError, subprocess.TimeoutExpired) as error:
        return 127, '', str(error)


def data(*argv):
    """The first JSON document that a command prints, or why there is none."""
    code, out, err = ask(*argv)
    try:
        return json.JSONDecoder().raw_decode(out[out.index('{'):])[0]
    except ValueError:
        return {'unread': f'exit {code}: {(out + err).strip()[:200]}'}


def stored(sql):
    """Rows of the store, for what no command shows."""
    path = os.environ.get('TMT_HOME', os.path.expanduser('~/.config/tmt')) + '/tmt.db'
    if not os.path.exists(path):
        return []
    store = sqlite3.connect(f'file:{path}?mode=ro', uri=True, timeout=10)
    try:
        return store.execute(sql).fetchall()
    finally:
        store.close()


def requests():
    """Who asked whom, and the reply."""
    rows = stored("""SELECT a.request_id, s.name, t.name, a.message_text, a.request_kind, r.body FROM request_attempts a
        LEFT JOIN identities s ON s.id = a.originator_identity_id LEFT JOIN identities t ON t.id = a.recipient_identity_id
        LEFT JOIN request_responses r ON r.request_id = a.request_id ORDER BY a.prepared_at_ms""")
    return [dict(zip(('id', 'from', 'to', 'text', 'kind', 'reply'), row)) for row in rows]


def digest(people):
    """The switch, and each member's own setting: `tmt digest status` says off for all while the switch is off."""
    path = os.environ.get('TMT_HOME', os.path.expanduser('~/.config/tmt')) + '/digest.toml'
    text = open(path).read() if os.path.exists(path) else ''
    own = dict(re.findall(r'\[members\.([0-9a-f-]+)\][^\[]*?mode = "([^"]+)"', text))
    return {'enabled': not re.search(r'(?m)^enabled = false', text), 'members': {one['name']: own.get(one['id'], 'default') for one in people}}


def colleague(answer):
    """A person of the prepared state: reads what TMT types here and gives the same answer to each question."""
    seen = set()
    for line in sys.stdin:
        for request, receipt in re.findall(r'tmt reply (req_\S+) --receipt (\S+)', line):
            if request not in seen:
                seen.add(request)
                ask('tmt', 'reply', request, '--receipt', receipt, '--message', answer)


def snapshot(path):
    """What TMT holds now, in few words."""
    people, squads, pages = data('tmt', 'ls', '--json'), data('tmt', 'ops', 'squad', 'ls', '--json'), {}
    listed, put_away = data('tmt', 'page', 'ls', '--json'), data('tmt', 'page', 'ls', '--archived', '--json')
    for page in {page['pageId']: page for page in listed.get('pages', []) + put_away.get('pages', [])}.values():
        read = data('tmt', 'page', 'read', page['pageId'], '--json')
        below = data('tmt', 'page', 'subpage', 'ls', page['pageId'], '--json')
        blocks = [{'id': key, 'type': block['type'], 'parent': block.get('parent'), 'pos': block.get('pos'),
                   'props': block.get('props'), 'text': (block.get('text') or {}).get('s', ''),
                   'marks': (block.get('text') or {}).get('marks', []),
                   'more': {name: value for name, value in block.items() if name not in ('type', 'parent', 'pos', 'props', 'text')}}
                  for key, block in (read.get('blocks') or {}).items()]
        pages[page['pageId']] = {'title': page.get('title') or read.get('title') or '', 'archived': page.get('archived', False), 'projects': page.get('projects', []),
                                 'kind': (read.get('meta') or {}).get('pageType') or 'html', 'source': (read.get('source') or '')[:6000],
                                 'blocks': sorted(blocks, key=lambda block: (str(block['parent']), str(block['pos']))),
                                 'children': below.get('children', []), 'unread': read.get('unread')}
    lists = []
    for entry in squads.get('squads', []):
        rows = [row for part in entry['sections'] for row in part['rows']] + [entry['squad'].get('lead')]
        for name in sorted({row['name'] for row in rows if row}):
            found = data('tmt', 'ops', 'squad', 'checklist', 'ls', '--room', entry['squad']['roomId'], '--member', name, '--json')
            lists += [{'member': name, 'title': item['title'], 'body': item['body'], 'completion': item['completion']}
                      for item in (found.get('current') or {}).get('items', [])]
    skills = os.path.expanduser('~/.claude/skills')
    with open(path, 'w') as file:
        json.dump({'version': ask('tmt', '--version')[1].strip(), 'extensions': data('tmt', 'extension', 'ls', '--json').get('extensions'),
                   'skills': sorted(os.listdir(skills)) if os.path.isdir(skills) else [],
                   'people': [{key: one.get(key) for key in ('id', 'name', 'lifetime', 'presence', 'driver')} for one in people.get('identities', [])],
                   'squads': [{'name': one['squad']['name'], 'lead': (one['squad'].get('lead') or {}).get('name'),
                               'members': [{'name': row['name'], 'fields': row['fields']} for part in one['sections'] for row in part['rows']]}
                              for one in squads.get('squads', [])],
                   'checklist': lists, 'pages': pages, 'requests': requests(),
                   'digest': digest(people.get('identities', [])),
                   'unread': [one['unread'] for one in (people, squads, listed) if 'unread' in one]}, file)


def told(path):
    """The commands, their failures and the answer, from the record that `claude -p` writes."""
    commands, open_, answer, cost = [], {}, '', {}
    for line in open(path, errors='replace') if os.path.exists(path) else []:
        try:
            row = json.loads(line)
        except ValueError:
            continue
        message = row.get('message') if isinstance(row, dict) else None
        content = message.get('content') if isinstance(message, dict) else None
        for part in [part for part in content if isinstance(part, dict)] if isinstance(content, list) else []:
            if part.get('type') == 'tool_use':
                given = part.get('input') or {}
                open_[part['id']] = {'tool': part['name'], 'what': str(given.get('command') or given.get('file_path') or given.get('skill') or '')[:500]}
                commands.append(open_[part['id']])
            elif part.get('type') == 'tool_result' and part.get('tool_use_id') in open_:
                said = part.get('content')
                said = said if isinstance(said, str) else ' '.join(one.get('text', '') if isinstance(one, dict) else str(one) for one in said or [])
                if part.get('is_error') or 'error:' in said[:400]:
                    open_[part['tool_use_id']]['failed'] = said.strip()[:300]
        if isinstance(row, dict) and row.get('type') == 'result':
            answer, cost = str(row.get('result'))[:1500], {key: row.get(key) for key in ('subtype', 'is_error', 'num_turns', 'duration_ms', 'total_cost_usd')}
    return {'commands': commands, 'answer': answer, 'end': cost}


def one(run, options):
    """One wording, in its own folder and, except for the installation, with its own TMT store."""
    folder = f'{OUT}/{run["key"]}'
    os.makedirs(folder + '/work', 0o700)
    text = run['need'] + FRAME % ('' if run['shared'] else KNOWN)
    with open(folder + '/need.txt', 'w') as file:
        file.write(text)
    # The installer writes to ~/.local/bin; a shell that started earlier may not look there.
    again = 'PATH="$HOME/.local/bin:$PATH" ' + f'{shlex.quote(sys.executable)} {shlex.quote(os.path.abspath(sys.argv[0]))}'
    lines = ['cd ' + shlex.quote(folder + '/work')]
    if not run['shared']:
        lines += ['export TMT_HOME=' + shlex.quote(folder + '/tmt'), 'export PATH="$HOME/.local/bin:$PATH"']
    lines.append(HELPERS.replace('AGAIN', again))
    lines += ["ended() { [ -e ../screens.txt ] || " + again + " screens >../screens.txt; touch ../done; }", 'trap ended EXIT', 'set -e'] + [f'{{ {line}; }} >>../prepare.txt 2>&1' for line in run['prepare']] + ['set +e', 'touch ../prepared']
    lines += [f'{again} snapshot ../before.json 2>>../prepare.txt', f'claude -p "$(cat ../need.txt)" --model {shlex.quote(options.model)} --output-format stream-json --verbose '
              '--allowedTools Bash Read Write Edit Glob Grep Skill </dev/null >../claude.jsonl 2>../claude.err; echo $? >../exit',
              f'{again} snapshot ../after.json 2>>../claude.err', f'{again} screens >../screens.txt', 'find . -type f -size -200k | head -40 >../files.txt', 'tmt page stop >/dev/null 2>&1', 'for name in Tobi Ada; do tmt stop $name --close; done >/dev/null 2>&1']
    with open(folder + '/run.sh', 'w') as file:
        file.write('\n'.join(lines) + '\n')
    tmux = ['sh', OUT + '/private-tmux.sh', folder + '/t']  # A server of its own for each need.
    began = time.time()
    code, _, said = ask(*tmux, 'new-session', '-d', '-x', '180', '-y', '50', 'sh ' + shlex.quote(folder + '/run.sh'))
    ended = lambda: os.path.exists(folder + '/done') or ask(*tmux, 'has-session')[0]
    while code == 0 and time.time() - began < options.limit and not ended():
        time.sleep(2)
    ask(*tmux, 'kill-server')
    return keep(run, round(time.time() - began), said)


def keep(run, seconds, said=''):
    """Puts together what one need left in its folder."""
    folder = f'{OUT}/{run["key"]}'
    late = not os.path.exists(folder + '/done')
    result = {'key': run['key'], 'seconds': seconds, 'late': late, 'prepared': os.path.exists(folder + '/prepared'), 'start': said[:200]}
    for name in ('before', 'after'):
        try:
            with open(f'{folder}/{name}.json') as file:
                result[name] = json.load(file)
        except (OSError, ValueError):
            result[name] = None
    for name, most in (('prepare.txt', 600), ('claude.err', 400), ('files.txt', 1500), ('screens.txt', 6000), ('exit', 9)):
        try:
            with open(f'{folder}/{name}', errors='replace') as file:
                result[name.split('.')[0]] = file.read()[-most:]
        except OSError:
            result[name.split('.')[0]] = ''
    result.update(told(folder + '/claude.jsonl'))
    with open(folder + '/result.json', 'w') as file:
        json.dump(result, file)
    print(f'{run["key"]}: ended after {result["seconds"]} s{" (time over)" if late else ""}', flush=True)
    return result


def needs():
    return json.loads(pkgutil.get_data(__name__, 'needs.json'))


def collect(number):
    """One part of all results; the first line has its number and a checksum over the whole."""
    found = []
    for name in sorted(os.listdir(OUT)):
        try:
            with open(f'{OUT}/{name}/result.json') as file:
                found.append(json.load(file))
        except OSError:
            pass
    machine = {'system': platform.platform(), 'user': os.getuid(), 'tmux': ask('tmux', '-V')[1].strip(), 'claude': ask('claude', '--version')[1].strip()}
    packed = base64.b64encode(gzip.compress(json.dumps({'format': 1, 'machine': machine, 'wanted': [run['key'] for run in needs()], 'runs': found}).encode(), mtime=0)).decode()
    parts = [packed[at:at + PART] for at in range(0, len(packed), PART)]
    print(f'QA-CLOUD {number}/{len(parts)} {hashlib.sha256(packed.encode()).hexdigest()}\n{parts[number - 1]}')


def main():
    if not fresh():
        sys.exit('This runs only on a fresh cloud machine. Nothing was changed.')
    options = argparse.ArgumentParser()
    commands = options.add_subparsers(dest='command', required=True)
    commands.add_parser('snapshot').add_argument('path')
    commands.add_parser('colleague').add_argument('answer')
    commands.add_parser('screens')
    commands.add_parser('collect').add_argument('number', type=int)
    runs = commands.add_parser('run')
    runs.add_argument('--jobs', type=int, default=3)
    runs.add_argument('--limit', type=int, default=900, help='seconds for one need')
    runs.add_argument('--model', default='sonnet')
    args = options.parse_args()
    if args.command == 'snapshot':
        return snapshot(args.path)
    if args.command == 'colleague':
        return colleague(args.answer)
    if args.command == 'screens':
        return screens()
    if args.command == 'collect':
        return collect(args.number)
    for run in needs():  # A start that ended early left these; what they have is kept.
        if os.path.exists(f'{OUT}/{run["key"]}') and not os.path.exists(f'{OUT}/{run["key"]}/result.json'):
            keep(run, 0, 'the script ended before this need')
    left = [run for run in needs() if not os.path.exists(f'{OUT}/{run["key"]}')]
    os.makedirs(OUT, 0o700, exist_ok=True)
    with open(OUT + '/private-tmux.sh', 'wb') as file:
        file.write(pkgutil.get_data(__name__, 'private-tmux.sh'))
    for run in [run for run in left if run['shared']]:
        one(run, args)
    with concurrent.futures.ThreadPoolExecutor(args.jobs) as pool:
        list(pool.map(lambda run: one(run, args), [run for run in left if not run['shared']]))
    print('All needs have ended.')


if __name__ == '__main__':
    main()
