"""QA-301: the state of a person's own message says what became of it."""
import json, os, sys, time
from concurrent.futures import ThreadPoolExecutor
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Failed, NotTested, main, until

PERSON = 'qa-person'
SIGN = 60  # Seconds that an idle agent has to show that it took a text.


def write(w, text):
    """The person types to the agent, as the board's chat does; returns the request."""
    return json.loads(w.must('talk', 'worker', text, '--identity', PERSON, '--passthrough', '--json'))['requestId']


def state(w, request):
    shown = json.loads(w.must('x', 'show', request, '--identity', PERSON, '--json'))['exchange']
    return shown['messageState']['state'], shown['messageState']['reason']['code'], shown['messageState']['reason']['text']


def ended(w, count):
    return lambda: sum(row['event'] == 'Stop' for row in w.rows('hooks')) >= count


def start(w):
    w.member('worker')
    w.squad('team', 'worker')
    w.must('identity', 'create', 'colleague')
    first = write(w, 'before-301 東京')
    until('the control message to be answered', lambda: state(w, first)[0] == 'answered')


def one_prompt(w):
    start(w)
    for turn in range(2, 8):  # Whether one Enter takes both is a matter of milliseconds.
        text = f'mine-{turn} 訊息'
        with ThreadPoolExecutor(1) as pool:
            other = pool.submit(w.tmt, 'talk', 'worker', f'from-a-colleague-{turn}', '--identity', 'colleague', '--detach', '--no-reply', '--urgent')
            time.sleep(.15)
            mine = write(w, text)
            other.result()
        until('the turn', lambda: any(text in row['text'] for row in w.turns()), 15, Failed)
        time.sleep(2)  # Both turns end here when they are two.
        glued = [row['text'] for row in w.turns() if text in row['text'] and 'from-a-colleague' in row['text']]
        if glued:
            break
    else:
        raise NotTested('the two messages were never submitted together')
    seen = state(w, mine)
    w.check(seen[0] == 'answered', 'the message in a shared prompt is answered', (seen, glued))


def report(w):
    start(w)
    mine = write(w, 'mine-301 [[report]]')
    until('the turn', ended(w, 2), 15, Failed)
    time.sleep(1)
    seen = state(w, mine)
    w.check(seen[0] == 'answered', "the agent's report to itself leaves the message with its answer", seen)


def lost(w):
    start(w)
    mine = write(w, 'mine-301 [[lost]]')
    w.check(state(w, mine)[0] == 'delivered', 'at first the message is delivered', state(w, mine))
    write(w, '/busy 4')
    until('another turn', lambda: any('/busy' in turn['text'] for turn in w.turns()), 15)
    time.sleep(1)  # Its prompt hook has ended; the turn has not.
    seen = state(w, mine)
    w.check(seen[0] == 'delivered', 'another turn is not work on this message', seen)
    until('the other turn to end', ended(w, 2), 15)
    time.sleep(SIGN + 3)
    seen = state(w, mine)
    w.check(seen[0] == 'unconfirmed' and 'terminal' in seen[2] and 'again' in seen[2], 'the state admits it and names the next step', seen)
    w.check(len(w.turns()) == 2, 'nothing was sent again', w.turns())


def command(w):
    start(w)
    mine = write(w, '/compact [[lost]]')
    time.sleep(SIGN + 3)
    seen = state(w, mine)
    w.check(seen[0] == 'delivered' and 'command' in seen[2], 'the state says that it was a command', seen)


if __name__ == '__main__':
    main({'one-prompt': one_prompt, 'report': report, 'lost': lost, 'command': command}, __doc__)
