import fs from 'node:fs';
import path from 'node:path';
import Database from 'better-sqlite3';
import { writeExecutable } from './executable-fixture.mjs';

/** Keep both directions of a board copy inside the fixture's private bin directory. */
export function installBoardClipboard(bin: string): void {
  writeExecutable(path.join(bin, 'pbcopy'), '#!/bin/sh\ncat > "${0%/*}/clipboard"\n');
  writeExecutable(path.join(bin, 'pbpaste'), '#!/bin/sh\ncat "${0%/*}/clipboard"\n');
}

/** Start a private board fixture after terminal key setup, with its default bindings. */
export function seedCompletedOpsKeySetup(globalDir: string, driver: 'tmux' | 'hosted'): void {
  fs.mkdirSync(globalDir, { recursive: true });
  const config = path.join(globalDir, 'ops.toml');
  const existing = fs.existsSync(config) ? fs.readFileSync(config, 'utf8') : '';
  fs.writeFileSync(config, `${driver} = {}\n${existing}`);
}

/**
 * A stored document of the Ops state database (`cron`, or one room's `checklist`), or
 * undefined when it is not stored yet. The file exists before the first Store creation has
 * committed its `documents` migration, and a writer may hold the lock meanwhile, so a missing
 * table or a busy database also means "not yet" for a poller. Every other error is real.
 */
export function storedDocument(
  database: string,
  kind: 'cron' | 'checklist',
  key = ''
): Buffer | undefined {
  if (!fs.existsSync(database)) return undefined;
  let db: Database.Database | undefined;
  try {
    db = new Database(database, { readonly: true, timeout: 200 });
    const row = db
      .prepare('SELECT body FROM documents WHERE kind = ? AND key = ?')
      .get(kind, key) as { body: Buffer } | undefined;
    return row?.body;
  } catch (error) {
    if (notStoredYet(error)) return undefined;
    throw error;
  } finally {
    db?.close();
  }
}

function notStoredYet(error: unknown): boolean {
  if (!(error instanceof Database.SqliteError)) return false;
  return (
    error.code === 'SQLITE_BUSY' ||
    error.code === 'SQLITE_LOCKED' ||
    error.message === 'no such table: documents'
  );
}
