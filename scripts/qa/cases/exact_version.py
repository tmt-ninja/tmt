"""QA-192: a person who names an exact version gets the set that was released with it, and can leave a newer set.

It runs the public installer and the real upgrade, so it runs only on a hosted CI runner that is thrown away
afterwards. Everywhere else it changes nothing and reports "not tested". It needs the release tags of the repository."""
import json, os, re, subprocess, sys
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from first_start import hosted
from world import PRODUCTS, NotTested, main

EXTENSIONS = ('ops', 'remote', 'colab', 'digest')
RELEASES = 'https://github.com/tmt-ninja/tmt/releases/download'
VERSION = r'\d+\.\d+\.\d+-alpha\.\d+'


def tags(*argv):
    done = subprocess.run(['git', 'tag', '--sort=-version:refname', *argv], capture_output=True, text=True,
                          cwd=os.path.dirname(os.path.realpath(__file__)))
    return done.stdout.split()


def released(core):
    """The extensions that were the newest when this core was released: the set that was tested together."""
    found = {name: tags('--merged', f'v{core}', '--list', f'tmt-{name}-v*') for name in EXTENSIONS}
    return {name: versions[0].split('-v', 1)[1] for name, versions in found.items() if versions}


def sets(w, wanted):
    """The newest published cores whose sets of extensions differ from each other, the newest first."""
    chosen = []
    for tag in tags('--list', 'v*-alpha.*')[:40]:
        core, code = tag[1:], w.run('curl', '-fsSLI', '-o', '/dev/null', f'{RELEASES}/{tag}/install.sh')[0]
        own = released(core)
        if code or len(own) < len(EXTENSIONS) or any(own[name] == other[name] for _, other in chosen for name in EXTENSIONS):
            continue
        chosen.append((core, own))
        if len(chosen) == wanted:
            return chosen
    raise NotTested(f'fewer than {wanted} published sets that differ in every extension: {chosen}')


def installed(w):
    """What each program itself says. An extension that does not start has no version."""
    said = {name: w.run(f'{w.home}/.local/bin/tmt' + ('' if name == 'core' else f'-{name}'), '--version')[1]
            for name in ('core', *EXTENSIONS)}
    return {name: (re.search(VERSION, text) or [None])[0] for name, text in said.items()}


def unpin(w, name):
    """`--to` pins, and a pinned extension stays where it is. A person who followed the channel up to this version has no pin."""
    path = f'{w.home}/.local/lib/tmt-{name}/current/receipt.json'
    with open(path) as file:
        text = file.read()
    fields = json.loads(text)
    if fields.get('pinned_version') is None:
        return
    fields['pinned_version'] = None
    with open(path, 'w') as file:
        file.write(json.dumps(fields, indent=2) + '\n')
    w.must('extension', 'ls')


def plain(said):
    """The answer without the pictures of its progress."""
    lines = re.sub(r'\x1b\[[0-9;?]*[a-zA-Z]', '', said).replace('\r', '\n').splitlines()
    return '\n'.join(line for line in lines if line.strip() and not re.match(r'\s*([⠀-⣿·✓] +(Download|Verify|Activate)|Upgrading )', line))


def start(w, core, own):
    """An account with this core and the extensions that were released with it."""
    for name in PRODUCTS:
        os.unlink(f'{w.bin}/{name}')
    for name in ('TMT_HOME', 'TMT_EXECUTABLE', 'TMT_HINTS'):
        del w.env[name]
    w.env['PATH'] = f'{w.home}/.local/bin:{w.env["PATH"]}'
    code, said = w.run('sh', '-c', f'curl -fsSL {RELEASES}/v{core}/install.sh | sh -s -- --no-setup --no-skill', timeout=180)
    if code:
        raise NotTested(f'the installer of {core}: {said[-600:]}')
    for name in EXTENSIONS:
        w.must('extension', 'install', name, '--to', own[name], '--yes', timeout=120)
        unpin(w, name)
    if installed(w) != {'core': core, **own}:
        raise NotTested(f'control: the start is not {core} with {own}: {installed(w)}')


def works(w):
    for argv in (('ls',), ('ops', 'squad', 'ls'), ('remote', 'status'), ('digest', 'status'), ('colab', 'page', 'ls')):
        code, said = w.tmt(*argv)
        w.check(code == 0 or not re.search(r'newer|incompatible|panic', said), f'`tmt {" ".join(argv)}` works with that set', said)


def exact(w):
    if not hosted():
        raise NotTested('it runs the real installer and upgrade: only on a hosted CI runner')
    newest, target, old = sets(w, 3)
    print(f'     newest {newest}\n     wanted {target}\n     start  {old}')
    start(w, *old)
    code, said = w.tmt('upgrade', '--to', target[0], '--yes', timeout=300)
    now = installed(w)
    print(f'     exit {code}, now {now}\n{plain(said)}')
    w.check(code == 0 and now['core'] == target[0], 'the named core is installed', f'{now}\n{plain(said)}')
    wrong = {name: now[name] for name in EXTENSIONS if now[name] not in (target[1][name], old[1][name])}
    w.check(not wrong, 'every extension stays as it was or is the one that was released with that core', wrong)
    works(w)


def down(w):
    if not hosted():
        raise NotTested('it runs the real installer and upgrade: only on a hosted CI runner')
    newest, older = sets(w, 2)
    start(w, *newest)
    code, said = w.tmt('extension', 'upgrade', 'colab', '--to', older[1]['colab'], '--yes', timeout=120)
    now = installed(w)
    print(f'     exit {code}, now {now}\n{said}')
    if code:
        w.check(now == {'core': newest[0], **newest[1]}, 'a refusal changes nothing', now)
        named = re.search(rf'\b(tmt [^\n`]*{re.escape(older[1]["colab"])}[^\n`]*)', said)
        if not w.check(named, 'a refusal names the command that leads to the older version', said):
            return works(w)
        code, said = w.run('sh', '-c', named[1] + ('' if '--yes' in named[1] else ' --yes'), timeout=300)
        now = installed(w)
        print(f'     {named[1]}: exit {code}, now {now}\n{said}')
    w.check(now['colab'] == older[1]['colab'], 'the older version is installed', f'{now}\n{said}')
    works(w)


if __name__ == '__main__':
    main({'exact': exact, 'down': down}, __doc__)
