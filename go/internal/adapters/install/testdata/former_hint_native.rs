//! Prints native's hint about a retained former installation for the active
//! executable in argv[1], and nothing when there is none.
use std::path::PathBuf;
use tmt_adapters::native_install::retained_former_hint;

fn main() {
    let mut args = std::env::args_os().skip(1);
    let active = PathBuf::from(args.next().expect("the active executable"));
    assert!(args.next().is_none());
    if let Some(hint) = retained_former_hint(&active) {
        println!("{hint}");
    }
}
