type Git = (args: string[]) => string;
export const SCHEMA_STORES: readonly { readonly name: string; readonly tags: string | readonly string[] }[];
export function checkSchemaNumbers(git: Git, rev?: string): string[];
export function storesWithNewMigrations(git: Git, from: string, to: string): string[];
export function gitIn(cwd: string): Git;
