import { existsSync, lstatSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import Database from 'better-sqlite3';
import { randomUUID } from 'node:crypto';
import path from 'node:path';
import { describe, expect, it } from 'vite-plus/test';
import { runCli, withSandbox, type Sandbox } from '../support/cli-process.js';

async function api(sandbox: Sandbox, operation: string, input: unknown, identity?: string) {
  const result = await runCli(sandbox, ['api'], {
    stdin: JSON.stringify({ version: 1, operation, input, ...(identity ? { identity } : {}) }),
  });
  expect(result.stderr).toBe('');
  return { ...result, body: JSON.parse(result.stdout) };
}

async function identity(sandbox: Sandbox, name: string): Promise<string> {
  const result = await runCli(sandbox, ['identity', 'create', name, '--json']);
  expect(result.status).toBe(0);
  return JSON.parse(result.stdout).identity.id;
}

// Independent oracle: every user table's rows, read without the implementation.
function everyTable(sandbox: Sandbox) {
  const db = new Database(sandbox.database, { readonly: true });
  try {
    const tables = db
      .prepare("SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name")
      .all() as { name: string }[];
    return Object.fromEntries(
      tables.map(({ name }) => [name, db.prepare(`SELECT * FROM "${name}"`).all()])
    );
  } finally {
    db.close();
  }
}

// Session, timeline, rename, room, origin, dispatch, originator-result,
// answered-ack and retirement-hook cases run on both arms in
// go/internal/cli/api_command_process_test.go.
describe('public local extension API', () => {
  it('reads recent pane output by UUID without renewing or acknowledging anything', async () => {
    await withSandbox(async (sandbox) => {
      const id = await identity(sandbox, 'Recent');
      const capabilities = await api(sandbox, 'capabilities', {});
      expect(capabilities.body.operations).toContain('responses.recent');
      const now = Date.now();
      const database = new Database(sandbox.database);
      try {
        const insert = database.prepare(
          'INSERT INTO recent_responses(identity_id,text,ended_ms,provider,truncated,session_id,expires_ms,original_bytes) VALUES(?,?,?,?,?,?,?,?)'
        );
        insert.run(id, 'same text', now, 'claude', 0, 'session-one', now + 86400000, 9);
        insert.run(id, 'same text', now - 1, 'codex', 0, null, now + 86400000, 9);
        insert.run(id, 'expired', now - 1000, 'claude', 0, null, now - 1, 7);
      } finally {
        database.close();
      }
      const before = everyTable(sandbox);
      const response = await api(sandbox, 'responses.recent', { identityId: id });
      expect(response.status).toBe(0);
      expect(response.body).toEqual({
        identityId: id,
        items: [
          {
            responseId: 'rsp_2',
            text: 'same text',
            endedMs: now - 1,
            provider: 'codex',
            truncated: false,
            originalBytes: 9,
          },
          {
            responseId: 'rsp_1',
            text: 'same text',
            endedMs: now,
            provider: 'claude',
            truncated: false,
            originalBytes: 9,
            sessionId: 'session-one',
          },
        ],
        // The expired answer was dropped and is named, not hidden.
        coverage: { olderDropped: true, droppedThroughMs: now - 1000 },
      });
      const first = await api(sandbox, 'responses.recent', { identityId: id, limit: 1 });
      expect(first.body.items).toEqual([response.body.items[0]]);
      // One more answer is kept, so the page names where the next one starts.
      expect(typeof first.body.nextBefore).toBe('number');
      const second = await api(sandbox, 'responses.recent', {
        identityId: id,
        limit: 1,
        before: first.body.nextBefore,
      });
      expect(second.body.items).toEqual([response.body.items[1]]);
      expect(second.body.nextBefore).toBeUndefined();
      expect(everyTable(sandbox)).toEqual(before);
      for (const input of [
        { limit: 0 },
        { limit: 51 },
        { limit: null },
        { limit: 1.5 },
        { before: null },
        { before: -1 },
      ]) {
        const invalid = await api(sandbox, 'responses.recent', { identityId: id, ...input });
        expect(invalid.status).toBe(1);
        expect(invalid.body.error.code).toBe('API_INPUT_INVALID');
      }
      const unknown = randomUUID();
      expect((await api(sandbox, 'responses.recent', { identityId: unknown })).body).toEqual({
        identityId: unknown,
        items: [],
        coverage: { olderDropped: false },
      });
      const removed = await runCli(sandbox, ['rm', 'Recent', '--force', '--json']);
      expect(removed.status).toBe(0);
      expect((await api(sandbox, 'responses.recent', { identityId: id })).body).toEqual({
        identityId: id,
        items: [],
        coverage: { olderDropped: false },
      });
      const successor = await identity(sandbox, 'Recent');
      expect(successor).not.toBe(id);
      expect((await api(sandbox, 'responses.recent', { identityId: successor })).body).toEqual({
        identityId: successor,
        items: [],
        coverage: { olderDropped: false },
      });
      const retired = new Database(sandbox.database, { readonly: true });
      try {
        expect(
          retired.prepare('SELECT count(*) AS n FROM recent_responses WHERE identity_id=?').get(id)
        ).toEqual({ n: 0 });
      } finally {
        retired.close();
      }
    });
  });

  it('bounds incomplete and oversized input before opening storage', async () => {
    await withSandbox(async (sandbox) => {
      const discovery = await api(sandbox, 'capabilities', {});
      const oversized = await runCli(sandbox, ['api'], {
        stdin: ' '.repeat(discovery.body.limits.inputBytes + 1),
      });
      expect(oversized.status).toBe(1);
      expect(JSON.parse(oversized.stdout).error.code).toBe('API_INPUT_INVALID');
      const unfinished = await runCli(sandbox, ['api'], {
        stdin: '{',
        closeStdin: false,
        deadlineMs: 8_000,
      });
      expect(unfinished.status).toBe(1);
      expect(JSON.parse(unfinished.stdout).error.code).toBe('API_INPUT_TIMEOUT');
      expect(existsSync(sandbox.globalDir)).toBe(false);
    });
  });

  it('publishes extension-owned skills only with consent and keeps owners apart', async () => {
    await withSandbox(async (sandbox) => {
      const skill = (name: string, body: string) => ({
        name,
        files: [
          { path: 'SKILL.md', content: body },
          { path: 'references/usage.md', content: 'reference' },
        ],
      });
      const refused = await api(sandbox, 'skills.install', {
        owner: 'squad',
        consent: false,
        skills: [skill('tmt-ops', 'lead playbook')],
      });
      expect(refused.status).toBe(1);
      expect(refused.body.error.code).toBe('API_CONSENT_REQUIRED');

      const installed = await api(sandbox, 'skills.install', {
        owner: 'squad',
        consent: true,
        skills: [skill('tmt-ops', 'lead playbook')],
      });
      expect(installed.status).toBe(0);
      expect(installed.body.owner).toBe('squad');
      const targets: string[] = installed.body.published.map(
        (item: { target: string }) => item.target
      );
      expect(targets.length).toBeGreaterThan(0);
      for (const target of targets) {
        expect(lstatSync(target).isSymbolicLink()).toBe(true);
        expect(readFileSync(path.join(target, 'SKILL.md'), 'utf8')).toBe('lead playbook');
        expect(target.startsWith(sandbox.home)).toBe(true);
      }

      const core = await api(sandbox, 'skills.install', {
        owner: 'squad',
        consent: true,
        skills: [skill('tmt', 'x')],
      });
      expect(core.body.error.code).toBe('SKILL_OWNED_ELSEWHERE');
      const taken = await api(sandbox, 'skills.install', {
        owner: 'other',
        consent: true,
        skills: [skill('tmt-ops', 'theirs')],
      });
      expect(taken.body.error.code).toBe('SKILL_OWNED_ELSEWHERE');
      expect(taken.body.error.message).toContain('belongs to squad');
      const invalid = await api(sandbox, 'skills.install', {
        owner: 'squad',
        consent: true,
        skills: [{ name: 'tmt-ops', files: [{ path: '../escape', content: 'x' }] }],
      });
      expect(invalid.body.error.code).toBe('SKILL_INVALID');
      for (const target of targets) {
        expect(readFileSync(path.join(target, 'SKILL.md'), 'utf8')).toBe('lead playbook');
      }

      const removed = await api(sandbox, 'skills.remove', { owner: 'squad', consent: true });
      expect(removed.body).toEqual({ owner: 'squad', removed: targets, kept: [] });
      for (const target of targets) expect(existsSync(target)).toBe(false);
      // Skill ownership never opens identity storage.
      expect(existsSync(sandbox.database)).toBe(false);
    });
  });

  it('refuses API skill replacement at user names unless force keeps a backup', async () => {
    await withSandbox(async (sandbox) => {
      // Even an official-looking name/owner cannot substitute for a verified release.
      for (const name of ['personal', 'tmt-colab']) {
        const target = path.join(sandbox.home, '.agents/skills', name);
        mkdirSync(target, { recursive: true });
        writeFileSync(path.join(target, 'SKILL.md'), 'user content');
        const input = {
          owner: 'colab',
          consent: true,
          skills: [{ name, files: [{ path: 'SKILL.md', content: 'API content' }] }],
        };
        const refused = await api(sandbox, 'skills.install', input);
        expect(refused.status).toBe(1);
        expect(refused.body.error.code).toBe('SKILL_CONFLICT');
        expect(refused.body.error.message).toContain(target);
        expect(lstatSync(target).isDirectory()).toBe(true);
        expect(readFileSync(path.join(target, 'SKILL.md'), 'utf8')).toBe('user content');
        const forced = await api(sandbox, 'skills.install', { ...input, force: true });
        expect(forced.status).toBe(0);
        const published = forced.body.published.find(
          (item: { target: string }) => item.target === target
        );
        expect(published.backup).toBeTruthy();
        expect(readFileSync(path.join(published.backup, 'SKILL.md'), 'utf8')).toBe('user content');
        expect(lstatSync(target).isSymbolicLink()).toBe(true);
        expect(readFileSync(path.join(target, 'SKILL.md'), 'utf8')).toBe('API content');
      }
      expect(existsSync(sandbox.database)).toBe(false);
    });
  });

  it('removes only the selected skills of an owner when skills.remove names them', async () => {
    await withSandbox(async (sandbox) => {
      const skill = (name: string, body: string) => ({
        name,
        files: [{ path: 'SKILL.md', content: body }],
      });
      const installed = await api(sandbox, 'skills.install', {
        owner: 'squad',
        consent: true,
        skills: [skill('tmt-ops', 'lead'), skill('tmux-squad', 'playbook')],
      });
      expect(installed.status).toBe(0);
      const targets = (name: string): string[] =>
        installed.body.published
          .filter((item: { name: string }) => item.name === name)
          .map((item: { target: string }) => item.target);
      expect(targets('tmux-squad').length).toBeGreaterThan(0);

      for (const bad of [[], ['Tmux-Squad'], ['tmux-squad', 'tmux-squad']]) {
        const refused = await api(sandbox, 'skills.remove', {
          owner: 'squad',
          consent: true,
          skills: bad,
        });
        expect(refused.status).toBe(1);
        expect(refused.body.error.code).toBe('SKILL_INVALID');
      }
      const mistyped = await api(sandbox, 'skills.remove', {
        owner: 'squad',
        consent: true,
        skills: 'tmux-squad',
      });
      expect(mistyped.body.error.code).toBe('API_INPUT_INVALID');
      for (const target of [...targets('tmt-ops'), ...targets('tmux-squad')]) {
        expect(existsSync(target)).toBe(true);
      }

      const removed = await api(sandbox, 'skills.remove', {
        owner: 'squad',
        consent: true,
        skills: ['tmux-squad'],
      });
      expect(removed.body).toEqual({ owner: 'squad', removed: targets('tmux-squad'), kept: [] });
      for (const target of targets('tmux-squad')) expect(existsSync(target)).toBe(false);
      for (const target of targets('tmt-ops')) {
        expect(readFileSync(path.join(target, 'SKILL.md'), 'utf8')).toBe('lead');
      }
      const rest = await api(sandbox, 'skills.remove', { owner: 'squad', consent: true });
      expect(rest.body.removed).toEqual(targets('tmt-ops'));
      expect(existsSync(sandbox.database)).toBe(false);
    });
  });
});
