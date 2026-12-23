"""QA-105: changing a lead and adding, moving and removing members ends whole or changes nothing."""
import concurrent.futures, json, os, sys
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import main

ROUNDS = 8


def squad(w, name):
    code, out = w.tmt('ops', 'squad', 'ls', '--squad', name, '--json')
    if code:
        return None
    view = json.loads(out)
    lead = (view['squad']['lead'] or {}).get('name')
    return lead, sorted([row['name'] for section in view['sections'] for row in section['rows']] + ([lead] if lead else []))


def may_lead(w, name):
    """Whether Core accepts this member as a lead: it asks for something that only a lead may do and undoes it."""
    code, _ = w.ask(w.panes[name], 'tmt orch route allow a b --until 1h --yes')
    return code == 0


def build(w):
    w.panes = {}
    for name in ('lead', 'a', 'b'):
        w.panes[name] = w.pane()
        w.type(w.panes[name], f'tmt name -s {name}')
        w.ask(w.panes[name], 'true')
    w.squad('alpha', 'lead', 'a', 'b', lead='lead')


def refused(w):
    """An ordinary member makes itself the lead: nothing changes, on both sides, and the answer helps."""
    build(w)
    w.check(squad(w, 'alpha')[0] == 'lead' and may_lead(w, 'lead') and not may_lead(w, 'a'), 'control: squad and Core agree before')
    code, out = w.ask(w.panes['a'], 'tmt ops squad lead a --squad alpha --yes')
    lead = squad(w, 'alpha')[0]
    w.check(code != 0, 'the change is refused', out)
    w.check((lead == 'a') == may_lead(w, 'a'), 'squad and Core still name the same lead', f'squad: {lead}; Core accepts a: {may_lead(w, "a")}')
    w.check(lead == 'lead', 'the lead is unchanged', lead)
    w.check('a leads squad' not in out, 'the answer does not report success', out)
    w.check('tmt ops squad lead a --squad alpha' in out, 'the answer names the command that works', out)
    code, out = w.ask(w.panes['lead'], 'tmt ops squad lead a --squad alpha --yes')
    w.check(code == 0 and squad(w, 'alpha')[0] == 'a' and may_lead(w, 'a'), 'the current lead can hand over', out)


def together(w, *commands):
    with concurrent.futures.ThreadPoolExecutor(len(commands)) as pool:
        return list(pool.map(lambda command: w.tmt(*command.split()), commands))


def race_lead(w):
    build(w)
    hidden = []
    for n in range(ROUNDS):
        w.tmt('ops', 'squad', 'lead', '--none', '--squad', 'alpha', '--yes')
        together(w, 'ops squad lead a --squad alpha --yes', 'ops squad lead b --squad alpha --yes')
        lead, members = squad(w, 'alpha')
        if members != ['a', 'b', 'lead'] or lead not in ('a', 'b'):
            hidden.append((n, lead, members))
    w.check(not hidden, f'two leads chosen at once: one wins and nobody is hidden, {ROUNDS} times', hidden)


def race_init(w):
    build(w)
    broken = []
    for n in range(ROUNDS):
        answers = together(w, *[f'ops squad init new{n}'] * 2)
        if squad(w, f'new{n}') is None:
            broken.append((n, [code for code, _ in answers]))
    w.check(not broken, f'one squad created twice at once stays usable, {ROUNDS} times', broken)


def race_add(w):
    build(w)
    names = [f'm{n}' for n in range(12)]
    for name in names:
        w.must('identity', 'create', name)
    answers = together(w, *[f'ops squad add {name} --squad alpha' for name in names])
    w.check(all(code == 0 for code, _ in answers), '12 members added at once: every command succeeds', [a for a in answers if a[0]])
    w.check(squad(w, 'alpha')[1] == sorted(['a', 'b', 'lead', *names]), 'and every one is in the squad', squad(w, 'alpha'))
    w.must('ops', 'squad', 'init', 'beta')
    together(w, *[f'ops squad add {name} --squad beta' for name in names[:6]], *[f'ops squad rm {name} --squad alpha' for name in names[6:]])
    w.check(set(names[:6]) <= set(squad(w, 'beta')[1]), 'six join a second squad while six others leave', squad(w, 'beta'))
    w.check(not set(names[6:]) & set(squad(w, 'alpha')[1]), 'the six that left are gone', squad(w, 'alpha'))
    w.check(all(w.identity(name) for name in names), 'nobody lost its identity')


if __name__ == '__main__':
    main({'refused': refused, 'race-lead': race_lead, 'race-init': race_init, 'race-add': race_add}, __doc__)
