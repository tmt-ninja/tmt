use super::*;

#[test]
fn terminal_ls_and_read_take_one_operand_and_nothing_else() {
    use crate::invocation::TerminalOperation;
    assert_eq!(
        parsed(&["terminal", "ls", "worker"]).invocation,
        Invocation::Terminal(TerminalOperation::List {
            member: "worker".into()
        })
    );
    assert_eq!(
        parsed(&["terminal", "read", "tmt/terminal/term_1"]).invocation,
        Invocation::Terminal(TerminalOperation::Read {
            terminal: "tmt/terminal/term_1".into()
        })
    );
    for words in [
        &["terminal", "read"][..],
        &["terminal", "ls"][..],
        &["terminal", "ls", "worker", "--identity", "lead"][..],
    ] {
        assert_eq!(
            parse(&args(words)).unwrap_err().code,
            "USAGE_ERROR",
            "{words:?}"
        );
    }
}
