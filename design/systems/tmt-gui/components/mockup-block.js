// A thin wrapper over the MockupBlock part, which owns the frame, the toolbar and the stages that
// hug their content. The tag resolves its preset and the page pin; the page runtime adds the shared portal.
export default ({ React, ui, pagePin }) =>
  function MockupBlockTag(props) {
    const system = props.system || pagePin.system;
    const lock = props.lock || pagePin.lock;
    const matchesLock =
      lock === pagePin.lock || (pagePin.lock !== 'follow' && lock === pagePin.version);
    const following = pagePin.lock === 'follow';
    const page = `${pagePin.system}@${pagePin.version}${following ? ' (following its draft)' : ''}`;
    // The notice names what differs and what to do about it; nothing about the page beyond its
    // own pin is revealed.
    let unavailable = false;
    if (system !== pagePin.system)
      unavailable = {
        heading: 'A different design system',
        message: `This stage asks for ${system}, but this page uses ${page}. Change the stage to use ${pagePin.system}, or open the page with ${system}.`,
      };
    else if (!matchesLock) {
      const [version] = lock.split('#');
      if (lock === 'follow')
        unavailable = {
          heading: 'A different version',
          message: `This stage follows the ${system} draft, but this page is locked to ${page}. Lock the stage to ${pagePin.version}, or open the page following the draft.`,
        };
      else if (following)
        unavailable = {
          heading: 'A different version',
          message: `This stage is locked to ${version}, but this page follows the ${system} draft. Leave the lock out so the stage follows the draft too, or open the page locked to ${version}.`,
        };
      else if (version !== pagePin.version)
        unavailable = {
          heading: 'A different version',
          message: `This stage is locked to ${version}, but this page is locked to ${pagePin.version}. Use ${pagePin.version} for the stage, or open the page locked to ${version}.`,
        };
      else
        unavailable = {
          heading: 'A different release hash',
          message: `This stage names ${version} with another hash than this page's ${page}, so it is not the same release. Use the page's lock for the stage, or leave the lock out.`,
        };
    }
    // Auto (the default) draws the content at its natural size; a width draws a stage of that
    // width, scaled to fit. `height` is legacy: the stage takes its content's height (#7244).
    const size =
      props.preset === '390' || props.preset === '1440'
        ? Number(props.preset)
        : props.preset === 'custom'
          ? Math.max(1, Math.min(4096, Number(props.width) || 390))
          : 'auto';
    const theme = ['light', 'dark', 'both'].includes(props.theme) ? props.theme : undefined;
    // `toolbar-labels` names Auto, Light, Dark, Both, Full screen, Close full screen, Mockup
    // settings and This mockup sets its own colours in the page's language, all eight or none: any
    // other count keeps the English words.
    return React.createElement(
      ui.MockupBlock,
      { system, version: lock, size, theme, unavailable, labels: props['toolbar-labels'] },
      props.children,
    );
  };
