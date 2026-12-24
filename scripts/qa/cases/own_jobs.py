"""QA-127: a member manages its own scheduled jobs, and nobody else's."""
import os, shlex, sys
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import main, until

CRON = ('ops', 'squad', 'cron')


def own(itself):
    return lambda w: jobs_of_two(w, itself)


def jobs_of_two(w, itself):
    pane = {name: w.member(name) for name in ('worker', 'other')}
    w.squad('qa', 'worker', 'other')

    def cron(*argv, by='worker'):
        if not itself:
            return w.tmt(*CRON, *argv, '--identity', by)
        said, code = w.home + '/said', w.home + '/code'  # The agent runs it, and TMT finds out who it is.
        for old in (said, code):
            if os.path.exists(old):
                os.unlink(old)
        w.type(pane[by], f'sh:tmt {shlex.join([*CRON, *argv])} >"$HOME/said" 2>&1; echo $? >"$HOME/code"')
        until('the command of the agent', lambda: os.path.exists(code) and open(code).read().strip())
        return int(open(code).read()), open(said).read()

    def jobs():
        return w.must(*CRON, 'ls')

    def job(number):
        code, out = w.tmt(*CRON, 'show', 'qa', number)
        return out if code == 0 else ''

    code, out = cron('add', 'qa', 'worker', '--every', '1h', 'my job')
    if not w.check(code == 0 and 'my job' in job('c1'), 'a member adds a job for itself, without the lead or the user', out):
        return
    code, out = cron('edit', 'qa', 'c1', '--message', 'my new job')
    w.check(code == 0 and 'my new job' in job('c1'), 'it changes that job', out)
    running = jobs()
    code, out = cron('pause', 'qa', 'c1')
    w.check(code == 0 and jobs() != running, 'it pauses it', out + jobs())
    code, out = cron('resume', 'qa', 'c1')
    w.check(code == 0 and jobs().split('every')[1].split()[1] == running.split('every')[1].split()[1], 'it resumes it', out + jobs())

    code, out = cron('add', 'qa', 'other', '--every', '1h', 'their job', by='other')
    w.check(code == 0, 'the other member adds one too', out)
    before = job('c2')
    for what, argv in (('add one for', ('add', 'qa', 'other', '--every', '1h', 'not mine')), ('change that of', ('edit', 'qa', 'c2', '--message', 'x')),
                       ('pause that of', ('pause', 'qa', 'c2')), ('remove that of', ('rm', 'qa', 'c2')), ('give its own to', ('reassign', 'qa', 'c1', 'other'))):
        code, out = cron(*argv)
        w.check(code != 0 and 'lead' in out and 'user' in out, f'the first member cannot {what} the other, and the message says who can', f'exit {code}: {out}')
    w.check(job('c2') == before and 'not mine' not in jobs() and job('c1').count('other') == 0, 'and nothing changed', jobs())
    code, out = cron('rm', 'qa', 'c1')
    w.check(code == 0 and not job('c1'), 'it removes its own job', out + jobs())


if __name__ == '__main__':
    main({'by-name': own(False), 'by-the-agent': own(True)}, __doc__)
