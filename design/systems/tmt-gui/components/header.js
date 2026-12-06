// BrowserHeader names its caption by an explicit id; the component gives it one, so a header with a
// caption draws instead of throwing (#7113: the Design overview draws its first example).
export default ({ React, ui }) => function Header({ heading = '', product = 'TMT', caption }) {
  const captionId = React.useId();
  return React.createElement(ui.BrowserHeader, {
    title: heading,
    productLabel: product,
    caption,
    captionId: caption === undefined ? undefined : captionId,
  });
};
