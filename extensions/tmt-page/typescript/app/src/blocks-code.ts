import { lateCode } from './code-unavailable.js';

/** The blocks' parts and editor, which load only for a page that has blocks (#6005). */
type BlocksCode = typeof import('./structured-page-live.js');

let loading: Promise<BlocksCode> | undefined;

export function loadBlocks(): Promise<BlocksCode> {
  return (loading ??= lateCode('blocks', import('./structured-page-live.js')).catch(
    (error: unknown) => {
      loading = undefined;
      throw error;
    },
  ));
}
