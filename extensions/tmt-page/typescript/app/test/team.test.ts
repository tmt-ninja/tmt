import { expect, it } from 'vite-plus/test';
import vectors from '../../../contracts/vectors/team-name-v1.json';
import { validateProjection } from '../src/fold-protocol.js';
import { validTeam } from '../src/team.js';

it('accepts a team name as the owner does (#7314)', () => {
  for (const { name, team, valid } of vectors.cases) expect(validTeam(team), name).toBe(valid);
});

it('folds a Work page with a team and refuses one that is not a team name (#7314)', () => {
  expect(() => validateProjection({ source: '', title: 'Work', team: 'tmt-gui' })).not.toThrow();
  expect(() => validateProjection({ source: '', title: 'Work', team: 'Tmt GUI' })).toThrow();
  expect(() => validateProjection({ source: '', title: 'Work', team: '' })).toThrow();
});
