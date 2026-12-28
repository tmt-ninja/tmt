"""QA-198: an installed Colab becomes `page` by an ordinary upgrade, and what a person has goes on.

It runs the public installer and the real upgrade, so it runs only on a hosted CI runner that is thrown away
afterwards. Everywhere else it changes nothing and reports "not tested". It needs the release tags of the
repository, node, and a NODE_PATH with Playwright and its Chromium. "colab" is the old name on purpose here."""
import json, os, re, signal, subprocess, sys, time, uuid
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from exact_version import RELEASES, plain, tags, unpin
from first_start import hosted
from world import PRODUCTS, Failed, NotTested, main, until

HERE = os.path.dirname(os.path.realpath(__file__))
SHARED = ('ops', 'remote', 'digest')
WORDS, DRAFT = 'words that stay 字', 'half a sentence 半句'
DEVICES = {'laptop': False, 'phone': True}


def answer(w, *argv, **options):
    """The JSON that a command prints, or None."""
    code, said = w.tmt(*argv, '--json', **options)
    start = min((at for at in (said.find('{'), said.find('[')) if at >= 0), default=-1)
    try:
        return json.JSONDecoder().raw_decode(said[start:])[0] if code == 0 and start >= 0 else None
    except ValueError:
        return None


def releases(w):
    """The last public core before the new name with its extensions, and the newest core that has the new name, or None."""
    old = new = None
    for tag in tags('--list', 'v*-alpha.*')[:60]:
        own = {name: tags('--merged', tag, '--list', f'tmt-{name}-v*') for name in (*SHARED, 'colab', 'page')}
        if new and own['page'] or w.run('curl', '-fsSLI', '-o', '/dev/null', f'{RELEASES}/{tag}/install.sh')[0]:
            continue
        if own['page']:
            new = tag[1:]
        elif all(own[name] for name in (*SHARED, 'colab')):
            old = tag[1:], {name: own[name][0].split('-v', 1)[1] for name in (*SHARED, 'colab')}
            break
    if not old:
        raise NotTested('no public release with the old name and all its extensions was found')
    return old, new


def extensions(w):
    listed = answer(w, 'extension', 'ls') or {'extensions': []}
    return {one['name']: one for one in listed['extensions'] if one['installed']}


def skills(w):
    """The skill folders that agents read, by name. The releases themselves are not among them."""
    found = {}
    for folder, names, _ in os.walk(w.home):
        names[:] = [name for name in names if name not in ('lib', 'node_modules', 'Library', '.cache')]
        if os.path.basename(folder) == 'skills':
            for name in os.listdir(folder):
                found.setdefault(name, []).append(f'{folder}/{name}')
    return found


def start(w, core, own, pinned=False, pin_all=False):
    """An account with the old release, as its installer and `tmt extension install` make it."""
    for name in PRODUCTS:
        os.unlink(f'{w.bin}/{name}')
    for name in ('TMT_HOME', 'TMT_EXECUTABLE', 'TMT_HINTS'):
        del w.env[name]
    w.env['PATH'] = f'{w.home}/.local/bin:{w.env["PATH"]}'
    os.makedirs(w.home + '/.claude', exist_ok=True)
    code, said = w.run('sh', '-c', f'curl -fsSL {RELEASES}/v{core}/install.sh | sh -s -- --no-setup --no-skill', timeout=180)
    if code:
        raise NotTested(f'the installer of {core}: {said[-600:]}')
    for name, version in own.items():
        w.must('extension', 'install', name, '--to', version, '--yes', *(['--skills'] if name == 'colab' else []), timeout=120)
        if not (pinned and (pin_all or name == 'colab')):
            unpin(w, name)
    now = extensions(w)
    if {name: one['version'] for name, one in now.items()} != own or bool(now['colab']['pinned']) != pinned:
        raise NotTested(f'control: the start is not {core} with {own}: {now}')
    if 'tmt-colab' not in skills(w):
        raise NotTested(f'control: the old release brought no skill: {skills(w)}')


class Browser:
    def __init__(self, w):
        self.w, self.errors = w, open(w.root + '/browser.log', 'w+')
        node = subprocess.run(['sh', '-c', 'command -v node'], capture_output=True, text=True).stdout.strip()
        if not node or not os.environ.get('NODE_PATH'):
            raise NotTested('it needs node, and NODE_PATH with Playwright')
        kept = {name: os.environ[name] for name in ('NODE_PATH', 'PLAYWRIGHT_BROWSERS_PATH') if name in os.environ}
        kept.setdefault('PLAYWRIGHT_BROWSERS_PATH', os.path.expanduser('~/Library/Caches/ms-playwright' if sys.platform == 'darwin' else '~/.cache/ms-playwright'))
        self.process = subprocess.Popen([node, f'{HERE}/page_upgrade_browser.cjs'], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                        stderr=self.errors, text=True, env={**w.env, **kept})

    def __call__(self, do, **what):
        self.process.stdin.write(json.dumps({'do': do, **what}) + '\n')
        self.process.stdin.flush()
        line = self.process.stdout.readline()
        if not line:
            self.errors.seek(0)
            raise NotTested(f'the browser ended: {self.errors.read()[-900:]}')
        return json.loads(line)

    def pair(self, device, phone):
        """What a person does with `tmt remote pair`: open the link, compare the words, confirm."""
        pairing = subprocess.Popen(['tmt', 'remote', 'pair', '--json', '--no-open', '--talk'], stdin=subprocess.PIPE,
                                   stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, env=self.w.env, cwd=self.w.work)

        def event(ready):
            for line in pairing.stdout:
                said = json.loads(line) if line.startswith('{') else {}
                if ready(said):
                    return said
            raise NotTested(f'control: {device} does not pair')
        link = event(lambda said: 'link' in said)['link']
        shown = self('pair', device=device, link=link, phone=phone, profile=f'{self.w.root}/{device}')
        words = ' '.join(event(lambda said: said.get('event') == 'candidate')['words'])
        if shown.get('words') != words:
            pairing.kill()
            raise NotTested(f'control: {device} shows {shown}, the computer {words}')
        pairing.stdin.write('confirm\n')
        pairing.stdin.flush()
        event(lambda said: said.get('reason') == 'paired')
        state = self('paired', device=device)
        pairing.wait(20)
        if state.get('state') != 'paired':
            raise NotTested(f'control: {device} is not paired: {state}')

    def close(self):
        self.process.stdin.close()
        try:
            self.process.wait(20)
        except subprocess.TimeoutExpired:
            self.process.kill()
            self.process.wait()
        self.errors.close()


def content(w, name, page):
    """Everything of the page that a command shows, without the name of the command."""
    return {'blocks': answer(w, name, 'block', 'ls', page, '--all'), 'store': (answer(w, name, 'settings') or {}).get('pageStore', {}).get('state')}


def fill(w):
    """What the person has before the upgrade: a page with text, a changed setting, a service that runs."""
    w.must('colab', 'serve')
    made = until('a page', lambda: answer(w, 'colab', 'page', 'create', '--title', 'Plan 計畫', '--no-open'), 30)
    text = json.dumps([{'op': 'insert', 'id': str(uuid.uuid4()), 'type': 'paragraph', 'text': WORDS}])
    w.must('colab', 'block', 'batch', made['pageId'], '--file', '-', text=text)
    w.must('colab', 'stop')  # The setting takes effect with the next start.
    w.must('colab', 'settings', 'page-store', 'on')
    w.must('colab', 'serve')
    before = until('the page after a start', lambda: (now := content(w, 'colab', made['pageId']))['blocks'] and now, 30)
    if WORDS not in json.dumps(before, ensure_ascii=False) or before['store'] != 'on':
        raise NotTested(f'control: the old release does not hold the page: {before}')
    return made, before


def open_devices(w, browser, made):
    old = f'{answer(w, "remote", "status")["origin"]}/colab/p/{made["workNumber"]}'
    for device, phone in DEVICES.items():
        browser.pair(device, phone)
        seen = browser('open', device=device, address=old, words=WORDS)
        if not seen.get('seen'):
            raise NotTested(f'control: {device} does not see the page: {str(seen)[:900]}')
        kept = browser('draft', device=device, text=f'{DRAFT} {device}')
        if DRAFT not in kept.get('draft', ''):
            raise NotTested(f'control: {device} has no draft: {kept}')
    return old


def public(new):
    """All before this is the control, which also runs while no release has the new name."""
    if not new:
        raise NotTested('no public release has the new name yet; everything before the upgrade works')


def upgrade(w, wanted):
    """`tmt upgrade`, a second time only when the first one says so."""
    code, said = w.tmt('upgrade', '--yes', timeout=300)
    said = plain(said)
    print(f'     exit {code}\n{said}')
    w.check(code == 0, 'the upgrade succeeds', said)
    if 'page' not in extensions(w) and w.check('tmt upgrade' in said, 'an upgrade that needs a second one says so', said):
        code, more = w.tmt('upgrade', '--yes', timeout=300)
        said += plain(more)
        print(f'     second: exit {code}\n{plain(more)}')
        w.check(code == 0, 'the second upgrade succeeds', more)
    core = w.tmt('--version')[1]
    w.check(wanted in core, 'the core is the new one', core)
    return said


def renamed(w):
    now = extensions(w)
    w.check('page' in now and 'colab' not in now, '`page` is installed and `colab` is not', now)
    left = [name for name in os.listdir(f'{w.home}/.local/bin') if 'colab' in name]
    w.check(not left, 'no program has the old name', left)
    w.check(all(name in now for name in SHARED), 'the other extensions are still there', list(now))


def same(w, made, before):
    now = content(w, 'page', made['pageId'])
    w.check(now == before, 'the page and the setting are the same', f'{before}\n{now}')


def devices_go_on(w, browser, made, old):
    for device in DEVICES:
        seen = browser('look', device=device, words=WORDS)
        w.check(seen.get('seen'), f'the page that was open on the {device} still shows its text', str(seen)[:900])
        seen = browser('open', device=device, address=old, words=WORDS)
        w.check(seen.get('seen'), f'its old address opens the page on the {device}, without a new pairing', str(seen)[:900])
        w.check(re.search(rf'/page/{made["workNumber"]}\b', seen.get('address', '')), 'and the address is the new one', seen.get('address'))
        w.check('colab' not in (seen.get('title', '') + seen.get('text', '')).lower(), 'and nothing there has the old name', str(seen)[:1500])
        kept = browser('drafted', device=device, text=f'{DRAFT} {device}')
        w.check(f'{DRAFT} {device}' in kept.get('draft', ''), f'the unsent message on the {device} is still there', kept)


def said_words(w, said=''):
    shown = {'the upgrade, after its first line about the change': '\n'.join(said.splitlines()[-3:])}
    for argv in (('--help',), ('extension', 'ls'), ('page', '--help'), ('page', 'ls'), ('remote', '--help')):
        shown[' '.join(argv)] = w.tmt(*argv)[1]
    wrong = {what: [line for line in text.splitlines() if 'colab' in line.lower()] for what, text in shown.items()}
    wrong = {what: lines for what, lines in wrong.items() if lines}
    w.check(not wrong, 'no command says the old name', wrong)


def prepare(w, pinned=False):
    if not hosted():
        raise NotTested('it runs the real installer and upgrade: only on a hosted CI runner')
    old, new = releases(w)
    print(f'     from {old}\n     to   {new}')
    start(w, *old, pinned=pinned)
    return new


def follows(w):
    """Everything that a person has, over the ordinary upgrade."""
    new, browser = prepare(w), Browser(w)
    try:
        made, before = fill(w)
        old = open_devices(w, browser, made)
        public(new)
        said = upgrade(w, new)
        renamed(w)
        same(w, made, before)
        devices_go_on(w, browser, made, old)
        now = skills(w)
        w.check('tmt-page' in now and 'tmt-colab' not in now, 'agents have the skill under its new name only', now)
        said_words(w, said)
        w.must('page', 'stop')
        w.must('page', 'serve')
        same(w, made, before)
    finally:
        browser.close()


def pinned(w):
    """A pinned `colab` becomes `page` too, or the upgrade names the one command that does it."""
    new = prepare(w, pinned=True)
    made, before = fill(w)
    public(new)
    code, said = w.tmt('upgrade', '--yes', timeout=300)
    said = plain(said)
    print(f'     exit {code}\n{said}')
    if 'page' not in extensions(w):
        w.check(answer(w, 'colab', 'page', 'ls') is not None, 'until then the pinned one goes on working', w.tmt('colab', 'page', 'ls')[1])
        named = [line for line in re.findall(r'\btmt (?:extension|upgrade)[^\n`"]*', said) if re.search(r'page|colab|unpin', line)]
        if not w.check(named, 'the upgrade names the command that brings the new name', said):
            return
        code, more = w.run('sh', '-c', named[0].rstrip(' .') + ('' if '--yes' in named[0] else ' --yes'), timeout=300)
        print(f'     {named[0]}: exit {code}\n{plain(more)}')
    w.check(new in w.tmt('--version')[1], 'the core is the new one', w.tmt('--version')[1])
    renamed(w)
    same(w, made, before)


def own_skill(w):
    """A skill that the person changed is theirs: it stays as it is."""
    new = prepare(w)
    path = skills(w)['tmt-colab'][0]
    file = f'{path}/SKILL.md'
    if os.path.islink(path):  # A person who edits it has a copy of their own.
        real = os.path.realpath(path)
        os.unlink(path)
        subprocess.run(['cp', '-R', real, path], check=True)
    os.chmod(file, 0o644)
    with open(file, 'a') as skill:
        skill.write('\nMy own rule 我的規則\n')
    with open(file) as skill:
        mine = skill.read()
    public(new)
    said = upgrade(w, new)
    renamed(w)
    kept = os.path.exists(file) and open(file).read()
    w.check(kept == mine, 'the changed skill is still there, unchanged', str(kept)[-300:])
    w.check('tmt-colab' in said, 'and the upgrade says that it was left', said)


def interrupted(w):
    """The upgrade is ended after `page` came and before `colab` went. The next one finishes."""
    new = prepare(w)
    made, before = fill(w)
    public(new)
    programs = f'{w.home}/.local/bin'
    running = subprocess.Popen(['tmt', 'upgrade', '--yes'], env=w.env, cwd=w.work, stdin=subprocess.DEVNULL,
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, start_new_session=True)
    end = time.time() + 300
    while running.poll() is None and time.time() < end and not os.path.lexists(f'{programs}/tmt-page'):
        time.sleep(.002)
    if running.poll() is None:
        os.killpg(running.pid, signal.SIGKILL)
        running.wait()
    there = [name for name in ('tmt-colab', 'tmt-page') if os.path.lexists(f'{programs}/{name}')]
    if there != ['tmt-colab', 'tmt-page']:
        raise NotTested(f'control: the upgrade was not ended between the two: {there}')
    name = next((name for name in ('page', 'colab') if content(w, name, made['pageId']) == before), None)
    w.check(name, 'after the interruption one of the two shows the page', {name: w.tmt(name, 'settings')[1] for name in ('page', 'colab')})
    upgrade(w, new)
    renamed(w)
    w.must('page', 'serve')
    same(w, made, before)


INITIAL = {'ops':'0.1.0-alpha.496','remote':'0.1.0-alpha.484','digest':'0.1.0-alpha.169','colab':'0.1.0-alpha.817'}

def require_mix(w, expected):
    now=extensions(w)
    if {k:(r['version'],r['pinned']) for k,r in now.items()} != {k:(v,v) for k,v in expected.items()}:
        raise Failed('Unexpected inventory or pin: '+str(now))

def core1000(w):
    if not hosted():
        raise NotTested('Disposable hosted runner only')
    core = '5.0.0-alpha.1000'
    start(w, '5.0.0-alpha.985', INITIAL, pinned=True, pin_all=True)
    require_mix(w, INITIAL)
    if w.must('--version').strip() != '5.0.0-alpha.985':
        raise NotTested('Wrong starting core')
    made, before = fill(w)
    installer = w.root + '/core-install.sh'
    code, out = w.run('curl', '-fsSL', f'{RELEASES}/v{core}/install.sh', '-o', installer, timeout=90)
    if code:
        raise NotTested(out[-500:])
    code, out = w.run('sh', installer, '--no-setup', '--no-skill', timeout=180)
    if code or w.must('--version').strip() != core:
        raise Failed(out[-500:])
    require_mix(w, INITIAL)
    w.check('tmt-colab' in skills(w), 'Colab skill retained')
    w.check(content(w, 'colab', made['pageId']) == before, 'page and store unchanged under new Core')
    w.must('colab', 'stop')
    w.must('colab', 'serve')
    restored = until('Colab after restart', lambda: (now := content(w, 'colab', made['pageId']))['blocks'] and now, 30, fault=Failed)
    w.check(restored == before, 'page and store unchanged after restart')
    require_mix(w, INITIAL)



def install_herdr(w):
    command = r'''(
set -eu
case "$(uname -s)-$(uname -m)" in
Darwin-arm64) target=aarch64-apple-darwin; sum=c63181c9f774d8168e0a182fc2902505002d763afe3e2cde2052820e1ab3b07d ;;
Linux-x86_64) target=x86_64-unknown-linux-musl; sum=3a41a18540cf9cade6fb174b9f6db03379045c508b64f5875bbd2748512cda8e ;;
*) exit 1 ;;
esac
mkdir -p "$HOME/.local/lib"
dir=$(mktemp -d "$HOME/.local/lib/herdr-85.XXXXXXXX")
cd "$dir"
name=tmt-driver-herdr-$target
curl -fsSL "https://github.com/tmt-ninja/tmt/releases/download/tmt-driver-herdr-v0.1.0-alpha.85/$name.tar.gz" -o driver.tar.gz
printf '%s  driver.tar.gz
' "$sum" | shasum -a 256 -c -
tar -xzf driver.tar.gz "$name/tmt-driver-herdr"
tmt driver install "$dir/$name/tmt-driver-herdr" --yes
tmt driver ls --json
)'''
    code, out = w.run('/bin/sh','-c',command,timeout=120)
    if code: raise Failed(out[-600:])
    def verify():
        rows=answer(w,'driver','ls')['drivers']
        print('Herdr inventory',[(d['name'], d['version'], d['state']) for d in rows],flush=True)
        if not any(d['name']=='herdr' and d['version']=='0.1.0-alpha.85' and d['state']=='ok' for d in rows):
            raise Failed('Herdr approval or version changed')
    verify()
    return verify


def setup9757(w, core, own, pinned=False, pin_all=False):
    """An account with the old release, as its installer and `tmt extension install` make it."""
    for name in PRODUCTS:
        os.unlink(f'{w.bin}/{name}')
    for name in ('TMT_HOME', 'TMT_EXECUTABLE', 'TMT_HINTS'):
        del w.env[name]
    w.env['PATH'] = f'{w.home}/.local/bin:{w.env["PATH"]}'
    os.makedirs(w.home + '/.claude', exist_ok=True)
    code, said = w.run('sh', '-c', f'curl -fsSL {RELEASES}/v{core}/install.sh | sh -s -- --no-setup --no-skill', timeout=180)
    if code:
        raise NotTested(f'the installer of {core}: {said[-600:]}')
    for name, version in own.items():
        w.must('extension', 'install', name, '--to', version, '--yes', *(['--skills'] if name == 'page' else []), timeout=120)
        if not (pinned and (pin_all or name == 'page')):
            unpin(w, name)
    now = extensions(w)
    if {name: one['version'] for name, one in now.items()} != own or bool(now['page']['pinned']) != pinned:
        raise NotTested(f'control: the start is not {core} with {own}: {now}')
    if 'tmt-page' not in skills(w):
        raise NotTested(f'control: the old release brought no skill: {skills(w)}')


def seed9757(w):
    """What the person has before the upgrade: a page with text, a changed setting, a service that runs."""
    w.must('page', 'serve','--background')
    made = until('a page', lambda: answer(w, 'page', 'create', '--title', 'Plan 計畫', '--no-open'), 30)
    text = json.dumps([{'op': 'insert', 'id': str(uuid.uuid4()), 'type': 'paragraph', 'text': WORDS}])
    w.must('page', 'block', 'batch', made['pageId'], '--file', '-', text=text)
    w.must('page', 'stop')  # The setting takes effect with the next start.
    w.must('page', 'settings', 'page-store', 'on')
    w.must('page', 'serve','--background')
    before = until('the page after a start', lambda: (now := content(w, 'page', made['pageId']))['blocks'] and now, 30)
    if WORDS not in json.dumps(before, ensure_ascii=False) or before['store'] != 'on':
        raise NotTested(f'control: the old release does not hold the page: {before}')
    return made, before


def page9757(w):
    import shutil
    if not hosted(): raise NotTested('hosted only')
    core='5.0.0-alpha.1016'
    initial={k:'0.1.0-alpha.'+v for k,v in [('ops','503'),('remote','503'),('digest','186'),('page','835')]}
    setup9757(w,core,initial,True,True)
    require_mix(w,initial)
    verify=install_herdr(w)
    print('Baseline',core,initial,flush=True)
    made,before=seed9757(w)
    probe=answer(w,'page','create','--title','Preview only','--no-open')['pageId']
    heading=answer(w,'page','block','insert',probe,'--type','heading','--text','Billing','--props','{"level":2,"topic":true}')['blockIds'][0]
    answer(w,'page','block','insert',probe,'--type','paragraph','--text','Keep these words.')
    original_blocks=content(w,'page',probe)
    pid=made['pageId']
    w.must('page','stop')
    files=list(__import__('pathlib').Path(w.home).rglob('colab/space.db'))
    if not files: raise Failed('No synthetic store')
    import stat
    def sockets(folder, entries):
        return [n for n in entries if stat.S_ISSOCK(os.lstat(os.path.join(folder,n)).st_mode)]
    for index,live in enumerate(sorted(set(f.parent.resolve() for f in files),key=lambda p:len(p.parts),reverse=True)):
        live.relative_to(__import__('pathlib').Path(w.home).resolve())
        print('Copy .835',live.relative_to(__import__('pathlib').Path(w.home).resolve()),flush=True)
        original=w.root+'/seed835-'+str(index)
        os.rename(live,original)
        shutil.copytree(original,live,symlinks=True,ignore=sockets)
    w.must('page','serve','--background')
    until('copied page',lambda: answer(w,'page','block','ls',pid,'--all'),30,fault=Failed)
    same(w,made,before)
    print('Copied .835 store verified',flush=True)
    browser=Browser(w)
    try:
        old=open_devices(w,browser,made)
        expected=dict(initial,page=os.environ['QA_PAGE_VERSION'])
        w.must('extension','upgrade','page','--to',expected['page'],'--yes',timeout=300)
        require_mix(w,expected)
        print('After upgrade',core,expected,flush=True)
        now = skills(w)
        w.check('tmt-page' in now and 'tmt-colab' not in now and 'tmt-design-system' in now,'managed skills transferred')
        w.check(w.must('page','skill').startswith('---\nname: tmt-page\n'),'embedded skill')
        same(w,made,before)
        for device in DEVICES:
            seen = browser('look', device=device, words=WORDS)
            w.check(seen.get('seen'), f'{device} open page still visible before restart', seen.get('error'))
        w.must('page','stop')
        w.must('page','serve','--background')
        until('Page after replacement',lambda: answer(w,'page','block','ls',pid,'--all'),30,fault=Failed)
        same(w,made,before)
        w.check(content(w,'page',probe)==original_blocks,'marked heading survived upgrade')
        def snapshot():
            return (content(w,'page',probe),answer(w,'page','show',probe))
        start=snapshot()
        preview=answer(w,'page','topic','convert',probe,'--check')
        w.check(preview['checkOnly'] and preview['changed'] and preview['topics']==1,'one pending conversion')
        w.check(snapshot()==start,'topic convert --check left blocks, page and settings unchanged')
        w.check(answer(w,'page','topic','convert',probe,'--check')==preview and snapshot()==start,'same conversion still pending')
        def workpage(name):
            return answer(w,'page','create','--title',name,'--no-open')['pageId']
        done,asks=workpage('Done'),workpage('Question')
        packed=answer(w,'page','block','insert',done,'--type','todo','--text','Pack')['blockIds'][0]
        w.must('page','block','props',done,packed,'--set','checked=true')
        w.must('page','block','insert',asks,'--type','question','--text','Which day?','--props','{"kind":"short","description":"For the review."}')
        def live_work():
            report=answer(w,'page','ls','--work')
            if not report or report.get('serveLate'): return False
            rows={r['pageId']:r.get('summary') or {} for r in report['pages']}
            d=rows.get(done,{})
            return rows.get(asks,{}).get('status')=='needs-you' and d.get('status')=='done' and d.get('doneAtMs') and d['todos'][0].get('doneAtMs')
        until('live ls --work --json',live_work,30,fault=Failed)
        print('Live ls --work --json needs-you, done and both observation times, no fallback',flush=True)
        print('QA9730 copied marked heading preview twice, unchanged',flush=True)
        devices_go_on(w,browser,made,old)
        for device in DEVICES:
            again = browser('reload',device=device,words=WORDS)
            w.check(again.get('seen') and '/page/'+made['workNumber'] in again.get('address',''),f'{device} reloads the same page',again.get('error'))
            kept = browser('drafted', device=device, text=f'{DRAFT} {device}')
            w.check(f'{DRAFT} {device}' in kept.get('draft',''),f'{device} draft after full reload',kept.get('error'))
            w.check(browser('dismiss',device=device).get('ok'),f'{device} closes Chat after draft check')
        post=answer(w,'page','block','insert',pid,'--type','paragraph','--text','After upgrade QA9757')['blockIds'][0]
        w.must('page','stop')
        w.must('page','serve','--background')
        restored=until('restart',lambda: answer(w,'page','block','ls',pid,'--all'),30,fault=Failed)
        w.check(sum(b['id']==post and b['text']['s']=='After upgrade QA9757' for b in restored['blocks'])==1 and WORDS in json.dumps(restored,ensure_ascii=False),'original and new content once after restart')
        require_mix(w,expected)
        verify()
        w.check(w.must('--version').strip()==core,'Core remains pinned')
        shots=os.environ['RUNNER_TEMP']+'/qa9757-shots'
        os.makedirs(shots,exist_ok=True)
        for device in DEVICES:
            for theme in ('light','dark'):
                result=browser('visit',device=device,address=old,theme=theme,words='After upgrade QA9757',shot=f'{shots}/{device}-{theme}.png')
                w.check(result.get('ok') and WORDS in result.get('body',''),f'{device} {theme} sees both edits',result.get('error'))
    finally:
        browser.close()

if __name__ == '__main__':
    main({'page9757': page9757, 'follows': follows, 'pinned': pinned, 'own-skill': own_skill, 'interrupted': interrupted}, __doc__)
