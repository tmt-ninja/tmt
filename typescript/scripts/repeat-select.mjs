/**
 * Which tests a pull request adds or changes (#8939), one by one. A changed helper is followed to
 * the tests of its own file (TypeScript) or package (Go) that name it, unless they are more than
 * HELPER_TESTS: ten runs are for changed tests, and the ordinary shards run the others. What cannot
 * be followed is reported by name, never guessed. Only tests that can start real programs count.
 */
import { posix } from 'node:path';
import ts from 'typescript';

export const HELPER_TESTS = 5;
const wideHelper = (names, count) => `${names.join(', ')} (${count} tests use it)`;

const TS_TEST = /^typescript\/test\/tooling\/.*\.test\.ts$/;
const TS_HELPER = /^typescript\/test\/(?:support|tooling)\//;
const GO_TEST = /^go\/.*_test\.go$/;
/** The packages Go tests share. The workflow's `paths` must name the same, which a test checks. */
const GO_HELPER_DIRS = ['testkit', 'testutil', 'testsupport', 'tmuxtest', 'clitest'];
export const GO_HELPER_PATHS = [
  ...GO_HELPER_DIRS.map((name) => `go/**/${name}/**`),
  'go/test/fixtures/**',
];
const GO_HELPER = new RegExp(`^go/(?:(?:.*/)?(?:${GO_HELPER_DIRS.join('|')})/|test/fixtures/)`);

/** New-side line numbers per file of a `git diff -U0`; a pure removal marks both neighbours. */
export function changedLines(diff) {
  const files = new Map();
  let lines;
  for (const line of diff.split('\n')) {
    if (line.startsWith('+++ ')) {
      lines = line === '+++ /dev/null' ? undefined : new Set();
      if (lines) files.set(line.slice('+++ b/'.length), lines);
      continue;
    }
    const hunk = /^@@ -\S+ \+(\d+)(?:,(\d+))? @@/.exec(line);
    if (!hunk || !lines) continue;
    const start = Number(hunk[1]);
    const count = Number(hunk[2] ?? 1);
    for (let n = start; n < start + Math.max(count, 2 - count * 2); n += 1) lines.add(n);
  }
  return files;
}

const escape = (text) => text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
/** `%s`, `$name` and `${...}` stand for whatever the row or template puts there. */
const titlePattern = (text) =>
  text
    .split(/(%[sdifjo#$]|\$[A-Za-z_][\w.]*)/)
    .map((part, index) => (index % 2 ? '.*' : escape(part)))
    .join('');

function title(node) {
  if (!node) return undefined;
  if (ts.isStringLiteralLike(node)) return titlePattern(node.text);
  if (ts.isTemplateExpression(node))
    return [node.head, ...node.templateSpans.map((span) => span.literal)]
      .map((part) => titlePattern(part.text))
      .join('.*');
  return undefined;
}

/** `it`, `test` or `describe` behind any `.skip`, `.each(rows)` or ``.each`table` `` chain. */
function rootName(node) {
  while (node) {
    if (ts.isIdentifier(node)) return node.text;
    if (ts.isTaggedTemplateExpression(node)) node = node.tag;
    else node = node.expression;
  }
  return undefined;
}

function identifiers(node) {
  const names = new Set();
  const visit = (child) => {
    if (ts.isIdentifier(child)) names.add(child.text);
    ts.forEachChild(child, visit);
  };
  visit(node);
  return names;
}

/** Changed tests of one test file as `-t` patterns, and the changed helpers no test names. */
export function selectTsTests(source, lines) {
  const file = ts.createSourceFile('test.ts', source, ts.ScriptTarget.Latest, true);
  const lineOf = (position) => file.getLineAndCharacterOfPosition(position).line + 1;
  const touched = (node) => {
    for (let n = lineOf(node.getStart(file)); n <= lineOf(node.end); n += 1)
      if (lines.has(n)) return true;
    return false;
  };
  const tests = [];
  const helpers = [];
  const hooks = [];
  const walk = (statements, suites) => {
    for (const statement of statements) {
      if (ts.isImportDeclaration(statement)) continue;
      const call =
        ts.isExpressionStatement(statement) && ts.isCallExpression(statement.expression)
          ? statement.expression
          : undefined;
      const kind = call && rootName(call.expression);
      const body = call?.arguments.find(
        (argument) => ts.isArrowFunction(argument) || ts.isFunctionExpression(argument)
      );
      if (kind === 'describe' && body && ts.isBlock(body.body)) {
        walk(body.body.statements, [
          ...suites,
          { node: statement, name: title(call.arguments[0]) },
        ]);
      } else if (kind === 'it' || kind === 'test') {
        tests.push({
          node: statement,
          suites,
          name: title(call.arguments[0]),
          line: lineOf(statement.getStart(file)),
        });
      } else {
        const declared = ts.isVariableStatement(statement)
          ? statement.declarationList.declarations.flatMap((entry) => [...identifiers(entry.name)])
          : statement.name
            ? [statement.name.text]
            : [];
        (declared.length ? helpers : hooks).push({ node: statement, suites, declared });
      }
    }
  };
  walk(file.statements, []);

  const picked = new Set(tests.filter((test) => touched(test.node)));
  const untraced = [];
  const wide = [];
  const follow = (declared, users) => {
    const reached = new Set(users);
    if (reached.size > HELPER_TESTS) wide.push(wideHelper(declared, reached.size));
    else for (const test of reached) picked.add(test);
  };
  const within = (suites) => (test) =>
    suites.every((suite, index) => test.suites[index]?.node === suite.node);
  // A hook or other bare statement applies to every test of its suite.
  for (const hook of hooks.filter((entry) => touched(entry.node)))
    follow([`line ${lineOf(hook.node.getStart(file))}`], tests.filter(within(hook.suites)));
  for (const changed of helpers.filter((entry) => touched(entry.node))) {
    const names = new Set(changed.declared);
    for (let grew = true; grew;) {
      grew = false;
      for (const helper of helpers)
        if (
          helper.declared.some((name) => !names.has(name)) &&
          [...identifiers(helper.node)].some((name) => names.has(name))
        ) {
          helper.declared.forEach((name) => names.add(name));
          grew = true;
        }
    }
    const users = tests.filter((test) => [...identifiers(test.node)].some((n) => names.has(n)));
    const hooked = hooks.filter((hook) => [...identifiers(hook.node)].some((n) => names.has(n)));
    for (const hook of hooked) users.push(...tests.filter(within(hook.suites)));
    if (!users.length) untraced.push(changed.declared.join(', '));
    follow(changed.declared, users);
  }
  const selected = [];
  for (const test of picked) {
    const parts = [...test.suites.map((suite) => suite.name), test.name];
    if (parts.includes(undefined)) untraced.push(`test at line ${test.line} (computed title)`);
    // Vitest matches `-t` against the titles joined like this.
    else selected.push({ line: test.line, pattern: `^${parts.join(' > ')}$` });
  }
  return { tests: selected.sort((a, b) => a.line - b.line), untraced, wide };
}

/** gofmt puts every top-level declaration at column 0 and closes a block with `}` or `)` there. */
export function goDeclarations(source) {
  const declarations = [];
  const lines = source.split('\n');
  for (let index = 0; index < lines.length; index += 1) {
    const head = /^(func|var|type|const)\b\s*(?:\([^)]*\)\s*)?(\w*)/.exec(lines[index]);
    if (!head) continue;
    let end = index;
    if (/[({]\s*$/.test(lines[index]))
      while (end + 1 < lines.length && !/^[})]/.test(lines[end])) end += 1;
    const text = lines.slice(index, end + 1).join('\n');
    const grouped = head[2] === '';
    const names = grouped ? [...text.matchAll(/^\t(\w+)/gm)].map((match) => match[1]) : [head[2]];
    declarations.push({
      names,
      text,
      start: index + 1,
      end: end + 1,
      test: head[1] === 'func' && /^Test(?![a-z])\w*$/.test(head[2]) && head[2] !== 'TestMain',
    });
    index = end;
  }
  return declarations;
}

const names = (text) => new Set(text.match(/\b[A-Za-z_]\w*\b/g) ?? []);

/** `files` are the package's `_test.go` sources as `{ path, source }`. */
export function selectGoTests(files, changed) {
  const all = files.flatMap(({ path, source }) =>
    goDeclarations(source).map((declaration) => ({ ...declaration, path }))
  );
  const picked = new Set();
  const untraced = [];
  const wide = [];
  for (const declaration of all) {
    const lines = changed.get(declaration.path);
    if (!lines) continue;
    if (![...lines].some((n) => n >= declaration.start && n <= declaration.end)) continue;
    if (declaration.test) {
      picked.add(declaration.names[0]);
      continue;
    }
    const reached = new Set([declaration]);
    for (let grew = true; grew;) {
      grew = false;
      const wanted = new Set([...reached].filter((d) => !d.test).flatMap((d) => d.names));
      for (const other of all)
        if (!reached.has(other) && [...names(other.text)].some((name) => wanted.has(name))) {
          reached.add(other);
          grew = true;
        }
    }
    const tests = [...reached].filter((entry) => entry.test);
    // TestMain runs around every test of the package; naming all of them would be a whole package.
    if (!tests.length) untraced.push(declaration.names.join(', '));
    if (tests.length > HELPER_TESTS) wide.push(wideHelper(declaration.names, tests.length));
    else for (const test of tests) picked.add(test.names[0]);
  }
  return { tests: [...picked].sort(), untraced, wide };
}

const STARTS_TS = /['"](?:node:)?child_process['"]/;
const STARTS_GO = /"os\/exec"|\bos\.StartProcess\b|\/(?:testkit|tmuxtest|clitest)"/;

/** A test file starts programs when it, or a relative import of it, reaches child_process. */
export function startsPrograms(path, read) {
  const seen = new Set();
  const queue = [path];
  while (queue.length) {
    const file = queue.pop();
    if (seen.has(file)) continue;
    seen.add(file);
    const source = read(file);
    if (source === undefined) continue;
    if (STARTS_TS.test(source)) return true;
    for (const [, specifier] of source.matchAll(
      /(?:\bfrom|\bimport\s*\(?)\s*['"](\.[^'"]+)['"]/g
    )) {
      const target = posix.join(posix.dirname(file), specifier);
      queue.push(target, target.replace(/\.js$/, '.ts'));
    }
  }
  return false;
}

/** `read(path)` gives a file of the head, or undefined; `list(dir)` the file names in it. */
export function selectRepeats(diff, { read, list }) {
  const changed = changedLines(diff);
  const selection = { go: [], ts: [], untraced: [], skipped: [] };
  const goDirs = new Set();
  for (const [path, lines] of changed) {
    if (TS_TEST.test(path)) {
      const { tests, untraced, wide } = selectTsTests(read(path), lines);
      selection.skipped.push(...wide.map((name) => `${path}: ${name}`));
      selection.untraced.push(...untraced.map((name) => `${path}: ${name}`));
      if (!tests.length) continue;
      if (startsPrograms(path, read)) selection.ts.push({ file: path, tests });
      else selection.skipped.push(`${path} (starts no program)`);
    } else if (GO_TEST.test(path)) goDirs.add(posix.dirname(path));
    else if (GO_HELPER.test(path) || TS_HELPER.test(path)) selection.untraced.push(path);
  }
  for (const dir of [...goDirs].sort()) {
    const sources = list(dir)
      .filter((name) => name.endsWith('.go'))
      .map((name) => ({ path: `${dir}/${name}`, source: read(`${dir}/${name}`) }));
    const { tests, untraced, wide } = selectGoTests(
      sources.filter((file) => file.path.endsWith('_test.go')),
      changed
    );
    selection.untraced.push(...untraced.map((name) => `${dir}: ${name}`));
    selection.skipped.push(...wide.map((name) => `${dir}: ${name}`));
    if (!tests.length) continue;
    if (sources.some((file) => STARTS_GO.test(file.source))) selection.go.push({ dir, tests });
    else selection.skipped.push(`${dir}: ${tests.join(', ')} (starts no program)`);
  }
  return selection;
}
