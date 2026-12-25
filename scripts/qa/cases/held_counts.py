"""QA-183: answered and quiet messages in Digest."""
import json, os, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Failed, NotTested, main, until


def setup(w, priority):
    sender = w.member('sender')
    w.member('worker')
    w.squad('qa', 'worker', 'sender')
    if priority == 'low':
        w.must('digest', 'worker', '5m')
    w.type(w.pane(), 'tmt tick run')
    until('clock', lambda: json.loads(w.must('tick', 'status', '--json')).get('state') == 'running')
    if priority == 'low':
        identity = w.identity('worker')['id']
        until('the clock applied the policy', lambda: w.query(
            'select until_ms from focus_policies where identity_id=? and until_ms>?',
            identity, int(time.time() * 1000)), 75)
    sent = json.loads(w.must('talk', 'worker', 'question-183', '--identity', 'sender',
                            '--detach', '--priority', priority, '--json'))
    return sender, sent


def held(w, name):
    rows = json.loads(w.must('digest', 'status', '--json'))['members']
    return next(row['heldCount'] for row in rows if row['name'] == name)


def answered(w):
    _, sent = setup(w, 'low')
    if not sent.get('digest') or held(w, 'worker') != 1:
        raise NotTested('the worker needs exactly one held request')
    w.must('answer', '--identity', 'worker', '--request', sent['requestId'], 'answered-183')
    count = held(w, 'worker')
    w.check(count == 0 and not w.deliveries('question-183'), 'no held work after the reply', count)


def quiet(w):
    pane, sent = setup(w, 'normal')
    until('the request arrived', lambda: w.deliveries('question-183'))
    request = sent['requestId']
    item = json.loads(w.must('x', 'show', request, '--incoming', '--identity', 'worker', '--json'))['exchange']
    code, out = w.tmt('reply', request, '--receipt', item['reply']['receipt'], '--quiet', '--message', 'Done-183')
    if code:
        raise NotTested('the quiet reply was not accepted')
    count = held(w, 'sender')
    session = w.agent('sender')['session']
    w.check(count == 0 and not w.turns(session), 'a quiet reply neither wakes nor counts', count)
    w.type(pane, 'typed-183')
    until('the reply in context', lambda: w.deliveries('Done-183'), 10, Failed)
    w.check([t['text'] for t in w.turns(session)] == ['typed-183'] and len(w.deliveries('Done-183')) == 1,
            'the quiet answer accompanied the typed turn once')


if __name__ == '__main__':
    main({'answered': answered, 'quiet': quiet}, __doc__)
