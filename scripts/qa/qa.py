#!/usr/bin/env python3
"""Critical QA cases: find them, run them against a build, and see what was not tested.

  qa.py list [filters] [--json]           every case and variant with its last result
  qa.py show QA-102                       one case: steps, pass criteria, proof
  qa.py run --bin DIR [ID ...] [filters]  run against the tmt, tmt-ops and tmt-digest in DIR
  qa.py check                             every case file is complete and valid

The guide beside this file explains the fields. Results are JSON lines on this computer, never in
the repository: $TMT_QA_RESULTS, or ~/.local/state/tmt-qa/results.jsonl."""
import argparse, concurrent.futures, glob, hashlib, json, os, platform, re, signal, subprocess, sys, time

HERE = os.path.dirname(os.path.realpath(__file__))
CASES = HERE + '/cases'
PAGE_CASES = os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', '..', 'extensions', 'tmt-colab', 'qa', 'cases.md')
RESULTS = os.environ.get('TMT_QA_RESULTS') or os.path.expanduser('~/.local/state/tmt-qa/results.jsonl')
AREAS = ('restore', 'host', 'board', 'commands', 'messages', 'jobs', 'install', 'remote', 'page')
SEVERITIES = ('high', 'medium', 'low')
VERDICT = {0: 'pass', 1: 'fail'}
LINES = ('start', 'steps', 'expect')


def load():
    cases = []
    for path in sorted(glob.glob(CASES + '/*.json')):
        with open(path) as file:
            cases.append(dict(json.load(file), file=os.path.relpath(path, CASES)))
    return cases


def faults(case):
    """What is wrong with one case file."""
    known = {'id', 'title', 'area', 'severity', 'origin', 'start', 'steps', 'expect', 'symptom', 'control', 'proof', 'needs',
             'limit_seconds', 'run', 'variants', 'automated_by', 'file'}
    wrong = [f'unknown field {name}' for name in sorted(set(case) - known)]
    wrong += [f'{name} is missing' for name in ('id', 'title', 'area', 'severity', 'origin', *LINES, 'symptom') if not case.get(name)]
    if wrong:
        return wrong
    if not re.fullmatch(r'QA-\d{3}', case['id']):
        wrong.append(f'id {case["id"]} is not QA- and three digits')
    if not re.fullmatch(re.escape(case['id']) + r'-[a-z0-9-]+\.json', case['file']):
        wrong.append(f'the file name does not start with {case["id"]}-')
    if case['area'] not in AREAS:
        wrong.append(f'area is not one of {", ".join(AREAS)}')
    if case['severity'] not in SEVERITIES:
        wrong.append(f'severity is not one of {", ".join(SEVERITIES)}')
    if not all(isinstance(number, int) for number in case['origin']):
        wrong.append('origin is not a list of issue numbers')
    wrong += [f'{name} is not a list of lines' for name in LINES
              if not isinstance(case[name], list) or not all(isinstance(line, str) and line for line in case[name])]
    if not case.get('run'):
        if case.get('variants') or case.get('proof'):
            wrong.append('variants and proof need a script in run')
        if not case.get('automated_by'):
            wrong.append('without a script, automated_by says which test covers it or why none does')
        return wrong
    script = f'{CASES}/{case["run"]}'
    if os.path.basename(case['run']) != case['run'] or not os.path.isfile(script):
        return wrong + [f'the script {case["run"]} is not beside the case']
    with open(script) as file:
        source = file.read()
    wrong += [f'{name} is missing' for name in ('control', 'proof', 'needs', 'limit_seconds', 'variants') if not case.get(name)]
    if wrong:
        return wrong
    if not isinstance(case['limit_seconds'], int) or not 0 < case['limit_seconds'] <= 3600:
        wrong.append('limit_seconds is not between 1 and 3600')
    if not {'fails_on', 'passes_on'} <= set(case['proof']):
        wrong.append('proof needs fails_on and passes_on')
    names = [variant.get('name') for variant in case['variants']]
    if len(set(names)) != len(names):
        wrong.append('two variants have one name')
    for variant in case['variants']:
        if set(variant) - {'name', 'runs', 'what', 'open'} or not variant.get('what') or not isinstance(variant.get('runs'), int) or variant['runs'] < 1:
            wrong.append(f'variant {variant.get("name")} needs name, runs and what')
        elif 'open' in variant and (not variant['open'] or not isinstance(variant['open'], list) or not all(isinstance(number, int) for number in variant['open'])):
            wrong.append(f'open of variant {variant["name"]} is not a list of issue numbers')
        elif f"'{variant['name']}'" not in source and not all(f"'{part}'" in source for part in variant['name'].split('-', 1)):
            wrong.append(f'the script does not know the variant {variant["name"]}')
    return wrong


def check(_):
    bad, seen = 0, {}
    for case in load():
        wrong = faults(case)
        if case.get('id') in seen:
            wrong.append(f'the id is already used by {seen[case["id"]]}')
        seen[case.get('id')] = case['file']
        for fault in wrong:
            print(f'{case["file"]}: {fault}')
        bad += bool(wrong)
    cases = len(seen)
    for path in glob.glob(HERE + '/cloud/cases/*.json'):  # They run only on a fresh cloud machine; see cloud/README.md.
        number = os.path.basename(path)[:6]
        if number in seen:
            print(f'cloud/cases: {number} is already used by {seen[number]}')
            bad += 1
    with open(PAGE_CASES) as page:  # The Pages case list keeps its own file until it moves here; no number may be in both.
        for number in sorted(set(re.findall(r'^### (QA-\d+)', page.read(), re.M)) & set(seen)):
            print(f'cases.md: {number} is already used by {seen[number]}')
            bad += 1
    print(f'{cases} cases, {bad} with faults')
    return 1 if bad or not seen else 0


def history():
    """The last batch of every variant: [case, variant] -> its rows."""
    last = {}
    if os.path.exists(RESULTS):
        with open(RESULTS) as file:
            for line in file:
                if line.endswith('\n') and line.strip():
                    row = json.loads(line)
                    key = row['case'], row['variant']
                    if key not in last or last[key][0]['batch'] != row['batch']:
                        last[key] = []
                    last[key].append(row)
    return last


def overview(case, last):
    """One line per variant. Only all required runs without a failure are a pass."""
    lines = []
    for variant in case.get('variants') or [{'name': None, 'runs': 0}]:
        rows = last.get((case['id'], variant['name']), [])
        counts = {kind: sum(row['result'] == kind for row in rows) for kind in ('pass', 'fail', 'not tested')}
        result = ('fail' if counts['fail'] else 'not tested' if counts['not tested'] or not rows
                  else 'pass' if counts['pass'] >= variant['runs'] else 'too few runs')
        newest = rows[-1] if rows else {}
        lines.append({'variant': variant['name'], 'what': variant.get('what'), 'required_runs': variant['runs'], 'open': variant.get('open', []), 'result': result, 'runs': len(rows),
                      'passed': counts['pass'], 'failed': counts['fail'], 'version': newest.get('version'), 'commit': newest.get('commit'),
                      'at': newest.get('at'), 'evidence': newest.get('evidence')})
    return lines


def selected(args):
    """Cases with the variants that match every filter given."""
    last, chosen = history(), []
    ids = {name.upper() for name in getattr(args, 'ids', [])}
    cases = load()
    unknown = ids - {case['id'] for case in cases}
    if unknown:
        sys.exit(f'no such case: {", ".join(sorted(unknown))}')
    for case in cases:
        text = json.dumps(case, ensure_ascii=False).lower()
        if (ids and case['id'] not in ids or args.area and case['area'] != args.area or args.severity and case['severity'] != args.severity
                or args.origin and args.origin not in case['origin'] or not all(word.lower() in text for word in args.text or [])):
            continue
        rows = overview(case, last)
        if args.variant:
            rows = [row for row in rows if row['variant'] == args.variant]
        if args.result:
            rows = [row for row in rows if row['result'] == args.result]
        if args.stale is not None:
            rows = [row for row in rows if not row['at'] or time.time() - time.mktime(time.strptime(row['at'], '%Y-%m-%dT%H:%M:%S')) > args.stale * 86400]
        if args.not_on:
            rows = [row for row in rows if row['result'] == 'not tested' or args.not_on != row['version'] and (' ' in (row['commit'] or '') or not (row['commit'] or '').startswith(args.not_on))]
        if rows:
            chosen.append((case, rows))
    return chosen


def issues(numbers):
    return ', '.join(f'#{number}' for number in sorted(set(numbers)))


def short(commit):
    """The first letters of the commit, and each part that comes from another one."""
    first, *others = (commit or '').split(' ')
    return ' '.join([first[:10], *others])


def show_list(args):
    chosen = selected(args)
    if args.json:
        print(json.dumps([{**{key: case[key] for key in ('id', 'title', 'area', 'severity', 'origin')}, 'script': case.get('run'),
                           'variants': rows} for case, rows in chosen], indent=1, ensure_ascii=False))
        return 0
    for case, rows in chosen:
        print(f'{case["id"]}  {case["severity"]:6}  {case["area"]:8}  {case["title"]}')
        for row in rows:
            state = row['result'] if row['variant'] else 'not tested (no script)'
            seen = f'{row["passed"]} of {row["runs"]} runs, {row["required_runs"]} needed  {row["at"]}  {row["version"]} {short(row["commit"])}' if row['runs'] else ''
            known = f'  open: {issues(row["open"])}' if row['open'] else ''
            print(f'        {row["variant"] or "-":18} {state:12} {seen}{known}'.rstrip())
    rows = [row for _, rows in chosen for row in rows]
    print(f'\n{len(chosen)} cases, {len(rows)} variants: ' + ', '.join(
        f'{sum(row["result"] == kind for row in rows)} {kind}' for kind in ('pass', 'fail', 'too few runs', 'not tested')))
    return 0


def show_one(args):
    for case in load():
        if case['id'] == args.id.upper():
            print(json.dumps(case, indent=2, ensure_ascii=False))
            return 0
    sys.exit(f'no such case: {args.id}')


def refuse(reason):
    print(reason, file=sys.stderr)
    sys.exit(2)


def tested(folder):
    """Version and commits come from the binaries, not from this worktree."""
    digest, commits = hashlib.sha256(), {}
    for name in ('tmt', 'tmt-ops', 'tmt-digest'):
        binary = os.path.join(folder, name)
        if not os.path.isfile(binary):
            refuse(f'{folder} has no {name}')
        with open(binary, 'rb') as file:
            digest.update(file.read())
        try:
            stamp = subprocess.run(['go', 'version', '-m', binary], capture_output=True, text=True).stdout
        except FileNotFoundError:
            refuse('go is needed to read which commit a build comes from')
        if name == 'tmt' and 'nativecompat' not in stamp:
            refuse(f'{binary} is built without `-tags nativecompat`: it does not use a private store, so nothing can be tested')
        commit = re.search(r'vcs\.revision=(\w+)', stamp)
        commits[name] = commit[1] if commit else 'unknown'
    version = subprocess.run([os.path.join(folder, 'tmt'), '--version'], capture_output=True, text=True, env={'HOME': '/nonexistent', 'PATH': '/usr/bin:/bin'}).stdout.split()
    mixed = ''.join(f' {name}:{commit[:10]}' for name, commit in commits.items() if commit != commits['tmt'])
    return {'version': version[-1] if version else None, 'commit': commits['tmt'] + mixed, 'binary': digest.hexdigest()[:16]}


RUNNING, STOPPED = set(), []


def stop(*_):
    """A stopped run starts nothing more, and each running script removes its world."""
    if not STOPPED:
        STOPPED.append(True)
        for process in list(RUNNING):
            process.send_signal(signal.SIGTERM)


def one(case, variant, number, args, build, batch):
    if STOPPED:
        return None
    folder = os.path.join(os.path.dirname(RESULTS), 'evidence', batch)
    os.makedirs(folder, exist_ok=True)
    evidence = f'{folder}/{case["id"]}-{variant}-{number}.log'
    command = [sys.executable, f'{CASES}/{case["run"]}', variant, '--bin', args.bin, *(['--old', args.old] if args.old else [])]
    began, late = time.time(), False
    with open(evidence, 'w') as log:
        process = subprocess.Popen(command, stdout=log, stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL, start_new_session=True)
        RUNNING.add(process)
        if STOPPED:  # The stop came while this one started.
            process.send_signal(signal.SIGTERM)
        try:
            code = process.wait(case['limit_seconds'])
        except subprocess.TimeoutExpired:
            late = True
            process.send_signal(signal.SIGTERM)  # The script removes its world.
            try:
                process.wait(20)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()
            code = 2
            log.write(f'\nNOT TESTED no end within {case["limit_seconds"]} s\n')
        RUNNING.discard(process)
    if STOPPED:
        return None  # Nobody can say what a stopped run would have shown.
    row = {'case': case['id'], 'variant': variant, 'run': number, 'batch': batch, 'at': time.strftime('%Y-%m-%dT%H:%M:%S', time.localtime(began)),
           'seconds': round(time.time() - began, 1), 'result': VERDICT.get(code, 'not tested'), **build,
           'platform': f'{platform.system().lower()}-{platform.machine()}', 'evidence': evidence}
    with open(evidence) as log:
        reasons = [line.strip() for line in log if line.startswith(('FAIL ', 'NOT TESTED '))]
    if row['result'] != 'pass':
        row['reasons'] = reasons[:8]
    known = next((v['open'] for v in case['variants'] if v['name'] == variant and 'open' in v), [])
    if known:
        row['open'] = known
    with open(RESULTS, 'a') as file:  # One short line in one write: parallel runs do not mix.
        file.write(json.dumps(row, ensure_ascii=False) + '\n')
    state = f' (known: {issues(known)})' if known and row['result'] == 'fail' else ''
    print(f'{row["result"]:10} {case["id"]} {variant} #{number} {row["seconds"]}s{state}' + ''.join(f'\n           {line[:200]}' for line in row.get('reasons', [])), flush=True)
    return row


def run(args):
    args.bin = os.path.realpath(args.bin)
    build, batch, jobs = tested(args.bin), time.strftime('%Y%m%d-%H%M%S') + f'-{os.getpid()}', []
    for case, rows in selected(args):
        if not case.get('run'):
            print(f'not tested {case["id"]} has no script: {case["automated_by"]}')
            continue
        wrong = faults(case)
        if wrong:
            sys.exit(f'{case["file"]}: {"; ".join(wrong)}')
        jobs += [(case, row['variant'], number) for row in rows for number in range(1, (args.runs or row['required_runs']) + 1)]
    if not jobs:
        print('nothing to run')
        return 2
    print(f'{len(jobs)} runs of {build["version"]} {build["commit"] or ""}, {args.jobs} at a time; results: {RESULTS}', flush=True)
    os.makedirs(os.path.dirname(RESULTS), exist_ok=True)
    for number in (signal.SIGTERM, signal.SIGINT):
        signal.signal(number, stop)
    with concurrent.futures.ThreadPoolExecutor(args.jobs) as pool:
        rows = [row for row in [future.result() for future in [pool.submit(one, *job, args, build, batch) for job in jobs]] if row]
    counts = {kind: sum(row['result'] == kind for row in rows) for kind in ('pass', 'fail', 'not tested')}
    known = [row for row in rows if row['result'] == 'fail' and row.get('open')]
    print(', '.join(f'{count} {kind}' for kind, count in counts.items()) + (', stopped before the end' if STOPPED else ''))
    if known:
        print(f'{len(known)} of the failures are known: {issues(number for row in known for number in row["open"])}; {counts["fail"] - len(known)} are new')
    for case, variant in sorted({(row['case'], row['variant']) for row in rows if row.get('open')}):
        if all(row['result'] == 'pass' for row in rows if (row['case'], row['variant']) == (case, variant)):
            print(f'{case} {variant} passes now: when its issue is closed, take `open` out of the case')
    return 1 if counts['fail'] > len(known) else 2 if counts['not tested'] or STOPPED else 3 if known else 0


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    commands = parser.add_subparsers(dest='command', required=True)
    filters = argparse.ArgumentParser(add_help=False)
    filters.add_argument('--text', action='append', metavar='WORD', help='in any field; repeat it for several words')
    filters.add_argument('--area', choices=AREAS)
    filters.add_argument('--severity', choices=SEVERITIES)
    filters.add_argument('--origin', type=int, metavar='ISSUE')
    filters.add_argument('--variant')
    filters.add_argument('--result', choices=('pass', 'fail', 'too few runs', 'not tested'))
    filters.add_argument('--stale', type=float, metavar='DAYS', help='not tested in the last DAYS days')
    filters.add_argument('--not-on', metavar='VERSION', help='not tested on this version or commit')
    listed = commands.add_parser('list', parents=[filters], help='cases with their last result; all filters combine')
    listed.add_argument('--json', action='store_true')
    listed.set_defaults(act=show_list)
    shown = commands.add_parser('show', help='one case')
    shown.add_argument('id')
    shown.set_defaults(act=show_one)
    ran = commands.add_parser('run', parents=[filters], help='run cases and append the results')
    ran.add_argument('ids', nargs='*', metavar='ID')
    ran.add_argument('--bin', required=True, metavar='DIR', help='the build under test')
    ran.add_argument('--old', metavar='DIR', help='an older release, for variants that upgrade')
    ran.add_argument('--runs', type=int, help='instead of the number that each variant needs for a pass')
    ran.add_argument('--jobs', type=int, default=3, help='runs at the same time (3)')
    ran.set_defaults(act=run)
    commands.add_parser('check', help='validate the case files').set_defaults(act=check)
    args = parser.parse_args()
    sys.exit(args.act(args))


if __name__ == '__main__':
    main()
