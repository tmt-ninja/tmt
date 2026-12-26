const line = 'height:46px;margin-top:4px;border-radius:10px;box-sizing:border-box';
const field = `${line};padding:11px 14px;border:1px solid var(--tmt-ui-surface-rule);color:var(--tmt-ui-color-secondary)`;
const press = `${line};display:grid;place-items:center;font-weight:600`;
/** A made-up screen with buttons that stand too close, to have something to talk about. */
export const login = `<div style="padding:40px 28px 60px;font:15px/1.5 system-ui;color:var(--tmt-ui-color-text)">
<div style="font-size:26px;font-weight:700">Welcome back</div>
<div style="margin:4px 0 24px;color:var(--tmt-ui-color-secondary)">Log in to go on where you were</div>
<div style="${field}">Email</div><div style="${field}">Password</div>
<div style="${press};background:var(--tmt-ui-color-text);color:var(--tmt-ui-surface-paper)">Log in</div>
<div style="${press};background:var(--tmt-ui-surface-rule)">Create an account</div></div>`;
