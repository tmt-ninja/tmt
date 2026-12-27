import fs from 'node:fs';

/**
 * The rows of a JSON Lines log that another process may still be appending to; none before it
 * exists. Only a newline completes a row, so a partly written last line is left for the next read
 * (#7402). A complete line that is not JSON still throws.
 */
export function readJsonLines<Row>(file: string): Row[] {
  if (!fs.existsSync(file)) return [];
  const text = fs.readFileSync(file, 'utf8');
  return text
    .slice(0, text.lastIndexOf('\n') + 1)
    .split('\n')
    .filter(Boolean)
    .map((line) => JSON.parse(line) as Row);
}
