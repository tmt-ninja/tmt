"""QA-128: a person switches the approval and the limits of check jobs off and on; an agent cannot."""
import json, os, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Failed, Terminal, main, until

JOB = ('orch', 'job')
FOUND = 'the-check-found-it'


def switches(w):
    pane = w.member('worker')
    w.squad('qa', 'worker')  # It also records who the person is.
    path = w.home + '/check.json'
    with open(path, 'w') as file:
        json.dump({'kind': 'check', 'ownerIdentityId': w.identity('worker')['id'], 'title': 'QA check', 'message': 'what it looks for',
                   'schedule': {'kind': 'every', 'zone': 'UTC', 'seconds': 3600, 'anchorMs': 0},
                   'check': {'probe': {'lang': 'sh', 'code': f'echo {FOUND}; exit 10', 'timeoutMs': 5000}}}, file)
    w.must(*JOB, 'add', '--file', path, '--yes', '--identity', 'worker')
    person = Terminal(w)

    def says(line, answer=None):
        person.shell(f'clear; tmt orch job {line}; echo "ended: $?"')
        if answer:
            person.wait('press Enter:')
            person.send(answer + '\r')
        person.wait(('ended: 0', 'ended: 1', 'ended: 5'))
        return person.text()

    def waits():
        code, out = w.tmt(*JOB, 'send', 'j1', '--yes')
        return code != 0 and FOUND not in out and 'tmt orch job approve j1' in out, out

    held, out = waits()
    w.check(held, 'a check without an approval does not run, and the answer names the command that approves it', out)
    listed = w.must(*JOB, 'ls')
    w.check('not approved' in listed and 'approve' in listed, 'the list says why it does not run', listed)

    answer = w.home + '/answer'
    w.type(pane, 'sh:for c in "approval off" "budget --daily-runs unlimited" "approve j1"; do tmt orch job $c; echo "exit $?"; done >"$HOME/answer" 2>&1; echo end >>"$HOME/answer"')
    until('the agent to try', lambda: os.path.exists(answer) and open(answer).read().endswith('end\n'))
    tried = open(answer).read()
    w.check(tried.count('Only the user') == 3 and 'exit 0' not in tried, 'an agent can switch nothing off and approve nothing, and is told that only the user can', tried)
    w.check(waits()[0] and '0 of 0' in w.must(*JOB, 'budget'), 'and nothing changed', w.tmt(*JOB, 'budget')[1])

    said = says('approval off', 'off')
    w.check('ended: 0' in said and 'off' in w.must(*JOB, 'approval'), 'a person switches the approval off', said)
    code, out = w.tmt(*JOB, 'send', 'j1', '--yes')
    w.check(code == 0 and FOUND in out, 'then the check runs without a question', out)
    try:
        until('the finding', lambda: w.deliveries(FOUND), 20, Failed)
    except Failed:
        pass
    w.check(w.deliveries(FOUND), 'and its owner gets what it found', w.screen(pane))

    said = says('approval on')
    held, out = waits()
    w.check('ended: 0' in said and held, 'with the approval on again it waits, and the answer names the command', said + out)
    said = says('approve j1', 'j1')
    code, out = w.tmt(*JOB, 'send', 'j1', '--yes')
    w.check(code == 0 and FOUND in out, 'approved once, it runs', said + out)

    said = says('budget --daily-runs unlimited --daily-usd unlimited')
    now = w.must(*JOB, 'budget')
    w.check(now.count('no daily limit') == 2 and 'used today' in now, 'a person lifts both limits, and use is still shown', said + now)
    says('budget --daily-runs 5')
    now = w.must(*JOB, 'budget')
    w.check('of 5' in now, 'a number brings a limit back', now)


if __name__ == '__main__':
    main({'switches': switches}, __doc__)
