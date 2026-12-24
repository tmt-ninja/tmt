"""QA-169: an upgrade changes the form of the store, and the person goes back to the version before."""
import glob, os, shutil, sqlite3, sys
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Failed, NotTested, main

SAID = 'said before the upgrade'
VERSION = 'SELECT max(version) FROM _migrations'


def before(w):
    """The older release makes a store with two members and a message. Returns the version of the store."""
    if not w.old:
        raise NotTested('needs --old')
    w.install(w.old)
    for name in ('ada', 'bob'):
        w.must('identity', 'create', name)
    w.must('talk', '--detach', 'ada', SAID, '--identity', 'bob')
    return w.query(VERSION)[0][0]


def known(w):
    code, out = w.tmt('identity', 'ls')
    said, inbox = w.tmt('inbox', '--identity', 'ada')
    return code == said == 0 and 'ada' in out and 'bob' in out and SAID in inbox, out + inbox


def copies(w):
    return sorted(glob.glob(w.home + '/tmt/tmt.db.pre-v*'))


def upgraded(w, old):
    w.install(w.binaries)
    good, seen = known(w)
    if w.query(VERSION)[0][0] == old:
        raise NotTested(f'the older release has the same store version {old}; take one from before the last change')
    w.check(good, 'the new version shows the members and the message', seen)
    w.check([os.path.basename(p) for p in copies(w)] == [f'tmt.db.pre-v{old}.bak'], 'one finished copy lies beside the store', copies(w))


def back(w):
    old = before(w)
    upgraded(w, old)
    if not copies(w):
        raise Failed('without a copy there is no way back')
    w.must('identity', 'create', 'late')
    for end in ('', '-wal', '-shm'):
        if os.path.exists(w.home + '/tmt/tmt.db' + end):
            os.remove(w.home + '/tmt/tmt.db' + end)
    shutil.copy2(copies(w)[0], w.home + '/tmt/tmt.db')
    w.install(w.old)
    good, seen = known(w)
    w.check(good and 'late' not in seen, 'the older release works again as it was before the upgrade', seen)
    upgraded(w, old)


def no_copy(w):
    old = before(w)
    os.makedirs(f'{w.home}/tmt/tmt.db.pre-v{old}.bak.partial/in-the-way')
    w.install(w.binaries)
    code, out = w.tmt('identity', 'ls')
    w.check(code != 0 and 'could not save a copy' in out and 'Nothing was changed' in out, 'the command says that the copy failed and nothing was changed', out)
    w.check(w.query(VERSION)[0][0] == old, 'the store still has its old form')
    w.install(w.old)
    good, seen = known(w)
    w.check(good, 'the older release still works', seen)


def refused(w):
    old = before(w)
    upgraded(w, old)
    store = sqlite3.connect(w.home + '/tmt/tmt.db')
    with store:
        store.execute("INSERT INTO _migrations SELECT max(version)+1, 'future', 'now' FROM _migrations")
    store.close()
    code, out = w.tmt('identity', 'ls')
    w.check(code != 0 and 'upgrade' in out and os.path.basename(copies(w)[0]) in out and 'only the user decides' in out,
            'a version that is too old names the upgrade and the copy, and leaves the way back to the user', out)
    w.check('-wal' not in out, 'the message holds no steps of the way back', out)
    code, out = w.tmt('storage', '--help')
    w.check(code == 0 and 'tmt.db-wal' in out and 'Do not delete' in out, 'the help of tmt storage has the steps', out)


main({'back': back, 'no-copy': no_copy, 'refused': refused}, __doc__)
