#!/usr/bin/env node
// Smoke test of a published alpha release through its public entry points, in an isolated home,
// state directory and prefix, so nothing touches a host installation. The pipeline's own checks
// read the release object and its attestation; this one installs from it, as a user does:
//   CLI        the public `releases/latest/download/install.sh` embeds the tag's version, installs
//              the tag, the installed `tmt` is the one PATH selects, the managed skills are the
//              tag's, and `tmt upgrade --channel alpha --to <version> --json` verifies exact
//              selection without depending on the verified-only channel pointer.
//   extension  the newest published CLI, installed the same way, runs `tmt extension install
//              <extension> --channel alpha --to <version>` without a channel pointer;
//              the install and list report that exact version and no CLI link appears.
// A failure is a result, never a rollback. Only data of the release is read from `--source`, a
// checkout of the tag; none of its code runs here.
//   node verify-public-install.mjs --product P --tag TAG --source DIR [--target T] [--result-file F]
import { spawnSync } from 'node:child_process';
import {
  appendFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  realpathSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { parseArgs } from 'node:util';
import { parseComponentMap } from './ci-scope.mjs';
import { isProductReleased } from './native-release-policy.mjs';
import { verifyColabApp } from './colab-runtime-proof.mjs';
import { runPackedCommand } from './packed-command.mjs';
import { compareVersions, isAlphaVersion, versionOfTag } from './release-versions.mjs';
import {
  assertMacOsArchitecture,
  assertNativeTarget,
  nativeHostTarget,
} from './native-runtime-proof.mjs';

const COMPONENTS = fileURLToPath(new URL('../../.github/components.json', import.meta.url));

export const installerUrl = (repository, tag) =>
  `https://github.com/${repository}/releases/${tag ? `download/${encodeURIComponent(tag)}` : 'latest/download'}/install.sh`;

/** `text` as one bounded line, so a result is safe to put in a log, a summary or an issue. */
function oneLine(text, limit = 300) {
  const line = String(text)
    .replace(/\p{Cc}+/gu, ' ')
    .replace(/ {2,}/g, ' ')
    .trim();
  return line.length > limit ? `${line.slice(0, limit - 3)}...` : line;
}

const PUBLIC_READ_ATTEMPT_MS = 60_000;
const PUBLIC_READ_ATTEMPTS = 3;
// Preserve the full body-read allowance for each attempt, plus the 1 s and 2 s backoff.
const PUBLIC_READ_DEADLINE_MS = PUBLIC_READ_ATTEMPTS * PUBLIC_READ_ATTEMPT_MS + 3000;

async function fetchPublic(url, readBody, { request, wait, now }) {
  const deadline = now() + PUBLIC_READ_DEADLINE_MS;
  let remaining = PUBLIC_READ_DEADLINE_MS;
  for (let attempt = 1; ; attempt += 1) {
    const signal = AbortSignal.timeout(Math.min(PUBLIC_READ_ATTEMPT_MS, remaining));
    let failure;
    let status;
    try {
      const response = await request(url, { signal, redirect: 'follow' });
      if (response.ok) return await readBody(response);
      status = response.status;
      failure = new Error(`HTTP ${status} for ${url}`);
      // Release the unsuccessful response without replacing the HTTP diagnostic.
      void response.body?.cancel().catch(() => {});
    } catch (error) {
      const timedOut = signal.aborted && (error === signal.reason || error?.name === 'AbortError');
      if (!(error instanceof TypeError) && !timedOut) throw error;
      failure = error;
    }
    const delay = 1000 * attempt;
    if (
      (status !== undefined && status < 500) ||
      attempt === PUBLIC_READ_ATTEMPTS ||
      Math.floor(deadline - now()) <= delay
    )
      throw failure;
    process.stderr.write(
      `Public fetch attempt ${attempt}/${PUBLIC_READ_ATTEMPTS} failed: ${oneLine(failure.message)}. Retrying in ${delay} ms.\n`
    );
    await wait(delay);
    remaining = Math.floor(deadline - now());
    if (remaining < 1) throw failure;
  }
}

/** Public assets are bounded and unauthenticated, including redirects. */
async function readBytes(response, maximum) {
  const chunks = [];
  let size = 0;
  if (!response.body) throw new Error('Public artifact has no response body');
  const reader = response.body.getReader();
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      size += value.length;
      if (size > maximum) throw new Error('Public artifact exceeds its byte bound');
      chunks.push(value);
    }
    return Buffer.concat(chunks);
  } finally {
    await reader.cancel().catch(() => {});
  }
}

/** How long, and how often, the public latest pointer may keep naming an older alpha. */
export const LATEST_LAG_DEADLINE_MS = 5 * 60_000;
export const LATEST_LAG_POLL_MS = 15_000;

const sleep = (milliseconds) => new Promise((resolve) => setTimeout(resolve, milliseconds));

/** `file` with its symlinks resolved, or as given when it does not exist. */
function resolved(file) {
  try {
    return realpathSync(file);
  } catch {
    return file;
  }
}

/** The first `name` executable on `searchPath`, which is what a shell would run. */
function findOnPath(name, searchPath) {
  for (const directory of searchPath.split(path.delimiter).filter(Boolean)) {
    const candidate = path.join(directory, name);
    if (existsSync(candidate)) return candidate;
  }
  return null;
}

/** Skill directories (those with a `SKILL.md`) of `directory`, mapped to the file's text. */
function skillsOf(directory) {
  if (!existsSync(directory)) return new Map();
  return new Map(
    readdirSync(directory)
      .filter((name) => existsSync(path.join(directory, name, 'SKILL.md')))
      .sort()
      .map((name) => [name, readFileSync(path.join(directory, name, 'SKILL.md'), 'utf8')])
  );
}

/**
 * Installs and checks `tag` of `product` from the public release, under `root`, and returns the
 * results, one per check, stopping at the first that fails (the later ones depend on it).
 * `source` is a checkout of the tag, `request` is the unauthenticated fetch transport, and
 * `wait` and `now` control retry backoff and latest-installer lag.
 */
export async function smokeRelease({
  product,
  tag,
  source,
  repository,
  root,
  target = nativeHostTarget(),
  inspectArchitecture = assertMacOsArchitecture,
  request = fetch,
  fetch: read = (url) => fetchPublic(url, (response) => response.text(), { request, wait, now }),
  download = (url, maximum) =>
    fetchPublic(url, (response) => readBytes(response, maximum), { request, wait, now }),
  wait = sleep,
  now = () => performance.now(),
  githubToken,
  systemPath = ['/usr/bin', '/bin', '/usr/sbin', '/sbin'],
  verifyColab = verifyColabApp,
}) {
  const version = versionOfTag(tag, product);
  const [home, state, tmp, prefix] = ['home', 'state', 'tmp', 'prefix'].map((name) => {
    const directory = path.join(root, name);
    mkdirSync(directory, { recursive: true });
    return directory;
  });
  const binary = path.join(prefix, 'bin', 'tmt');
  const env = {
    HOME: home,
    TMT_HOME: state,
    TMPDIR: tmp,
    PATH: [path.join(prefix, 'bin'), ...systemPath].join(path.delimiter),
    LANG: 'C',
    CI: 'true',
  };
  // Only acquisition processes receive the read-only credential; assets and inspection stay public.
  const acquisitionEnv = githubToken ? { ...env, GITHUB_TOKEN: githubToken } : env;
  const redact = (text) =>
    githubToken ? String(text).replaceAll(githubToken, '[REDACTED]') : String(text);
  const tmt = (args, { timeoutMs = 120_000, acquire = false } = {}) => {
    let stdout;
    try {
      stdout = runPackedCommand(binary, args, {
        cwd: root,
        env: acquire ? acquisitionEnv : env,
        timeoutMs,
      });
    } catch (error) {
      // Inspect full streams before the packed runner's bounded diagnostic can split a credential.
      if (
        githubToken &&
        [error.cause?.stdout, error.cause?.stderr].some((stream) => stream?.includes(githubToken))
      )
        throw new Error('Acquisition credential appeared in command output: [REDACTED]');
      throw error;
    }
    if (githubToken && stdout.includes(githubToken))
      throw new Error('Acquisition credential appeared in command output');
    return stdout;
  };
  const inspect = (executable) => inspectArchitecture(executable, target, { cwd: root, env });
  const results = [];
  const check = async (name, step) => {
    try {
      results.push({ check: name, ok: true, reason: oneLine(redact((await step()) ?? '')) });
      return true;
    } catch (error) {
      const reason = oneLine(redact(error.message), 500);
      // Keep the packed runner's bounded command/streams instead of losing them in the short reason.
      const detail = redact(error.message)
        .replace(/[\p{Cc}\p{Zl}\p{Zp}]/gu, (character) => (character === '\n' ? '\n' : ' '))
        .slice(0, 6000);
      results.push({
        check: name,
        ok: false,
        reason,
        ...(detail === reason ? {} : { detail }),
      });
      return false;
    }
  };
  const finish = () => {
    if (githubToken) {
      // Follow neither directory links nor paths outside this invocation's temporary installation.
      const containsCredential = (directory) =>
        readdirSync(directory, { withFileTypes: true }).some((entry) => {
          const file = path.join(directory, entry.name);
          return entry.isDirectory()
            ? containsCredential(file)
            : entry.isFile() && readFileSync(file).includes(githubToken);
        });
      if (containsCredential(root))
        results.push({
          check: 'credential isolation',
          ok: false,
          reason: 'Acquisition credential persisted in installed state',
        });
    }
    return results;
  };
  const isCli = product === 'cli';

  let installer = '';
  const fetched = await check('public installer', async () => {
    const startedAt = now();
    let lagged = false;
    for (;;) {
      installer = await read(installerUrl(repository));
      const embedded = /^\s*version='([^']+)'$/m.exec(installer)?.[1];
      if (!embedded) throw new Error('the installer names no version');
      if (!isCli || embedded === version) break;
      if (isAlphaVersion(embedded) && compareVersions(embedded, version) > 0) {
        // A higher published CLI owns latest; independently prove this older cut's installer.
        installer = await read(installerUrl(repository, tag));
        const exact = /^\s*version='([^']+)'$/m.exec(installer)?.[1];
        if (exact !== version)
          throw new Error(
            `the versioned installer is for ${exact ?? 'no version'}, not ${version}`
          );
        break;
      }
      const mismatch = `the latest installer is for ${embedded}, not ${version}`;
      // The published latest pointer can lag publication by minutes (#813, #1745). Only an older
      // alpha is that condition. An exhausted download, malformed data or an unexpected newer
      // version fails without a lag poll. One deadline bounds the lag wait, not a read count.
      const lagging = isAlphaVersion(embedded) && compareVersions(embedded, version) < 0;
      if (!lagging || now() - startedAt + LATEST_LAG_POLL_MS > LATEST_LAG_DEADLINE_MS)
        throw new Error(mismatch);
      lagged = true;
      await wait(LATEST_LAG_POLL_MS);
    }
    const embeds = `embeds ${/^\s*version='([^']+)'$/m.exec(installer)[1]}`;
    return lagged
      ? `${embeds} after latest lagged for ${Math.round((now() - startedAt) / 1000)}s`
      : embeds;
  });
  if (!fetched) return finish();

  const installed = await check('install', async () => {
    const result = spawnSync('sh', ['-s', '--', '--prefix', prefix, '--no-setup'], {
      input: installer,
      env: acquisitionEnv,
      cwd: root,
      encoding: 'utf8',
      timeout: 300_000,
    });
    if (result.error) throw result.error;
    if (githubToken && `${result.stdout}${result.stderr}`.includes(githubToken))
      throw new Error('Acquisition credential appeared in installer output');
    if (result.status !== 0)
      throw new Error(`the installer exited ${result.status}: ${oneLine(redact(result.stderr))}`);
  });
  if (!installed) return finish();

  const cliVersion = /^\s*version='([^']+)'$/m.exec(installer)[1];
  const selected = await check('PATH selects the installed tmt', async () => {
    const found = findOnPath('tmt', env.PATH);
    if (!found || resolved(found) !== resolved(binary)) {
      throw new Error(`PATH selects ${found ?? 'no tmt'}, not ${binary}`);
    }
  });
  if (!selected) return finish();
  if (
    !(await check('installed version', async () => {
      inspect(binary);
      const actual = tmt(['--version']).trim();
      if (actual !== cliVersion) throw new Error(`tmt --version is ${actual}, not ${cliVersion}`);
      return actual;
    }))
  )
    return finish();

  if (isCli) {
    if (
      !(await check('managed skills', async () => {
        const expected = skillsOf(path.join(source, 'skills'));
        const actual = skillsOf(path.join(home, '.agents', 'skills'));
        const names = (skills) => [...skills.keys()].join(', ') || 'none';
        if (names(expected) !== names(actual)) {
          throw new Error(
            `installed skills are ${names(actual)}, the release has ${names(expected)}`
          );
        }
        for (const [name, text] of expected) {
          if (actual.get(name) !== text) throw new Error(`${name}/SKILL.md differs from ${tag}`);
        }
        return names(actual);
      }))
    )
      return finish();
    await check('tmt upgrade', async () => {
      const stdout = tmt(['upgrade', '--channel', 'alpha', '--to', version, '--json'], {
        acquire: true,
      });
      const report = JSON.parse(stdout);
      inspect(binary);
      if (resolved(report.executable) !== resolved(binary)) {
        throw new Error(`it upgraded ${report.executable}, not ${binary}`);
      }
      if (report.pathWarning) throw new Error(`PATH warning: ${report.pathWarning}`);
      if (report.skills?.conflicts?.length) throw new Error('skill conflicts were reported');
      if (report.version === version && typeof report.changed === 'boolean')
        return report.changed ? `${version} exact selection verified` : `${version} is current`;
      throw new Error(`it reports ${report.version} (changed: ${report.changed}), not ${version}`);
    });
    return finish();
  }

  if (product === 'driver-herdr') {
    if (
      !(await check('current public CLI', async () => {
        const report = JSON.parse(
          tmt(['upgrade', '--channel', 'alpha', '--to', cliVersion, '--json'], { acquire: true })
        );
        inspect(binary);
        if (
          resolved(report.executable) !== resolved(binary) ||
          report.pathWarning ||
          report.version !== cliVersion ||
          !isAlphaVersion(report.version) ||
          report.skills?.conflicts?.length
        )
          throw new Error('Public CLI upgrade selected an unexpected installation');
        return report.version;
      }))
    )
      return finish();
    await check('driver public archive and approval', async () => {
      // #1084 owns named driver acquisition. Exercise today's supported path approval surface.
      const { selectNativeArtifact, withNativeArtifact } =
        await import('./native-artifact-policy.mjs');
      if (!target) throw new Error('Driver public smoke requires a target');
      const archiveName = `tmt-driver-herdr-${target}.tar.gz`;
      const directory = path.join(root, 'driver assets');
      mkdirSync(directory);
      const manifest = path.join(directory, 'dist-manifest.json');
      const archive = path.join(directory, archiveName);
      const url = `https://github.com/${repository}/releases/download/${tag}/`;
      writeFileSync(manifest, await download(`${url}dist-manifest.json`, 4 * 1024 * 1024), {
        flag: 'wx',
      });
      writeFileSync(archive, await download(`${url}${archiveName}`, 64 * 1024 * 1024), {
        flag: 'wx',
      });
      const metadata = selectNativeArtifact(manifest, archive, target, product, { release: true });
      if (metadata.version !== version)
        throw new Error(`Driver manifest version is ${metadata.version}, not ${version}`);
      await withNativeArtifact(archive, metadata, async (extracted) => {
        const executable = path.join(extracted, 'tmt-driver-herdr');
        inspect(executable);
        const report = JSON.parse(tmt(['driver', 'install', executable, '--yes', '--json']));
        if (report.approved?.name !== 'herdr' || report.approved?.version !== version)
          throw new Error('Driver approval did not record the published capabilities');
        const listed = JSON.parse(tmt(['driver', 'ls', '--json'])).drivers.find(
          (driver) => driver.name === 'herdr'
        );
        if (
          listed?.state !== 'ok' ||
          listed?.version !== version ||
          listed?.sha256 !== report.approved.sha256
        )
          throw new Error('Durable driver approval differs from the public archive');
      });
      return version;
    });
    return finish();
  }

  const extensionPrefix = path.join(root, 'extension prefix');
  const extensionInstalled = await check(`${product} install`, async () => {
    const report = JSON.parse(
      tmt(
        [
          'extension',
          'install',
          product,
          '--yes',
          '--json',
          '--channel',
          'alpha',
          '--to',
          version,
          '--prefix',
          extensionPrefix,
        ],
        { timeoutMs: 300_000, acquire: true }
      )
    );
    if (report.extension !== product)
      throw new Error(`it installed ${report.extension}, not ${product}`);
    if (report.version !== version)
      throw new Error(`it installed ${report.version}, not ${version}`);
    inspect(path.join(extensionPrefix, 'bin', `tmt-${product}`));
    return version;
  });
  if (!extensionInstalled) return finish();
  const listed = await check(`${product} list`, async () => {
    const { extensions } = JSON.parse(
      tmt(['extension', 'list', '--json', '--prefix', extensionPrefix])
    );
    const listed = extensions.find(({ name }) => name === product);
    if (listed?.version !== version)
      throw new Error(`the list reports ${listed?.version}, not ${version}`);
    if (existsSync(path.join(extensionPrefix, 'bin', 'tmt'))) {
      throw new Error('an extension install must not create the CLI link');
    }
    return listed.version;
  });
  if (listed && product === 'colab') {
    await check('colab embedded app', async () => {
      const executable = realpathSync(path.join(extensionPrefix, 'bin', 'tmt-colab'));
      await verifyColab({
        executable,
        tmtExecutable: binary,
        version,
        notices: readFileSync(
          path.join(path.dirname(executable), 'THIRD-PARTY-NOTICES.txt'),
          'utf8'
        ),
      });
      return 'relocated embedded app/assets and combined notices; socket cleaned up';
    });
  }
  return finish();
}

/** Markdown for the run summary. */
export function renderSmokeSummary({ tag, target, results }) {
  const lines = [`### Public install of \`${tag}\` (${target})`, ''];
  for (const { check, ok, reason, detail } of results) {
    lines.push(`- ${ok ? 'passed' : 'FAILED'} ${check}${reason ? `: ${reason}` : ''}`);
    if (detail) lines.push('', ...detail.split('\n').map((line) => `    ${line}`), '');
  }
  return `${lines.join('\n')}\n`;
}

async function main(argv, environment) {
  const { values } = parseArgs({
    args: argv,
    options: {
      product: { type: 'string' },
      tag: { type: 'string' },
      source: { type: 'string' },
      target: { type: 'string', default: nativeHostTarget() },
      'result-file': { type: 'string', default: '' },
    },
  });
  for (const name of ['product', 'tag', 'source']) {
    if (!values[name]) throw new Error(`--${name} is required.`);
  }
  const version = versionOfTag(values.tag, values.product);
  if (!isAlphaVersion(version)) throw new Error(`${values.tag} is not an alpha release.`);
  const map = parseComponentMap(readFileSync(COMPONENTS, 'utf8'));
  if (!isProductReleased(map, values.product)) {
    throw new Error(
      `${values.product} is not released (release: false), so there is nothing to install.`
    );
  }
  const repository = environment.GITHUB_REPOSITORY;
  if (!repository) throw new Error('GITHUB_REPOSITORY is not set.');
  assertNativeTarget(values.target, 'Public install requires a matching verification process');
  const root = realpathSync(mkdtempSync(path.join(os.tmpdir(), 'tmt public install ')));
  let results;
  try {
    results = await smokeRelease({
      product: values.product,
      tag: values.tag,
      source: path.resolve(values.source),
      repository,
      root,
      githubToken: environment.GITHUB_TOKEN,
      target: values.target,
    });
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
  const summary = renderSmokeSummary({ tag: values.tag, target: values.target, results });
  process.stderr.write(summary);
  if (environment.GITHUB_STEP_SUMMARY) appendFileSync(environment.GITHUB_STEP_SUMMARY, summary);
  if (values['result-file']) {
    writeFileSync(
      values['result-file'],
      JSON.stringify({
        product: values.product,
        tag: values.tag,
        target: values.target,
        runAttempt: Number(environment.GITHUB_RUN_ATTEMPT ?? '1'),
        failed: results.filter(({ ok }) => !ok).map(({ ok: _ok, ...failure }) => failure),
      })
    );
  }
  if (results.some(({ ok }) => !ok)) process.exitCode = 1;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  main(process.argv.slice(2), process.env).catch((error) => {
    const message = process.env.GITHUB_TOKEN
      ? String(error.message).replaceAll(process.env.GITHUB_TOKEN, '[REDACTED]')
      : error.message;
    process.stderr.write(`${message}\n`);
    process.exitCode = 1;
  });
}
