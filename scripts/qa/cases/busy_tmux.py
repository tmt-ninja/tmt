"""QA-160: members stay online while a busy tmux answers late (#9319).

Only the tmux server of the case is held up, with SIGSTOP and SIGCONT."""
import json, os, random, signal, sys, threading, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import World, NotTested, main, until

MEMBERS, PAUSE = 40, .13


def online(w):
    said = json.loads(w.must('ls', '--json'))
    return {row['name'] for row in said.get('identities') or said.get('agents') or said.get('members') if row.get('pane')}


def panes(w):
    return set(w.tmux('list-panes', '-a', '-F', '#{pane_id}').split())


def case(w):
    names = {f'm{i:02}' for i in range(MEMBERS)}
    for name in sorted(names):
        w.pane(f'tmt name --save {name}; exec sleep 900')
    until('everybody to be online', lambda: online(w) == names, 60)
    pid = int(w.tmux('display-message', '-p', '#{pid}'))
    said = w.run('ps', '-o', 'args=', '-p', str(pid))[1]
    if w.server not in said:
        raise NotTested(f'process {pid} is not the tmux server of this case: {said}')
    before = panes(w)
    over, held = threading.Event(), []

    def hold():
        while not over.wait(random.uniform(.004, .05)):
            os.kill(pid, signal.SIGSTOP)
            try:
                time.sleep(PAUSE)
            finally:
                os.kill(pid, signal.SIGCONT)
            held.append(1)

    holder = threading.Thread(target=hold)
    holder.start()
    lists, end = 0, time.time() + 35
    try:
        while time.time() < end:
            w.tmt('ls', '--json')
            lists += 1
    finally:
        over.set()
        holder.join()
    time.sleep(1)
    print(f'     {lists} times `tmt ls`, the server held up {len(held)} times')
    if lists < 5 or len(held) < 50:
        raise NotTested('the server was not held up often enough')
    if panes(w) != before:
        raise NotTested(f'other panes live than before: {before ^ panes(w)}')
    left = online(w)
    w.check(left == names, f'all {MEMBERS} members are still online', sorted(names - left))
    gone = w.identity('m00')
    w.tmux('kill-pane', '-t', gone['pane']) if gone else None
    time.sleep(1)
    w.check('m00' not in online(w), 'a member whose pane really closed is offline')


if __name__ == '__main__':
    main({'held-up': case}, __doc__)
