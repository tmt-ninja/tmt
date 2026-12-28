"""QA-428: a message to a built-in member whose agent still loads reaches it, once, or the sender hears that it did not (#9747)."""
import os, re, sys, threading, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Failed, NotTested, arrives, main, until

TEXT = 'right after the restore 早安'


def restored(w, kind):
    """The team is restored, and its agent has started but does not read its terminal."""
    w.member('worker', host='pty')
    first = w.agent('worker')
    w.must('talk', 'worker', 'first turn', '--detach', '--no-reply')
    until('its first turn', lambda: w.turns(first['session']))
    time.sleep(32)  # Hooks save the workspace at most once in 30 seconds.
    w.must('talk', 'worker', 'so that it is saved', '--detach', '--no-reply', '--urgent')
    until('its second turn', lambda: len(w.turns(first['session'])) == 2)
    time.sleep(2)
    w.end_everything()
    with open(w.home + '/loading', 'w') as mark:
        mark.write(kind)
    said = w.must('workspace', 'restore', '--host', 'pty', timeout=60)
    if '1 started' not in said:
        raise NotTested(said)
    return until('the agent', lambda: w.agent('worker'))


def ready(w):
    os.remove(w.home + '/loading')


def loads(kind):
    def case(w):
        agent, answer = restored(w, kind), []
        sender = threading.Thread(target=lambda: answer.append(w.tmt('talk', 'worker', TEXT, '--detach', '--no-reply', '--urgent')))
        sender.start()
        sender.join(2)  # The older way has typed it by now; the agent becomes ready well within the 5 seconds.
        ready(w)
        sender.join(20)
        if not answer:
            raise Failed('talk does not end')
        w.check(answer[0][0] == 0, 'the sender hears that it was sent', answer)
        arrives(w, TEXT, answer[0][1])
        time.sleep(1)
        w.check(len(w.deliveries(TEXT)) == 1, 'the agent got the message, once', (answer, w.deliveries(TEXT), w.received(agent['pid'])))
        if 'will follow automatically' in answer[0][1]:
            return  # It was held, so it came with a checklist.
        last = w.turns(agent['session'])[-1:]
        w.check(last and last[0]['text'].startswith(TEXT + '\n\n<tmt-message'), 'as a message of its own, whole from its first letter', last)
    return case


def never(w):
    agent = restored(w, 'keep')
    w.must('identity', 'create', 'sender')
    code, said = w.tmt('talk', 'worker', TEXT, '--detach', '--urgent', '--identity', 'sender')
    w.check(code == 1 and 'still starting' in said and 'Nothing was typed' in said, 'the sender hears that nothing was typed, and why', (code, said))
    step = re.search(r"'tmt (send-now req_[0-9a-f-]+)'", said)
    w.check(step and 'nothing types it later by itself' in said, 'and that it does not come by itself, with the next step', said)
    ready(w)
    said = w.must('talk', 'worker', 'the next one', '--detach', '--no-reply', '--urgent')
    if not arrives(w, 'the next one', said):
        raise Failed(f'the next message does not come: {said}')
    time.sleep(20)  # The time in which nothing may come: the agent has started, reported and ended a turn.
    w.check(not w.deliveries(TEXT), 'it did not come by itself', w.deliveries(TEXT))
    w.check(TEXT in w.must('inbox', '--identity', 'worker'), 'it waits in the inbox')
    if not step:
        return
    w.must(*step[1].split(), '--identity', 'sender')
    until('the message', lambda: w.deliveries(TEXT), 15, Failed)
    w.tmt(*step[1].split(), '--identity', 'sender')  # Once more changes nothing.
    time.sleep(5)
    w.check(len(w.deliveries(TEXT)) == 1, 'the next step brings exactly one copy', (w.deliveries(TEXT), w.received(agent['pid'])))


if __name__ == '__main__':
    main({'keeps': loads('keep'), 'drops': loads('drop'), 'never': never}, __doc__)
