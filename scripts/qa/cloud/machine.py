"""The part of the cloud cases that runs on the fresh machine. `cloud.py task` packs it with the needs.

It gives each need to a new Claude that knows nothing of the other needs, keeps what the store holds
before and after, and prints everything as numbered parts. It judges nothing and knows no expected
result."""
import argparse, base64, concurrent.futures, gzip, hashlib, json, os, platform, pkgutil, shlex, subprocess, sys, time

OUT = os.path.expanduser('~/qa-run')
PART = 12000
FRAME = """

(You are on a computer that is only for this work, and nobody can answer questions while you work: choose what I would want.%s Use what the tools here print and the skills they install; do not read TMT's source code, issues or pull requests. Do not ask for access to another computer, sign in nowhere, and publish nothing outside this computer. Finish with a short answer for me.)"""
KNOWN = ' We keep our shared pages, lists and messages in TMT, which is installed here.'


def fresh():
    """Only a cloud session or a private world of scripts/qa. It must never run on a person's computer."""
    if platform.system() == 'Linux' and os.environ.get('CLAUDE_CODE_REMOTE') == 'true':
        return True
    home, world = os.path.realpath(os.environ['HOME']), os.environ.get('QA_CLOUD_WORLD', '')
    return bool(world) and os.path.basename(world).startswith('tmtqa-') and home.startswith(os.path.realpath(world) + '/')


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


def snapshot(path):
    """What TMT holds now, in few words."""
    people, squads, pages = data('tmt', 'ls', '--json'), data('tmt', 'ops', 'squad', 'ls', '--json'), {}
    listed = data('tmt', 'colab', 'ls', '--json')
    for page in listed.get('pages', []):
        read = data('tmt', 'colab', 'page', 'read', page['pageId'], '--json')
        below = data('tmt', 'colab', 'subpage', 'ls', page['pageId'], '--json')
        blocks = [{'id': key, 'type': block['type'], 'parent': block.get('parent'), 'pos': block.get('pos'),
                   'props': block.get('props'), 'text': (block.get('text') or {}).get('s', ''),
                   'marks': (block.get('text') or {}).get('marks', []),
                   'more': {name: value for name, value in block.items() if name not in ('type', 'parent', 'pos', 'props', 'text')}}
                  for key, block in (read.get('blocks') or {}).items()]
        pages[page['pageId']] = {'title': page['title'], 'archived': page['archived'], 'projects': page['projects'],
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
                   'checklist': lists, 'pages': pages,
                   'unread': [one['unread'] for one in (people, squads, listed) if 'unread' in one]}, file)


def told(path):
    """The commands, their failures and the answer, from the record that `claude -p` writes."""
    commands, open_, answer, cost = [], {}, '', {}
    for line in open(path, errors='replace') if os.path.exists(path) else []:
        try:
            row = json.loads(line)
        except ValueError:
            continue
        content = (row.get('message') or {}).get('content')
        for part in content if isinstance(content, list) else []:
            if part.get('type') == 'tool_use':
                given = part.get('input') or {}
                open_[part['id']] = {'tool': part['name'], 'what': str(given.get('command') or given.get('file_path') or given.get('skill') or '')[:500]}
                commands.append(open_[part['id']])
            elif part.get('type') == 'tool_result' and part.get('tool_use_id') in open_:
                said = part.get('content')
                said = said if isinstance(said, str) else ' '.join(one.get('text', '') for one in said or [])
                if part.get('is_error') or 'error:' in said[:400]:
                    open_[part['tool_use_id']]['failed'] = said.strip()[:300]
        if row.get('type') == 'result':
            answer, cost = str(row.get('result'))[:1500], {key: row.get(key) for key in ('subtype', 'is_error', 'num_turns', 'duration_ms', 'total_cost_usd')}
    return {'commands': commands, 'answer': answer, 'end': cost}


def one(run, options):
    """One wording, in its own folder and, except for the installation, with its own TMT store."""
    folder = f'{OUT}/{run["key"]}'
    os.makedirs(folder + '/work', 0o700)
    text = run['need'] + FRAME % ('' if run['shared'] else KNOWN)
    with open(folder + '/need.txt', 'w') as file:
        file.write(text)
    again = f'{shlex.quote(sys.executable)} {shlex.quote(os.path.abspath(sys.argv[0]))}'
    lines = ['cd ' + shlex.quote(folder + '/work')]
    # A tmux server that is older than this run does not pass these on.
    lines += [f'export {name}={shlex.quote(os.environ[name])}' for name in ('CLAUDE_CODE_REMOTE', 'QA_CLOUD_WORLD', 'PATH') if name in os.environ]
    if not run['shared']:
        lines.append('export TMT_HOME=' + shlex.quote(folder + '/tmt'))
    lines += ['set -e'] + [f'{{ {line}; }} >>../prepare.txt 2>&1' for line in run['prepare']] + ['set +e', 'touch ../prepared']
    lines += [f'{again} snapshot ../before.json 2>>../prepare.txt', f'claude -p "$(cat ../need.txt)" --model {shlex.quote(options.model)} --output-format stream-json --verbose '
              '--allowedTools Bash Read Write Edit Glob Grep Skill </dev/null >../claude.jsonl 2>../claude.err; echo $? >../exit',
              f'{again} snapshot ../after.json 2>>../claude.err', 'find . -type f -size -200k | head -40 >../files.txt', 'tmt colab stop >/dev/null 2>&1']
    with open(folder + '/run.sh', 'w') as file:
        file.write('\n'.join(lines) + '\ntouch ../done\n')
    tmux, session = ['tmux', *(['-S', options.socket] if options.socket else [])], 'qa-' + run['key']
    began = time.time()
    code, _, said = ask(*tmux, 'new-session', '-d', '-s', session, '-x', '180', '-y', '50', 'sh ' + shlex.quote(folder + '/run.sh'))
    ended = lambda: os.path.exists(folder + '/done') or ask(*tmux, 'has-session', '-t', '=' + session)[0]
    while code == 0 and time.time() - began < options.limit and not ended():
        time.sleep(2)
    late = not os.path.exists(folder + '/done')
    ask(*tmux, 'kill-session', '-t', '=' + session)
    result = {'key': run['key'], 'seconds': round(time.time() - began), 'late': late, 'prepared': os.path.exists(folder + '/prepared'), 'start': said[:200]}
    for name in ('before', 'after'):
        try:
            with open(f'{folder}/{name}.json') as file:
                result[name] = json.load(file)
        except (OSError, ValueError):
            result[name] = None
    for name, most in (('prepare.txt', 600), ('claude.err', 400), ('files.txt', 1500), ('exit', 9)):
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
    packed = base64.b64encode(gzip.compress(json.dumps({'format': 1, 'machine': machine, 'runs': found}).encode(), mtime=0)).decode()
    parts = [packed[at:at + PART] for at in range(0, len(packed), PART)]
    print(f'QA-CLOUD {number}/{len(parts)} {hashlib.sha256(packed.encode()).hexdigest()}\n{parts[number - 1]}')


def main():
    if not fresh():
        sys.exit('This runs only on a fresh cloud machine. Nothing was changed.')
    options = argparse.ArgumentParser()
    commands = options.add_subparsers(dest='command', required=True)
    commands.add_parser('snapshot').add_argument('path')
    commands.add_parser('collect').add_argument('number', type=int)
    runs = commands.add_parser('run')
    runs.add_argument('--jobs', type=int, default=3)
    runs.add_argument('--limit', type=int, default=900, help='seconds for one need')
    runs.add_argument('--model', default='sonnet')
    runs.add_argument('--socket', help='for a test in a private world')
    args = options.parse_args()
    if args.command == 'snapshot':
        return snapshot(args.path)
    if args.command == 'collect':
        return collect(args.number)
    needs = [run for run in json.loads(pkgutil.get_data(__name__, 'needs.json')) if not os.path.exists(f'{OUT}/{run["key"]}')]
    for run in [run for run in needs if run['shared']]:
        one(run, args)
    with concurrent.futures.ThreadPoolExecutor(args.jobs) as pool:
        list(pool.map(lambda run: one(run, args), [run for run in needs if not run['shared']]))
    print('All needs have ended.')


if __name__ == '__main__':
    main()
