"""QA-182: the failed start of a job remains visible after the clock exits."""
import json, os, sqlite3, sys, time
from contextlib import closing
from pathlib import Path
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Board, Failed, NotTested, main


def jobs(w):
    return json.loads(w.must('orch', 'job', 'ls', '--json'))['jobs']


def reject(w):
    w.member('worker')
    w.squad('qa', 'worker')
    w.must('ops', 'squad', 'cron', 'add', 'qa', 'worker', '--every', '1h', '--priority', 'low',
           'job-182', '--identity', 'worker')
    job, = jobs(w)
    # Change only the schedule in the disposable fixture, before starting any clock.
    # The finite clock looks back one minute. The edit must predate the due slot.
    slot = int(time.time() * 1000) - 8000
    with closing(sqlite3.connect(w.home + '/tmt/tmt.db')) as db, db:
        db.execute("UPDATE orchestration_jobs SET schedule=json_set(schedule, '$.anchorMs', ?) WHERE id=?",
                   (slot - 3600000, job['jobId']))
        if any(row[1] == 'changed_ms' for row in db.execute("PRAGMA table_info(orchestration_jobs)")):
            db.execute("UPDATE orchestration_jobs SET changed_ms=? WHERE id=?", (slot - 3600000, job['jobId']))
    settings = Path(w.home, 'tmt', 'digest.toml')
    with settings.open('x') as config:
        config.write('enabled = invalid-value\n')
    try:
        code, out = w.tmt('tick', '--json', timeout=80)
    finally:
        settings.unlink()
    report = json.loads(out).get('jobs', {})
    errors = report.get('failures', [])
    if (len(errors) != 1 or report.get('accepted') != 0 or report.get('complete') is not False
            or errors[0].get('jobId') != job['jobId'] or errors[0].get('slotMs') != slot
            or errors[0].get('code') != 'CONFIG_ERROR'):
        raise NotTested(f'expected one rejected start, exit {code}: {out[:850]}')
    return errors[0]


def listing(w):
    refused = reject(w)
    job, = jobs(w)
    failure = job.get('lastFailure') or {}
    w.check(refused.get('recorded') and job['jobId'] == refused['jobId'] and failure.get('current')
            and failure.get('slotMs') == refused['slotMs'] and failure.get('code') == refused['code']
            and failure.get('message'), 'the same rejected start has a durable explanation', job)
    w.check(job['lastRun'] is None and not job['recentRuns'] and not w.deliveries('job-182'),
            'the failure did not become an accepted run')


def board(w):
    reject(w)
    view = Board(w, 'worker', cols=120)
    view.send('2')
    view.wait('Jobs')
    view.send('J')
    view.wait('job-182')
    view.wait('CONFIG_ERROR', 10, Failed)
    screen = view.text()
    w.check('✕ failed' in screen and 'Next' in screen and 'Digest' in screen,
            'the board shows the failed attempt, the reason and next run', screen)


if __name__ == '__main__':
    main({'list': listing, 'board': board}, __doc__)
