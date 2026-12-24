"""QA-188: job control while the launcher starts helpers."""
import os, sys, time
from pathlib import Path
sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), '..', 'support'))
from world import Failed, NotTested, main, until


def startup(w):
    pane = w.pane('exec /bin/bash --noprofile --norc -im')
    shell = w.tmux('display-message', '-p', '-t', pane, '#{pane_pid}')
    program = Path(w.bin, 'one-line')
    program.write_text('#!/bin/sh\necho ready > "$HOME/$1.ready"\nIFS= read -r line && echo "$line" > "$HOME/$1.got"\n')
    program.chmod(0o700)
    w.type(pane, 'set -m; echo yes > "$HOME/bash-ready"')
    until('interactive Bash', Path(w.home, 'bash-ready').exists)
    stopped = 0

    def foreground():
        if sys.platform == 'darwin':
            code, out = w.run('ps', '-p', shell, '-o', 'tpgid=')
            if code or not out.strip().isdigit():
                raise NotTested('could not observe the foreground process group')
            return out.strip()
        # /proc stat fields after the command start at field 3. Field 8 is tpgid.
        return Path('/proc', shell, 'stat').read_text().rsplit(')', 1)[1].split()[5]

    duration = 0
    for n in range(121):
        name = f'launch-{n}'
        ready, got, done = [Path(w.home, name + suffix) for suffix in ('.ready', '.got', '.done')]
        fault = Failed if n else NotTested
        w.type(pane, f'{w.bin}/tmt run worker one-line {name}; rc=$?; jobs -s -p > "$HOME/{name}.stopped"; echo $rc > "$HOME/{name}.done"', enter=False)
        start = time.monotonic()
        w.tmux('send-keys', '-t', pane, 'Enter')
        if n:
            # Sweep the measured interval, interleaving early and late starts.
            target = start + duration * (((n - 1) * 47) % 120) / 119
            time.sleep(max(0, target - time.monotonic()))
            w.tmux('send-keys', '-t', pane, 'C-z')
        until(f'{name} started or returned control', lambda: ready.exists() or done.exists(), 10, fault)
        if not n:
            duration = time.monotonic() - start
        # The child can write ready just before Bash handles Ctrl-Z. Recheck
        # terminal ownership on the next sample before deciding to skip fg.
        samples = 0

        def settled():
            nonlocal samples
            if done.exists():
                return True
            samples = samples + 1 if ready.exists() and foreground() != shell else 0
            return samples >= 2

        if n:
            until(f'{name} stopped or running', settled, 10, fault)
        if done.exists() and not Path(w.home, name + '.stopped').read_text().strip():
            raise NotTested(f'{name} did not launch: {w.screen(pane).strip()[-400:]}')
        if done.exists() or foreground() == shell:
            until('Bash reports the stopped job', lambda: done.exists() and Path(w.home, name + '.stopped').read_text().strip(),
                  10, fault)
            stopped += 1
            code, out = w.tmt('ls', '--json', timeout=10)
            if code or 'Could not update identity state' in out:
                raise Failed(f'{name} stopped, ls failed: {out[:250]}')
            done.unlink(missing_ok=True)
            w.type(pane, f'fg; echo $? > "$HOME/{name}.done"')
        try:
            until(f'{name} ready in foreground', lambda: ready.exists() and foreground() != shell, 10, fault)
            w.type(pane, name)
            until(f'{name} read its line and exited', lambda: got.exists() and got.read_text().strip() == name
                  and done.exists() and done.read_text().strip() == '0' and foreground() == shell, 10, fault)
        except Failed:
            print(f'foreground={foreground()} bash={shell}')
            for marker in (ready, got, done):
                print(marker.name, marker.read_text().strip() if marker.exists() else 'absent')
            print(w.screen(pane).strip()[-800:])
            for pid, command in w.programs().items():
                print(command, w.run('ps', '-o', 'pid,ppid,pgid,stat', '-p', str(pid)))
            raise
    if not stopped:
        raise NotTested('no launch stopped')
    w.check(True, f'120 starts completed, including {stopped} stops and resumes')


if __name__ == '__main__':
    main({'startup': startup}, __doc__)
