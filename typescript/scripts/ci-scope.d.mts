import type { CargoWorkspace } from './cargo-workspace.mjs';
/** The Cargo workspace plus, when the map has a Go-built CLI, its Go tmt closure. */
export type ReleaseWorkspace = CargoWorkspace & {
  readonly goSources?: Readonly<Record<string, GoTmtSources>>;
};
export interface CiAreas {
  readonly native: boolean;
}

export interface ComponentMap {
  readonly components: readonly {
    readonly name: string;
    readonly package?: string;
    /** The CLI's Go tmt release-closure inputs (#6938). */
    readonly go?: {
      readonly platforms: readonly string[];
      readonly files: readonly string[];
      /** The archive's Go executables; ./cmd/tmt alone in snapshots that predate #7485. */
      readonly commands: readonly string[];
      readonly cargoCompanions: readonly string[];
      readonly closureOnly: readonly string[];
    };
    readonly skills?: boolean;
    readonly release?: boolean;
    readonly releaseStatus?: 'never' | 'parked';
    readonly bootstrapSha?: string;
    readonly initialVersion?: string;
    readonly requiresCliSha?: string;
    readonly messageProtocols?: readonly number[];
    readonly uses?: readonly {
      feature: string;
      label: string;
      extension: string;
      requires: string;
    }[];
    readonly predecessor?: string;
    readonly releaseConsumers: readonly string[];
    readonly owns: readonly string[];
    readonly excludes: readonly string[];
    readonly migrations: readonly string[];
    readonly selectedBy: readonly { readonly glob: string; readonly pattern: RegExp }[];
    readonly scopedChecks?: {
      readonly nativeTests: readonly string[];
      readonly e2eFiles: readonly string[];
      readonly unitTests: boolean;
    };
    readonly neverShippedPaths: readonly {
      readonly root: string;
      readonly reason: string;
      readonly testOnlyReferences: readonly { readonly file: string; readonly reason: string }[];
    }[];
    readonly generatedInputs: readonly {
      readonly includeSite: string;
      readonly expression: string;
      readonly generator: string;
      readonly generatorBlob: string;
      readonly buildScript: string;
      readonly variable: string;
      readonly inputDirectory: string;
      readonly packageRoot: string;
      readonly releaseScript: string;
      readonly reason: string;
    }[];
  }[];
  readonly rules: readonly {
    readonly id: string;
    readonly why: string;
    readonly consumers: readonly ('native' | 'tooling')[];
    readonly globs: readonly string[];
    readonly patterns: readonly RegExp[];
  }[];
  /** Which whole test packages a light merge group runs (#9238). */
  readonly queueRules: readonly {
    readonly id: string;
    readonly why: string;
    readonly tests: readonly QueueTests[];
    readonly globs: readonly string[];
    readonly patterns: readonly RegExp[];
  }[];
  readonly digest: string;
}

export type QueueTests = 'go' | 'release' | 'workspace';
export const MERGE_QUEUE_SETTING: string;
export const QUEUE_JOB_NAMES: readonly string[];
export function isLightQueue(text: string): boolean;
export function mainQueueIsLight(git: (args: string[]) => string): boolean;
export function selectQueueTests(
  paths: readonly string[],
  map?: ComponentMap
): Map<QueueTests, { path: string; rule: string }>;

export interface CiSelectionRow extends CiAreas {
  readonly path: string;
  readonly owner: string;
  readonly rule: string;
  readonly why: string;
  /** Set on a path whose rule selects the tooling tests alone. */
  readonly tooling?: boolean;
}

export interface CiSelection {
  readonly paths: readonly string[];
  readonly rows: readonly CiSelectionRow[];
  readonly areas: CiAreas;
  readonly nativeScope: string;
  readonly digest: string;
}

export interface NativeJobResults {
  readonly nativeProcess: string;
  readonly unitTests: string;
  readonly e2eShard1: string;
  readonly e2eShard2: string;
  readonly e2eShard3: string;
  readonly runtimeBuild: string;
  readonly packedInstall: string;
  readonly macosRuntimeBuild: string;
  readonly macosPackedInstall: string;
}

export interface E2eShardResults {
  readonly e2eShard1: string;
  readonly e2eShard2: string;
  readonly e2eShard3: string;
}

export function globToRegExp(glob: string): RegExp;
export function parseComponentMap(text: string, options?: { historical?: boolean }): ComponentMap;
export function releasedComponentNamesOfPath(
  path: string,
  map: ComponentMap,
  workspace?: ReleaseWorkspace,
  only?: string
): Set<string>;
export function isReleased(map: ComponentMap, name: string): boolean;
export function componentMap(): ComponentMap;
export function ownerOf(path: string, map?: ComponentMap): string;
/** Released roots and build closure (Cargo, or the CLI's Go tmt); fixtures may omit workspace. */
export function releasedComponentsForPath(
  path: string,
  map?: ComponentMap,
  workspace?: ReleaseWorkspace,
  only?: string
): ComponentMap['components'];
export function explainCiSelection(
  paths: readonly string[],
  map?: ComponentMap
): readonly CiSelectionRow[];
export function selectCiAreas(paths: readonly string[], map?: ComponentMap): CiAreas;
export function selectColabHarness(paths: readonly string[], map?: ComponentMap): boolean;
export function selectColabApp(
  paths: readonly string[],
  map?: ComponentMap,
  lockfileAffectsApp?: () => boolean
): boolean;
export function colabAppLockfilesDiffer(...texts: string[]): boolean;
export function selectColabServed(paths: readonly string[], selectApp?: () => boolean): boolean;
export interface GoTmtSources {
  readonly packages: readonly string[];
  readonly embedded: readonly string[];
}
export function colabSharedInputs(root?: string): Set<string>;
export function selectsColabFull(
  path: string,
  map?: ComponentMap,
  inputs?: ReadonlySet<string> | null
): boolean;
export interface ColabSpecGraph {
  readonly specs: ReadonlyMap<string, ReadonlySet<string>>;
  readonly sources: ReadonlyMap<string, ReadonlySet<string>>;
  readonly shared: ReadonlySet<string>;
  readonly acceptance: ReadonlySet<string>;
  readonly exists: (path: string) => 'file' | 'directory' | undefined;
}
export function colabSpecGraph(root?: string): ColabSpecGraph;
export function colabSpecsForPath(path: string, graph?: ColabSpecGraph | null): string[] | null;
export function splitColabSpecChanges(
  paths: readonly string[],
  graph?: ColabSpecGraph | null
): { specs: string[]; rest: string[] };
export function unaffectedColabSpecs(
  paths: readonly string[],
  map?: ComponentMap,
  graph?: ColabSpecGraph | null
): string[];
export function selectColabAcceptance(
  paths: readonly string[],
  map?: ComponentMap,
  tmtSources?: () => GoTmtSources | null
): boolean;
export function readGoTmtSources(
  cwd: string,
  run?: (
    command: string,
    args: readonly string[],
    options: { cwd: string; env: NodeJS.ProcessEnv; timeoutMs: number }
  ) => string,
  /** Release platforms (GOOS/GOARCH) read offline and unioned; absent reads the host. */
  platforms?: readonly string[],
  /** The Go packages built; ./cmd/tmt when absent. */
  commands?: readonly string[],
  /** The Go build tags; nativecompat, as released, when absent. */
  tags?: string
): GoTmtSources;
export function goTmtSourcesInclude(closure: GoTmtSources, path: string): boolean;
export function selectColabChrome(paths: readonly string[], map?: ComponentMap): boolean;
export function selectColabPowerCut(paths: readonly string[]): boolean;
export function selectColabContainer(paths: readonly string[], root?: string): boolean;
export function selectBrowserUi(
  paths: readonly string[],
  workflowAffects?: () => boolean
): boolean;
export function browserUiWorkflowChanged(before: string, after: string): boolean;
export interface E2eImageSources {
  readonly packages: readonly string[];
  readonly embedded: readonly string[];
}
export function e2eImageCommands(root?: string): string[];
export function readE2eImageSources(root?: string): E2eImageSources;
export function checkE2eImageSources(
  root?: string,
  list?: (root: string) => readonly string[]
): number;
export function readColabAcceptanceSources(
  root?: string,
  run?: (
    command: string,
    args: string[],
    options: { env: Record<string, string | undefined> }
  ) => string
): GoTmtSources;
export function listE2eImagePackages(
  root?: string,
  run?: (
    command: string,
    args: string[],
    options: { env: Record<string, string | undefined> }
  ) => string
): string[];
export function selectDockerE2e(
  paths: readonly string[],
  map?: ComponentMap,
  readSources?: () => E2eImageSources,
  exists?: (path: string) => boolean
): boolean;
export function selectWireContracts(paths: readonly string[]): boolean;
export function selectNativeNotices(paths: readonly string[]): boolean;
export function selectNativeScope(paths: readonly string[], map?: ComponentMap): string;
export function scopedChecks(
  scope: string,
  map?: ComponentMap
): {
  readonly nativeTests: readonly string[];
  readonly e2eFiles: readonly string[];
  readonly unitTests: boolean;
};
export function nativeGatePasses(
  scope: string,
  results: NativeJobResults,
  macos: string,
  map?: ComponentMap,
  dockerE2e?: string
): boolean;
export function e2eGatePasses(
  scope: string,
  results: E2eShardResults,
  map?: ComponentMap,
  dockerE2e?: string
): boolean;
export function processGatePasses(
  scope: string,
  results: readonly string[],
  map?: ComponentMap
): boolean;
export function renderSelectionEvidence(input: {
  readonly base: string;
  readonly head: string;
  readonly rows: readonly CiSelectionRow[];
  readonly areas: CiAreas;
  readonly digest: string;
  readonly nativeScope?: string;
  readonly range?: '..' | '...';
}): string;
export function readChangedCiSelection(
  base: string,
  head: string,
  cwd: string,
  range?: '..' | '...'
): CiSelection;
export function readChangedCiAreas(base: string, head: string, cwd: string): CiAreas;
export function runCiScope(
  args: readonly string[],
  io: {
    readonly cwd: string;
    readonly stdout: { write(text: string): unknown };
    readonly stderr: { write(text: string): unknown };
    readonly summaryFile?: string;
    readonly env?: Readonly<Record<string, string | undefined>>;
    readonly request?: MainVerificationRequest;
    readonly parseLockfiles?: (
      texts: readonly string[]
    ) => Pick<
      import('node:child_process').SpawnSyncReturns<string>,
      'status' | 'signal' | 'stdout' | 'stderr' | 'error'
    >;
    readonly readTmtSources?: (cwd: string) => GoTmtSources;
  }
): void;
export function ciGatePasses(selected: string, results: readonly string[]): boolean;
export const PROCESS_JOBS: readonly ['build', 'shard1', 'shard2', 'shard3'];
export interface MainVerificationContext {
  readonly repository?: string;
  readonly eventName?: string;
  readonly ref?: string;
  readonly sha?: string;
  readonly runId?: string;
  readonly runAttempt?: string;
  readonly needs?: unknown;
}
export type MainVerificationRequest = (
  route: string,
  method?: 'GET' | 'POST',
  body?: string
) => unknown;
export const MAIN_FULL_JOBS: readonly string[];
/** The `Go tests` matrix shards, in workflow order. */
export const GO_TEST_SHARDS: readonly string[];
export function mainFullGatePasses(context: MainVerificationContext, needs: unknown): boolean;
export function notifyMainFullFailure(
  context: MainVerificationContext,
  request: MainVerificationRequest,
  options?: { sleep?: (milliseconds: number) => void }
): { readonly created: boolean; readonly commentId: number };
export const COLAB_CORE_ONLY_GO: readonly string[];
export function isColabCoreOnlyGo(path: string): boolean;
export function selectColabSmoke(
  paths: readonly string[],
  map?: unknown,
  tmtSources?: () => unknown
): boolean;
export function selectColabWorker(paths: readonly string[]): boolean;
