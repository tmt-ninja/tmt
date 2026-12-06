export default ({ React, ui }) => function Todo({ checked, children, indent, ...props }) {
  const [value, setValue] = React.useState(checked);
  React.useEffect(() => setValue(checked), [checked]);
  return React.createElement(ui.TodoBlock, { ...props, indent: indent === undefined ? undefined : Number(indent), checked: value, label: 'To-do', onCheckedChange: setValue }, children);
};
