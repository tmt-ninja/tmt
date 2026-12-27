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
    import hashlib, platform, tarfile
    version = '0.1.0-alpha.85'
    tag = 'tmt-driver-herdr-v' + version
    arch = {'arm64':'aarch64','aarch64':'aarch64','x86_64':'x86_64'}[platform.machine()]
    target = arch + ('-apple-darwin' if sys.platform=='darwin' else '-unknown-linux-musl')
    def download(name, limit):
        path = os.path.join(w.root,name)
        code, text = w.run('curl','-fsSL','--max-filesize',str(limit),f'{RELEASES}/{tag}/{name}','-o',path,timeout=90)
        if code: raise NotTested(text[-400:])
        return path
    with open(download('dist-manifest.json',4<<20)) as stream:
        manifest = json.load(stream)
    name = 'tmt-driver-herdr-' + target + '.tar.gz'
    archive = download(name,64<<20)
    with open(archive,'rb') as stream:
        if manifest['announcement_tag'] != tag or hashlib.sha256(stream.read()).hexdigest()!=manifest['artifacts'][name]['checksums']['sha256']:
            raise Failed('Herdr archive does not match public release')
    binary = os.path.join(w.root,'tmt-driver-herdr')
    with tarfile.open(archive,'r:gz') as tar:
        member = tar.getmember(name[:-7]+'/tmt-driver-herdr')
        if not member.isfile() or not 0 < member.size < 128<<20: raise Failed('Unexpected driver archive')
        with open(binary,'xb') as out:
            out.write(tar.extractfile(member).read())
    os.chmod(binary,0o700)
    installed = answer(w,'driver','install',binary,'--yes')
    if not installed or installed['approved']['version']!=version: raise Failed('Driver installation failed')
    def verify():
        listed = answer(w,'driver','ls')['drivers']
        if not any(d['name']=='herdr' and d['version']==version and d['state']=='ok' and d['sha256']==installed['approved']['sha256'] for d in listed):
            raise Failed('Herdr approval or version changed')
        print('Herdr driver',version,'verified',flush=True)
    verify()
    return verify


def page820(w):
    """An owner with only Colab pinned keeps the same page and paired devices across the rename."""
    if not hosted():
        raise NotTested('Disposable hosted runner only')
    core, remote, page = '5.0.0-alpha.1002', '0.1.0-alpha.503', '0.1.0-alpha.820'
    initial = {**INITIAL, 'ops':'0.1.0-alpha.501'}
    def verify_start():
        installed = extensions(w)
        if {k:r['version'] for k,r in installed.items()} != initial or {k:r.get('pinned') for k,r in installed.items() if r.get('pinned')} != {'colab':initial['colab']}:
            raise Failed('Wrong starting versions or pins: '+str(installed))
    start(w, '5.0.0-alpha.999', initial, pinned=True)
    verify_start()
    print('Starting Core .999, only Colab pinned', initial, flush=True)
    if w.must('--version').strip() != '5.0.0-alpha.999':
        raise NotTested('Unexpected starting Core')
    retained = os.path.realpath(w.home + '/.local/bin/tmt-colab')
    made, before = fill(w)
    pid = made['pageId']
    def cli(*args):
        result = answer(w, *args)
        if not result:
            raise Failed('No answer to ' + ' '.join(args[:3]))
        return result
    extra = cli('colab','page','create','--structured','--title','Scope','--no-open')['pageId']
    def add(kind, text):
        return cli('colab','block','insert',extra,'--type',kind,'--text',text)['blockIds'][0]
    add('paragraph','Outside this topic')
    heading = add('heading','Budget 820')
    add('paragraph','Only inside 820')
    add('heading','Next section 820')
    cli('colab','block','topic',extra,heading)
    topic = 'T-' + heading.replace('-','')[:6].upper()
    browser = Browser(w)
    try:
        old = open_devices(w,browser,made)
        installer = w.root + '/core-install.sh'
        code,out = w.run('curl','-fsSL',f'{RELEASES}/v{core}/install.sh','-o',installer,timeout=90)
        if code: raise NotTested(out[-500:])
        code,out = w.run('sh',installer,'--no-setup','--no-skill',timeout=180)
        if code or w.must('--version').strip()!=core: raise Failed(out[-500:])
        verify_start()
        w.must('extension','upgrade','remote','--to',remote,'--yes',timeout=180)
        expected = {**initial,'remote':remote}
        for product, version in [('ops','0.1.0-alpha.503'),('digest','0.1.0-alpha.186')]:
            w.must('extension','upgrade',product,'--to',version,'--yes',timeout=180)
            expected[product] = version
        verify_driver = install_herdr(w)
        require_mix(w,expected)
        print('Core', core, 'before Page replacement',expected,flush=True)
        code,out = w.tmt('extension','upgrade','page','--to',page,'--yes',timeout=300)
        if code: raise Failed(plain(out)[-900:])
        hint = ' '.join(plain(out).split())
        w.check('tmt page stop' in hint and 'tmt page serve --background' in hint,
                'upgrade shows both service restart commands', hint[-700:])
        del expected['colab']
        expected['page'] = page
        require_mix(w,expected)
        print('After replacement', expected,flush=True)
        renamed(w)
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
        devices_go_on(w,browser,made,old)
        for device in DEVICES:
            again = browser('reload',device=device,words=WORDS)
            w.check(again.get('seen') and '/page/'+made['workNumber'] in again.get('address',''),f'{device} reloads the same page',again.get('error'))
            kept = browser('drafted', device=device, text=f'{DRAFT} {device}')
            w.check(f'{DRAFT} {device}' in kept.get('draft',''),f'{device} draft after full reload',kept.get('error'))
        link = w.home + '/.local/bin/tmt-page'
        current = os.path.realpath(link)
        w.must('page','stop')
        driver = w.home + '/.local/bin/tmt'
        if current == retained or not all(os.access(path, os.X_OK) for path in (driver,current,retained)):
            raise Failed('Expected Core and two distinct executable releases')
        def invoke(binary,*args):
            code,out = w.run(binary,*args,'--json',env={'TMT_EXECUTABLE':driver})
            if code: raise Failed(out[-500:])
            return json.JSONDecoder().raw_decode(out[out.index('{'):])[0]
        def rows(binary):
            return invoke(binary,'block','ls',pid)['blocks']
        def insert(binary,text):
            return invoke(binary,'block','insert',pid,'--type','paragraph','--text',text)['blockIds'][0]
        post = insert(current,'After upgrade 820')
        previous = rows(retained)
        w.check(any(b['id']==post and b['text']['s']=='After upgrade 820' for b in previous),'retained .817 reads .820 write')
        back = insert(retained,'Written by retained 817')
        restored = rows(current)
        w.check([b for b in restored if b['id']!=back]==previous and sum(b['id']==back and b['text']['s']=='Written by retained 817' for b in restored)==1,'Page reads retained binary write once, earlier blocks unchanged')
        w.check(os.path.realpath(link)==current,'Page remains active')
        w.must('page','serve','--background')
        until('Page after restart',lambda: answer(w,'page','block','ls',pid,'--all'),30,fault=Failed)
        w.check(rows(current)==restored and content(w,'page',pid)['store']=='on','durable restart')
        require_mix(w,expected)
        verify_driver()
        w.check(w.must('--version').strip()==core,'Core remains .1002 after restart')
        origin = old.split('/colab/')[0]
        shots = os.path.join(os.environ['RUNNER_TEMP'], 'qa820-shots')
        os.makedirs(shots,exist_ok=True)
        for device in DEVICES:
            for theme in ('light','dark'):
                for path in ['/p/'+made['workNumber'],'/colab/pages/'+pid,'/colab/short/'+pid[:8],'/page/'+made['workNumber']]:
                    seen = browser('visit',device=device,address=origin+path,theme=theme,words='Written by retained 817',shot=f'{shots}/{device}-{theme}-page.png' if path.startswith('/page/') else None)
                    w.check(seen.get('ok') and WORDS in seen.get('body','') and 'After upgrade 820' in seen.get('body',''),f'{device} {theme} {path} shows all three edits',seen.get('error'))
                for prefix in ['/page/','/colab/p/','/p/']:
                    seen = browser('visit',device=device,address=origin+prefix+topic,theme=theme,words='Only inside 820',shot=f'{shots}/{device}-{theme}-topic.png' if prefix=='/colab/p/' else None)
                    w.check(seen.get('ok') and seen.get('path')=='/page/'+topic and 'Budget 820' in seen.get('body','') and 'Outside this topic' not in seen['body'] and 'Next section 820' not in seen['body'],f'{device} {theme} {prefix} topic opens alone',seen.get('error'))
        for device in DEVICES:
            result = browser('place',device=device,origin=origin,root=w.root,shot=f'{shots}/{device}-reload.png')
            print('QA-417',device,result,flush=True)
            w.check(result.get('ok'),f'{device} reload position, late pictures, fresh navigation, block, owner route and HTML',result.get('error'))
    finally:
        browser.close()


if __name__ == '__main__':
    main({'page820': page820, 'follows': follows, 'pinned': pinned, 'own-skill': own_skill, 'interrupted': interrupted}, __doc__)
