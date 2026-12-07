/**
 * What the Digest web view (`/digest/`) reads: the usage report the terminal Digest shows. The
 * types follow the public document of `tmt digest usage report --json` (digest `usage-v1.md`) and
 * the exchange flow of `tmt x flow --json`, and what Digest saved is `tmt digest decisions
 * --report --recompute <interval> --json` (digest `digest-v1.md`); the page depends only on
 * `DigestSource`. The product source reads the owner's browser reads (`x/-/digest/<range>`,
 * `x/-/digest/savings/<range>/<interval>` and `x/-/limits`, contracts/remote-channel-v1.md); the
 * seeded sample lives in `digest-mock.ts` for tests, the gallery and dev only.
 */
import { ownerRead, type OwnerReadAnswer, type OwnerReadReason } from './owner-reads.js';

export const USAGE_RANGES = ['24h', '7d', '30d'] as const;
export type UsageRange = (typeof USAGE_RANGES)[number];

/** The intervals the simulation read admits (#7347); the page starts on 5m. */
export const SIMULATION_INTERVALS = ['2m', '5m', '10m', '15m'] as const;
export type SimulationInterval = (typeof SIMULATION_INTERVALS)[number];
export const DEFAULT_INTERVAL: SimulationInterval = '5m';
const INTERVAL_MS: Record<SimulationInterval, number> = {
  '2m': 120_000,
  '5m': 300_000,
  '10m': 600_000,
  '15m': 900_000,
};

export interface UsageTotals {
  input: number;
  output: number;
  /** Part of `input`, never added to it. */
  cached: number;
}

export interface UsagePoint extends UsageTotals {
  fromMs: number;
  toMs: number;
  /** Core's read coverage of the bucket; absent on older reports. Zero tokens with zero coverage
   * is no data, never a measured zero. */
  coveredMs?: number;
  /** False: the bucket is a lower bound, not an error. */
  complete: boolean;
}

export interface ModelUsage extends UsageTotals {
  modelId: string;
}

export interface UsageSeat {
  id: string;
  /** Null when Core could not resolve the name. */
  name: string | null;
  retired: boolean;
  totals: UsageTotals;
  /** The model families its tokens belong to (`claude`, `gpt`, `other`, `unattributed`). */
  lines: readonly string[];
  /** Core's attribution by model; null when Core attributed none of the total, absent on older
   * reports. The rows may sum to less than `totals`. */
  byModel?: readonly ModelUsage[] | null;
  /** The report's whole-seat estimate. Earlier usage-v1 reports may omit these fields. */
  cost?: UsageCost | null;
  costUnavailable?: readonly string[];
  /** What no model row covers, present only when `byModel` is not null and falls short. */
  unattributed?: UsageTotals;
  /** Hourly for 24h, daily for 7d and 30d, oldest first. */
  series: readonly UsagePoint[];
  coverage: {
    coveredMs: number;
    windowMs: number;
    startsAtMs: number | null;
    complete: boolean;
    gap: boolean;
  };
}

/** A recorded driver's share, independent of allowance windows and model families. */
export interface UsageProvider {
  driver: string;
  totals: UsageTotals;
  seats: readonly string[];
  partialSeats: number;
  inputCost: { usdMicros: number } | null;
  costUnavailable: readonly string[];
}

export interface UsageCost {
  usdMicros: number;
  lowerBound: boolean;
}

interface UsageModelCost {
  modelId: string;
  cost: UsageCost | null;
  costUnavailable: readonly string[];
}

const PRICING_BASIS = 'standard-list';
const isPriceDate = (value: unknown): value is string =>
  typeof value === 'string' && /^\d{4}-\d{2}-\d{2}$/.test(value);

export function pricingVersion(pricing: UsageDocument['pricing']): string | undefined {
  return pricing?.basis === PRICING_BASIS && isPriceDate(pricing.version)
    ? pricing.version
    : undefined;
}

const safeCount = (value: unknown): value is number =>
  typeof value === 'number' && Number.isSafeInteger(value) && value >= 0;

function isTotals(value: unknown): value is UsageTotals {
  const totals = value as Partial<UsageTotals> | null;
  return (
    !!totals &&
    safeCount(totals.input) &&
    safeCount(totals.output) &&
    safeCount(totals.cached) &&
    totals.cached <= totals.input &&
    Number.isSafeInteger(totals.input + totals.output)
  );
}

/** An older or malformed projection is unavailable, never verified empty. */
export function providerRecords(doc: UsageDocument): readonly UsageProvider[] | undefined {
  const rows: unknown = doc.usage.providers;
  if (!Array.isArray(rows)) return undefined;
  const seen = new Set<string>();
  const parsed: UsageProvider[] = [];
  const priced = pricingVersion(doc.pricing) !== undefined;
  for (const value of rows) {
    const row = value as Partial<UsageProvider> | null;
    if (
      !row ||
      typeof row.driver !== 'string' ||
      !/^[a-z][a-z0-9_-]{0,63}$/.test(row.driver) ||
      seen.has(row.driver) ||
      !isTotals(row.totals) ||
      !Array.isArray(row.seats) ||
      !row.seats.every((id) => typeof id === 'string') ||
      !safeCount(row.partialSeats) ||
      row.partialSeats > row.seats.length
    )
      return undefined;
    seen.add(row.driver);
    const reasons = row.costUnavailable;
    const validReasons = isCostReasonList(reasons);
    const validCost = validReasons && reasons.length === 0 && safeCount(row.inputCost?.usdMicros);
    const inputCost = priced && validCost ? { usdMicros: row.inputCost!.usdMicros } : null;
    const costUnavailable = inputCost
      ? []
      : row.inputCost === null && validReasons && reasons.length
        ? reasons
        : [validCost && !priced ? 'pricing_unavailable' : 'cost_evidence_invalid'];
    parsed.push({
      driver: row.driver,
      totals: row.totals,
      seats: row.seats,
      partialSeats: row.partialSeats,
      inputCost,
      costUnavailable,
    });
  }
  return parsed.filter((row) => row.totals.input + row.totals.output > 0);
}

function isCostReasonList(value: unknown): value is string[] {
  return (
    Array.isArray(value) &&
    value.every((reason) => typeof reason === 'string' && /^[a-z_]{1,64}$/.test(reason))
  );
}

function reportedQuote(row: Record<string, unknown>): UsageCost | null {
  const { usdMicros, lowerBound } = record(row.cost);
  return isCostReasonList(row.costUnavailable) &&
    row.costUnavailable.length === 0 &&
    safeCount(usdMicros) &&
    typeof lowerBound === 'boolean'
    ? { usdMicros, lowerBound }
    : null;
}

/** Read the seat total from Digest and preserve reasons even if the amount is unusable. */
export function seatQuote(
  value: unknown,
  pricing: UsageDocument['pricing'],
): { cost: UsageCost | null; reasons: readonly string[] } {
  const row = record(value);
  const cost = reportedQuote(row);
  if (cost && pricingVersion(pricing)) return { cost, reasons: [] };
  const reasons = row.costUnavailable;
  return {
    cost: null,
    reasons:
      isCostReasonList(reasons) && reasons.length > 0
        ? reasons
        : [cost ? 'pricing_unavailable' : 'cost_evidence_invalid'],
  };
}

/** The browser consumes quotes from Digest. A bad or ambiguous row leaves that model unpriced. */
export function modelQuotes(doc: UsageDocument): ReadonlyMap<string, UsageCost | null> {
  const quotes = new Map<string, UsageCost | null>();
  const rows: unknown = doc.usage.models;
  if (!pricingVersion(doc.pricing) || !Array.isArray(rows)) return quotes;
  for (const value of rows) {
    const row = record(value);
    const model = row.modelId;
    if (typeof model !== 'string' || !/^[A-Za-z0-9._-]{1,64}$/.test(model)) continue;
    quotes.set(model, quotes.has(model) ? null : reportedQuote(row));
  }
  return quotes;
}

export interface UsageUnavailable {
  id: string;
  name: string | null;
  retired: boolean;
  reason: string;
  /** Core's reason nothing is sampled, on a `no_evidence` row; a later host may add values. */
  cause?: string;
}

/** One bucket's credit balance, the newest observation among the seats (digest `usage-v1.md`). */
export interface CreditPoint {
  fromMs: number;
  toMs: number;
  /** The provider's decimal text in its credit unit. */
  balance: string;
  observedAtMs: number;
  hasCredits: boolean;
  unlimited: boolean;
  serviceTiers: readonly string[];
}

/**
 * Which of a provider's accounts a limit belongs to, as Core reports it in `rateLimits.account`
 * (#5274): an opaque grouping key, never shown, and a display label, shown as text.
 */
export interface LimitAccount {
  key: string;
  label: string;
}

const ACCOUNT_KEY = /^[0-9a-f]{12}$/;
const ACCOUNT_LABEL = /^[A-Za-z0-9._-]{1,32}$/;

/** The shape Core writes; anything else is no account, so it cannot fold into another's. */
export function isLimitAccount(value: unknown): value is LimitAccount {
  const account = value as Partial<LimitAccount> | null;
  return (
    typeof account?.key === 'string' &&
    ACCOUNT_KEY.test(account.key) &&
    typeof account.label === 'string' &&
    ACCOUNT_LABEL.test(account.label)
  );
}

/** An account window, newest observation wins; windows are never summed. */
export interface LimitWindow {
  /** The driver of the source line, as Core reports it; never inferred from a seat's models. */
  provider: string;
  /** Absent for a provider with one implicit account and for a Core that predates the field. */
  account?: LimitAccount;
  windowMinutes: number;
  resetsAtMs: number;
  usedPercent: number;
  observedAtMs: number;
  /** Null for a stale window. */
  elapsedPercent: number | null;
  paceDeltaPoints: number | null;
  stale: boolean;
  /** The seats that reported it. */
  seats: readonly string[];
}

export interface FlowParty {
  id: string | null;
  name: string | null;
  retired: boolean;
}

export interface FlowPair {
  sender: FlowParty;
  recipient: FlowParty;
  /** `talk`, `reply`, `ack`, `result`; the page counts talk and reply like the terminal. */
  kind: string;
  count: number;
}

/**
 * Percent left of a weekly window sampled over time, from `x/-/limits` (the board's local cache).
 * Without it the page shows the latest window only.
 */
export interface LimitHistory {
  provider: string;
  account?: LimitAccount;
  windowMinutes: number;
  resetsAtMs: number;
  points: readonly { atMs: number; percentLeft: number }[];
}

export interface UsageDocument {
  version: 1;
  observedAtMs: number;
  since: UsageRange;
  /** The window Core read, which the series buckets evenly; null when no identity could be read,
   * absent on older reports. */
  window?: { fromMs: number; toMs: number } | null;
  usage: {
    seats: readonly UsageSeat[];
    /** Absent on older report producers. */
    providers?: readonly UsageProvider[];
    /** Quotes by model as reported by Digest pricing v2. */
    models?: readonly UsageModelCost[];
    providerUnattributed?: UsageTotals;
    unavailable: readonly UsageUnavailable[];
  };
  limits: readonly LimitWindow[];
  /** A line whose seats reported no limits, or an account Core knows without a current window. */
  limitsUnavailable: readonly { line?: string; provider?: string; reason: string }[];
  exchange: { sinceMs: number; observedAtMs: number; pairs: readonly FlowPair[] } | null;
  limitHistory?: readonly LimitHistory[];
  pricing?: { version: string; basis: string; origin: string };
  /** Codex's credit balance over the window; null when no seat observed one, absent on older reports. */
  credits?: { points: readonly CreditPoint[] } | null;
}

export interface AllowanceReport {
  /** Fixed weekly snapshot, independent of the selected usage range. */
  allowance?: UsageDocument;
  allowanceUnavailable?: string;
}

export interface DigestReport extends AllowanceReport {
  range: UsageRange;
  /** Whether this is sample data, not the owner's usage. */
  sample: boolean;
  /** Why the source cannot report; the page then shows only this. */
  unavailable?: string;
  document?: UsageDocument;
  /**
   * What the delivered digests saved over the same range (#6751 D) and its wake-ups recomputed at
   * one interval (#7347): one read, so the ranking and the simulation share their arrivals.
   */
  savings?: SavingsReport;
}

export interface DigestSource {
  /** Range switches reuse this mount's allowance; the minute refresh requests a fresh read. */
  report(
    range: UsageRange,
    signal?: AbortSignal,
    refreshAllowance?: boolean,
    interval?: SimulationInterval,
  ): Promise<DigestReport>;
}

/** What `x/-/digest/<range>` answers: the usage report document, unchanged, under `report`. */
interface DigestPayload {
  since: UsageRange;
  report: UsageDocument;
}

/** What `x/-/limits` answers: the weekly samples the board keeps, as the terminal prints them. */
interface LimitsPayload {
  limitHistory: readonly {
    provider: string;
    /** Present only for an account Core named. */
    account?: LimitAccount;
    windowMinutes: number;
    /** `[observedAtMs, percentLeft, resetsAtMs]`, oldest first. */
    points: readonly (readonly [number, number, number])[];
  }[];
}

/** One plain sentence per reason, each saying what the person can do. */
const REASONS: Record<OwnerReadReason | 'no-session' | 'unreachable', string> = {
  not_installed:
    'Digest is not installed on your machine. Run `tmt extension install digest`, then reload this page.',
  core_unavailable: 'TMT on your machine did not answer. This page tries again shortly.',
  timeout: 'Your machine took too long to read usage. This page tries again shortly.',
  read_failed:
    'Your machine could not read usage. Run `tmt digest usage report` in a terminal to see it.',
  too_large:
    'The usage report is too large for the browser. Run `tmt digest usage report` in a terminal to see it.',
  not_sampled:
    'Your machine could not read usage. Run `tmt digest usage report` in a terminal to see it.',
  unknown:
    'Usage is not available right now. Run `tmt digest usage report` in a terminal to see it.',
  'no-session':
    'This browser has no owner session for your machine. Pair it from Remote to see your usage.',
  unreachable: 'Your machine did not answer. This page tries again shortly.',
};

/** Keep each reset's samples separate, including older windows still active this week. */
export function limitHistoryFrom(
  answer: OwnerReadAnswer<LimitsPayload>,
): readonly LimitHistory[] | undefined {
  if (answer.state !== 'ok') return undefined;
  const histories: unknown = answer.payload.limitHistory;
  if (!Array.isArray(histories)) return undefined;
  const isPoint = (point: unknown): point is readonly [number, number, number] =>
    Array.isArray(point) && point.length === 3 && point.every((value) => Number.isFinite(value));
  return histories.flatMap((entry: unknown) => {
    const history = entry as Partial<LimitsPayload['limitHistory'][number]> | null;
    if (
      typeof history?.provider !== 'string' ||
      !Number.isFinite(history.windowMinutes) ||
      !Array.isArray(history.points) ||
      (history.account != null && !isLimitAccount(history.account))
    )
      return [];
    const groups = new Map<number, { atMs: number; percentLeft: number }[]>();
    for (const [atMs, percentLeft, reset] of history.points.filter(isPoint)) {
      const points = groups.get(reset) ?? [];
      points.push({ atMs, percentLeft });
      groups.set(reset, points);
    }
    return [...groups].map(([resetsAtMs, points]) => ({
      provider: history.provider!,
      ...(history.account ? { account: history.account } : {}),
      windowMinutes: history.windowMinutes as number,
      resetsAtMs,
      points: points.sort((a, b) => a.atMs - b.atMs),
    }));
  });
}

/** A failed weekly read stays explicit; the selected usage range is never its fallback. */
export function allowanceFromAnswers(
  weekly: OwnerReadAnswer<DigestPayload>,
  limits: OwnerReadAnswer<LimitsPayload>,
): AllowanceReport {
  if (
    weekly.state !== 'ok' ||
    weekly.payload.since !== '7d' ||
    weekly.payload.report?.since !== '7d'
  )
    return { allowanceUnavailable: 'Allowance could not be read. This page tries again shortly.' };
  const limitHistory = limitHistoryFrom(limits);
  return { allowance: { ...weekly.payload.report, ...(limitHistory ? { limitHistory } : {}) } };
}

/** Selected usage and independently acquired allowance through the existing owner reads. */
export function reportFromAnswers(
  range: UsageRange,
  digest: OwnerReadAnswer<DigestPayload>,
  allowance: AllowanceReport,
): DigestReport {
  if (digest.state !== 'ok') {
    const reason = digest.state === 'unavailable' ? digest.reason : digest.state;
    return { range, sample: false, ...allowance, unavailable: REASONS[reason] };
  }
  const document = digest.payload.report;
  if (digest.payload.since !== range || document?.since !== range)
    return { range, sample: false, ...allowance, unavailable: REASONS.unknown };
  return { range, sample: false, document, ...allowance };
}

/** One source per mount: range switches share even an in-flight weekly read, never global state. */
export function createDigestSource(): DigestSource {
  let weekly: Promise<OwnerReadAnswer<DigestPayload>> | undefined;
  let allowance: Promise<AllowanceReport> | undefined;
  return {
    async report(
      range,
      signal = new AbortController().signal,
      refreshAllowance = false,
      interval = DEFAULT_INTERVAL,
    ) {
      if (refreshAllowance) {
        weekly = undefined;
        allowance = undefined;
      }
      const selected =
        range === '7d' && weekly ? weekly : ownerRead<DigestPayload>(`digest/${range}`, signal);
      // What Digest saved follows the selected range and interval: every switch and refresh reads
      // it again.
      const savings = readSavings(range, interval, signal);
      if (!allowance) {
        weekly = range === '7d' ? selected : ownerRead<DigestPayload>('digest/7d', signal);
        allowance = Promise.all([weekly, ownerRead<LimitsPayload>('limits', signal)]).then(
          ([weekly, limits]) => allowanceFromAnswers(weekly, limits),
        );
      }
      const [digest, snapshot, saved] = await Promise.all([selected, allowance, savings]);
      return { ...reportFromAnswers(range, digest, snapshot), savings: saved };
    },
  };
}

/** A count the delivery report names: a safe whole number from zero, else unknown (null); a value
 * is never coerced, and a null stays null (#6752). */
const count = (value: unknown): number | null =>
  Number.isSafeInteger(value) && (value as number) >= 0 ? (value as number) : null;
/** `measuredSaved` may be negative (Digest added wake-ups), so it is any safe whole number. */
const whole = (value: unknown): number | null =>
  Number.isSafeInteger(value) ? (value as number) : null;
const record = (value: unknown): Record<string, unknown> =>
  typeof value === 'object' && value !== null && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : {};
const text = (value: unknown) => (typeof value === 'string' ? value : null);

/** One row of `digest decisions --report` (digest `digest-v1.md`, Delivery report), as read. */
export interface SavingsFigures {
  messages: number | null;
  deliveries: number | null;
  /** Upper bound: every held message counted as its own wake-up. */
  turnsSaved: number | null;
  /** Measured: idle arrivals less their checklists' deliveries; null when none qualifies. */
  measuredSaved: number | null;
  /** Arrival to delivery, in ms; null when any of the three is unknown. */
  delay: { median: number; p90: number; max: number } | null;
  /** An estimate; `usdMicros` null with the report's reason when nothing could be priced. */
  avoidedCost: SavingsCost;
  /** The same arrivals batched at the read's interval; an estimate whose delays are lower bounds. */
  recomputed: { deliveries: number | null; delay: SavingsDelay | null } | null;
}

export interface SavingsDelay {
  median: number;
  p90: number;
  max: number;
}

/** Core's wake-up turns that ended in the range (#7347). */
export interface WakeUps {
  delivered: number | null;
  /** Complete samples. */
  measured: number | null;
  /** Turns with some tokens but not both boundary reads. */
  partial: number | null;
  /** Median input plus output tokens over the complete samples. */
  tokensMedian: number | null;
  /** Median priced cost of a complete wake-up; null with its reason when none could be priced. */
  cost: { usdMicros: number | null; lowerBound: boolean; reason: string | null };
}

/** Delivered messages by what their member was doing when each arrived. */
export interface Arrivals {
  idle: number | null;
  working: number | null;
  waiting: number | null;
  unknown: number | null;
}

/** The member's stored setting when the report was read; caps only on its own auto setting. */
export interface MemberSetting {
  mode: string;
  inherited: boolean;
  maxWaitMs: number | null;
  maxCount: number | null;
}

/**
 * The avoided cost as the report gives it (#6794): a member's only when every measured wake-up
 * had a price; the total the sum over `covered`, with every other member with a saving in
 * `unpriced` and no cost. A negative figure is Digest adding wake-ups. `covered` and `unpriced`
 * are null on a member's row and on a total from a Digest that does not list them.
 */
export interface SavingsCost {
  usdMicros: number | null;
  reason: string | null;
  lowerBound: boolean | null;
  covered:
    | {
        id: string;
        measuredSaved: number | null;
        usdMicros: number | null;
        lowerBound: boolean | null;
      }[]
    | null;
  unpriced:
    | { id: string; measuredSaved: number | null; models: string[]; reason: string | null }[]
    | null;
}

export interface SavingsMember extends SavingsFigures {
  id: string;
  /** Plain text for display; null when the roster could not name it. */
  name: string | null;
  /** The member's evidence covers the whole range; null without a coverage row. */
  complete: boolean | null;
  /** Null when Core could not answer its wake-up turns. */
  wakeUps: WakeUps | null;
  arrivals: Arrivals | null;
  /** Null when the settings could not be read. */
  setting: MemberSetting | null;
  /** Text the owner copies: try the interval, and put the setting back. */
  commands: { set: string; restore: string } | null;
}

export interface SavingsDocument {
  since: UsageRange;
  members: SavingsMember[];
  total: SavingsFigures;
  /** The price table the estimate used; null when the report names none. */
  pricing: { version: string; asOf: string; origin: string } | null;
  interval: SimulationInterval;
  /** What the report says about its own estimate, as it says it. */
  notes: string[];
}

export interface SavingsReport {
  range: UsageRange;
  interval: SimulationInterval;
  document?: SavingsDocument;
  /** Why it cannot be shown, in words the person can act on. */
  unavailable?: string;
}

function delayOf(value: unknown): SavingsDelay | null {
  const delay = record(value);
  const median = count(delay.median);
  const p90 = count(delay.p90);
  const max = count(delay.max);
  return median !== null && p90 !== null && max !== null ? { median, p90, max } : null;
}

function savingsFigures(row: Record<string, unknown>): SavingsFigures {
  const actual = record(row.actual);
  const recomputed = row.recomputed == null ? null : record(row.recomputed);
  const cost = record(row.avoidedCost);
  const rows = (value: unknown) =>
    Array.isArray(value)
      ? value
          .map(record)
          .filter(
            (entry): entry is Record<string, unknown> & { id: string } =>
              typeof entry.id === 'string',
          )
      : null;
  return {
    messages: count(row.messages),
    deliveries: count(actual.deliveries),
    turnsSaved: whole(row.turnsSaved),
    measuredSaved: whole(row.measuredSaved),
    delay: delayOf(actual.delayMs),
    recomputed: recomputed && {
      deliveries: count(recomputed.deliveries),
      delay: delayOf(recomputed.delayMs),
    },
    avoidedCost: {
      usdMicros: whole(cost.usdMicros),
      lowerBound: typeof cost.lowerBound === 'boolean' ? cost.lowerBound : null,
      reason: text(cost.reason),
      covered:
        rows(cost.covered)?.map((entry) => ({
          id: entry.id,
          measuredSaved: whole(entry.measuredSaved),
          usdMicros: whole(entry.usdMicros),
          lowerBound: typeof entry.lowerBound === 'boolean' ? entry.lowerBound : null,
        })) ?? null,
      unpriced:
        rows(cost.unpriced)?.map((entry) => ({
          id: entry.id,
          measuredSaved: whole(entry.measuredSaved),
          models: Array.isArray(entry.models)
            ? entry.models.filter((model): model is string => typeof model === 'string')
            : [],
          reason: text(entry.reason),
        })) ?? null,
    },
  };
}

function wakeUpsOf(value: unknown): WakeUps | null {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return null;
  const wake = value as Record<string, unknown>;
  const cost = record(wake.costPerWake);
  return {
    delivered: count(wake.delivered),
    measured: count(wake.measured),
    partial: count(wake.partial),
    tokensMedian: count(record(record(wake.tokensPerWake).measured).median),
    cost: {
      usdMicros: count(cost.medianUsdMicros),
      lowerBound: cost.lowerBound === true,
      reason: text(cost.reason),
    },
  };
}

function arrivalsOf(value: unknown): Arrivals | null {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return null;
  const arrivals = value as Record<string, unknown>;
  return {
    idle: count(arrivals.idle),
    working: count(arrivals.working),
    waiting: count(arrivals.waiting),
    unknown: count(arrivals.unknown),
  };
}

function settingOf(value: unknown): MemberSetting | null {
  const setting = record(value);
  if (typeof setting.mode !== 'string' || typeof setting.inherited !== 'boolean') return null;
  return {
    mode: setting.mode,
    inherited: setting.inherited,
    maxWaitMs: count(setting.maxWaitMs),
    maxCount: count(setting.maxCount),
  };
}

/** A Digest setting command as the report writes it: `tmt digest`, a shell-safe member and a
 * mode with its caps. Anything else is not offered for copying into a terminal. */
const COMMAND =
  /^tmt digest [A-Za-z0-9._][A-Za-z0-9._-]* [a-z0-9]+(?: --max-(?:wait|count) [a-z0-9]+)*$/;

/** The member a Digest command names, as Digest writes it: a shell-safe name, else the ID. */
function commandMember(id: string, name: string | null): string {
  return name !== null && /^[A-Za-z0-9._][A-Za-z0-9._-]*$/.test(name) ? name : id;
}

/** This row's own pair only: both name its member, and `set` tries the interval this read
 * simulated. Anything else offers no command (#7347). */
function commandsOf(
  value: unknown,
  member: string,
  interval: SimulationInterval,
): SavingsMember['commands'] {
  const commands = record(value);
  const restore = text(commands.restore);
  const set = text(commands.set);
  const own = `tmt digest ${member} `;
  if (
    restore === null ||
    !COMMAND.test(restore) ||
    !restore.startsWith(own) ||
    set !== `${own}${interval}`
  )
    return null;
  return { set, restore };
}

const SAVINGS_REASONS: Record<OwnerReadReason | 'no-session' | 'unreachable', string> = {
  not_installed:
    'Digest is not installed on your machine. Run `tmt extension install digest`, then reload this page.',
  core_unavailable: 'TMT on your machine did not answer. This page tries again shortly.',
  timeout: 'Your machine took too long to read what Digest saved. This page tries again shortly.',
  read_failed:
    'Your machine could not read what Digest saved. Run `tmt digest decisions --report` in a terminal to see it.',
  too_large:
    'The savings report is too large for the browser. Run `tmt digest decisions --report` in a terminal to see it.',
  not_sampled:
    'Your machine could not read what Digest saved. Run `tmt digest decisions --report` in a terminal to see it.',
  unknown:
    'What Digest saved is not available right now. Run `tmt digest decisions --report` in a terminal to see it.',
  'no-session':
    'This browser has no owner session for your machine. Pair it from Remote to see what Digest saved.',
  unreachable: 'Your machine did not answer. This page tries again shortly.',
};

/**
 * What `x/-/digest/savings/<range>/<interval>` answers, read to the figures the page shows
 * (#6751 D, #7347): the delivery report with its recomputed batches, for that range and interval.
 */
export function savingsFromAnswer(
  range: UsageRange,
  interval: SimulationInterval,
  answer: OwnerReadAnswer<{ since?: unknown; interval?: unknown; report?: unknown }>,
): SavingsReport {
  if (answer.state !== 'ok') {
    const reason = answer.state === 'unavailable' ? answer.reason : answer.state;
    return { range, interval, unavailable: SAVINGS_REASONS[reason] ?? SAVINGS_REASONS.unknown };
  }
  const report = record(answer.payload.report);
  const recompute = record(report.recompute);
  if (
    answer.payload.since !== range ||
    report.since !== range ||
    answer.payload.interval !== interval ||
    recompute.intervalMs !== INTERVAL_MS[interval] ||
    !Array.isArray(report.members)
  )
    return { range, interval, unavailable: SAVINGS_REASONS.unknown };
  const pricing = record(record(report.wakeMethod).pricing);
  return {
    range,
    interval,
    document: {
      since: range,
      members: report.members.flatMap((entry: unknown) => {
        const row = record(entry);
        if (typeof row.id !== 'string') return [];
        const coverage = row.coverage === null ? null : record(row.coverage);
        const name = typeof row.name === 'string' ? row.name : null;
        return [
          {
            id: row.id,
            name,
            complete: coverage && typeof coverage.complete === 'boolean' ? coverage.complete : null,
            ...savingsFigures(row),
            wakeUps: wakeUpsOf(row.wakeUps),
            arrivals: arrivalsOf(row.arrivals),
            setting: settingOf(row.setting),
            commands: commandsOf(row.commands, commandMember(row.id, name), interval),
          },
        ];
      }),
      total: savingsFigures(record(report.total)),
      pricing:
        pricing.basis === PRICING_BASIS &&
        isPriceDate(pricing.version) &&
        isPriceDate(pricing.asOf) &&
        typeof pricing.origin === 'string'
          ? { version: pricing.version, asOf: pricing.asOf, origin: pricing.origin }
          : null,
      interval,
      notes: Array.isArray(recompute.notes)
        ? recompute.notes.filter((note): note is string => typeof note === 'string')
        : [],
    },
  };
}

/** One read of what Digest saved over `range`, recomputed at `interval`; the page's refresh owns
 * the cadence. */
export async function readSavings(
  range: UsageRange,
  interval: SimulationInterval,
  signal: AbortSignal,
): Promise<SavingsReport> {
  return savingsFromAnswer(
    range,
    interval,
    await ownerRead(`digest/savings/${range}/${interval}`, signal),
  );
}
