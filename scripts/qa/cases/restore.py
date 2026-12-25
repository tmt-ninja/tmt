"""QA-101: one restore brings back every member. The proof itself is support/restore_proof.py."""
import argparse, os, signal, subprocess, sys, tempfile

VARIANTS = ('kill', 'ending', 'reboot', 'twice', 'upgrade', 'upgradesoon', 'coldupgrade', 'reuse', 'detached', 'rebootls', 'coldls', 'coldboard', 'lostbefore', 'lostone', 'coldno', 'coldnobody', 'limits', 'upgradelimits', 'busy', 'busier', 'stores', 'nested', 'nestedrun', 'nestedname',
            'partial', 'newteam', 'unboundtmux', 'unboundpty', 'moved', 'badlatest', 'badoldest', 'badnewest', 'badindex', 'together', 'interrupted', 'locked', 'lockedlong', 'lockednamed', 'orphaned',
            'pruned', 'unknown', 'midreboot')

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument('variant', choices=VARIANTS)
parser.add_argument('--bin', required=True)
parser.add_argument('--old', help='folder with an older release; half of the team starts with it')
args = parser.parse_args()
if not args.old:
    print('NOT TESTED needs --old: a folder with an older release')
    sys.exit(2)
proof = os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support', 'restore_proof.py')
with tempfile.TemporaryDirectory(prefix='tmtqa-restore-') as out:
    run = subprocess.Popen([sys.executable, proof, '--new', args.bin + '/tmt', '--old', args.old + '/tmt', '--only', args.variant,
                            '--runs', '1', '--jobs', '1', '--out', out], stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
                           start_new_session=True)  # A second signal, sent to the whole group, would end it before it cleans up.
    signal.signal(signal.SIGTERM, lambda *_: run.terminate())  # The proof ends its own world.
    said = run.communicate()[0]
code = run.returncode if run.returncode in (0, 1) else 2
for line in said.splitlines():
    print({1: 'FAIL ', 2: 'NOT TESTED '}.get(code, '') + line if line.startswith(args.variant) and '#1' in line else line)
sys.exit(code)
