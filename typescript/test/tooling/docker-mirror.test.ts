import { spawnSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { describe, expect, it } from 'vite-plus/test';

const root = path.resolve(import.meta.dirname, '../../..');
const action = readFileSync(
  path.join(root, '.github/actions/setup-docker-mirror/action.yml'),
  'utf8'
);
const script = action
  .split('      run: |\n')[1]
  .split('\n')
  .map((line) => line.slice(8))
  .join('\n');

describe('hosted Docker mirror setup', () => {
  function run(mode: string, contents = '{"live-restore":true}') {
    const directory = mkdtempSync(path.join(tmpdir(), 'tmt-docker-mirror-'));
    try {
      const config = path.join(directory, 'daemon.json');
      writeFileSync(config, contents);
      if (mode === 'symlink') {
        rmSync(config);
        symlinkSync(path.join(directory, 'foreign.json'), config);
        writeFileSync(path.join(directory, 'foreign.json'), contents);
      }
      const mocks = `
record() { printf '%s\\n' "$*" >> "$MIRROR_TEST_ROOT/calls"; }
sudo() { record sudo "$@"; "$@"; }
install() {
  record install "$@"
  if [ "$MIRROR_TEST_MODE" = install-failure ]; then
    printf '{"partial":true}' > "$DAEMON_CONFIG"
    return 1
  fi
  command install "$@"
}
dockerd() { record dockerd "$@"; [ "$MIRROR_TEST_MODE" != validate-failure ]; }
systemctl() {
  record systemctl "$@"
  if [ "$1" = restart ] && [ "$MIRROR_TEST_MODE" = restart-failure ]; then return 1; fi
  if [ "$1" = restart ] || { [ "$MIRROR_TEST_MODE" != restart ] && [ "$MIRROR_TEST_MODE" != restart-failure ]; }; then
    python3 -c 'import json,os,pathlib; pathlib.Path(os.environ["MIRROR_TEST_ROOT"],"state").write_text(json.dumps(json.loads(pathlib.Path(os.environ["DAEMON_CONFIG"]).read_text()).get("registry-mirrors",[])))'
  fi
}
docker() {
  record docker "$@"
  if [ -f "$MIRROR_TEST_ROOT/state" ]; then cat "$MIRROR_TEST_ROOT/state"; else printf '[]\\n'; fi
}
`;
      const result = spawnSync('/bin/bash', ['-c', mocks + script], {
        encoding: 'utf8',
        env: {
          ...process.env,
          PATH: '/usr/bin:/bin:/opt/homebrew/bin',
          DAEMON_CONFIG: config,
          MIRROR_TEST_MODE: mode,
          MIRROR_TEST_ROOT: directory,
        },
      });
      return {
        status: result.status,
        output: result.stdout + result.stderr,
        config: readFileSync(config, 'utf8'),
        calls: (() => {
          try {
            return readFileSync(path.join(directory, 'calls'), 'utf8');
          } catch {
            return '';
          }
        })(),
      };
    } finally {
      rmSync(directory, { recursive: true, force: true });
    }
  }

  it('preserves daemon fields and reloads before considering a restart', () => {
    const result = run('reload');
    expect(result.status).toBe(0);
    expect(JSON.parse(result.config)).toEqual({
      'live-restore': true,
      'registry-mirrors': ['https://mirror.gcr.io'],
    });
    expect(result.calls).toContain('systemctl kill --kill-who=main --signal=HUP docker');
    expect(result.calls).not.toContain('systemctl restart');
    expect(result.output).toContain('SIGHUP reload took effect.');
  });

  it('restarts only when the mirror was not observed after reload', () => {
    const result = run('restart');
    expect(result.status).toBe(0);
    expect(result.calls.indexOf('systemctl kill')).toBeLessThan(
      result.calls.indexOf('systemctl restart')
    );
    expect(result.output).toContain('reload not observed');
  });

  it.each(['validate-failure', 'install-failure', 'restart-failure', 'symlink'])(
    'fails open and preserves original config for %s',
    (mode) => {
      const result = run(mode);
      expect(result.status).toBe(0);
      expect(result.config).toBe('{"live-restore":true}');
      expect(result.output).toContain('::warning::Docker mirror setup failed');
      expect(result.output).toContain('(best effort).');
    }
  );

  it('fails open on malformed configuration before installing or signalling', () => {
    const result = run('reload', 'not json');
    expect(result.status).toBe(0);
    expect(result.config).toBe('not json');
    expect(result.calls).toBe('');
  });

  it('retries only the pull of the exact image used by Colab offline recovery', () => {
    const ci = readFileSync(path.join(root, '.github/workflows/ci.yml'), 'utf8');
    const job = ci.split('\n  colab-container:\n')[1].split(/\n  [a-z0-9-]+:\n/)[0];
    const file = 'extensions/tmt-colab/scripts/container-recovery.mjs';
    const source = readFileSync(path.join(root, file), 'utf8');
    const pin = source.match(
      /\.\.\.options,\s*'(node:[^']+@sha256:[a-f0-9]{64})',\s*\.\.\.command/
    )![1];
    const pull = job
      .split('uses: ./.github/actions/setup-docker-mirror\n')[1]
      .split('run: |\n')[1]
      .split('\n      - name:')[0];
    expect(job).not.toMatch(/@sha256:[a-f0-9]{64}/);
    expect(job.match(/retry-command\.sh/g)).toHaveLength(1);
    expect(job.split(pull)[1].split('\n\n')[0].trim()).toBe(
      `- name: Recover Colab after replacing its container\n        run: node ${file}`
    );
    const cwd = mkdtempSync(path.join(tmpdir(), 'tmt-recovery-pull-'));
    try {
      mkdirSync(path.dirname(path.join(cwd, file)), { recursive: true });
      function run(input: string) {
        writeFileSync(path.join(cwd, file), input);
        return spawnSync('/bin/bash', ['-ec', `sh() { echo "$@"; return 42; }\n${pull}`], {
          cwd,
          encoding: 'utf8',
          env: { PATH: '/usr/bin:/bin' },
        });
      }
      const result = run(source);
      expect(result.stdout).toBe(`scripts/retry-command.sh 3 5 docker pull ${pin}\n`);
      expect(result.status).toBe(42);
      for (const invalid of [source.replace(pin, 'node:latest'), source + source]) {
        const rejected = run(invalid);
        expect(rejected.status).toBe(1);
        expect(rejected.stdout).toBe('');
      }
    } finally {
      rmSync(cwd, { recursive: true, force: true });
    }
  });

  it('wires all hosted daemon consumers before their image builds', () => {
    const ci = readFileSync(path.join(root, '.github/workflows/ci.yml'), 'utf8');
    expect(ci.match(/uses: \.\/\.github\/actions\/setup-docker-mirror/g)).toHaveLength(3);
    const recovery = ci.split('\n  colab-container:\n')[1].split(/\n  [a-z0-9-]+:\n/)[0];
    expect(recovery).toMatch(
      /uses: \.\/\.github\/actions\/setup-docker-mirror[\s\S]*run: node extensions\/tmt-colab\/scripts\/container-recovery.mjs/
    );
    expect(ci).toContain('steps: *docker-e2e-steps');
    expect(ci.indexOf('Configure the hosted Docker mirror')).toBeLessThan(
      ci.indexOf('Run Docker end-to-end tests')
    );
    expect(ci.lastIndexOf('Configure the hosted Docker mirror')).toBeLessThan(
      ci.indexOf('Build the verification-only Alpine environment')
    );
    expect(action).toContain('continue-on-error: true');
    expect(action).not.toContain("config['debug']");
  });
});
