// Shared shell fragment for fixture barriers and invocation tracing. Inspect
// supported global socket/config options without changing the forwarded argv.
export const TMUX_COMMAND_INSPECTION = `
tmux_command=""
tmux_command_arg_count=0
tmux_last_arg=""
skip_option_value=0
for arg in "${'$'}@"; do
  if [ -n "${'$'}tmux_command" ]; then
    tmux_command_arg_count=${'$'}((tmux_command_arg_count + 1))
    tmux_last_arg="${'$'}arg"
    continue
  fi
  if [ "${'$'}skip_option_value" = "1" ]; then skip_option_value=0; continue; fi
  case "${'$'}arg" in
    -S|-L|-f) skip_option_value=1 ;;
    -*) ;;
    *) tmux_command="${'$'}arg" ;;
  esac
done
# TMT types only into a pane without a tmux mode: the typing command is the last
# word of an if-shell. The barriers and the trace name that command.
tmux_typed() {
  tmux_command="${'$'}1"
  tmux_command_arg_count=${'$'}((${'$'}# - 1))
  for tmux_last_arg; do :; done
}
case "${'$'}tmux_command ${'$'}*" in
  if-shell*"#{pane_in_mode}"*) eval "tmux_typed ${'$'}tmux_last_arg" ;;
esac
`;
