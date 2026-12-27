// Imported only by the owner Design intake. Never evaluate a package in chrome.
import {
  USER_LIBRARY_BYTES,
  validUserLibraryAlias,
} from '../../../../../design/systems/compiler.mjs';
import { parse, type Identifier, type Literal } from 'acorn';
import { parse as lex } from 'es-module-lexer/minimal/js';

const externals = new Set(['react', 'react-dom', 'react/jsx-runtime']);
/** An allowlisted peer module as esm.sh names it inside a bundle (#8033): its package and caret range. */
const PEER_IMPORT =
  /^\/(@emotion\/(?:react|styled))@(\^(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)(?:-[a-zA-Z0-9-]+(?:\.[a-zA-Z0-9-]+)*)?)\?external=react&target=es2022$/;

/** The module a lowered import reads from the frame's map: an external, or a peer's package. */
function moduleKey(specifier: string): string | undefined {
  if (externals.has(specifier)) return specifier;
  return PEER_IMPORT.exec(specifier)?.[1];
}

/**
 * The allowlisted peers a package imports (#8033), each with the caret range it asks for. One
 * package imported under two ranges is refused: the frame holds one instance of each peer.
 */
export function libraryPeers(source: string): { package: string; range: string }[] {
  const [imports] = lex(source);
  const peers = new Map<string, string>();
  for (const entry of imports) {
    const match = typeof entry.n === 'string' ? PEER_IMPORT.exec(entry.n) : null;
    if (!match) continue;
    const known = peers.get(match[1]!);
    requireSource(
      known === undefined || known === match[2],
      'The package asks for one peer under two ranges.',
    );
    peers.set(match[1]!, match[2]!);
  }
  return [...peers].map(([name, range]) => ({ package: name, range }));
}
const runtime = '__tmtLibraryRuntime';
const bytes = (text: string) => new TextEncoder().encode(text).byteLength;
const identifier = (node: Identifier | Literal) =>
  node.type === 'Identifier' ? node.name : String(node.value);

function requireSource(condition: unknown, message: string): asserts condition {
  if (!condition) throw new Error(message);
}

/** A strict classic-script factory with one frozen namespace and no module loader. */
export function lowerUserLibrary(source: string, alias: string): string {
  requireSource(validUserLibraryAlias(alias), 'Use a unique lowercase library name.');
  requireSource(bytes(source) <= USER_LIBRARY_BYTES, 'The package exceeds the library byte limit.');
  requireSource(!source.includes(runtime), 'The package uses a reserved library binding.');
  const [imports, exports] = lex(source);
  requireSource(
    imports.every(
      (entry) =>
        entry.t === 1 &&
        entry.a === -1 &&
        typeof entry.n === 'string' &&
        moduleKey(entry.n) !== undefined &&
        source.slice(entry.ss, entry.ss + 6) === 'import',
    ),
    'The package imports an unsupported dependency or uses unsupported module syntax.',
  );
  const removals: [number, number][] = [];
  const directives: [number, number][] = [];
  const tree = parse(source, {
    ecmaVersion: 2022,
    sourceType: 'module',
    onComment(_block, text, start, end) {
      if (/^\s*[#@]\s*source(?:Mapping)?URL\s*=/.test(text)) directives.push([start, end]);
    },
  });
  const bindings: string[] = [];
  const statements = tree.body.filter((node) => node.type === 'ImportDeclaration');
  requireSource(statements.length === imports.length, 'The package must have one entry module.');
  for (const [index, node] of statements.entries()) {
    const entry = imports[index]!;
    requireSource(
      node.start === entry.ss &&
        (node.end === entry.se || (node.end === entry.se + 1 && source[entry.se] === ';')),
      'The package has an unsupported import declaration.',
    );
    // An import with no bindings only loads a module the frame already holds: it is dropped.
    const namespace = runtime + '[' + JSON.stringify(moduleKey(entry.n!)) + ']';
    for (const spec of node.specifiers) {
      const member =
        spec.type === 'ImportNamespaceSpecifier'
          ? ''
          : '[' +
            JSON.stringify(
              spec.type === 'ImportSpecifier' ? identifier(spec.imported) : 'default',
            ) +
            ']';
      bindings.push('const ' + spec.local.name + '=' + namespace + member + ';');
    }
    removals.push([entry.ss, node.end]);
  }

  const declarations = tree.body.filter((node) => node.type.startsWith('Export'));
  const list = tree.body.at(-1);
  requireSource(
    declarations.length === 1 &&
      list?.type === 'ExportNamedDeclaration' &&
      !list.declaration &&
      !list.source &&
      list.specifiers.length > 0 &&
      list.specifiers.length === exports.length,
    'The package must end with one local export list.',
  );
  const getters = list.specifiers.map((spec, index) => {
    const entry = exports[index]!;
    const key = identifier(spec.exported);
    requireSource(
      identifier(spec.local) === entry.ln &&
        key === entry.n &&
        spec.local.start === entry.ls &&
        spec.exported.start === entry.s,
      'The package has an unsupported export declaration.',
    );
    return 'get [' + JSON.stringify(key) + '](){return ' + entry.ln + ';}';
  });
  removals.push([list.start, list.end]);
  for (const [start, end] of directives)
    if (!removals.some(([left, right]) => left <= start && end <= right))
      removals.push([start, end]);
  let body = source;
  for (const [start, end] of removals.sort((a, b) => b[0] - a[0]))
    body = body.slice(0, start) + '\n' + body.slice(end);
  const script =
    '(function(' +
    runtime +
    '){"use strict";\n' +
    bindings.join('\n') +
    '\n' +
    body +
    '\nreturn {__proto__:null,' +
    getters.join(',') +
    '};\n})';
  requireSource(
    bytes(script) <= USER_LIBRARY_BYTES && !/<!--|<script|<\/script/i.test(script),
    'The package cannot be embedded as a bounded classic script.',
  );
  // The lexer does not report top-level await. Parse the strict classic result without executing it.
  try {
    parse(script, { ecmaVersion: 2022, sourceType: 'script' });
  } catch {
    throw new Error('The package needs unsupported asynchronous or invalid classic syntax.');
  }
  return script;
}
