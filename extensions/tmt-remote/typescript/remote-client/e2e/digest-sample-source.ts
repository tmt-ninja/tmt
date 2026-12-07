/**
 * Test-only stand-in for `digest-source.ts` in the shell harness: the product module with the
 * sample. `?seats=<n>`, `?one-provider` and `?asleep` pick the sample's shape; `?no-tokens` and
 * `?older-usage` the usage a report can lack; `?savings=partial|mixed|unpriced|older|unavailable|long|added|empty`
 * the state of what Digest saved; `?interval-fails=<interval>` and `?report-fails=<interval>` an
 * interval whose savings read, or whole report, the machine could not answer (#7347).
 */
import { mockDocument, mockSavings, type MockShape } from '../src/digest-mock.js';
import { savingsFromAnswer, type DigestSource } from '../src/digest-source.js';
export {
  DEFAULT_INTERVAL,
  SIMULATION_INTERVALS,
  USAGE_RANGES,
  pricingVersion,
  providerRecords,
} from '../src/digest-source.js';

export function sampleShape(search = location.search): MockShape {
  const params = new URLSearchParams(search);
  const seats = Number(params.get('seats'));
  return {
    ...(seats > 0 ? { seats } : {}),
    oneProvider: params.has('one-provider'),
    asleep: params.has('asleep'),
  };
}

const sampleSource: DigestSource = {
  async report(range, _signal, _refresh, interval = '5m') {
    if (new URLSearchParams(location.search).get('report-fails') === interval)
      return {
        range,
        sample: false,
        unavailable: 'Your machine did not answer. This page tries again shortly.',
      };
    const document = mockDocument(range, sampleShape());
    const allowance = mockDocument('7d', sampleShape());
    if (new URLSearchParams(location.search).has('stale-allowance'))
      for (const limit of allowance.limits) {
        limit.stale = true;
        limit.elapsedPercent = null;
        limit.paceDeltaPoints = null;
      }
    if (new URLSearchParams(location.search).has('missing-evidence')) {
      document.usage.seats = document.usage.seats.map((seat) => ({
        ...seat,
        coverage: { ...seat.coverage, complete: true, gap: false },
        series: seat.series.map((point) => ({ ...point, complete: true })),
      }));
      document.usage.unavailable = [
        {
          id: 'missing-seat',
          name: 'missing-seat',
          retired: false,
          reason: 'no_evidence',
          cause: 'not_sampled',
        },
        {
          id: 'idle-seat',
          name: 'idle-seat',
          retired: false,
          reason: 'no_evidence',
          cause: 'idle',
        },
      ];
      allowance.limits = [];
      document.limitsUnavailable = [{ line: 'claude', reason: 'not_sampled' }];
    }
    // `?no-tokens`: no seat has a reading in the range, so every seat is unavailable.
    if (new URLSearchParams(location.search).has('no-tokens')) {
      document.usage.unavailable = document.usage.seats.map((seat) => ({
        id: seat.id,
        name: seat.name,
        retired: false,
        reason: 'no_evidence' as const,
        cause: 'not_sampled' as const,
      }));
      document.usage.seats = [];
    }
    // `?older-usage`: a Digest from before Core's model attribution and window reached the report.
    if (new URLSearchParams(location.search).has('older-usage')) {
      delete document.window;
      document.usage.seats = document.usage.seats.map(
        ({ byModel: _byModel, unattributed: _unattributed, ...seat }) => seat,
      );
    }
    const count = Number(new URLSearchParams(location.search).get('providers'));
    for (let at = 1; at < count; at++)
      allowance.limits = [
        ...allowance.limits,
        { ...allowance.limits[0]!, provider: `sample-provider-${at}` },
      ];
    const saved = new URLSearchParams(location.search).get('savings');
    const savings =
      saved === 'unavailable' ||
      new URLSearchParams(location.search).get('interval-fails') === interval
        ? savingsFromAnswer(range, interval, {
            state: 'unavailable',
            observedAtMs: 1,
            reason: 'read_failed',
          })
        : {
            range,
            interval,
            document: mockSavings(
              range,
              saved === 'partial' || saved === 'mixed' || saved === 'unpriced' ? saved : 'whole',
              interval,
            ),
          };
    if (saved === 'floor' && savings.document) savings.document.total.avoidedCost.lowerBound = true;
    // `?savings=long`: long member names and large figures, where the table and tiles break first.
    if (saved === 'long' && savings.document) {
      const keys = ['messages', 'deliveries', 'turnsSaved', 'measuredSaved'] as const;
      const { members, total } = savings.document;
      for (const [index, member] of members.entries()) {
        const short = member.name;
        member.name = `${member.name}-reviewer-for-the-weekly-release-train-${index + 1}`;
        // The report's commands name the member as its name does (digest-source commandsOf), so a
        // renamed member's commands follow it.
        if (short && member.commands) {
          const rename = (command: string) =>
            command.replace(`tmt digest ${short} `, `tmt digest ${member.name} `);
          member.commands = {
            set: rename(member.commands.set),
            restore: rename(member.commands.restore),
          };
        }
        for (const key of keys) member[key] = member[key] === null ? null : member[key] * 4_321;
      }
      for (const key of keys) total[key] = total[key] === null ? null : total[key] * 4_321;
      if (total.avoidedCost.usdMicros !== null) total.avoidedCost.usdMicros *= 4_321;
    }
    // `?savings=empty`: Digest woke no member and held nothing in the range (#7347).
    if (saved === 'empty' && savings.document) savings.document.members = [];
    // `?savings=added`: Digest delivered more digests than there were idle arrivals (#7347).
    if (saved === 'added' && savings.document) {
      savings.document.total.measuredSaved = -497;
      savings.document.members[0]!.measuredSaved = -3;
    }
    // `?savings=older`: a Digest from before #6794 lists neither covered nor unpriced members.
    if (saved === 'older' && savings.document) {
      savings.document.total.avoidedCost.covered = null;
      savings.document.total.avoidedCost.unpriced = null;
    }
    return { range, sample: true, document, allowance, savings };
  },
};

export const createDigestSource = (): DigestSource => sampleSource;
