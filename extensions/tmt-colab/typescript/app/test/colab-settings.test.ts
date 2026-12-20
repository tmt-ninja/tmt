import { expect, test } from 'vite-plus/test';
import { colabSettingsSource } from '../src/colab-settings-source.js';

test('the production source only hands off to the CLI without inventing a machine read', async () => {
  expect(await colabSettingsSource.read()).toEqual({
    unavailable: 'View current settings in the terminal',
    command: 'tmt colab settings',
  });
});
