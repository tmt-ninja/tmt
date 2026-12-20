/**
 * What the Colab settings page reads: the settings `tmt colab settings --json` prints. The
 * page depends only on `ColabSettingsSource`; the default source reports that the browser read
 * is unavailable. Missing values are never inferred from schema defaults.
 */
export interface ColabSettingsView {
  /** `serve` and `page create` open the browser. */
  open: boolean;
  /** Default inactivity period for an archive date. Null disables expiry. */
  pageExpiryDays: number | null;
  /** Only show this when the read supplies it. Do not fill gaps with a default. */
  agentPages?: boolean;
  /** Only the reported state and timing are displayable. Never render paths or raw diagnostics. */
  pageStore?: {
    state: 'on' | 'off' | 'closed' | 'stopped';
    sinceMs?: number;
    stopped?: { atMs?: number; differs?: readonly string[]; waiting?: readonly string[] };
  };
}
/** A missing browser read: the terminal handoff, never a current-value snapshot. */
export interface ColabSettingsUnavailable {
  unavailable: string;
  /** The terminal command that shows these settings. */
  command?: string;
}
export interface ColabSettingsSource {
  read(): Promise<ColabSettingsView | ColabSettingsUnavailable>;
}

/** The source the page reads by default. It needs a Colab read of these settings served to the
 * owner's browser; until then the page points to the terminal. */
export const colabSettingsSource: ColabSettingsSource = {
  async read() {
    return {
      unavailable: 'View current settings in the terminal',
      command: 'tmt colab settings',
    };
  },
};
